package upstream

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

// APIKeyAdapter talks to standard API-key upstreams across all four protocols.
type APIKeyAdapter struct {
	doer baseHTTPDoer

	// geminiBearers remembers, per upstream id + host, a relay Gemini API that took the key as an
	// Authorization: Bearer token after refusing it in x-goog-api-key (Magpie gemini_relay.go).
	geminiMu      sync.Mutex
	geminiBearers map[string]bool
}

var _ types.UpstreamAdapter = (*APIKeyAdapter)(nil)

// NewAPIKeyAdapter creates an adapter for types.AuthAPIKey upstreams.
func NewAPIKeyAdapter(client *http.Client) *APIKeyAdapter {
	return &APIKeyAdapter{doer: baseHTTPDoer{client: client}}
}

func (a *APIKeyAdapter) AuthType() types.AuthType {
	return types.AuthAPIKey
}

func (a *APIKeyAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	var eps []types.ProtocolEndpoint
	if u.Protocols.Anthropic != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolAnthropic, BaseURL: u.Protocols.Anthropic})
	}
	if u.Protocols.Responses != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolResponses, BaseURL: u.Protocols.Responses})
	}
	if u.Protocols.Chat != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolChat, BaseURL: u.Protocols.Chat})
	}
	if u.Protocols.Gemini != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolGemini, BaseURL: u.Protocols.Gemini})
	}
	return eps
}

// applyFn returns the header callback for a call, merging BuildHeaders into the request headers and
// forcing a Bearer token for a Gemini relay when asked.
func (a *APIKeyAdapter) applyFn(call types.UpstreamCall, baseURL string, bearer bool) func(http.Header) {
	key := apiKeyOf(call.Upstream, call.Account)
	return func(h http.Header) {
		bh := BuildHeadersWithClient(call.Upstream, call.Account, call.Request, call.Protocol, call.ClientHeaders)
		for name, values := range bh {
			for _, v := range values {
				h.Set(name, v)
			}
		}
		if bearer {
			h.Del("x-goog-api-key")
			if key != "" {
				h.Set("Authorization", "Bearer "+key)
			}
		}
	}
}

// openWithGeminiRetry opens a request, retrying once with Authorization: Bearer when a Gemini relay
// refuses the key in x-goog-api-key with a 401, and remembers hosts that take the Bearer.
func (a *APIKeyAdapter) openWithGeminiRetry(ctx context.Context, call types.UpstreamCall, baseURL string, stream bool) (*http.Response, error) {
	proto := call.Protocol
	key := apiKeyOf(call.Upstream, call.Account)
	if proto != types.ProtocolGemini || key == "" {
		return a.doer.open(ctx, call, baseURL, stream, a.applyFn(call, baseURL, false))
	}
	remembered := a.geminiBearerRemembered(call.Upstream.ID, baseURL)
	resp, err := a.doer.open(ctx, call, baseURL, stream, a.applyFn(call, baseURL, remembered))
	if err != nil {
		return nil, err
	}
	if remembered || resp.StatusCode != http.StatusUnauthorized || isGoogleAPIHost(baseURL) {
		return resp, nil
	}
	// Read and close the first answer; retry with a Bearer. On failure, hand on the first answer.
	firstBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	resp2, err2 := a.doer.open(ctx, call, baseURL, stream, a.applyFn(call, baseURL, true))
	if err2 == nil {
		if resp2.StatusCode != http.StatusUnauthorized && resp2.StatusCode != http.StatusForbidden {
			a.rememberGeminiBearer(call.Upstream.ID, baseURL)
			return resp2, nil
		}
		resp2.Body.Close()
	}
	resp.Body = io.NopCloser(strings.NewReader(string(firstBody)))
	return resp, nil
}

func (a *APIKeyAdapter) geminiBearerKey(upstreamID, baseURL string) string {
	host := ""
	if u, err := url.Parse(baseURL); err == nil {
		host = strings.ToLower(u.Host)
	}
	return upstreamID + "\x00" + host
}

func (a *APIKeyAdapter) geminiBearerRemembered(upstreamID, baseURL string) bool {
	a.geminiMu.Lock()
	defer a.geminiMu.Unlock()
	return a.geminiBearers[a.geminiBearerKey(upstreamID, baseURL)]
}

func (a *APIKeyAdapter) rememberGeminiBearer(upstreamID, baseURL string) {
	a.geminiMu.Lock()
	defer a.geminiMu.Unlock()
	if a.geminiBearers == nil {
		a.geminiBearers = map[string]bool{}
	}
	a.geminiBearers[a.geminiBearerKey(upstreamID, baseURL)] = true
}

func isGoogleAPIHost(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, "googleapis.com")
}

func (a *APIKeyAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return nil, err
	}
	resp, err := a.openWithGeminiRetry(ctx, call, baseURL, false)
	if err != nil {
		return nil, err
	}
	return a.doer.completeSend(call, resp)
}

func (a *APIKeyAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return err
	}
	resp, err := a.openWithGeminiRetry(ctx, call, baseURL, true)
	if err != nil {
		return err
	}
	return a.doer.completeStream(ctx, call, resp, events)
}

func (a *APIKeyAdapter) FetchModels(ctx context.Context, u types.Upstream, account *types.Account) ([]types.Model, error) {
	eps := a.Protocols(u)
	if len(eps) == 0 {
		return nil, fmt.Errorf("upstream %q has no protocols configured: %w", u.ID, types.ErrUnsupported)
	}
	var lastErr error
	for _, ep := range eps {
		models, err := a.fetchModelsAt(ctx, u, account, ep)
		if err != nil {
			lastErr = err
			continue
		}
		if len(models) > 0 {
			return models, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return []types.Model{}, nil
}

// fetchModelsAt asks one protocol endpoint for its model list, with the protocol's own auth and
// URL shape (Gemini pages with pageSize, and falls back to a Bearer token on a 401).
func (a *APIKeyAdapter) fetchModelsAt(ctx context.Context, u types.Upstream, account *types.Account, ep types.ProtocolEndpoint) ([]types.Model, error) {
	key := apiKeyOf(u, account)
	modelsURL := joinBasePath(ep.BaseURL, "/models")
	if ep.Protocol == types.ProtocolGemini {
		modelsURL += "?pageSize=1000"
	}
	build := func(bearer bool) *http.Request {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
		req.Header.Set("Accept", "application/json")
		bh := BuildHeaders(u, account, nil, ep.Protocol)
		for name, values := range bh {
			for _, v := range values {
				req.Header.Set(name, v)
			}
		}
		if bearer {
			req.Header.Del("x-goog-api-key")
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
		}
		return req
	}
	resp, err := a.doer.client.Do(build(false))
	if err != nil {
		return nil, &types.UpstreamError{UpstreamID: u.ID, AccountID: accountIDOf(account), Status: 0, Body: RedactExcerpt(err.Error()), Err: err}
	}
	if resp.StatusCode == http.StatusUnauthorized && ep.Protocol == types.ProtocolGemini && key != "" && !isGoogleAPIHost(ep.BaseURL) {
		resp.Body.Close()
		resp, err = a.doer.client.Do(build(true))
		if err != nil {
			return nil, &types.UpstreamError{UpstreamID: u.ID, AccountID: accountIDOf(account), Status: 0, Body: RedactExcerpt(err.Error()), Err: err}
		}
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			a.rememberGeminiBearer(u.ID, ep.BaseURL)
		}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &types.UpstreamError{UpstreamID: u.ID, AccountID: accountIDOf(account), Status: resp.StatusCode, Body: RedactExcerpt(string(body))}
	}
	return parseModelsPayload(body)
}
