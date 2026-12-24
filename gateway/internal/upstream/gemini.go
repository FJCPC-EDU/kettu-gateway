package upstream

import (
	"context"
	"net/http"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const defaultGeminiOAuthBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// GeminiOAuthAdapter talks to Google Gemini / Cloud Code Assist using OAuth Bearer tokens.
type GeminiOAuthAdapter struct {
	doer      baseHTTPDoer
	refresher TokenRefresher
}

var _ types.UpstreamAdapter = (*GeminiOAuthAdapter)(nil)

// NewGeminiOAuthAdapter creates an adapter for types.AuthOAuthGemini upstreams.
func NewGeminiOAuthAdapter(client *http.Client, refresher TokenRefresher) *GeminiOAuthAdapter {
	return &GeminiOAuthAdapter{
		doer:      baseHTTPDoer{client: client},
		refresher: refresher,
	}
}

func (a *GeminiOAuthAdapter) AuthType() types.AuthType {
	return types.AuthOAuthGemini
}

func (a *GeminiOAuthAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	gemURL := u.Protocols.Gemini
	if gemURL == "" {
		gemURL = defaultGeminiOAuthBaseURL
	}
	return []types.ProtocolEndpoint{
		{Protocol: types.ProtocolGemini, BaseURL: gemURL},
	}
}

func (a *GeminiOAuthAdapter) ensureAccount(ctx context.Context, upstreamID string, acc *types.Account) (types.Account, error) {
	if acc == nil {
		return types.Account{}, &types.UpstreamError{
			UpstreamID: upstreamID,
			Status:     http.StatusUnauthorized,
			Body:       "gemini oauth account is required",
		}
	}
	fresh := *acc
	if a.refresher != nil {
		var err error
		fresh, err = a.refresher.EnsureFresh(ctx, upstreamID, types.AuthOAuthGemini, fresh)
		if err != nil {
			return types.Account{}, &types.UpstreamError{
				UpstreamID: upstreamID,
				AccountID:  acc.ID,
				Status:     http.StatusUnauthorized,
				Body:       RedactExcerpt(err.Error()),
				Err:        err,
			}
		}
	}
	return fresh, nil
}

func applyGeminiOAuthHeaders(h http.Header, acc types.Account) {
	if acc.TokenData.AccessToken != "" {
		h.Set("Authorization", "Bearer "+acc.TokenData.AccessToken)
	}
	if acc.TokenData.ProjectID != "" {
		h.Set("x-goog-user-project", acc.TokenData.ProjectID)
	}
}

func (a *GeminiOAuthAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return nil, err
	}
	acc, err := a.ensureAccount(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return nil, err
	}
	return a.doer.send(ctx, call, baseURL, func(h http.Header) {
		applyGeminiOAuthHeaders(h, acc)
	})
}

func (a *GeminiOAuthAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return err
	}
	acc, err := a.ensureAccount(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return err
	}
	return a.doer.stream(ctx, call, baseURL, func(h http.Header) {
		applyGeminiOAuthHeaders(h, acc)
	}, events)
}

func (a *GeminiOAuthAdapter) FetchModels(ctx context.Context, u types.Upstream, account *types.Account) ([]types.Model, error) {
	if account != nil {
		if acc, err := a.ensureAccount(ctx, u.ID, account); err == nil {
			eps := a.Protocols(u)
			if models, mErr := fetchModelsFromURL(ctx, a.doer.client, u.ID, acc.ID, joinBasePath(eps[0].BaseURL, "/models"), func(h http.Header) {
				applyGeminiOAuthHeaders(h, acc)
			}, u.ExtraHeaders); mErr == nil && len(models) > 0 {
				return models, nil
			}
		}
	}
	return oauth.BuiltinModelsFor(types.AuthOAuthGemini), nil
}
