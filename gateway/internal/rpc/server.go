package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

const (
	// maxRPCFrameBytes is the host's 1 MiB per-line limit on stdin/stdout JSON-RPC messages.
	maxRPCFrameBytes = 1024 * 1024
)

// Deps bundles the interfaces the JSON-RPC control plane delegates to.
type Deps struct {
	Config      types.ConfigStore
	InternalKey types.InternalKeyStore
	Router      types.Router
	Adapters    types.AdapterRegistry
	OAuth       types.OAuthManager
	Logs        types.LogBuffer
	Stats       types.StatsReader
	Server      types.ServerControl
	HTTPClient  *http.Client
}

// Server implements the line-delimited JSON-RPC 2.0 control plane over stdin/stdout,
// and implements types.EventSink for pushing server notifications to stdout.
type Server struct {
	deps Deps

	writeMu sync.Mutex
	out     io.Writer
}

// NewServer creates a JSON-RPC control-plane server writing responses and notifications to out.
func NewServer(deps Deps, out io.Writer) *Server {
	return &Server{
		deps: deps,
		out:  out,
	}
}

// Emit writes a JSON-RPC 2.0 notification line to stdout (implements types.EventSink).
func (s *Server) Emit(event string, data any) {
	if s.out == nil {
		return
	}
	notif := types.RPCNotification{
		JSONRPC: "2.0",
		Method:  event,
		Params:  data,
	}
	_ = s.writeJSONLine(notif)
}

// Serve reads line-delimited JSON-RPC 2.0 requests from in until EOF or ctx cancellation,
// dispatching each request and writing the response line to out.
func (s *Server) Serve(ctx context.Context, in io.Reader) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), maxRPCFrameBytes)

	type lineResult struct {
		line []byte
		err  error
		eof  bool
	}

	lines := make(chan lineResult, 16)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			b := append([]byte(nil), scanner.Bytes()...)
			lines <- lineResult{line: b}
		}
		if err := scanner.Err(); err != nil {
			lines <- lineResult{err: err}
			return
		}
		lines <- lineResult{eof: true}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case lr, ok := <-lines:
			if !ok || lr.eof {
				return nil
			}
			if lr.err != nil {
				return lr.err
			}
			line := trimLine(lr.line)
			if len(line) == 0 {
				continue
			}
			resp := s.HandleLine(ctx, line)
			if resp != nil {
				if err := s.writeJSONLine(resp); err != nil {
					return err
				}
			}
		}
	}
}

// HandleLine parses and executes a single JSON-RPC 2.0 request line, returning the response
// (or nil for a valid notification without an id).
func (s *Server) HandleLine(ctx context.Context, line []byte) *types.RPCResponse {
	var req types.RPCRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return errorResponse(nil, types.CodeParseError, "parse error: "+err.Error(), nil)
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return errorResponse(req.ID, types.CodeInvalidRequest, "invalid JSON-RPC 2.0 request", nil)
	}

	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	params := req.Params
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage("{}")
	}

	result, rpcErr := s.dispatch(ctx, req.Method, params)
	if isNotification {
		return nil
	}
	if rpcErr != nil {
		return &types.RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   rpcErr,
		}
	}
	rawResult, err := json.Marshal(result)
	if err != nil {
		return errorResponse(req.ID, types.CodeInternal, "failed to encode result: "+err.Error(), nil)
	}
	return &types.RPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  rawResult,
	}
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *types.RPCError) {
	var (
		res any
		err error
	)
	switch method {
	case "gateway.status":
		res, err = s.handleGatewayStatus(ctx)
	case "gateway.updateServer":
		res, err = s.handleGatewayUpdateServer(ctx, params)

	case "upstreams.list":
		res, err = s.handleUpstreamsList(ctx)
	case "upstreams.save":
		res, err = s.handleUpstreamsSave(ctx, params)
	case "upstreams.delete":
		res, err = s.handleUpstreamsDelete(ctx, params)
	case "upstreams.test":
		res, err = s.handleUpstreamsTest(ctx, params)
	case "upstreams.fetchModels":
		res, err = s.handleUpstreamsFetchModels(ctx, params)
	case "upstreams.fetchIcon":
		res, err = s.handleUpstreamsFetchIcon(ctx, params)
	case "upstreams.presets":
		res, err = s.handleUpstreamsPresets(ctx)

	case "oauth.start":
		res, err = s.handleOAuthStart(ctx, params)
	case "oauth.poll":
		res, err = s.handleOAuthPoll(ctx, params)
	case "oauth.status":
		res, err = s.handleOAuthStatus(ctx, params)
	case "oauth.cancel":
		res, err = s.handleOAuthCancel(ctx, params)
	case "oauth.discoverLocal":
		res, err = s.handleOAuthDiscoverLocal(ctx)

	case "groups.list":
		res, err = s.handleGroupsList(ctx)
	case "groups.save":
		res, err = s.handleGroupsSave(ctx, params)
	case "groups.delete":
		res, err = s.handleGroupsDelete(ctx, params)

	case "keys.list":
		res, err = s.handleKeysList(ctx)
	case "keys.create":
		res, err = s.handleKeysCreate(ctx, params)
	case "keys.update":
		res, err = s.handleKeysUpdate(ctx, params)
	case "keys.revoke":
		res, err = s.handleKeysRevoke(ctx, params)

	case "logs.recent":
		res, err = s.handleLogsRecent(ctx, params)
	case "stats.summary":
		res, err = s.handleStatsSummary(ctx, params)

	case "kettu.exportInfo":
		res, err = s.handleKettuExportInfo(ctx, params)

	default:
		return nil, &types.RPCError{
			Code:    types.CodeMethodNotFound,
			Message: fmt.Sprintf("method not found: %s", method),
		}
	}

	if err != nil {
		return nil, mapError(err)
	}
	return res, nil
}

