package kettubridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"
)

// JSON-RPC 2.0 error codes shared with the Kettu host and the old gateway
// control plane (docs/contracts/rpc-protocol.md §1.3).
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32000
	CodeConflict       = -32001
	CodeNotFound       = -32002
)

// maxFrameBytes bounds one incoming JSON-RPC line. The Kettu host refuses to
// send a message over 1 MiB; the bridge allows some slack and answers an
// oversized line with a parse error instead of buffering without end.
const maxFrameBytes = 4 << 20

// RPCError is a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return e.Message }

func rpcError(code int, msg string, data any) *RPCError {
	return &RPCError{Code: code, Message: msg, Data: data}
}

func invalidParams(field, msg string) *RPCError {
	return &RPCError{Code: CodeInvalidParams, Message: msg, Data: map[string]any{"field": field}}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

func errorResponse(id json.RawMessage, err *RPCError) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: err}
}

// Serve runs the line-delimited JSON-RPC 2.0 control plane over in/out until
// in reaches EOF or ctx is cancelled. Requests are dispatched concurrently so a
// slow HTTP request (an upstream test, a large state read) never blocks the
// events or the requests behind it; responses carry their request id and may
// arrive out of order, as JSON-RPC allows.
func (b *Bridge) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	b.setOut(out)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopEvents := b.startEvents(runCtx)
	defer stopEvents()

	reader := bufio.NewReaderSize(in, 64*1024)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	pending := make(chan struct{}, 64) // match the page limit, leaving cancel frames unblocked

	// Read separately: a pipe can stay open after the parent is cancelled.
	type frame struct {
		line []byte
		err  error
	}
	frames := make(chan frame)
	go func() {
		for {
			line, err := readFrame(reader)
			select {
			case frames <- frame{line, err}:
			case <-runCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var readErr error
loop:
	for {
		select {
		case <-ctx.Done():
			if closer, ok := in.(io.Closer); ok {
				go closer.Close()
			}
			break loop
		case f := <-frames:
			line := bytes.TrimSpace(f.line)
			if len(line) > maxFrameBytes {
				_ = b.writeJSON(errorResponse(nil, rpcError(CodeParseError, fmt.Sprintf("request line exceeds %d bytes", maxFrameBytes), nil)))
			} else if len(line) > 0 {
				var req rpcRequest
				if err := json.Unmarshal(line, &req); err != nil {
					_ = b.writeJSON(errorResponse(nil, rpcError(CodeParseError, "parse error: "+err.Error(), nil)))
				} else if req.Method == "cancel" {
					if resp := b.handleRequest(runCtx, req); resp != nil {
						_ = b.writeJSON(resp)
					}
				} else {
					// Register before the next frame, so an immediate cancel cannot race dispatch.
					reqCtx, release := b.trackRequest(runCtx, string(bytes.TrimSpace(req.ID)))
					select {
					case pending <- struct{}{}:
						wg.Add(1)
						go func() {
							defer wg.Done()
							defer release()
							defer func() { <-pending }()
							select {
							case sem <- struct{}{}:
								defer func() { <-sem }()
							case <-reqCtx.Done():
							}
							if runCtx.Err() != nil {
								return
							}
							if resp := b.handleRequest(reqCtx, req); resp != nil && runCtx.Err() == nil {
								_ = b.writeJSON(resp)
							}
						}()
					default:
						release()
						if len(req.ID) > 0 {
							_ = b.writeJSON(errorResponse(req.ID, rpcError(CodeConflict, "too many pending requests", nil)))
						}
					}
				}
			}
			if f.err != nil {
				if !errors.Is(f.err, io.EOF) && ctx.Err() == nil {
					readErr = f.err
					cancel()
				}
				break loop
			}
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return readErr
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	return readErr
}

func readFrame(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf) > maxFrameBytes*2 {
				// Discard the rest of this oversized line without buffering it.
				for errors.Is(err, bufio.ErrBufferFull) {
					_, err = r.ReadSlice('\n')
				}
				if err != nil && !errors.Is(err, io.EOF) {
					return nil, err
				}
				return buf, nil
			}
			continue
		}
		if len(buf) > 0 && buf[len(buf)-1] == '\n' {
			buf = buf[:len(buf)-1]
		}
		if len(buf) > 0 && buf[len(buf)-1] == '\r' {
			buf = buf[:len(buf)-1]
		}
		return buf, err
	}
}

func (b *Bridge) handleLine(ctx context.Context, line []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return errorResponse(nil, rpcError(CodeParseError, "parse error: "+err.Error(), nil))
	}
	reqCtx, release := b.trackRequest(ctx, string(bytes.TrimSpace(req.ID)))
	defer release()
	return b.handleRequest(reqCtx, req)
}

func (b *Bridge) handleRequest(ctx context.Context, req rpcRequest) *rpcResponse {
	if req.JSONRPC != "2.0" || req.Method == "" {
		return errorResponse(req.ID, rpcError(CodeInvalidRequest, "invalid JSON-RPC 2.0 request", nil))
	}
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	params := req.Params
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage("{}")
	}

	// Bound the request to its own cancel frame: a "cancel" notification
	// naming this request's id cancels it (long-running pickers answer
	// canceled at once).
	result, rpcErr := b.dispatch(ctx, req.Method, params)
	if isNotification {
		return nil
	}
	if rpcErr != nil {
		return errorResponse(req.ID, rpcErr)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return errorResponse(req.ID, rpcError(CodeInternal, "failed to encode result: "+err.Error(), nil))
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: raw}
}

