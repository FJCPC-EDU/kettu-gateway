package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// Option customizes a Manager.
type Option func(*Manager)

// WithHTTPClient sets the HTTP client used for OAuth token exchanges.
func WithHTTPClient(c *http.Client) Option {
	return func(m *Manager) {
		if c != nil {
			m.httpClient = c
		}
	}
}

// WithEndpoints overrides OAuth endpoints (primarily for tests).
func WithEndpoints(ep Endpoints) Option {
	return func(m *Manager) {
		m.endpoints = ep.withDefaults()
	}
}

// WithHomeDir overrides the user home directory lookup (primarily for tests).
func WithHomeDir(fn func() string) Option {
	return func(m *Manager) {
		if fn != nil {
			m.homeDir = fn
		}
	}
}

// WithLookPath overrides exec.LookPath for discovering local CLI binaries (primarily for tests).
func WithLookPath(fn func(string) (string, error)) Option {
	return func(m *Manager) {
		m.lookPath = fn
	}
}

// WithClock overrides time.Now (primarily for tests).
func WithClock(fn func() time.Time) Option {
	return func(m *Manager) {
		if fn != nil {
			m.now = fn
		}
	}
}

// WithPKCETimeout overrides the PKCE callback wait timeout.
func WithPKCETimeout(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.pkceTimeout = d
		}
	}
}

// WithMinPollInterval overrides the minimum polling interval for device code flows (useful in tests).
func WithMinPollInterval(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.minPollInterval = d
		}
	}
}

// Manager implements types.OAuthManager for GitHub Copilot, OpenAI Codex, Gemini and Claude Code.
type Manager struct {
	store           types.ConfigStore
	credWriter      types.CredentialWriter
	events          types.EventSink
	httpClient      *http.Client
	endpoints       Endpoints
	homeDir         func() string
	lookPath        func(string) (string, error)
	now             func() time.Time
	pkceTimeout     time.Duration
	minPollInterval time.Duration

	mu    sync.Mutex
	flows map[string]*oauthFlow
}

type oauthFlow struct {
	mu              sync.Mutex
	flowID          string
	kind            types.OAuthFlowKind
	upstreamID      string
	authType        types.AuthType
	accountID       string
	label           string
	projectID       string
	state           types.OAuthFlowState
	startedAt       int64
	expiresAt       time.Time
	interval        int
	authURL         string
	verificationURI string
	userCode        string
	account         *types.Account
	reason          string
	message         string
	cancel          context.CancelFunc
	srv             *http.Server
}

var _ types.OAuthManager = (*Manager)(nil)

