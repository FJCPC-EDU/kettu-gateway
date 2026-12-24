package protocol

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// DecodeRequest parses a client request body in the given wire protocol into the
// protocol-neutral types.Request. It preserves req.Raw for same-protocol fast-path rewriting.
func DecodeRequest(proto types.Protocol, modelFromPath string, body []byte) (*types.Request, error) {
	var req *types.Request
	var err error
	switch proto {
	case types.ProtocolChat:
		req, err = decodeChatRequest(body)
	case types.ProtocolResponses:
		req, err = decodeResponsesRequest(body)
	case types.ProtocolAnthropic:
		req, err = decodeAnthropicRequest(body)
	case types.ProtocolGemini:
		req, err = decodeGeminiRequest(modelFromPath, body)
	default:
		return nil, fmt.Errorf("protocol %q: %w", proto, types.ErrUnsupported)
	}
	if err != nil {
		return nil, err
	}
	req.InProtocol = proto
	if req.Model == "" && modelFromPath != "" {
		req.Model = strings.TrimPrefix(modelFromPath, "models/")
	}
	if len(body) > 0 {
		req.Raw = append(json.RawMessage(nil), body...)
	}
	return req, nil
}

// RewriteModelInRawJSON replaces the top-level "model" field in raw JSON when inbound
// and outbound protocols match, preserving all vendor-specific fields untouched.
// For Gemini, the model lives in the URL path so raw is returned unchanged.
func RewriteModelInRawJSON(proto types.Protocol, raw []byte, upstreamModel string) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	if proto == types.ProtocolGemini {
		if !json.Valid(trimmed) {
			return nil, false
		}
		out := make([]byte, len(trimmed))
		copy(out, trimmed)
		return out, true
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, false
	}
	modelBytes, err := json.Marshal(upstreamModel)
	if err != nil {
		return nil, false
	}
	obj["model"] = modelBytes
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, false
	}
	return out, true
}

// EncodeUpstreamRequest encodes a protocol-neutral Request into the wire format of proto.
// Returned path is relative to the upstream protocol endpoint root (e.g. "/chat/completions").
func EncodeUpstreamRequest(proto types.Protocol, model string, req *types.Request, stream bool) (path string, contentType string, body []byte, err error) {
	if req == nil {
		return "", "", nil, errors.New("nil request")
	}
	if model == "" {
		model = req.Model
	}
	switch proto {
	case types.ProtocolChat:
		return encodeChatRequest(model, req, stream)
	case types.ProtocolResponses:
		return encodeResponsesRequest(model, req, stream)
	case types.ProtocolAnthropic:
		return encodeAnthropicRequest(model, req, stream)
	case types.ProtocolGemini:
		return encodeGeminiRequest(model, req, stream)
	default:
		return "", "", nil, fmt.Errorf("protocol %q: %w", proto, types.ErrUnsupported)
	}
}

// DecodeUpstreamResponse parses a non-streaming upstream HTTP response body into types.Response.
func DecodeUpstreamResponse(proto types.Protocol, body []byte) (*types.Response, error) {
	switch proto {
	case types.ProtocolChat:
		return decodeChatResponse(body)
	case types.ProtocolResponses:
		return decodeResponsesResponse(body)
	case types.ProtocolAnthropic:
		return decodeAnthropicResponse(body)
	case types.ProtocolGemini:
		return decodeGeminiResponse(body)
	default:
		return nil, fmt.Errorf("protocol %q: %w", proto, types.ErrUnsupported)
	}
}

