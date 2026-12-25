package upstream

import (
	"context"
	"net/http"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

const defaultCopilotBaseURL = "https://api.githubcopilot.com"

// CopilotAdapter talks to GitHub Copilot API using short-lived exchanged Copilot tokens.
type CopilotAdapter struct {
	doer      baseHTTPDoer
	refresher TokenRefresher
}

var _ types.UpstreamAdapter = (*CopilotAdapter)(nil)

// NewCopilotAdapter creates an adapter for types.AuthOAuthCopilot upstreams.
func NewCopilotAdapter(client *http.Client, refresher TokenRefresher) *CopilotAdapter {
	return &CopilotAdapter{
		doer:      baseHTTPDoer{client: client},
		refresher: refresher,
	}
}

func (a *CopilotAdapter) AuthType() types.AuthType {
	return types.AuthOAuthCopilot
}

func (a *CopilotAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	chatURL := u.Protocols.Chat
	if chatURL == "" {
		chatURL = defaultCopilotBaseURL
	}
	eps := []types.ProtocolEndpoint{
		{Protocol: types.ProtocolChat, BaseURL: chatURL},
	}
	if u.Protocols.Responses != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolResponses, BaseURL: u.Protocols.Responses})
	}
	if u.Protocols.Anthropic != "" {
		eps = append(eps, types.ProtocolEndpoint{Protocol: types.ProtocolAnthropic, BaseURL: u.Protocols.Anthropic})
	}
	return eps
}

func (a *CopilotAdapter) ensureToken(ctx context.Context, upstreamID string, acc *types.Account) (types.Account, error) {
	if acc == nil {
		return types.Account{}, &types.UpstreamError{
			UpstreamID: upstreamID,
			Status:     http.StatusUnauthorized,
			Body:       "copilot account is required",
		}
	}
	fresh := *acc
	if a.refresher != nil {
		var err error
		fresh, err = a.refresher.EnsureFresh(ctx, upstreamID, types.AuthOAuthCopilot, fresh)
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
	if fresh.TokenData.CopilotToken == "" {
		fresh.TokenData.CopilotToken = fresh.TokenData.AccessToken
	}
	return fresh, nil
}

func (a *CopilotAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return nil, err
	}
	acc, err := a.ensureToken(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return nil, err
	}
	return a.doer.send(ctx, call, baseURL, func(h http.Header) {
		mergeBuiltHeaders(h, call.Upstream, &acc, call.Request, call.Protocol, call.ClientHeaders)
	})
}

func (a *CopilotAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return err
	}
	acc, err := a.ensureToken(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return err
	}
	return a.doer.stream(ctx, call, baseURL, func(h http.Header) {
		mergeBuiltHeaders(h, call.Upstream, &acc, call.Request, call.Protocol, call.ClientHeaders)
	}, events)
}

func (a *CopilotAdapter) FetchModels(ctx context.Context, u types.Upstream, account *types.Account) ([]types.Model, error) {
	if account == nil {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	acc, err := a.ensureToken(ctx, u.ID, account)
	if err != nil {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	eps := a.Protocols(u)
	modelsURL := joinBasePath(eps[0].BaseURL, "/models")
	req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if rErr != nil {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	req.Header.Set("Accept", "application/json")
	mergeBuiltHeaders(req.Header, u, &acc, nil, types.ProtocolChat, nil)
	req.Header.Set("X-GitHub-Api-Version", copilotModelsVersion)
	models, mErr := doModelsGET(a.doer.client, u, acc.ID, req)
	if mErr != nil || len(models) == 0 {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	return models, nil
}