// NewManager creates a concurrency-safe OAuthManager.
func NewManager(store types.ConfigStore, credWriter types.CredentialWriter, events types.EventSink, opts ...Option) *Manager {
	m := &Manager{
		store:           store,
		credWriter:      credWriter,
		events:          events,
		httpClient:      &http.Client{Timeout: 30 * time.Second},
		endpoints:       DefaultEndpoints(),
		homeDir:         defaultHomeDir,
		lookPath:        defaultLookPath,
		now:             time.Now,
		pkceTimeout:     10 * time.Minute,
		minPollInterval: 5 * time.Second,
		flows:           make(map[string]*oauthFlow),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	m.endpoints = m.endpoints.withDefaults()
	return m
}

// Start begins an OAuth or local-import login flow.
func (m *Manager) Start(ctx context.Context, params types.OAuthStartParams) (*types.OAuthStartResult, error) {
	if params.UpstreamID == "" {
		return nil, &types.ValidationError{Issues: []types.Issue{{Path: "upstreamId", Message: "is required"}}}
	}
	authType := params.AuthType
	if authType == "" && m.store != nil {
		if cfg := m.store.Snapshot(); cfg != nil {
			for _, u := range cfg.Upstreams {
				if u.ID == params.UpstreamID {
					authType = u.AuthType
					break
				}
			}
		}
	}
	if authType == "" {
		return nil, &types.ValidationError{Issues: []types.Issue{{Path: "authType", Message: "is required for new upstream"}}}
	}

	flowID := newFlowID()
	now := m.now()

	if params.Path != "" || authType == types.AuthCLIClaude {
		flow := &oauthFlow{
			flowID:     flowID,
			kind:       types.FlowLocalImport,
			upstreamID: params.UpstreamID,
			authType:   authType,
			accountID:  params.AccountID,
			label:      params.Label,
			projectID:  params.ProjectID,
			state:      types.FlowPending,
			startedAt:  now.UnixMilli(),
			expiresAt:  now.Add(60 * time.Second),
			interval:   1,
		}
		m.registerFlow(flow)
		if err := m.runLocalImport(ctx, flow, params, authType); err != nil {
			var oe *types.OAuthError
			reason := types.OAuthReasonUpstream
			msg := err.Error()
			if errors.As(err, &oe) {
				reason = oe.Reason
				msg = oe.Message
			}
			m.failFlow(flow, types.FlowFailed, reason, msg)
			return nil, err
		}
		return &types.OAuthStartResult{
			FlowID:    flowID,
			Kind:      types.FlowLocalImport,
			ExpiresIn: 60,
			Interval:  1,
		}, nil
	}

	switch authType {
	case types.AuthOAuthCopilot:
		return m.startDeviceFlow(ctx, flowID, params, authType)
	case types.AuthOAuthOpenAICodex, types.AuthOAuthGemini:
		return m.startPKCEFlow(ctx, flowID, params, authType)
	default:
		return nil, fmt.Errorf("authType %q does not support oauth: %w", authType, types.ErrUnsupported)
	}
}

func (m *Manager) startDeviceFlow(ctx context.Context, flowID string, params types.OAuthStartParams, authType types.AuthType) (*types.OAuthStartResult, error) {
	form := url.Values{
		"client_id": {m.endpoints.GitHubClientID},
		"scope":     {"read:user"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoints.GitHubDeviceCodeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &types.OAuthError{
			Reason:  types.OAuthReasonUpstream,
			Message: fmt.Sprintf("device code endpoint returned HTTP %d", resp.StatusCode),
		}
	}
	var dc struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if err := json.Unmarshal(body, &dc); err != nil || dc.DeviceCode == "" || dc.UserCode == "" {
		return nil, &types.OAuthError{Reason: types.OAuthReasonUpstream, Message: "invalid device code response"}
	}
	if dc.ExpiresIn <= 0 {
		dc.ExpiresIn = 900
	}
	if dc.Interval <= 0 {
		dc.Interval = 5
	}

	flowCtx, cancel := context.WithTimeout(context.Background(), time.Duration(dc.ExpiresIn)*time.Second)
	now := m.now()
	flow := &oauthFlow{
		flowID:          flowID,
		kind:            types.FlowDeviceCode,
		upstreamID:      params.UpstreamID,
		authType:        authType,
		accountID:       params.AccountID,
		label:           params.Label,
		state:           types.FlowPending,
		startedAt:       now.UnixMilli(),
		expiresAt:       now.Add(time.Duration(dc.ExpiresIn) * time.Second),
		interval:        dc.Interval,
		verificationURI: dc.VerificationURI,
		userCode:        dc.UserCode,
		message:         "waiting for device authorization",
		cancel:          cancel,
	}
	m.registerFlow(flow)

	go m.pollDeviceCode(flowCtx, flow, dc.DeviceCode, time.Duration(dc.Interval)*time.Second)

	return &types.OAuthStartResult{
		FlowID:          flowID,
		Kind:            types.FlowDeviceCode,
		VerificationURI: dc.VerificationURI,
		UserCode:        dc.UserCode,
		ExpiresIn:       dc.ExpiresIn,
		Interval:        dc.Interval,
	}, nil
}

func (m *Manager) pollDeviceCode(ctx context.Context, flow *oauthFlow, deviceCode string, interval time.Duration) {
	defer func() {
		flow.mu.Lock()
		if flow.cancel != nil {
			flow.cancel()
		}
		flow.mu.Unlock()
	}()

	if m.minPollInterval > 0 && interval > m.minPollInterval && m.minPollInterval < time.Second {
		interval = m.minPollInterval
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				m.failFlow(flow, types.FlowExpired, types.OAuthReasonExpired, "device authorization timed out")
			} else {
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonCancelled, "cancelled")
			}
			return
		case <-ticker.C:
			form := url.Values{
				"client_id":   {m.endpoints.GitHubClientID},
				"device_code": {deviceCode},
				"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoints.GitHubTokenURL, strings.NewReader(form.Encode()))
			if err != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Accept", "application/json")

			resp, err := m.httpClient.Do(req)
			if err != nil {
				continue
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			resp.Body.Close()

			var tr struct {
				AccessToken string `json:"access_token"`
				TokenType   string `json:"token_type"`
				Scope       string `json:"scope"`
				Error       string `json:"error"`
				ErrorDesc   string `json:"error_description"`
			}
			if err := json.Unmarshal(body, &tr); err != nil {
				continue
			}

			switch tr.Error {
			case "":
				if tr.AccessToken == "" {
					continue
				}
				td := types.TokenData{
					AccessToken: tr.AccessToken,
					TokenType:   tr.TokenType,
					Scope:       tr.Scope,
					Source:      types.TokenSourceDeviceCode,
				}
				var expiresAt int64
				if copTok, copExp, exErr := exchangeCopilotToken(ctx, m.httpClient, m.endpoints.CopilotTokenURL, tr.AccessToken); exErr == nil {
					td.CopilotToken = copTok
					td.CopilotExpiresAt = copExp
					expiresAt = copExp
				}
				label := flow.label
				if label == "" {
					label = defaultLabelForAuth(flow.authType)
				}
				acc, saveErr := m.saveAccount(ctx, flow.upstreamID, flow.authType, flow.accountID, label, td, expiresAt)
				if saveErr != nil {
					m.failFlow(flow, types.FlowFailed, types.OAuthReasonUpstream, saveErr.Error())
					return
				}
				m.completeFlow(flow, acc)
				return
			case "authorization_pending":
				continue
			case "slow_down":
				interval += 5 * time.Second
				ticker.Reset(interval)
				continue
			case "expired_token":
				m.failFlow(flow, types.FlowExpired, types.OAuthReasonExpired, "device code expired")
				return
			case "access_denied":
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonDenied, "user denied authorization")
				return
			default:
				msg := tr.ErrorDesc
				if msg == "" {
					msg = tr.Error
				}
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonUpstream, msg)
				return
			}
		}
	}
}