// DecodeUpstreamStream reads an SSE stream from r, converting it incrementally into
// protocol-neutral StreamEvents sent on events. It supports arbitrarily long SSE lines
// without bufio.Scanner's 64KB limit and respects ctx cancellation.
func DecodeUpstreamStream(ctx context.Context, proto types.Protocol, r io.Reader, events chan<- types.StreamEvent) error {
	switch proto {
	case types.ProtocolChat:
		return decodeChatStream(ctx, r, events)
	case types.ProtocolResponses:
		return decodeResponsesStream(ctx, r, events)
	case types.ProtocolAnthropic:
		return decodeAnthropicStream(ctx, r, events)
	case types.ProtocolGemini:
		return decodeGeminiStream(ctx, r, events)
	default:
		return fmt.Errorf("protocol %q: %w", proto, types.ErrUnsupported)
	}
}

// WriteClientResponse encodes a complete Response into the client's protocol and writes it to w.
func WriteClientResponse(w http.ResponseWriter, proto types.Protocol, resp *types.Response) error {
	if resp == nil {
		return errors.New("nil response")
	}
	var payload any
	switch proto {
	case types.ProtocolChat:
		payload = buildChatResponse(resp)
	case types.ProtocolResponses:
		payload = buildResponsesResponse(resp)
	case types.ProtocolAnthropic:
		payload = buildAnthropicResponse(resp)
	case types.ProtocolGemini:
		payload = buildGeminiResponse(resp)
	default:
		return fmt.Errorf("protocol %q: %w", proto, types.ErrUnsupported)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	return json.NewEncoder(w).Encode(payload)
}

// WriteClientStream consumes StreamEvents from events and writes SSE frames in proto to w,
// flushing after every frame. It returns the aggregated Usage observed in the stream.
func WriteClientStream(ctx context.Context, w http.ResponseWriter, proto types.Protocol, model string, events <-chan types.StreamEvent) (types.Usage, error) {
	switch proto {
	case types.ProtocolChat:
		return writeChatStream(ctx, w, model, events)
	case types.ProtocolResponses:
		return writeResponsesStream(ctx, w, model, events)
	case types.ProtocolAnthropic:
		return writeAnthropicStream(ctx, w, model, events)
	case types.ProtocolGemini:
		return writeGeminiStream(ctx, w, model, events)
	default:
		return types.Usage{}, fmt.Errorf("protocol %q: %w", proto, types.ErrUnsupported)
	}
}

// WriteClientError writes a protocol-standard error JSON body with the given HTTP status.
func WriteClientError(w http.ResponseWriter, proto types.Protocol, status int, errType, message string) {
	if status <= 0 {
		status = http.StatusInternalServerError
	}
	if errType == "" {
		errType = defaultErrorType(status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	var body any
	switch proto {
	case types.ProtocolAnthropic:
		body = map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    errType,
				"message": message,
			},
		}
	case types.ProtocolGemini:
		body = map[string]any{
			"error": map[string]any{
				"code":    status,
				"message": message,
				"status":  geminiErrorStatus(status, errType),
			},
		}
	default: // chat & responses use OpenAI error envelope
		body = map[string]any{
			"error": map[string]any{
				"message": message,
				"type":    errType,
				"code":    errType,
			},
		}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func defaultErrorType(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return "overloaded_error"
	default:
		return "api_error"
	}
}

func geminiErrorStatus(status int, errType string) string {
	switch status {
	case http.StatusBadRequest:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	default:
		if errType != "" {
			return strings.ToUpper(errType)
		}
		return "INTERNAL"
	}
}

// sseFrame is one parsed Server-Sent Event.
type sseFrame struct {
	Event string
	Data  string
}

// sseReader reads SSE frames line-by-line using bufio.Reader.ReadBytes so arbitrarily long
// lines (e.g. >64KB tool call arguments or base64 data) are never truncated.
type sseReader struct {
	br *bufio.Reader
}

func newSSEReader(r io.Reader) *sseReader {
	return &sseReader{br: bufio.NewReaderSize(r, 32*1024)}
}

const (
	newlineByte = byte(10)
	newlineStr  = string(byte(10))
	crlfStr     = string(byte(13)) + string(byte(10))
)

// Next returns the next non-empty SSE frame, or io.EOF when the stream ends.
func (s *sseReader) Next() (sseFrame, error) {
	var frame sseFrame
	var dataLines []string
	hasField := false

	for {
		lineBytes, err := s.br.ReadBytes(newlineByte)
		if len(lineBytes) > 0 {
			line := strings.TrimRight(string(lineBytes), crlfStr)
			if line == "" {
				if hasField {
					frame.Data = strings.Join(dataLines, newlineStr)
					return frame, nil
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				// SSE comment line
				if err == io.EOF {
					break
				}
				continue
			}
			field, val, found := strings.Cut(line, ":")
			if found && strings.HasPrefix(val, " ") {
				val = val[1:]
			}
			switch field {
			case "event":
				frame.Event = val
				hasField = true
			case "data":
				dataLines = append(dataLines, val)
				hasField = true
			}
		}
		if err != nil {
			if err == io.EOF {
				if hasField {
					frame.Data = strings.Join(dataLines, newlineStr)
					return frame, nil
				}
				return sseFrame{}, io.EOF
			}
			return sseFrame{}, err
		}
	}
	if hasField {
		frame.Data = strings.Join(dataLines, newlineStr)
		return frame, nil
	}
	return sseFrame{}, io.EOF
}

// sendEvent delivers ev to events unless ctx is cancelled.
func sendEvent(ctx context.Context, events chan<- types.StreamEvent, ev types.StreamEvent) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case events <- ev:
		return nil
	}
}

// prepareSSEHeaders sets standard SSE headers and returns the http.Flusher if supported.
func prepareSSEHeaders(w http.ResponseWriter) http.Flusher {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	return flusher
}

func writeSSEData(w io.Writer, flusher http.Flusher, event string, payload any) error {
	var data []byte
	var err error
	switch v := payload.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		data, err = json.Marshal(v)
		if err != nil {
			return err
		}
	}
	if event != "" {
		if _, err := fmt.Fprintf(w, "event: %s"+newlineStr, event); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s"+newlineStr+newlineStr, data); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

// parseImageURL parses either a data URL ("data:image/png;base64,...") or a regular HTTP(S) URL.
func parseImageURL(raw string) *types.Image {
	if strings.HasPrefix(raw, "data:") {
		rest := strings.TrimPrefix(raw, "data:")
		meta, payload, ok := strings.Cut(rest, ",")
		if ok {
			mediaType := strings.TrimSuffix(meta, ";base64")
			if mediaType == "" {
				mediaType = "image/png"
			}
			return &types.Image{
				MediaType: mediaType,
				Data:      payload,
			}
		}
	}
	return &types.Image{URL: raw}
}

// imageToURL returns a data URL if img has inline base64 data, otherwise img.URL.
func imageToURL(img *types.Image) string {
	if img == nil {
		return ""
	}
	if img.Data != "" {
		mt := img.MediaType
		if mt == "" {
			mt = "image/png"
		}
		return "data:" + mt + ";base64," + img.Data
	}
	return img.URL
}

// collectSystemText gathers all text from req.System and any RoleSystem messages in req.Messages.
func collectSystemText(req *types.Request) string {
	var parts []string
	for _, m := range req.System {
		for _, p := range m.Parts {
			if p.Kind == types.PartText && p.Text != "" {
				parts = append(parts, p.Text)
			}
		}
	}
	for _, m := range req.Messages {
		if m.Role != types.RoleSystem {
			continue
		}
		for _, p := range m.Parts {
			if p.Kind == types.PartText && p.Text != "" {
				parts = append(parts, p.Text)
			}
		}
	}
	return strings.Join(parts, newlineStr)
}

// toolResultText extracts text from a ToolResult's content parts.
func toolResultText(tr *types.ToolResult) string {
	if tr == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range tr.Content {
		if p.Kind == types.PartText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// ensureJSONObject returns raw if it is valid JSON, or "{}" otherwise.
func ensureJSONObject(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return json.RawMessage(`{}`)
	}
	return trimmed
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
