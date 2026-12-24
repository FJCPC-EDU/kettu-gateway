package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// Endpoints configures the remote OAuth endpoints. Zero values fall back to official defaults.
type Endpoints struct {
	GitHubDeviceCodeURL string
	GitHubTokenURL      string
	GitHubClientID      string
	CopilotTokenURL     string

	CodexAuthURL   string
	CodexTokenURL  string
	CodexClientID  string
	CodexScope     string
	CodexCallback  string // optional fixed callback listen addr, e.g. "127.0.0.1:0"

	GeminiAuthURL      string
	GeminiTokenURL     string
	GeminiClientID     string
	GeminiClientSecret string
	GeminiScope        string
	GeminiCallback     string // optional fixed callback listen addr, e.g. "127.0.0.1:0"
}

// DefaultEndpoints returns the standard endpoints used by GitHub Copilot, OpenAI Codex and Gemini CLI.
func DefaultEndpoints() Endpoints {
	return Endpoints{
		GitHubDeviceCodeURL: "https://github.com/login/device/code",
		GitHubTokenURL:      "https://github.com/login/oauth/access_token",
		GitHubClientID:      "Iv1.b507a08c87ecfe98",
		CopilotTokenURL:     "https://api.github.com/copilot_internal/v2/token",

		CodexAuthURL:  "https://auth.openai.com/oauth/authorize",
		CodexTokenURL: "https://auth.openai.com/oauth/token",
		CodexClientID: "app_EMoamEEZ73f0CkXaXp7hrann",
		CodexScope:    "openid profile email offline_access",
		CodexCallback: "127.0.0.1:0",

		GeminiAuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		GeminiTokenURL: "https://oauth2.googleapis.com/token",
		GeminiClientID: "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com",
		GeminiScope:    "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email",
		GeminiCallback: "127.0.0.1:0",
	}
}

func (e Endpoints) withDefaults() Endpoints {
	d := DefaultEndpoints()
	if e.GitHubDeviceCodeURL == "" {
		e.GitHubDeviceCodeURL = d.GitHubDeviceCodeURL
	}
	if e.GitHubTokenURL == "" {
		e.GitHubTokenURL = d.GitHubTokenURL
	}
	if e.GitHubClientID == "" {
		e.GitHubClientID = d.GitHubClientID
	}
	if e.CopilotTokenURL == "" {
		e.CopilotTokenURL = d.CopilotTokenURL
	}
	if e.CodexAuthURL == "" {
		e.CodexAuthURL = d.CodexAuthURL
	}
	if e.CodexTokenURL == "" {
		e.CodexTokenURL = d.CodexTokenURL
	}
	if e.CodexClientID == "" {
		e.CodexClientID = d.CodexClientID
	}
	if e.CodexScope == "" {
		e.CodexScope = d.CodexScope
	}
	if e.CodexCallback == "" {
		e.CodexCallback = d.CodexCallback
	}
	if e.GeminiAuthURL == "" {
		e.GeminiAuthURL = d.GeminiAuthURL
	}
	if e.GeminiTokenURL == "" {
		e.GeminiTokenURL = d.GeminiTokenURL
	}
	if e.GeminiClientID == "" {
		e.GeminiClientID = d.GeminiClientID
	}
	if e.GeminiScope == "" {
		e.GeminiScope = d.GeminiScope
	}
	if e.GeminiCallback == "" {
		e.GeminiCallback = d.GeminiCallback
	}
	return e
}

// RefreshLeadTime is how early before expiry a token is refreshed.
const RefreshLeadTime = 60 * time.Second

// TokenRefresher renews OAuth and Copilot tokens with per-account singleflight deduplication.
type TokenRefresher struct {
	httpClient *http.Client
	credWriter types.CredentialWriter
	endpoints  Endpoints
	now        func() time.Time

	mu       sync.Mutex
	inFlight map[string]*refreshCall
}

type refreshCall struct {
	done chan struct{}
	acc  types.Account
	err  error
}

// NewTokenRefresher builds a TokenRefresher backed by httpClient and credWriter.
func NewTokenRefresher(httpClient *http.Client, credWriter types.CredentialWriter, opts ...func(*TokenRefresher)) *TokenRefresher {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	r := &TokenRefresher{
		httpClient: httpClient,
		credWriter: credWriter,
		endpoints:  DefaultEndpoints(),
		now:        time.Now,
		inFlight:   make(map[string]*refreshCall),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.endpoints = r.endpoints.withDefaults()
	return r
}

// WithRefresherEndpoints overrides OAuth endpoints (primarily for tests).
func WithRefresherEndpoints(ep Endpoints) func(*TokenRefresher) {
	return func(r *TokenRefresher) {
		r.endpoints = ep.withDefaults()
	}
}

// WithRefresherClock overrides time.Now (primarily for tests).
func WithRefresherClock(fn func() time.Time) func(*TokenRefresher) {
	return func(r *TokenRefresher) {
		if fn != nil {
			r.now = fn
		}
	}
}

// EnsureFresh returns an Account with a valid, non-expiring token. Concurrent callers for the
// same (upstreamID, account.ID) coalesce into a single refresh HTTP call via singleflight.
func (r *TokenRefresher) EnsureFresh(ctx context.Context, upstreamID string, authType types.AuthType, acc types.Account) (types.Account, error) {
	if !r.needsRefresh(authType, acc) {
		return acc, nil
	}

	key := upstreamID + "/" + acc.ID + ":" + string(authType)
	r.mu.Lock()
	if call, ok := r.inFlight[key]; ok {
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return acc, ctx.Err()
		case <-call.done:
			return call.acc, call.err
		}
	}
	call := &refreshCall{done: make(chan struct{})}
	r.inFlight[key] = call
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.inFlight, key)
		r.mu.Unlock()
		close(call.done)
	}()

	updated, err := r.doRefresh(ctx, upstreamID, authType, acc)
	call.acc = updated
	call.err = err
	return updated, err
}