func (m *Manager) startPKCEFlow(_ context.Context, flowID string, params types.OAuthStartParams, authType types.AuthType) (*types.OAuthStartResult, error) {
	listenAddr := m.endpoints.CodexCallback
	authBase := m.endpoints.CodexAuthURL
	tokenURL := m.endpoints.CodexTokenURL
	clientID := m.endpoints.CodexClientID
	clientSecret := ""
	scope := m.endpoints.CodexScope

	if authType == types.AuthOAuthGemini {
		listenAddr = m.endpoints.GeminiCallback
		authBase = m.endpoints.GeminiAuthURL
		tokenURL = m.endpoints.GeminiTokenURL
		clientID = m.endpoints.GeminiClientID
		clientSecret = m.endpoints.GeminiClientSecret
		scope = m.endpoints.GeminiScope
	}
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, &types.OAuthError{Reason: types.OAuthReasonPortBusy, Message: err.Error()}
	}

	verifier := randomURLToken(32)
	challenge := pkceS256(verifier)
	state := randomURLToken(24)

	redirectURI := fmt.Sprintf("http://%s/auth/callback", ln.Addr().String())
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {scope},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	if authType == types.AuthOAuthGemini {
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	}
	fullAuthURL := authBase + "?" + q.Encode()

	timeout := m.pkceTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	flowCtx, cancel := context.WithTimeout(context.Background(), timeout)
	now := m.now()

	flow := &oauthFlow{
		flowID:     flowID,
		kind:       types.FlowBrowserPKCE,
		upstreamID: params.UpstreamID,
		authType:   authType,
		accountID:  params.AccountID,
		label:      params.Label,
		projectID:  params.ProjectID,
		state:      types.FlowPending,
		startedAt:  now.UnixMilli(),
		expiresAt:  now.Add(timeout),
		interval:   2,
		authURL:    fullAuthURL,
		message:    "waiting for the browser",
		cancel:     cancel,
	}

	mux := http.NewServeMux()
	var once sync.Once
	srv := &http.Server{Handler: mux}
	flow.srv = srv

	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if errParam := query.Get("error"); errParam != "" {
			desc := query.Get("error_description")
			if desc == "" {
				desc = errParam
			}
			reason := types.OAuthReasonUpstream
			if errParam == "access_denied" {
				reason = types.OAuthReasonDenied
			}
			once.Do(func() {
				m.failFlow(flow, types.FlowFailed, reason, desc)
				cancel()
			})
			writeCallbackHTML(w, http.StatusBadRequest, "登录失败", desc)
			return
		}
		gotState := query.Get("state")
		if gotState != state {
			once.Do(func() {
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonStateMismatch, "oauth state mismatch")
				cancel()
			})
			writeCallbackHTML(w, http.StatusBadRequest, "状态校验失败", "State mismatch, please retry from Kettu.")
			return
		}
		code := query.Get("code")
		if code == "" {
			once.Do(func() {
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonUpstream, "missing authorization code")
				cancel()
			})
			writeCallbackHTML(w, http.StatusBadRequest, "登录失败", "Missing authorization code.")
			return
		}

		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {redirectURI},
			"client_id":     {clientID},
			"code_verifier": {verifier},
		}
		if clientSecret != "" {
			form.Set("client_secret", clientSecret)
		}
		tok, exErr := refreshOAuthToken(r.Context(), m.httpClient, tokenURL, form)
		if exErr != nil {
			once.Do(func() {
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonUpstream, exErr.Error())
				cancel()
			})
			writeCallbackHTML(w, http.StatusBadGateway, "令牌交换失败", "Token exchange failed, please retry from Kettu.")
			return
		}

		td := types.TokenData{
			AccessToken:  tok.AccessToken,
			RefreshToken: tok.RefreshToken,
			IDToken:      tok.IDToken,
			TokenType:    tok.TokenType,
			Scope:        tok.Scope,
			ProjectID:    flow.projectID,
			Source:       types.TokenSourceBrowserPKCE,
		}
		var expMs int64
		if tok.ExpiresIn > 0 {
			expMs = m.now().Add(time.Duration(tok.ExpiresIn) * time.Second).UnixMilli()
		}
		email, _, jwtExp := extractJWTClaims(tok.IDToken)
		if expMs == 0 && jwtExp > 0 {
			expMs = jwtExp
		}
		label := flow.label
		if label == "" {
			label = email
		}
		if label == "" {
			label = defaultLabelForAuth(authType)
		}

		acc, saveErr := m.saveAccount(r.Context(), flow.upstreamID, authType, flow.accountID, label, td, expMs)
		if saveErr != nil {
			once.Do(func() {
				m.failFlow(flow, types.FlowFailed, types.OAuthReasonUpstream, saveErr.Error())
				cancel()
			})
			writeCallbackHTML(w, http.StatusInternalServerError, "保存账号失败", saveErr.Error())
			return
		}
		once.Do(func() {
			m.completeFlow(flow, acc)
			cancel()
		})
		writeCallbackHTML(w, http.StatusOK, "登录成功", "登录成功，请返回 Kettu。")
	})

	m.registerFlow(flow)

	go func() {
		_ = srv.Serve(ln)
	}()

	go func() {
		<-flowCtx.Done()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shutCtx)
		shutCancel()
		if errors.Is(flowCtx.Err(), context.DeadlineExceeded) {
			m.failFlow(flow, types.FlowExpired, types.OAuthReasonExpired, "browser login timed out")
		} else {
			m.failFlow(flow, types.FlowFailed, types.OAuthReasonCancelled, "cancelled")
		}
	}()

	return &types.OAuthStartResult{
		FlowID:    flowID,
		Kind:      types.FlowBrowserPKCE,
		AuthURL:   fullAuthURL,
		ExpiresIn: int(timeout.Seconds()),
		Interval:  2,
	}, nil
}

