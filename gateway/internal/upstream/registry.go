package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/protocol"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

// TokenRefresher renews an account's credential when close to expiry.
// *oauth.TokenRefresher implements this interface.
type TokenRefresher interface {
	EnsureFresh(ctx context.Context, upstreamID string, authType types.AuthType, acc types.Account) (types.Account, error)
}

// NewRegistry builds an AdapterRegistry containing all 5 upstream adapters.
// If httpClient is nil a default client with 5-minute timeout is used.
// If refresher is nil, a default *oauth.TokenRefresher backed by httpClient and credWriter is created.
func NewRegistry(httpClient *http.Client, credWriter types.CredentialWriter, refresher TokenRefresher) types.AdapterRegistry {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Minute}
	}
	if refresher == nil {
		refresher = oauth.NewTokenRefresher(httpClient, credWriter)
	}
	return types.AdapterRegistry{
		types.AuthAPIKey:           NewAPIKeyAdapter(httpClient),
		types.AuthOAuthCopilot:     NewCopilotAdapter(httpClient, refresher),
		types.AuthOAuthOpenAICodex: NewCodexAdapter(httpClient, refresher),
		types.AuthOAuthGemini:      NewGeminiOAuthAdapter(httpClient, refresher),
		types.AuthCLIClaude:        NewCLIClaudeAdapter(httpClient, ""),
	}
}

// baseHTTPDoer handles common HTTP execution, same-protocol fast-path rewriting,
// response/stream decoding, and redacted UpstreamError wrapping.
type baseHTTPDoer struct {
	client *http.Client
}

// buildHTTPRequest renders the request payload and request object for a call. It sets the body's
// content type and, for a stream, the SSE Accept header, then applies applyHeaders.
func (b *baseHTTPDoer) buildHTTPRequest(
	ctx context.Context,
	call types.UpstreamCall,
	baseURL string,
	stream bool,
	applyHeaders func(h http.Header),
) (*http.Request, error) {
	reqURL, contentType, body, err := buildUpstreamHTTPPayload(baseURL, call.Protocol, call.Model, call.Request, stream, call.Upstream.ExtraBody)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", contentType)
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	if applyHeaders != nil {
		applyHeaders(httpReq.Header)
	}
	return httpReq, nil
}

// open sends the request and returns the raw response, leaving the body unread so a caller can
// inspect the status (for an authentication retry) before completing. The caller closes the body.
func (b *baseHTTPDoer) open(
	ctx context.Context,
	call types.UpstreamCall,
	baseURL string,
	stream bool,
	applyHeaders func(h http.Header),
) (*http.Response, error) {
	httpReq, err := b.buildHTTPRequest(ctx, call, baseURL, stream, applyHeaders)
	if err != nil {
		return nil, err
	}
	resp, err := b.client.Do(httpReq)
	if err != nil {
		return nil, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     0,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}
	return resp, nil
}

// completeSend reads and decodes a response into a full answer.
func (b *baseHTTPDoer) completeSend(call types.UpstreamCall, resp *http.Response) (*types.Response, error) {
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		return nil, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     resp.StatusCode,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     resp.StatusCode,
			Body:       RedactExcerpt(string(respBody)),
		}
	}
	decoded, err := protocol.DecodeUpstreamResponse(call.Protocol, respBody)
	if err != nil {
		return nil, &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     resp.StatusCode,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}
	if decoded.Model == "" {
		decoded.Model = call.Model
	}
	decoded.ReplyHeaders = copyReplyHeaders(call.Upstream.ReplyHeaders, resp.Header)
	return decoded, nil
}

// completeStream checks the status and decodes the response body as a stream.
func (b *baseHTTPDoer) completeStream(ctx context.Context, call types.UpstreamCall, resp *http.Response, events chan<- types.StreamEvent) error {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024))
		return &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     resp.StatusCode,
			Body:       RedactExcerpt(string(errBody)),
		}
	}
	return protocol.DecodeUpstreamStream(ctx, call.Protocol, resp.Body, events)
}

func (b *baseHTTPDoer) send(
	ctx context.Context,
	call types.UpstreamCall,
	baseURL string,
	applyHeaders func(h http.Header),
) (*types.Response, error) {
	resp, err := b.open(ctx, call, baseURL, false, applyHeaders)
	if err != nil {
		return nil, err
	}
	return b.completeSend(call, resp)
}

func (b *baseHTTPDoer) stream(
	ctx context.Context,
	call types.UpstreamCall,
	baseURL string,
	applyHeaders func(h http.Header),
	events chan<- types.StreamEvent,
) error {
	resp, err := b.open(ctx, call, baseURL, true, applyHeaders)
	if err != nil {
		return err
	}
	return b.completeStream(ctx, call, resp, events)
}

