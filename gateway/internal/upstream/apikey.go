package upstream

import (
	"context"
	"fmt"
	"net/http"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// APIKeyAdapter talks to standard API-key upstreams across all four protocols.
type APIKeyAdapter struct {
	doer baseHTTPDoer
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

func (a *APIKeyAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return nil, err
	}
	key := resolveAPIKey(call.Upstream, call.Account)
	return a.doer.send(ctx, call, baseURL, func(h http.Header) {
		applyAPIKeyHeaders(h, call.Protocol, key)
	})
}

func (a *APIKeyAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return err
	}
	key := resolveAPIKey(call.Upstream, call.Account)
	return a.doer.stream(ctx, call, baseURL, func(h http.Header) {
		applyAPIKeyHeaders(h, call.Protocol, key)
	}, events)
}

func (a *APIKeyAdapter) FetchModels(ctx context.Context, u types.Upstream, account *types.Account) ([]types.Model, error) {
	eps := a.Protocols(u)
	if len(eps) == 0 {
		return nil, fmt.Errorf("upstream %q has no protocols configured: %w", u.ID, types.ErrUnsupported)
	}
	ep := eps[0]
	key := resolveAPIKey(u, account)
	modelsURL := joinBasePath(ep.BaseURL, "/models")
	return fetchModelsFromURL(ctx, a.doer.client, u.ID, accountIDOf(account), modelsURL, func(h http.Header) {
		applyAPIKeyHeaders(h, ep.Protocol, key)
	}, u.ExtraHeaders)
}

func resolveAPIKey(u types.Upstream, acc *types.Account) string {
	if acc != nil && acc.TokenData.AccessToken != "" {
		return acc.TokenData.AccessToken
	}
	return u.APIKey
}

func applyAPIKeyHeaders(h http.Header, proto types.Protocol, key string) {
	switch proto {
	case types.ProtocolAnthropic:
		if key != "" {
			h.Set("x-api-key", key)
		}
		h.Set("anthropic-version", types.AnthropicVersion)
	case types.ProtocolGemini:
		if key != "" {
			h.Set("x-goog-api-key", key)
		}
	default: // chat & responses
		if key != "" {
			h.Set("Authorization", "Bearer "+key)
		}
	}
}
