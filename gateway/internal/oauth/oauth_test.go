package oauth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type memConfigStore struct {
	mu  sync.Mutex
	cfg *types.Config
}

func newMemConfigStore() *memConfigStore {
	cfg := &types.Config{}
	cfg.Normalize()
	return &memConfigStore{cfg: cfg}
}

func (s *memConfigStore) Load(context.Context) error { return nil }
func (s *memConfigStore) Snapshot() *types.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Clone()
}
func (s *memConfigStore) Update(_ context.Context, fn func(*types.Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.cfg.Clone()
	if err := fn(cp); err != nil {
		return err
	}
	cp.Normalize()
	s.cfg = cp
	return nil
}

func (s *memConfigStore) WriteCredential(_ context.Context, upstreamID, accountID string, token types.TokenData, expiresAt int64) (types.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Upstreams {
		if s.cfg.Upstreams[i].ID == upstreamID {
			for j := range s.cfg.Upstreams[i].Accounts {
				if s.cfg.Upstreams[i].Accounts[j].ID == accountID {
					s.cfg.Upstreams[i].Accounts[j].TokenData = token.Clone()
					s.cfg.Upstreams[i].Accounts[j].ExpiresAt = expiresAt
					return s.cfg.Upstreams[i].Accounts[j].Clone(), nil
				}
			}
		}
	}
	return types.Account{}, types.ErrNotFound
}

type captureEventSink struct {
	mu     sync.Mutex
	events []types.OAuthFinishedEvent
}

func (c *captureEventSink) Emit(event string, data any) {
	if event != types.EventOAuthFinished {
		return
	}
	if ev, ok := data.(types.OAuthFinishedEvent); ok {
		c.mu.Lock()
		c.events = append(c.events, ev)
		c.mu.Unlock()
	}
}

func (c *captureEventSink) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.events)
}