// copyReplyHeaders picks the named upstream response headers into a map for relaying to the client.
func copyReplyHeaders(names []string, header http.Header) map[string]string {
	if len(names) == 0 || header == nil {
		return nil
	}
	out := make(map[string]string, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if values, ok := header[http.CanonicalHeaderKey(name)]; ok && len(values) > 0 {
			out[name] = strings.Join(values, ", ")
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildUpstreamHTTPPayload(baseURL string, proto types.Protocol, model string, req *types.Request, stream bool, extraBody map[string]json.RawMessage) (fullURL, contentType string, body []byte, err error) {
	path, ct, encoded, err := protocol.EncodeUpstreamRequest(proto, model, req, stream)
	if err != nil {
		return "", "", nil, err
	}
	// Fast path: when inbound and outbound protocols match and stream flag matches,
	// rewrite only the top-level "model" field in req.Raw to preserve vendor extensions.
	if req != nil && req.InProtocol == proto && req.Stream == stream && len(req.Raw) > 0 {
		if rewritten, ok := protocol.RewriteModelInRawJSON(proto, req.Raw, model); ok {
			encoded = rewritten
		}
	}
	if len(extraBody) > 0 {
		encoded = mergeExtraBody(encoded, extraBody)
	}
	fullURL = joinBasePath(baseURL, path)
	return fullURL, ct, encoded, nil
}

// mergeExtraBody merges the upstream's ExtraBody fields into an encoded request body. A key that
// starts with "!" overwrites an existing field (the "!" is stripped); other keys are added only
// when the body does not already have them. A body that is not a JSON object is left unchanged.
func mergeExtraBody(body []byte, extra map[string]json.RawMessage) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body
	}
	for key, value := range extra {
		if key == "" {
			continue
		}
		if strings.HasPrefix(key, "!") {
			name := strings.TrimPrefix(key, "!")
			if name == "" {
				continue
			}
			obj[name] = value
			continue
		}
		if _, exists := obj[key]; !exists {
			obj[key] = value
		}
	}
	merged, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return merged
}

func joinBasePath(baseURL, relPath string) string {
	base := strings.TrimRight(baseURL, "/")
	if !strings.HasPrefix(relPath, "/") {
		relPath = "/" + relPath
	}
	return base + relPath
}

func applyExtraHeaders(h http.Header, extra map[string]string) {
	for k, v := range extra {
		if k != "" {
			h.Set(k, v)
		}
	}
}

// mergeBuiltHeaders merges BuildHeadersWithClient's result into an existing header set.
func mergeBuiltHeaders(h http.Header, u types.Upstream, acc *types.Account, req *types.Request, proto types.Protocol, client http.Header) {
	bh := BuildHeadersWithClient(u, acc, req, proto, client)
	for name, values := range bh {
		for _, v := range values {
			h.Set(name, v)
		}
	}
}

// doModelsGET executes a prepared model-list request and parses the response.
func doModelsGET(client *http.Client, u types.Upstream, accountID string, req *http.Request) ([]types.Model, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, &types.UpstreamError{UpstreamID: u.ID, AccountID: accountID, Status: 0, Body: RedactExcerpt(err.Error()), Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &types.UpstreamError{UpstreamID: u.ID, AccountID: accountID, Status: resp.StatusCode, Body: RedactExcerpt(string(body))}
	}
	return parseModelsPayload(body)
}

func accountIDOf(acc *types.Account) string {
	if acc == nil {
		return ""
	}
	return acc.ID
}

func findEndpoint(endpoints []types.ProtocolEndpoint, proto types.Protocol) (string, error) {
	for _, ep := range endpoints {
		if ep.Protocol == proto && ep.BaseURL != "" {
			return ep.BaseURL, nil
		}
	}
	if len(endpoints) > 0 && proto == "" {
		return endpoints[0].BaseURL, nil
	}
	return "", fmt.Errorf("protocol %q not configured on upstream: %w", proto, types.ErrUnsupported)
}

func fetchModelsFromURL(ctx context.Context, client *http.Client, upstreamID, accountID, modelsURL string, applyHeaders func(http.Header), extra map[string]string) ([]types.Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if applyHeaders != nil {
		applyHeaders(req.Header)
	}
	applyExtraHeaders(req.Header, extra)

	resp, err := client.Do(req)
	if err != nil {
		return nil, &types.UpstreamError{
			UpstreamID: upstreamID,
			AccountID:  accountID,
			Status:     0,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &types.UpstreamError{
			UpstreamID: upstreamID,
			AccountID:  accountID,
			Status:     resp.StatusCode,
			Body:       RedactExcerpt(string(body)),
		}
	}
	return parseModelsPayload(body)
}

func parseModelsPayload(body []byte) ([]types.Model, error) {
	// Support both OpenAI/Anthropic `{ "data": [{ "id": "...", "display_name": "..." }] }`
	// and Gemini `{ "models": [{ "name": "models/...", "displayName": "...", "inputTokenLimit": ... }] }`.
	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		Models []struct {
			Name             string `json:"name"`
			ID               string `json:"id"`
			DisplayName      string `json:"displayName"`
			InputTokenLimit  int    `json:"inputTokenLimit"`
			OutputTokenLimit int    `json:"outputTokenLimit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse models response: %w", err)
	}
	var models []types.Model
	seen := map[string]bool{}
	for _, d := range payload.Data {
		id := strings.TrimPrefix(d.ID, "models/")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := d.DisplayName
		if name == "" {
			name = d.Name
		}
		models = append(models, types.Model{ID: id, Name: name})
	}
	for _, m := range payload.Models {
		id := m.ID
		if id == "" {
			id = strings.TrimPrefix(m.Name, "models/")
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, types.Model{
			ID:              id,
			Name:            m.DisplayName,
			ContextWindow:   m.InputTokenLimit,
			MaxOutputTokens: m.OutputTokenLimit,
		})
	}
	if models == nil {
		models = []types.Model{}
	}
	return models, nil
}

const maxExcerptRunes = 500

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)token\s+[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{10,}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
}

// RedactExcerpt strips recognizable tokens/keys and truncates to at most 500 runes.
func RedactExcerpt(s string) string {
	s = strings.TrimSpace(s)
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, types.Redacted)
	}
	runes := []rune(s)
	if len(runes) > maxExcerptRunes {
		return string(runes[:maxExcerptRunes])
	}
	return s
}