func (r *TokenRefresher) needsRefresh(authType types.AuthType, acc types.Account) bool {
	cutoff := r.now().Add(RefreshLeadTime).UnixMilli()
	switch authType {
	case types.AuthOAuthCopilot:
		if acc.TokenData.CopilotToken == "" {
			return acc.TokenData.AccessToken != ""
		}
		return acc.TokenData.CopilotExpiresAt > 0 && acc.TokenData.CopilotExpiresAt <= cutoff
	case types.AuthOAuthOpenAICodex, types.AuthOAuthGemini:
		if acc.TokenData.RefreshToken == "" {
			return false
		}
		if acc.TokenData.AccessToken == "" {
			return true
		}
		return acc.ExpiresAt > 0 && acc.ExpiresAt <= cutoff
	default:
		return false
	}
}

func (r *TokenRefresher) doRefresh(ctx context.Context, upstreamID string, authType types.AuthType, acc types.Account) (types.Account, error) {
	td := acc.TokenData.Clone()
	expiresAt := acc.ExpiresAt

	switch authType {
	case types.AuthOAuthCopilot:
		if td.AccessToken == "" {
			return acc, &types.OAuthError{Reason: types.OAuthReasonExpired, Message: "missing github access token"}
		}
		tok, expMs, err := exchangeCopilotToken(ctx, r.httpClient, r.endpoints.CopilotTokenURL, td.AccessToken)
		if err != nil {
			return acc, err
		}
		td.CopilotToken = tok
		td.CopilotExpiresAt = expMs
		expiresAt = expMs

	case types.AuthOAuthOpenAICodex:
		if td.RefreshToken == "" {
			return acc, &types.OAuthError{Reason: types.OAuthReasonExpired, Message: "missing refresh token"}
		}
		res, err := refreshOAuthToken(ctx, r.httpClient, r.endpoints.CodexTokenURL, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {td.RefreshToken},
			"client_id":     {r.endpoints.CodexClientID},
		})
		if err != nil {
			return acc, err
		}
		td.AccessToken = res.AccessToken
		if res.RefreshToken != "" {
			td.RefreshToken = res.RefreshToken
		}
		if res.IDToken != "" {
			td.IDToken = res.IDToken
		}
		if res.TokenType != "" {
			td.TokenType = res.TokenType
		}
		if res.ExpiresIn > 0 {
			expiresAt = r.now().Add(time.Duration(res.ExpiresIn) * time.Second).UnixMilli()
		}

	case types.AuthOAuthGemini:
		if td.RefreshToken == "" {
			return acc, &types.OAuthError{Reason: types.OAuthReasonExpired, Message: "missing refresh token"}
		}
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {td.RefreshToken},
			"client_id":     {r.endpoints.GeminiClientID},
		}
		if r.endpoints.GeminiClientSecret != "" {
			form.Set("client_secret", r.endpoints.GeminiClientSecret)
		}
		res, err := refreshOAuthToken(ctx, r.httpClient, r.endpoints.GeminiTokenURL, form)
		if err != nil {
			return acc, err
		}
		td.AccessToken = res.AccessToken
		if res.RefreshToken != "" {
			td.RefreshToken = res.RefreshToken
		}
		if res.TokenType != "" {
			td.TokenType = res.TokenType
		}
		if res.ExpiresIn > 0 {
			expiresAt = r.now().Add(time.Duration(res.ExpiresIn) * time.Second).UnixMilli()
		}
	default:
		return acc, nil
	}

	acc.TokenData = td
	acc.ExpiresAt = expiresAt

	if r.credWriter != nil && upstreamID != "" && acc.ID != "" {
		stored, err := r.credWriter.WriteCredential(ctx, upstreamID, acc.ID, td, expiresAt)
		if err != nil && !errors.Is(err, types.ErrNotFound) {
			return acc, err
		}
		if err == nil {
			return stored, nil
		}
	}
	return acc, nil
}

type oauthTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func refreshOAuthToken(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (*oauthTokenResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: err.Error()}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var parsed oauthTokenResp
	_ = json.Unmarshal(body, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.Error != "" {
		msg := parsed.ErrorDesc
		if msg == "" {
			msg = parsed.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("token endpoint returned HTTP %d", resp.StatusCode)
		}
		return nil, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: msg}
	}
	if parsed.AccessToken == "" {
		return nil, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: "empty access_token in response"}
	}
	return &parsed, nil
}

func exchangeCopilotToken(ctx context.Context, client *http.Client, copilotURL, githubToken string) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, copilotURL, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "token "+githubToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Editor-Version", "vscode/1.96.0")
	req.Header.Set("Editor-Plugin-Version", "copilot-chat/0.24.0")
	req.Header.Set("User-Agent", "GitHubCopilotChat/0.24.0")

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: err.Error()}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, &types.OAuthError{
			Reason:  types.OAuthReasonUpstream,
			Message: fmt.Sprintf("copilot token exchange failed with HTTP %d", resp.StatusCode),
		}
	}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Token == "" {
		return "", 0, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: "invalid copilot token payload"}
	}
	expMs := out.ExpiresAt
	if expMs > 0 && expMs < 1_000_000_000_000 {
		expMs *= 1000 // convert Unix seconds to ms
	}
	if expMs == 0 {
		expMs = time.Now().Add(25 * time.Minute).UnixMilli()
	}
	return out.Token, expMs, nil
}