func (b *Bridge) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	var (
		res any
		err error
	)
	// A long dialog (bridge.chooseFolder: the user may leave it open) still
	// closes when the caller sends {"method":"cancel","params":{"id":<the
	// request's id>}}: the request's context is cancelled and it answers
	// {path:"", canceled:true} at once. The cancel frame itself has no
	// response.
	if method == "cancel" {
		b.cancelRequest(params)
		return nil, nil
	}
	// Both the worker slot and cancellation can become ready together.
	if ctx.Err() != nil {
		switch method {
		case "bridge.chooseFolder", "bridge.saveDialog", "bridge.openDialog", "bridge.saveExport", "bridge.saveWords":
			return map[string]any{"path": "", "canceled": true}, nil
		case "http.request":
			var p httpRequestParams
			if json.Unmarshal(params, &p) == nil && isPluginPicker(p) {
				return httpInlineResponse{Status: 200, Headers: map[string]string{"content-type": "application/json"}, Body: `{"dir":""}`}, nil
			}
		}
		return nil, rpcError(CodeInternal, "request cancelled: "+ctx.Err().Error(), nil)
	}
	switch method {
	case "http.request":
		res, err = b.handleHTTPRequest(ctx, params)
	case "http.chunk":
		res, err = b.handleHTTPChunk(params)
	case "bridge.exportInfo", "kettu.exportInfo":
		res, err = b.handleExportInfo(params)
	case "bridge.uiState.get":
		res, err = b.handleUIStateGet(params)
	case "bridge.uiState.set":
		res, err = b.handleUIStateSet(params)
	case "bridge.icon":
		res, err = b.handleIcon(ctx, params)
	case "bridge.migration":
		res, err = b.handleMigration(ctx, params)
	case "gateway.status":
		res, err = b.handleGatewayStatus(), nil
	case "bridge.lan":
		res, err = b.handleLan(params)
	case "bridge.capabilities":
		res, err = b.handleCapabilities(params)
	case "bridge.chooseFolder":
		res, err = b.handleChooseFolder(ctx, params)
	case "bridge.saveDialog":
		res, err = b.handleSaveDialog(ctx, params, nil)
	case "bridge.openDialog":
		res, err = b.handleOpenDialog(ctx, params)
	case "bridge.saveWords":
		res, err = b.handleSaveWords(ctx, params)
	case "bridge.saveExport":
		res, err = b.handleSaveExport(ctx, params)
	case "bridge.saveFile":
		res, err = b.handleSaveFile(ctx, params)
	case "bridge.readFile":
		res, err = b.handleReadFile(params)
	case "bridge.openPath":
		res, err = b.handleOpenPath(params)
	default:
		return nil, rpcError(CodeMethodNotFound, "method not found: "+method, nil)
	}
	if err != nil {
		var re *RPCError
		if errors.As(err, &re) {
			return nil, re
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, rpcError(CodeInternal, "request cancelled: "+err.Error(), nil)
		}
		return nil, rpcError(CodeInternal, err.Error(), nil)
	}
	return res, nil
}

func (b *Bridge) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// Kettu discards oversized stdout lines before Tier 2 sees the id.
	// Measure the actual envelope, including JSON escaping, not the raw file.
	const messageLimit = 1_000_000
	if len(data) > messageLimit {
		resp, ok := v.(*rpcResponse)
		if !ok {
			log.Print("[kettugw] notification exceeds the 1 MB message limit")
			return nil
		}
		tooLarge := rpcError(CodeInternal, "Response exceeds the 1 MB message limit", nil)
		data, err = json.Marshal(errorResponse(resp.ID, tooLarge))
		if err != nil || len(data) > messageLimit { // even the supplied id cannot fit
			data, _ = json.Marshal(errorResponse(nil, tooLarge))
		}
	}
	// json.Marshal escapes CR/LF inside strings; this is the only line break.
	data = append(data, '\n')
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if b.out == nil {
		return nil
	}
	_, err = b.out.Write(data)
	return err
}

func (b *Bridge) emitNotification(method string, params any) error {
	return b.writeJSON(rpcNotification{JSONRPC: "2.0", Method: method, Params: params})
}

// trackRequest registers a cancellable context for one incoming request id
// so a later {"method":"cancel","params":{"id":id}} notification can stop
// it. Requests without an id share the parent context.
func (b *Bridge) trackRequest(parent context.Context, id string) (context.Context, func()) {
	if id == "" || id == "null" {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	b.reqMu.Lock()
	b.reqCancels[id] = cancel
	b.reqMu.Unlock()
	return ctx, func() {
		b.reqMu.Lock()
		delete(b.reqCancels, id)
		b.reqMu.Unlock()
		cancel()
	}
}

func (b *Bridge) cancelRequest(raw json.RawMessage) {
	var p struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	id := string(bytes.TrimSpace(p.ID))
	if id == "" || id == "null" {
		return
	}
	b.reqMu.Lock()
	cancel := b.reqCancels[id]
	b.reqMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