func TestCopilotDeviceFlow(t *testing.T) {
	var pollCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device/code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev_123",
				"user_code":        "ABCD-1234",
				"verification_uri": "https://github.com/login/device",
				"expires_in":       60,
				"interval":         1,
			})
		case "/oauth/access_token":
			n := pollCount.Add(1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "ghu_testtoken123456",
				"token_type":   "bearer",
				"scope":        "read:user",
			})
		case "/copilot/token":
			if r.Header.Get("Authorization") != "token ghu_testtoken123456" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "tid=copilot_short_lived",
				"expires_at": time.Now().Add(30 * time.Minute).Unix(),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	store := newMemConfigStore()
	sink := &captureEventSink{}
	mgr := oauth.NewManager(store, store, sink,
		oauth.WithHTTPClient(srv.Client()),
		oauth.WithMinPollInterval(20*time.Millisecond),
		oauth.WithEndpoints(oauth.Endpoints{
			GitHubDeviceCodeURL: srv.URL + "/device/code",
			GitHubTokenURL:      srv.URL + "/oauth/access_token",
			CopilotTokenURL:     srv.URL + "/copilot/token",
		}),
	)

	res, err := mgr.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "copilot",
		AuthType:   types.AuthOAuthCopilot,
		Label:      "My Copilot",
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if res.Kind != types.FlowDeviceCode || res.UserCode != "ABCD-1234" {
		t.Fatalf("unexpected start result: %+v", res)
	}

	deadline := time.Now().Add(3 * time.Second)
	var pollRes *types.OAuthPollResult
	for time.Now().Before(deadline) {
		pollRes, err = mgr.Poll(context.Background(), res.FlowID)
		if err != nil {
			t.Fatalf("Poll failed: %v", err)
		}
		if pollRes.State == types.FlowCompleted {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pollRes == nil || pollRes.State != types.FlowCompleted {
		t.Fatalf("expected FlowCompleted, got %+v", pollRes)
	}
	if pollRes.Account == nil || pollRes.Account.TokenData.CopilotToken != types.Redacted {
		t.Fatalf("expected redacted copilotToken in Poll result, got %+v", pollRes.Account)
	}

	cfg := store.Snapshot()
	if len(cfg.Upstreams) != 1 || len(cfg.Upstreams[0].Accounts) != 1 {
		t.Fatalf("expected 1 upstream with 1 account, got %+v", cfg.Upstreams)
	}
	acc := cfg.Upstreams[0].Accounts[0]
	if acc.TokenData.CopilotToken != "tid=copilot_short_lived" {
		t.Fatalf("expected real copilotToken persisted, got %q", acc.TokenData.CopilotToken)
	}
	if sink.count() != 1 {
		t.Fatalf("expected 1 EventOAuthFinished, got %d", sink.count())
	}
}

func TestPKCEFlowCallbackAndStateValidation(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("grant_type") != "authorization_code" || r.FormValue("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "codex_at_123",
			"refresh_token": "codex_rt_456",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	}))
	defer tokenSrv.Close()

	store := newMemConfigStore()
	sink := &captureEventSink{}
	mgr := oauth.NewManager(store, store, sink,
		oauth.WithHTTPClient(tokenSrv.Client()),
		oauth.WithEndpoints(oauth.Endpoints{
			CodexAuthURL:  "https://auth.example.test/authorize",
			CodexTokenURL: tokenSrv.URL + "/token",
			CodexCallback: "127.0.0.1:0",
		}),
	)

	// 1. Test state mismatch rejection.
	resBad, err := mgr.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "codex-bad",
		AuthType:   types.AuthOAuthOpenAICodex,
	})
	if err != nil {
		t.Fatalf("Start bad flow: %v", err)
	}
	uBad, _ := url.Parse(resBad.AuthURL)
	cbBad := uBad.Query().Get("redirect_uri") + "?code=abc&state=WRONG_STATE"
	respBad, err := http.Get(cbBad)
	if err != nil {
		t.Fatalf("callback bad GET: %v", err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on state mismatch, got %d", respBad.StatusCode)
	}
	pollBad, _ := mgr.Poll(context.Background(), resBad.FlowID)
	if pollBad.State != types.FlowFailed || pollBad.Reason != types.OAuthReasonStateMismatch {
		t.Fatalf("expected state_mismatch failure, got %+v", pollBad)
	}

	// 2. Test happy path PKCE callback.
	resOK, err := mgr.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "codex",
		AuthType:   types.AuthOAuthOpenAICodex,
		Label:      "plus@example.com",
	})
	if err != nil {
		t.Fatalf("Start ok flow: %v", err)
	}
	uOK, _ := url.Parse(resOK.AuthURL)
	if uOK.Query().Get("code_challenge_method") != "S256" || uOK.Query().Get("code_challenge") == "" {
		t.Fatalf("missing PKCE S256 challenge in %s", resOK.AuthURL)
	}
	cbOK := uOK.Query().Get("redirect_uri") + "?code=valid_code&state=" + url.QueryEscape(uOK.Query().Get("state"))
	respOK, err := http.Get(cbOK)
	if err != nil {
		t.Fatalf("callback ok GET: %v", err)
	}
	respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid callback, got %d", respOK.StatusCode)
	}
	pollOK, _ := mgr.Poll(context.Background(), resOK.FlowID)
	if pollOK.State != types.FlowCompleted {
		t.Fatalf("expected FlowCompleted, got %+v", pollOK)
	}
	cfg := store.Snapshot()
	if len(cfg.Upstreams) != 1 || cfg.Upstreams[0].Accounts[0].TokenData.RefreshToken != "codex_rt_456" {
		t.Fatalf("expected persisted codex refresh token, got %+v", cfg.Upstreams)
	}
}

func TestPKCECancelAndTimeout(t *testing.T) {
	store := newMemConfigStore()
	mgr := oauth.NewManager(store, store, nil,
		oauth.WithPKCETimeout(80*time.Millisecond),
		oauth.WithEndpoints(oauth.Endpoints{
			GeminiAuthURL:  "https://accounts.example.test/auth",
			GeminiTokenURL: "https://accounts.example.test/token",
			GeminiCallback: "127.0.0.1:0",
		}),
	)

	// Test timeout -> FlowExpired.
	resTimeout, err := mgr.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "gem-timeout",
		AuthType:   types.AuthOAuthGemini,
	})
	if err != nil {
		t.Fatalf("Start timeout flow: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	p, err := mgr.Poll(context.Background(), resTimeout.FlowID)
	if err != nil || p.State != types.FlowExpired {
		t.Fatalf("expected FlowExpired, got %+v err=%v", p, err)
	}

	// Test explicit Cancel.
	mgr2 := oauth.NewManager(store, store, nil,
		oauth.WithPKCETimeout(5*time.Second),
		oauth.WithEndpoints(oauth.Endpoints{
			GeminiAuthURL:  "https://accounts.example.test/auth",
			GeminiTokenURL: "https://accounts.example.test/token",
			GeminiCallback: "127.0.0.1:0",
		}),
	)
	resCancel, err := mgr2.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "gem-cancel",
		AuthType:   types.AuthOAuthGemini,
	})
	if err != nil {
		t.Fatalf("Start cancel flow: %v", err)
	}
	flows, _ := mgr2.Status(context.Background(), "")
	if len(flows) != 1 {
		t.Fatalf("expected 1 pending flow in Status, got %d", len(flows))
	}
	if err := mgr2.Cancel(context.Background(), resCancel.FlowID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if err := mgr2.Cancel(context.Background(), "non-existent"); err != nil {
		t.Fatalf("Cancel unknown flow should not error: %v", err)
	}
}