// Poll returns the current state of a login flow.
func (m *Manager) Poll(_ context.Context, flowID string) (*types.OAuthPollResult, error) {
	m.mu.Lock()
	flow, ok := m.flows[flowID]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("flow %q: %w", flowID, types.ErrNotFound)
	}

	flow.mu.Lock()
	defer flow.mu.Unlock()

	res := &types.OAuthPollResult{
		FlowID:     flow.flowID,
		Kind:       flow.kind,
		UpstreamID: flow.upstreamID,
		State:      flow.state,
		StartedAt:  flow.startedAt,
		Message:    flow.message,
	}
	switch flow.state {
	case types.FlowPending:
		rem := int(time.Until(flow.expiresAt).Seconds())
		if rem < 0 {
			rem = 0
		}
		res.AuthURL = flow.authURL
		res.VerificationURI = flow.verificationURI
		res.UserCode = flow.userCode
		res.ExpiresIn = rem
		res.Interval = flow.interval
	case types.FlowCompleted:
		if flow.account != nil {
			red := flow.account.Clone()
			red.TokenData = red.TokenData.Redacted()
			res.AccountID = red.ID
			res.Account = &red
		}
	case types.FlowFailed:
		res.Reason = flow.reason
	}
	return res, nil
}

// Status lists unfinished flows, or the single flow named by flowID (even after it finished).
func (m *Manager) Status(_ context.Context, flowID string) ([]types.OAuthFlowSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	makeSummary := func(f *oauthFlow) types.OAuthFlowSummary {
		f.mu.Lock()
		defer f.mu.Unlock()
		rem := int(time.Until(f.expiresAt).Seconds())
		if rem < 0 || f.state != types.FlowPending {
			rem = 0
		}
		return types.OAuthFlowSummary{
			FlowID:     f.flowID,
			Kind:       f.kind,
			UpstreamID: f.upstreamID,
			State:      f.state,
			StartedAt:  f.startedAt,
			ExpiresIn:  rem,
		}
	}

	if flowID != "" {
		f, ok := m.flows[flowID]
		if !ok {
			return []types.OAuthFlowSummary{}, nil
		}
		return []types.OAuthFlowSummary{makeSummary(f)}, nil
	}

	var out []types.OAuthFlowSummary
	for _, f := range m.flows {
		s := makeSummary(f)
		if s.State == types.FlowPending {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartedAt > out[j].StartedAt
	})
	if out == nil {
		out = []types.OAuthFlowSummary{}
	}
	return out, nil
}

