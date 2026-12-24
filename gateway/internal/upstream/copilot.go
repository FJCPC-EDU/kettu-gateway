package upstream

import (
	"context"
	"net/http"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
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

func (a *CopilotAdapter) ensureToken(ctx context.Context, upstreamID string, acc *types.Account) (string, error) {
	if acc == nil {
		return "", &types.UpstreamError{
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
			return "", &types.UpstreamError{
				UpstreamID: upstreamID,
				AccountID:  acc.ID,
				Status:     http.StatusUnauthorized,
				Body:       RedactExcerpt(err.Error()),
				Err:        err,
			}
		}
	}
	tok := fresh.TokenData.CopilotToken
	if tok == "" {
		tok = fresh.TokenData.AccessToken
	}
	return tok, nil
}

func applyCopilotHeaders(h http.Header, token string) {
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	h.Set("Editor-Version", "vscode/1.96.0")
	h.Set("Editor-Plugin-Version", "copilot-chat/0.24.0")
	h.Set("Copilot-Integration-Id", "vscode-chat")
	h.Set("Openai-Intent", "conversation-panel")
}

func (a *CopilotAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return nil, err
	}
	tok, err := a.ensureToken(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return nil, err
	}
	return a.doer.send(ctx, call, baseURL, func(h http.Header) {
		applyCopilotHeaders(h, tok)
	})
}

func (a *CopilotAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
	if err != nil {
		return err
	}
	tok, err := a.ensureToken(ctx, call.Upstream.ID, call.Account)
	if err != nil {
		return err
	}
	return a.doer.stream(ctx, call, baseURL, func(h http.Header) {
		applyCopilotHeaders(h, tok)
	}, events)
}

func (a *CopilotAdapter) FetchModels(ctx context.Context, u types.Upstream, account *types.Account) ([]types.Model, error) {
	if account == nil {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	tok, err := a.ensureToken(ctx, u.ID, account)
	if err != nil {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	eps := a.Protocols(u)
	models, err := fetchModelsFromURL(ctx, a.doer.client, u.ID, account.ID, joinBasePath(eps[0].BaseURL, "/models"), func(h http.Header) {
		applyCopilotHeaders(h, tok)
	}, u.ExtraHeaders)
	if err != nil || len(models) == 0 {
		return oauth.BuiltinModelsFor(types.AuthOAuthCopilot), nil
	}
	return models, nil
}