func TestDiscoverLocalAndImport(t *testing.T) {
	tmpHome := t.TempDir()

	// Write fake Codex auth.json & Claude credentials.
	codexDir := filepath.Join(tmpHome, ".codex")
	_ = os.MkdirAll(codexDir, 0o700)
	codexPath := filepath.Join(codexDir, "auth.json")
	_ = os.WriteFile(codexPath, []byte(`{"tokens":{"access_token":"secret_codex_at","refresh_token":"secret_codex_rt","account_id":"acct_1"}}`), 0o600)

	claudeDir := filepath.Join(tmpHome, ".claude")
	_ = os.MkdirAll(claudeDir, 0o700)
	claudePath := filepath.Join(claudeDir, ".credentials.json")
	_ = os.WriteFile(claudePath, []byte(`{"claudeAiOauth":{"accessToken":"secret_claude_at","refreshToken":"secret_claude_rt","subscriptionType":"max"}}`), 0o600)

	store := newMemConfigStore()
	mgr := oauth.NewManager(store, store, nil,
		oauth.WithHomeDir(func() string { return tmpHome }),
		oauth.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	found, err := mgr.DiscoverLocal(context.Background())
	if err != nil {
		t.Fatalf("DiscoverLocal failed: %v", err)
	}
	if len(found) < 2 {
		t.Fatalf("expected at least 2 local credentials, got %+v", found)
	}
	rawJSON, _ := json.Marshal(found)
	if strings.Contains(string(rawJSON), "secret_codex_at") || strings.Contains(string(rawJSON), "secret_claude_at") {
		t.Fatalf("DiscoverLocal leaked secrets: %s", string(rawJSON))
	}

	// Reject arbitrary path outside allowed locations.
	_, err = mgr.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "bad",
		AuthType:   types.AuthOAuthOpenAICodex,
		Path:       filepath.Join(tmpHome, "not-allowed.json"),
	})
	if err == nil {
		t.Fatal("expected error when importing disallowed path")
	}

	// Import discovered Codex path.
	startRes, err := mgr.Start(context.Background(), types.OAuthStartParams{
		UpstreamID: "codex-local",
		AuthType:   types.AuthOAuthOpenAICodex,
		Path:       codexPath,
	})
	if err != nil {
		t.Fatalf("local import failed: %v", err)
	}
	pollRes, _ := mgr.Poll(context.Background(), startRes.FlowID)
	if pollRes.State != types.FlowCompleted {
		t.Fatalf("expected completed local import, got %+v", pollRes)
	}
}

func TestTokenRefresherSingleflight(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "fresh_token",
			"refresh_token": "fresh_rt",
			"expires_in":    3600,
		})
	}))
	defer srv.Close()

	store := newMemConfigStore()
	_ = store.Update(context.Background(), func(cfg *types.Config) error {
		cfg.Upstreams = append(cfg.Upstreams, types.Upstream{
			ID:       "codex",
			Name:     "Codex",
			Enabled:  true,
			AuthType: types.AuthOAuthOpenAICodex,
			Accounts: []types.Account{{
				ID:        "a1",
				Label:     "a1",
				Enabled:   true,
				Weight:    1,
				ExpiresAt: time.Now().Add(10 * time.Second).UnixMilli(), // within 60s lead time
				TokenData: types.TokenData{
					AccessToken:  "old_token",
					RefreshToken: "old_rt",
				},
			}},
		})
		return nil
	})

	refresher := oauth.NewTokenRefresher(srv.Client(), store,
		oauth.WithRefresherEndpoints(oauth.Endpoints{
			CodexTokenURL: srv.URL + "/token",
		}),
	)

	expiringAcc := store.Snapshot().Upstreams[0].Accounts[0]
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := refresher.EnsureFresh(context.Background(), "codex", types.AuthOAuthOpenAICodex, expiringAcc)
			if err != nil {
				errs <- err
				return
			}
			if got.TokenData.AccessToken != "fresh_token" {
				errs <- context.DeadlineExceeded
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("EnsureFresh goroutine error: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce 8 callers into 1 HTTP request, got %d", hits.Load())
	}
	persisted := store.Snapshot().Upstreams[0].Accounts[0]
	if persisted.TokenData.AccessToken != "fresh_token" {
		t.Fatalf("expected persisted fresh_token, got %q", persisted.TokenData.AccessToken)
	}
}