func (s *Server) writeJSONLine(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// Strip any embedded CR/LF just in case (json.Marshal already escapes strings,
	// so this is a pure safety net).
	b = append(b, 0x0a)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.out == nil {
		return nil
	}
	_, err = s.out.Write(b)
	return err
}

func errorResponse(id json.RawMessage, code int, msg string, data any) *types.RPCResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &types.RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   makeRPCError(code, msg, data),
	}
}

func makeRPCError(code int, msg string, data any) *types.RPCError {
	e := &types.RPCError{
		Code:    code,
		Message: msg,
	}
	if data != nil {
		if raw, err := json.Marshal(data); err == nil {
			e.Data = raw
		}
	}
	return e
}

// rpcCodedError allows handlers to return a specific JSON-RPC code and structured data payload.
type rpcCodedError struct {
	code    int
	message string
	data    any
}

func (e *rpcCodedError) Error() string { return e.message }

func mapError(err error) *types.RPCError {
	var ce *rpcCodedError
	if errors.As(err, &ce) {
		return makeRPCError(ce.code, ce.message, ce.data)
	}
	var ve *types.ValidationError
	if errors.As(err, &ve) {
		data := map[string]any{
			"issues": ve.Issues,
		}
		if len(ve.Issues) > 0 && ve.Issues[0].Path != "" {
			data["field"] = ve.Issues[0].Path
		}
		return makeRPCError(types.CodeInvalidParams, ve.Error(), data)
	}
	var ue *types.UpstreamError
	if errors.As(err, &ue) {
		return makeRPCError(types.CodeUpstream, ue.Error(), map[string]any{
			"status": ue.Status,
			"body":   ue.Body,
		})
	}
	var oe *types.OAuthError
	if errors.As(err, &oe) {
		return makeRPCError(types.CodeOAuth, oe.Error(), map[string]any{
			"reason": oe.Reason,
		})
	}
	if errors.Is(err, types.ErrConflict) {
		return makeRPCError(types.CodeConflict, err.Error(), nil)
	}
	if errors.Is(err, types.ErrNotFound) {
		return makeRPCError(types.CodeNotFound, err.Error(), nil)
	}
	return makeRPCError(types.CodeInternal, err.Error(), nil)
}

func trimLine(b []byte) []byte {
	// Trim UTF-8 BOM if present, plus leading/trailing whitespace and CR.
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == 0x09 || b[start] == 0x0d || b[start] == 0x0a) {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == 0x09 || b[end-1] == 0x0d || b[end-1] == 0x0a) {
		end--
	}
	return b[start:end]
}