// Close cancels all active OAuth flows and gracefully shuts down any temporary local callback servers.
func (m *Manager) Close() {
	m.mu.Lock()
	flows := make([]*oauthFlow, 0, len(m.flows))
	for _, f := range m.flows {
		flows = append(flows, f)
	}
	m.flows = make(map[string]*oauthFlow)
	m.mu.Unlock()

	for _, f := range flows {
		f.mu.Lock()
		cancel := f.cancel
		srv := f.srv
		f.cancel = nil
		f.srv = nil
		f.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if srv != nil {
			shutCtx, done := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(shutCtx)
			done()
		}
	}
}

// Cancel terminates and discards a flow. Unknown flowIDs are not an error.
func (m *Manager) Cancel(_ context.Context, flowID string) error {
	m.mu.Lock()
	flow, ok := m.flows[flowID]
	delete(m.flows, flowID)
	m.mu.Unlock()
	if !ok {
		return nil
	}

	flow.mu.Lock()
	cancel := flow.cancel
	srv := flow.srv
	wasPending := flow.state == types.FlowPending
	if wasPending {
		flow.state = types.FlowFailed
		flow.reason = types.OAuthReasonCancelled
		flow.message = "cancelled"
	}
	flow.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shutCtx)
		shutCancel()
	}
	return nil
}

func (m *Manager) registerFlow(flow *oauthFlow) {
	m.mu.Lock()
	m.flows[flow.flowID] = flow
	m.mu.Unlock()
}

func (m *Manager) completeFlow(flow *oauthFlow, acc types.Account) {
	flow.mu.Lock()
	if flow.state != types.FlowPending {
		flow.mu.Unlock()
		return
	}
	accCopy := acc.Clone()
	flow.state = types.FlowCompleted
	flow.account = &accCopy
	flow.accountID = accCopy.ID
	flow.message = "ok"
	flowID := flow.flowID
	upstreamID := flow.upstreamID
	flow.mu.Unlock()

	if m.events != nil {
		m.events.Emit(types.EventOAuthFinished, types.OAuthFinishedEvent{
			FlowID:     flowID,
			UpstreamID: upstreamID,
			AccountID:  accCopy.ID,
			State:      types.FlowCompleted,
		})
	}
}

func (m *Manager) failFlow(flow *oauthFlow, state types.OAuthFlowState, reason, message string) {
	flow.mu.Lock()
	if flow.state != types.FlowPending {
		flow.mu.Unlock()
		return
	}
	flow.state = state
	flow.reason = reason
	flow.message = message
	flowID := flow.flowID
	upstreamID := flow.upstreamID
	flow.mu.Unlock()

	if m.events != nil {
		m.events.Emit(types.EventOAuthFinished, types.OAuthFinishedEvent{
			FlowID:     flowID,
			UpstreamID: upstreamID,
			State:      state,
			Reason:     reason,
			Message:    message,
		})
	}
}

