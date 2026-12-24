package upstream

import (
	"context"
	"net/http"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const defaultCodexBaseURL = "https://chatgpt.com/backend-api/codex"

// CodexAdapter talks to OpenAI Codex / ChatGPT subscription endpoints using OAuth access tokens.
type CodexAdapter struct {
	doer      baseHTTPDoer
	refresher TokenRefresher
}

var _ types.UpstreamAdapter = (*CodexAdapter)(nil)

// NewCodexAdapter creates an adapter for types.AuthOAuthOpenAICodex upstreams.
func NewCodexAdapter(client *http.Client, refresher TokenRefresher) *CodexAdapter {
	return &CodexAdapter{
		doer:      baseHTTPDoer{client: client},
		refresher: refresher,
	}
}

func (a *CodexAdapter) AuthType() types.AuthType {
	return types.AuthOAuthOpenAICodex
}

func (a *CodexAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	respURL := u.Protocols.Responses
	if respURL == "" {
		respURL = defaultCodexBaseURL
	}
	eps := []types.ProtocolEndpoint{
		{Protocol: types.ProtocolResponses, BaseURL: respURL},
	}
	if u.Protocols.Chat != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolChat, BaseURL: u.Protocols.Chat})
	}
	return eps
}

func (a *CodexAdapter) ensureAccount(ctx context.Context, upstreamID string, acc *types.Account) (types.Account, error) {
	if acc == nil {
		return types.Account{}, &types.UpstreamError{
			UpstreamID: upstreamID,
			Status:     http.StatusUnauthorized,
			Body:       "codex account is required",
		}
	}
	fresh := *acc
	if a.refresher != nil {
		var err error
		fresh, err = a.refresher.EnsureFresh(ctx, upstreamID, types.AuthOAuthOpenAICodex, fresh)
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

func applyCodexHeaders(h http.Header, acc types.Account) {
	if acc.TokenData.AccessToken != "" {
		h.Set("Authorization", "Bearer "+acc.TokenData.AccessToken)
	}
	if acc.TokenData.AccountID != "" {
		h.Set("ChatGPT-Account-Id", acc.TokenData.AccountID)
	}
	h.Set("OpenAI-Beta", "responses=experimental")
}

func (a *CodexAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return nil, err
	}
	acc, err := a.ensureAccount(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return nil, err
	}
	return a.doer.send(ctx, call, baseURL, func(h http.Header) {
		applyCodexHeaders(h, acc)
	})
}

func (a *CodexAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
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
		applyCodexHeaders(h, acc)
	}, events)
}

func (a *CodexAdapter) FetchModels(ctx context.Context, u types.Upstream, account *types.Account) ([]types.Model, error) {
	if account != nil && u.Protocols.Chat != "" {
		if acc, err := a.ensureAccount(ctx, u.ID, account); err == nil {
			if models, mErr := fetchModelsFromURL(ctx, a.doer.client, u.ID, acc.ID, joinBasePath(u.Protocols.Chat, "/models"), func(h http.Header) {
				applyCodexHeaders(h, acc)
			}, u.ExtraHeaders); mErr == nil && len(models) > 0 {
				return models, nil
			}
		}
	}
	return oauth.BuiltinModelsFor(types.AuthOAuthOpenAICodex), nil
}
