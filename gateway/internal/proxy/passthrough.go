package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const passthroughBufSize = 32 * 1024

var copyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, passthroughBufSize)
		return &buf
	},
}

// HTTPPassthrough is a default PassthroughHook implementation for same-protocol standard HTTP
// api_key upstreams. It copies the upstream response body through a pooled 32 KiB buffer while
// parsing SSE / JSON usage on the side, and withholds writing to the client on retryable statuses
// (408, 429, 5xx) so the pipeline can transparently fail over.
type HTTPPassthrough struct {
	Client *http.Client
}

// NewHTTPPassthrough creates a default HTTPPassthrough hook.
func NewHTTPPassthrough(client *http.Client) *HTTPPassthrough {
	if client == nil {
		client = &http.Client{}
	}
	return &HTTPPassthrough{Client: client}
}

// CanPassthrough reports whether call qualifies for zero-deserialization same-protocol passthrough.
func (h *HTTPPassthrough) CanPassthrough(req *types.Request, call types.UpstreamCall) bool {
	if req == nil || len(req.Raw) == 0 {
		return false
	}
	if req.InProtocol != call.Protocol {
		return false
	}
	if call.Upstream.AuthType != types.AuthAPIKey {
		return false
	}
	return endpointForProtocol(call.Upstream.Protocols, call.Protocol) != ""
}

// Passthrough forwards rawBody directly to the upstream endpoint and streams the response to w.
func (h *HTTPPassthrough) Passthrough(ctx context.Context, w http.ResponseWriter, call types.UpstreamCall, rawBody []byte) (PassthroughResult, error) {
	var res PassthroughResult
	baseURL := strings.TrimRight(endpointForProtocol(call.Upstream.Protocols, call.Protocol), "/")
	if baseURL == "" {
		return res, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			Status:     0,
			Body:       "missing protocol endpoint",
		}
	}

	targetURL := buildUpstreamURL(baseURL, call.Protocol, call.Model, call.Request != nil && call.Request.Stream)
	bodyToSend := rewriteModelInRawJSON(rawBody, call.Protocol, call.Model)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyToSend))
	if err != nil {
		return res, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			Status:     0,
			Err:        err,
		}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if call.Request != nil && call.Request.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}

	apiKey := resolveUpstreamAPIKey(call)
	applyUpstreamAuth(httpReq, call.Protocol, apiKey)
	for k, v := range call.Upstream.ExtraHeaders {
		httpReq.Header.Set(k, v)
	}

	start := time.Now()
	resp, err := h.Client.Do(httpReq)
	if err != nil {
		return res, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     0,
			Err:        err,
		}
	}
	defer resp.Body.Close()

	res.Status = resp.StatusCode
	if resp.StatusCode >= 400 {
		excerptBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return res, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     resp.StatusCode,
			Body:       obs.RedactText(string(excerptBytes), obs.MaxExcerptLen),
		}
	}

	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	res.HeaderWritten = true

	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	bufPtr := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bufPtr)
	buf := *bufPtr

	var sniffer usageSniffer
	firstChunk := true

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if firstChunk {
				res.FirstByteMs = time.Since(start).Milliseconds()
				firstChunk = false
			}
			chunk := buf[:n]
			sniffer.Feed(chunk)

			wn, writeErr := w.Write(chunk)
			res.BytesWritten += int64(wn)
			if canFlush {
				flusher.Flush()
			}
			if writeErr != nil {
				res.Usage = sniffer.Usage()
				return res, writeErr
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			res.Usage = sniffer.Usage()
			return res, readErr
		}
	}

	res.Usage = sniffer.Usage()
	return res, nil
}

func endpointForProtocol(p types.Protocols, proto types.Protocol) string {
	switch proto {
	case types.ProtocolChat:
		return p.Chat
	case types.ProtocolResponses:
		return p.Responses
	case types.ProtocolAnthropic:
		return p.Anthropic
	case types.ProtocolGemini:
		return p.Gemini
	default:
		return ""
	}
}

func buildUpstreamURL(baseURL string, proto types.Protocol, model string, stream bool) string {
	switch proto {
	case types.ProtocolAnthropic:
		if strings.HasSuffix(baseURL, "/v1") {
			return baseURL + "/messages"
		}
		return baseURL + "/v1/messages"
	case types.ProtocolChat:
		return baseURL + "/chat/completions"
	case types.ProtocolResponses:
		return baseURL + "/responses"
	case types.ProtocolGemini:
		if stream {
			return fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", baseURL, model)
		}
		return fmt.Sprintf("%s/models/%s:generateContent", baseURL, model)
	default:
		return baseURL
	}
}

