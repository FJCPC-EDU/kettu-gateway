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

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/protocol"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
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

func (b *baseHTTPDoer) send(
	ctx context.Context,
	call types.UpstreamCall,
	baseURL string,
	applyHeaders func(h http.Header),
) (*types.Response, error) {
	reqURL, contentType, body, err := buildUpstreamHTTPPayload(baseURL, call.Protocol, call.Model, call.Request, false)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", contentType)
	if applyHeaders != nil {
		applyHeaders(httpReq.Header)
	}
	applyExtraHeaders(httpReq.Header, call.Upstream.ExtraHeaders)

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
	return decoded, nil
}

func (b *baseHTTPDoer) stream(
	ctx context.Context,
	call types.UpstreamCall,
	baseURL string,
	applyHeaders func(h http.Header),
	events chan<- types.StreamEvent,
) error {
	reqURL, contentType, body, err := buildUpstreamHTTPPayload(baseURL, call.Protocol, call.Model, call.Request, true)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", contentType)
	httpReq.Header.Set("Accept", "text/event-stream")
	if applyHeaders != nil {
		applyHeaders(httpReq.Header)
	}
	applyExtraHeaders(httpReq.Header, call.Upstream.ExtraHeaders)

	resp, err := b.client.Do(httpReq)
	if err != nil {
		return &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     0,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}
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

func buildUpstreamHTTPPayload(baseURL string, proto types.Protocol, model string, req *types.Request, stream bool) (fullURL, contentType string, body []byte, err error) {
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
	fullURL = joinBasePath(baseURL, path)
	return fullURL, ct, encoded, nil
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