func (m *Manager) saveAccount(ctx context.Context, upstreamID string, authType types.AuthType, accountID, label string, td types.TokenData, expiresAt int64) (types.Account, error) {
	if accountID == "" {
		accountID = sanitizeID(label)
		if accountID == "" {
			accountID = "acct-" + randomHex(4)
		}
	}
	newAcc := types.Account{
		ID:        accountID,
		Label:     label,
		Enabled:   true,
		Weight:    1,
		TokenData: td,
		ExpiresAt: expiresAt,
	}

	// If the account already exists and a CredentialWriter is provided, try updating it first.
	if m.store != nil {
		var stored types.Account
		err := m.store.Update(ctx, func(cfg *types.Config) error {
			uIdx := -1
			for i := range cfg.Upstreams {
				if cfg.Upstreams[i].ID == upstreamID {
					uIdx = i
					break
				}
			}
			if uIdx < 0 {
				name := label
				if name == "" {
					name = defaultLabelForAuth(authType)
				}
				cfg.Upstreams = append(cfg.Upstreams, types.Upstream{
					ID:              upstreamID,
					Name:            name,
					Enabled:         true,
					AuthType:        authType,
					ExtraHeaders:    map[string]string{},
					Models:          BuiltinModelsFor(authType),
					Accounts:        []types.Account{newAcc},
					AccountStrategy: types.StrategySmart,
				})
				stored = newAcc
				return nil
			}
			u := &cfg.Upstreams[uIdx]
			for j := range u.Accounts {
				if u.Accounts[j].ID == accountID {
					u.Accounts[j].Label = label
					u.Accounts[j].TokenData = td
					u.Accounts[j].ExpiresAt = expiresAt
					u.Accounts[j].Enabled = true
					stored = u.Accounts[j]
					return nil
				}
			}
			u.Accounts = append(u.Accounts, newAcc)
			stored = newAcc
			return nil
		})
		if err != nil {
			return types.Account{}, err
		}
		return stored, nil
	}

	if m.credWriter != nil {
		return m.credWriter.WriteCredential(ctx, upstreamID, accountID, td, expiresAt)
	}
	return newAcc, nil
}

// BuiltinModelsFor returns the default starter model catalog when an upstream is implicitly created by OAuth.
func BuiltinModelsFor(authType types.AuthType) []types.Model {
	switch authType {
	case types.AuthOAuthCopilot:
		return []types.Model{
			{ID: "gpt-4o", Name: "GPT-4o", ContextWindow: 128000},
			{ID: "claude-sonnet-4", Name: "Claude Sonnet 4", ContextWindow: 200000, Reasoning: true},
			{ID: "o3-mini", Name: "o3-mini", ContextWindow: 200000, Reasoning: true},
		}
	case types.AuthOAuthOpenAICodex:
		return []types.Model{
			{ID: "gpt-5.2-codex", Name: "GPT-5.2 Codex", ContextWindow: 400000, Reasoning: true},
			{ID: "gpt-5.2", Name: "GPT-5.2", ContextWindow: 400000, Reasoning: true},
			{ID: "o4-mini", Name: "o4-mini", ContextWindow: 200000, Reasoning: true},
		}
	case types.AuthOAuthGemini:
		return []types.Model{
			{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", ContextWindow: 1000000, Reasoning: true},
			{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", ContextWindow: 1000000, Reasoning: true},
		}
	case types.AuthCLIClaude:
		return []types.Model{
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", ContextWindow: 200000, Reasoning: true},
			{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", ContextWindow: 200000, Reasoning: true},
			{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", ContextWindow: 200000},
		}
	default:
		return []types.Model{}
	}
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newFlowID() string {
	return "f-" + randomHex(4)
}

func sanitizeID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else if sb.Len() > 0 {
			sb.WriteByte('-')
		}
		if sb.Len() >= 32 {
			break
		}
	}
	res := strings.Trim(sb.String(), "-_")
	if res == "" || (res[0] < 'a' || res[0] > 'z') && (res[0] < '0' || res[0] > '9') {
		return ""
	}
	return res
}

func writeCallbackHTML(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>%s</title><style>body{font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;background:#0f172a;color:#e2e8f0}.card{padding:28px 36px;border-radius:14px;background:#1e293b;box-shadow:0 12px 30px rgba(0,0,0,.35);text-align:center;max-width:420px}h1{margin:0 0 10px;font-size:20px}p{margin:0;color:#94a3b8;font-size:14px}</style></head><body><div class="card"><h1>%s</h1><p>%s</p></div></body></html>`, title, title, body)
}