func rewriteModelInRawJSON(raw []byte, proto types.Protocol, model string) []byte {
	if proto == types.ProtocolGemini || model == "" {
		return raw
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return raw
	}
	obj["model"] = encoded
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

func resolveUpstreamAPIKey(call types.UpstreamCall) string {
	if call.Account != nil && call.Account.TokenData.AccessToken != "" {
		return call.Account.TokenData.AccessToken
	}
	return call.Upstream.APIKey
}

func applyUpstreamAuth(req *http.Request, proto types.Protocol, apiKey string) {
	if apiKey == "" {
		return
	}
	switch proto {
	case types.ProtocolAnthropic:
		req.Header.Set("x-api-key", apiKey)
		if req.Header.Get("anthropic-version") == "" {
			req.Header.Set("anthropic-version", types.AnthropicVersion)
		}
	case types.ProtocolGemini:
		req.Header.Set("x-goog-api-key", apiKey)
	default:
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

func copyResponseHeaders(dst, src http.Header) {
	for k, vals := range src {
		lk := strings.ToLower(k)
		switch lk {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
			"te", "trailer", "transfer-encoding", "upgrade", "content-length",
			"access-control-allow-origin", "access-control-allow-methods", "access-control-allow-headers":
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

// usageSniffer scans streamed SSE lines or JSON payloads for token usage objects without
// buffering the entire response.
type usageSniffer struct {
	pending []byte
	usage   types.Usage
}

func (u *usageSniffer) Feed(chunk []byte) {
	u.pending = append(u.pending, chunk...)
	// Keep pending bounded if a single non-SSE payload is huge without newlines.
	if len(u.pending) > 256*1024 {
		u.inspectLine(u.pending)
		u.pending = u.pending[:0]
		return
	}
	for {
		idx := bytes.IndexByte(u.pending, 0x0a)
		if idx < 0 {
			break
		}
		line := bytes.TrimSpace(u.pending[:idx])
		u.pending = u.pending[idx+1:]
		if len(line) > 0 {
			u.inspectLine(line)
		}
	}
}

func (u *usageSniffer) Usage() types.Usage {
	if len(u.pending) > 0 {
		u.inspectLine(bytes.TrimSpace(u.pending))
		u.pending = u.pending[:0]
	}
	return u.usage.Normalized()
}

func (u *usageSniffer) inspectLine(line []byte) {
	if bytes.HasPrefix(line, []byte("data:")) {
		line = bytes.TrimSpace(line[5:])
	}
	if len(line) == 0 || line[0] != '{' {
		return
	}
	if !bytes.Contains(line, []byte("usage")) && !bytes.Contains(line, []byte("usageMetadata")) {
		return
	}
	var payload struct {
		Usage *struct {
			PromptTokens             int `json:"prompt_tokens"`
			CompletionTokens         int `json:"completion_tokens"`
			TotalTokens              int `json:"total_tokens"`
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
		Message *struct {
			Usage *struct {
				InputTokens              int `json:"input_tokens"`
				OutputTokens             int `json:"output_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		Response *struct {
			Usage *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		} `json:"response"`
		UsageMetadata *struct {
			PromptTokenCount        int `json:"promptTokenCount"`
			CandidatesTokenCount    int `json:"candidatesTokenCount"`
			TotalTokenCount         int `json:"totalTokenCount"`
			CachedContentTokenCount int `json:"cachedContentTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(line, &payload); err != nil {
		return
	}
	if payload.Usage != nil {
		if payload.Usage.InputTokens > 0 {
			u.usage.Input = payload.Usage.InputTokens
		} else if payload.Usage.PromptTokens > 0 {
			u.usage.Input = payload.Usage.PromptTokens
		}
		if payload.Usage.OutputTokens > 0 {
			u.usage.Output = payload.Usage.OutputTokens
		} else if payload.Usage.CompletionTokens > 0 {
			u.usage.Output = payload.Usage.CompletionTokens
		}
		if payload.Usage.CacheReadInputTokens > 0 {
			u.usage.CacheRead = payload.Usage.CacheReadInputTokens
		}
		if payload.Usage.CacheCreationInputTokens > 0 {
			u.usage.CacheWrite = payload.Usage.CacheCreationInputTokens
		}
		if payload.Usage.TotalTokens > 0 {
			u.usage.Total = payload.Usage.TotalTokens
		}
	}
	if payload.Message != nil && payload.Message.Usage != nil {
		if payload.Message.Usage.InputTokens > 0 {
			u.usage.Input = payload.Message.Usage.InputTokens
		}
		if payload.Message.Usage.OutputTokens > 0 {
			u.usage.Output = payload.Message.Usage.OutputTokens
		}
		if payload.Message.Usage.CacheReadInputTokens > 0 {
			u.usage.CacheRead = payload.Message.Usage.CacheReadInputTokens
		}
		if payload.Message.Usage.CacheCreationInputTokens > 0 {
			u.usage.CacheWrite = payload.Message.Usage.CacheCreationInputTokens
		}
	}
	if payload.Response != nil && payload.Response.Usage != nil {
		if payload.Response.Usage.InputTokens > 0 {
			u.usage.Input = payload.Response.Usage.InputTokens
		}
		if payload.Response.Usage.OutputTokens > 0 {
			u.usage.Output = payload.Response.Usage.OutputTokens
		}
		if payload.Response.Usage.TotalTokens > 0 {
			u.usage.Total = payload.Response.Usage.TotalTokens
		}
	}
	if payload.UsageMetadata != nil {
		if payload.UsageMetadata.PromptTokenCount > 0 {
			u.usage.Input = payload.UsageMetadata.PromptTokenCount
		}
		if payload.UsageMetadata.CandidatesTokenCount > 0 {
			u.usage.Output = payload.UsageMetadata.CandidatesTokenCount
		}
		if payload.UsageMetadata.CachedContentTokenCount > 0 {
			u.usage.CacheRead = payload.UsageMetadata.CachedContentTokenCount
		}
		if payload.UsageMetadata.TotalTokenCount > 0 {
			u.usage.Total = payload.UsageMetadata.TotalTokenCount
		}
	}
}

func accountIDOf(a *types.Account) string {
	if a == nil {
		return ""
	}
	return a.ID
}
