package rpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

// --- Test Fakes ---

type memConfig struct {
	mu  sync.RWMutex
	cfg *types.Config
}

func newMemConfig(cfg *types.Config) *memConfig {
	c := cfg.Clone()
	c.Normalize()
	return &memConfig{cfg: c}
}

func (m *memConfig) Load(context.Context) error { return nil }
func (m *memConfig) Snapshot() *types.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Clone()
}
func (m *memConfig) Update(_ context.Context, fn func(*types.Config) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.cfg.Clone()
	if err := fn(cp); err != nil {
		return err
	}
	cp.Normalize()
	m.cfg = cp
	return nil
}

type fakeInternalKey string

func (f fakeInternalKey) InternalKey(context.Context) (string, error) { return string(f), nil }

type fakeServerCtrl struct {
	mu    sync.Mutex
	state types.GatewayState
	err   error
}

func (f *fakeServerCtrl) Status() types.GatewayState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeServerCtrl) UpdateServer(_ context.Context, p types.UpdateServerParams) (types.GatewayState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.state, f.err
	}
	if p.Port != nil {
		f.state.Port = *p.Port
	}
	if p.LANEnabled != nil {
		f.state.LANEnabled = *p.LANEnabled
	}
	return f.state, nil
}

type fakeRouter struct {
	states map[string]map[string]types.MemberState
}

func (f *fakeRouter) Route(context.Context, *types.Request, []string) (*types.RouteDecision, error) {
	return nil, types.ErrNoRoute
}
func (f *fakeRouter) Report(types.Attempt) {}
func (f *fakeRouter) MemberStates(groupID string) map[string]types.MemberState {
	return f.states[groupID]
}

type fakeAdapter struct {
	authType types.AuthType
	sendErr  error
	models   []types.Model
	fetchErr error
}

func (f *fakeAdapter) AuthType() types.AuthType { return f.authType }
func (f *fakeAdapter) Send(context.Context, types.UpstreamCall) (*types.Response, error) {
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &types.Response{ID: "ok", Model: "m"}, nil
}
func (f *fakeAdapter) Stream(_ context.Context, _ types.UpstreamCall, events chan<- types.StreamEvent) error {
	close(events)
	return nil
}
func (f *fakeAdapter) FetchModels(context.Context, types.Upstream, *types.Account) ([]types.Model, error) {
	if f.fetchErr != nil {
		return nil, f.fetchErr
	}
	return f.models, nil
}
func (f *fakeAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	return []types.ProtocolEndpoint{{Protocol: types.ProtocolChat, BaseURL: u.Protocols.Chat}}
}

type fakeOAuth struct {
	pollRes *types.OAuthPollResult
}

func (f *fakeOAuth) Start(_ context.Context, p types.OAuthStartParams) (*types.OAuthStartResult, error) {
	return &types.OAuthStartResult{FlowID: "f-1", Kind: types.FlowBrowserPKCE, AuthURL: "https://auth.example", ExpiresIn: 300, Interval: 5}, nil
}
func (f *fakeOAuth) Poll(context.Context, string) (*types.OAuthPollResult, error) {
	if f.pollRes != nil {
		return f.pollRes, nil
	}
	return &types.OAuthPollResult{FlowID: "f-1", State: types.FlowPending}, nil
}
func (f *fakeOAuth) Status(context.Context, string) ([]types.OAuthFlowSummary, error) {
	return []types.OAuthFlowSummary{{FlowID: "f-1", State: types.FlowPending}}, nil
}
func (f *fakeOAuth) Cancel(context.Context, string) error { return nil }
func (f *fakeOAuth) DiscoverLocal(context.Context) ([]types.LocalCredential, error) {
	return []types.LocalCredential{{AuthType: types.AuthOAuthOpenAICodex, Path: "/tmp/auth.json", Importable: true}}, nil
}

func callRPC(t *testing.T, srv *Server, method string, params any) *types.RPCResponse {
	t.Helper()
	var pRaw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		pRaw = b
	}
	reqBytes, _ := json.Marshal(types.RPCRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`"r-1"`),
		Method:  method,
		Params:  pRaw,
	})
	return srv.HandleLine(context.Background(), reqBytes)
}

// --- Tests ---

func TestRPCErrorsAndFraming(t *testing.T) {
	var out bytes.Buffer
	srv := NewServer(Deps{}, &out)

	// Invalid JSON -> -32700
	resp := srv.HandleLine(context.Background(), []byte(`{bad json`))
	if resp.Error == nil || resp.Error.Code != types.CodeParseError {
		t.Fatalf("expected parse error, got %+v", resp)
	}

	// Missing jsonrpc 2.0 -> -32600
	resp = srv.HandleLine(context.Background(), []byte(`{"id":"1","method":"gateway.status"}`))
	if resp.Error == nil || resp.Error.Code != types.CodeInvalidRequest {
		t.Fatalf("expected invalid request, got %+v", resp)
	}

	// Unknown method -> -32601
	resp = callRPC(t, srv, "no.such.method", nil)
	if resp.Error == nil || resp.Error.Code != types.CodeMethodNotFound {
		t.Fatalf("expected method not found, got %+v", resp)
	}

	// Serve loop over stdin/stdout produces single-line LF-delimited JSON
	in := strings.NewReader(`{"jsonrpc":"2.0","id":"1","method":"no.such"}` + string([]byte{10}))
	if err := srv.Serve(context.Background(), in); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), string([]byte{10})), string([]byte{10}))
	if len(lines) != 1 || strings.Contains(out.String(), string([]byte{13})) {
		t.Fatalf("expected 1 LF-only line, got %q", out.String())
	}
}

func TestRPCUpstreamsRedactMergeAndDeleteGuard(t *testing.T) {
	cfg := newMemConfig(&types.Config{
		Upstreams: []types.Upstream{
			{
				ID:       "openai",
				Name:     "OpenAI",
				Enabled:  true,
				AuthType: types.AuthAPIKey,
				Protocols: types.Protocols{
					Chat: "https://api.openai.com/v1",
				},
				APIKey: "sk-real-secret-key",
				Models: []types.Model{{ID: "gpt-5", Alias: "gpt"}},
				Accounts: []types.Account{
					{
						ID:      "acc1",
						Label:   "Primary",
						Enabled: true,
						Weight:  1,
						TokenData: types.TokenData{
							AccessToken:  "real-access",
							RefreshToken: "real-refresh",
							AccountID:    "acct_123",
							Extra:        map[string]json.RawMessage{"org": json.RawMessage(`"acme"`)},
						},
					},
				},
			},
		},
		Groups: []types.RouteGroup{
			{
				ID:      "main",
				Name:    "Main",
				Enabled: true,
				Members: []types.Member{{Target: "openai/gpt-5", Weight: 1, Enabled: true}},
			},
		},
	})

	var out bytes.Buffer
	srv := NewServer(Deps{
		Config: cfg,
		Server: &fakeServerCtrl{state: types.GatewayState{Running: true, Port: 18425, BaseURL: "http://127.0.0.1:18425"}},
		Adapters: types.AdapterRegistry{
			types.AuthAPIKey: &fakeAdapter{
				authType: types.AuthAPIKey,
				models:   []types.Model{{ID: "gpt-5", Alias: "should-be-stripped"}},
			},
		},
	}, &out)

	// 1. upstreams.list must return redacted copy
	resp := callRPC(t, srv, "upstreams.list", nil)
	if resp.Error != nil {
		t.Fatalf("upstreams.list error: %+v", resp.Error)
	}
	if strings.Contains(string(resp.Result), "sk-real-secret-key") || strings.Contains(string(resp.Result), "real-access") {
		t.Fatalf("secret leaked in upstreams.list: %s", string(resp.Result))
	}

	// 2. upstreams.save with "***" preserves existing credentials and Extra fields
	savePayload := json.RawMessage(`{
		"id": "openai",
		"name": "OpenAI Renamed",
		"enabled": true,
		"authType": "api_key",
		"protocols": {"chat": "https://api.openai.com/v1"},
		"apiKey": "***",
		"models": [{"id": "gpt-5", "alias": "gpt"}],
		"accounts": [{
			"id": "acc1",
			"label": "Primary",
			"enabled": true,
			"weight": 1,
			"tokenData": {"accessToken": "***", "refreshToken": "", "accountId": "acct_123"}
		}]
	}`)
	resp = callRPC(t, srv, "upstreams.save", savePayload)
	if resp.Error != nil {
		t.Fatalf("upstreams.save error: %+v", resp.Error)
	}
	stored := cfg.Snapshot().Upstreams[0]
	if stored.APIKey != "sk-real-secret-key" {
		t.Fatalf("expected apiKey preserved, got %q", stored.APIKey)
	}
	if stored.Accounts[0].TokenData.AccessToken != "real-access" {
		t.Fatalf("expected accessToken preserved, got %q", stored.Accounts[0].TokenData.AccessToken)
	}
	if stored.Accounts[0].TokenData.RefreshToken != "" {
		t.Fatalf("expected empty string to clear refreshToken, got %q", stored.Accounts[0].TokenData.RefreshToken)
	}
	if string(stored.Accounts[0].TokenData.Extra["org"]) != `"acme"` {
		t.Fatalf("expected Extra field preserved, got %v", stored.Accounts[0].TokenData.Extra)
	}

	// 3. upstreams.delete blocked by group reference -> -32001 with referencedBy
	resp = callRPC(t, srv, "upstreams.delete", map[string]string{"id": "openai"})
	if resp.Error == nil || resp.Error.Code != types.CodeConflict || !strings.Contains(string(resp.Error.Data), "main") {
		t.Fatalf("expected conflict with referencedBy main, got %+v", resp.Error)
	}

	// 4. upstreams.test returns ok=true
	resp = callRPC(t, srv, "upstreams.test", map[string]string{"id": "openai"})
	if resp.Error != nil {
		t.Fatalf("upstreams.test rpc error: %+v", resp.Error)
	}
	var tr types.UpstreamTestResult
	_ = json.Unmarshal(resp.Result, &tr)
	if !tr.OK || tr.Status != 200 {
		t.Fatalf("expected ok test result, got %+v", tr)
	}

	// 5. upstreams.fetchModels strips alias
	resp = callRPC(t, srv, "upstreams.fetchModels", map[string]string{"id": "openai"})
	if resp.Error != nil {
		t.Fatalf("upstreams.fetchModels error: %+v", resp.Error)
	}
	var fm types.FetchModelsResult
	_ = json.Unmarshal(resp.Result, &fm)
	if len(fm.Models) != 1 || fm.Models[0].Alias != "" || fm.Source != types.ModelsFromUpstream {
		t.Fatalf("unexpected fetchModels result: %+v", fm)
	}
}

func TestRPCGroupsCycleDepthAndKeysLifecycle(t *testing.T) {
	cfg := newMemConfig(&types.Config{
		Upstreams: []types.Upstream{
			{ID: "u1", Name: "U1", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u1.test/v1"}, APIKey: "k", Models: []types.Model{{ID: "m1"}}},
		},
		Groups: []types.RouteGroup{
			{ID: "g1", Name: "G1", Enabled: true, Members: []types.Member{{Target: "u1/m1", Weight: 1, Enabled: true}}},
		},
		GatewayKeys: []types.GatewayKey{
			{ID: types.InternalKeyID, Name: "Internal", Prefix: "sk-kgw-000000", KeyHash: types.HashGatewayKey("sk-kgw-00000000000000000000000000000000"), PlainHint: "0000", Enabled: true, AllowedModels: []string{"*"}},
		},
	})

	var out bytes.Buffer
	srv := NewServer(Deps{
		Config: cfg,
		Router: &fakeRouter{states: map[string]map[string]types.MemberState{
			"g1": {"u1/m1": {Healthy: true, LastLatencyMs: 120}},
		}},
		Server: &fakeServerCtrl{state: types.GatewayState{Running: true, Port: 18425, BaseURL: "http://127.0.0.1:18425"}},
	}, &out)

	// 1. Cycle detection on groups.save
	resp := callRPC(t, srv, "groups.save", types.RouteGroup{
		ID:      "g1",
		Name:    "G1",
		Enabled: true,
		Members: []types.Member{{Target: "group/g1", Weight: 1, Enabled: true}},
	})
	if resp.Error == nil || resp.Error.Code != types.CodeInvalidParams || !strings.Contains(string(resp.Error.Data), "cycle") {
		t.Fatalf("expected cycle error, got %+v", resp.Error)
	}

	// 2. keys.create returns plaintext once, stores only hash
	resp = callRPC(t, srv, "keys.create", map[string]any{
		"name":          "App Key",
		"allowedModels": []string{"group/g1"},
		"rpmLimit":      60,
	})
	if resp.Error != nil {
		t.Fatalf("keys.create error: %+v", resp.Error)
	}
	var ck types.CreateKeyResult
	_ = json.Unmarshal(resp.Result, &ck)
	if !strings.HasPrefix(ck.Key, types.GatewayKeyPrefix) || len(ck.Key) != len(types.GatewayKeyPrefix)+32 {
		t.Fatalf("unexpected generated key format: %q", ck.Key)
	}
	if ck.GatewayKey.KeyHash != types.HashGatewayKey(ck.Key) {
		t.Fatalf("keyHash mismatch")
	}

	// 3. keys.update forbids keyHash, allows setting rpmLimit to null
	resp = callRPC(t, srv, "keys.update", map[string]any{"id": ck.GatewayKey.ID, "keyHash": "evil"})
	if resp.Error == nil || resp.Error.Code != types.CodeInvalidParams {
		t.Fatalf("expected invalid params when modifying keyHash, got %+v", resp.Error)
	}
	resp = callRPC(t, srv, "keys.update", map[string]any{"id": ck.GatewayKey.ID, "rpmLimit": nil, "enabled": false})
	if resp.Error != nil {
		t.Fatalf("keys.update error: %+v", resp.Error)
	}
	var ku types.KeyResult
	_ = json.Unmarshal(resp.Result, &ku)
	if ku.Key.RPMLimit != nil || ku.Key.Enabled {
		t.Fatalf("expected rpmLimit=nil and enabled=false, got %+v", ku.Key)
	}

	// 4. keys.revoke forbids revoking "internal"
	resp = callRPC(t, srv, "keys.revoke", map[string]string{"id": types.InternalKeyID})
	if resp.Error == nil || resp.Error.Code != types.CodeConflict {
		t.Fatalf("expected conflict revoking internal key, got %+v", resp.Error)
	}
	resp = callRPC(t, srv, "keys.revoke", map[string]string{"id": ck.GatewayKey.ID})
	if resp.Error != nil {
		t.Fatalf("expected revoke success, got %+v", resp.Error)
	}
}

func TestRPCExportInfoOAuthLogsStatsAndUpdateServerConflict(t *testing.T) {
	cfg := newMemConfig(&types.Config{
		Upstreams: []types.Upstream{
			{ID: "openai", Name: "OpenAI", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://api.openai.com/v1"}, APIKey: "k", Models: []types.Model{{ID: "gpt-5"}}},
		},
		Groups: []types.RouteGroup{
			{ID: "main", Name: "Main", Enabled: true, Members: []types.Member{{Target: "openai/gpt-5", Weight: 1, Enabled: true}}},
		},
	})
	logs := obs.NewRingBuffer(nil)
	logs.Append(types.LogEntry{Level: types.LogInfo, Kind: types.LogSystem, Message: "started"})
	stats := obs.NewStats()
	stats.Record(types.StatSample{Model: "group/main", UpstreamID: "openai", KeyID: "internal", LatencyMs: 100, Usage: types.Usage{Input: 10, Output: 5}})

	srvCtrl := &fakeServerCtrl{
		state: types.GatewayState{
			Running:      true,
			Port:         18425,
			LANEnabled:   true,
			LANAddresses: []string{"192.168.1.23"},
			BaseURL:      "http://127.0.0.1:18425",
		},
	}

	var out bytes.Buffer
	srv := NewServer(Deps{
		Config:      cfg,
		InternalKey: fakeInternalKey("sk-kgw-loopbacksecret1234567890abcdef"),
		OAuth: &fakeOAuth{
			pollRes: &types.OAuthPollResult{
				FlowID:     "f-1",
				State:      types.FlowCompleted,
				UpstreamID: "codex",
				AccountID:  "plus",
				Account: &types.Account{
					ID:        "plus",
					TokenData: types.TokenData{AccessToken: "secret-oauth-token"},
				},
			},
		},
		Logs:   logs,
		Stats:  stats,
		Server: srvCtrl,
	}, &out)

	// 1. kettu.exportInfo
	resp := callRPC(t, srv, "kettu.exportInfo", map[string]string{"protocol": "anthropic"})
	if resp.Error != nil {
		t.Fatalf("kettu.exportInfo error: %+v", resp.Error)
	}
	var ei types.ExportInfo
	_ = json.Unmarshal(resp.Result, &ei)
	if ei.Provider.ID != "kettu-gateway-anthropic" || ei.Provider.KeySetting != types.LoopbackKeySetting {
		t.Fatalf("unexpected provider registration: %+v", ei.Provider)
	}
	if len(ei.ImportLinks) != 4 || len(ei.LANUrls) != 1 || ei.LANUrls[0] != "http://192.168.1.23:18425" {
		t.Fatalf("unexpected exportInfo links/lanUrls: %+v", ei)
	}
	// Verify import link data decodes properly
	u, err := url.Parse(ei.ImportLinks[types.ProtocolAnthropic])
	if err != nil || u.Scheme != "kettu" || u.Host != "provider" || u.Path != "/import" {
		t.Fatalf("invalid import link: %s", ei.ImportLinks[types.ProtocolAnthropic])
	}
	decoded, err := base64.RawURLEncoding.DecodeString(u.Query().Get("data"))
	if err != nil || !strings.Contains(string(decoded), "sk-kgw-loopbacksecret1234567890abcdef") {
		t.Fatalf("invalid base64url data in import link: %v %s", err, string(decoded))
	}

	// 2. oauth.poll redacts account token
	resp = callRPC(t, srv, "oauth.poll", map[string]string{"flowId": "f-1"})
	if resp.Error != nil {
		t.Fatalf("oauth.poll error: %+v", resp.Error)
	}
	if strings.Contains(string(resp.Result), "secret-oauth-token") {
		t.Fatalf("oauth.poll leaked token: %s", string(resp.Result))
	}

	// 3. logs.recent & stats.summary
	resp = callRPC(t, srv, "logs.recent", map[string]int{"limit": 10})
	if resp.Error != nil || !strings.Contains(string(resp.Result), `"started"`) {
		t.Fatalf("unexpected logs.recent: %+v %s", resp.Error, string(resp.Result))
	}
	resp = callRPC(t, srv, "stats.summary", map[string]string{"window": "day"})
	if resp.Error != nil || !strings.Contains(string(resp.Result), `"requests":1`) {
		t.Fatalf("unexpected stats.summary: %+v %s", resp.Error, string(resp.Result))
	}

	// 4. gateway.updateServer conflict maps to -32001 with reason port_busy
	srvCtrl.err = errors.Join(types.ErrConflict, errors.New("busy"))
	resp = callRPC(t, srv, "gateway.updateServer", map[string]int{"port": 18426})
	if resp.Error == nil || resp.Error.Code != types.CodeConflict || !strings.Contains(string(resp.Error.Data), "port_busy") {
		t.Fatalf("expected conflict with port_busy, got %+v", resp.Error)
	}
}

func TestRPCUpstreamsFetchIcon(t *testing.T) {
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/favicon.ico":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	srv := NewServer(Deps{
		HTTPClient: ts.Client(),
	}, &bytes.Buffer{})

	// 1. Valid URL returns OK=true with base64 data URL.
	resp := callRPC(t, srv, "upstreams.fetchIcon", types.FetchIconParams{URL: ts.URL + "/v1"})
	if resp.Error != nil {
		t.Fatalf("unexpected RPC error: %+v", resp.Error)
	}
	var got types.FetchIconResult
	if err := json.Unmarshal(resp.Result, &got); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if !got.OK || !strings.HasPrefix(got.IconDataURL, "data:image/png;base64,") || got.SourceURL != ts.URL+"/favicon.ico" {
		t.Fatalf("unexpected fetchIcon result: %+v", got)
	}

	// 2. Empty or non-http(s) URL returns -32602.
	for _, bad := range []string{"", "ftp://example.com", "javascript:alert(1)", "not-a-url"} {
		resp = callRPC(t, srv, "upstreams.fetchIcon", types.FetchIconParams{URL: bad})
		if resp.Error == nil || resp.Error.Code != types.CodeInvalidParams {
			t.Fatalf("url=%q: expected -32602, got %+v", bad, resp.Error)
		}
	}

	// 3. Server with no icon returns normal JSON-RPC result { ok: false, detail: "..." } (no RPC error).
	emptySrv := httptest.NewServer(http.NotFoundHandler())
	defer emptySrv.Close()
	resp = callRPC(t, srv, "upstreams.fetchIcon", types.FetchIconParams{URL: emptySrv.URL})
	if resp.Error != nil {
		t.Fatalf("expected non-fatal result when icon not found, got RPC error: %+v", resp.Error)
	}
	var failRes types.FetchIconResult
	if err := json.Unmarshal(resp.Result, &failRes); err != nil {
		t.Fatalf("unmarshal fail result: %v", err)
	}
	if failRes.OK || failRes.Detail == "" {
		t.Fatalf("expected OK=false with detail, got %+v", failRes)
	}
}

// TestRPCUpstreamsSaveNewFieldsRoundTrip checks that the v0.3 Magpie-parity upstream fields persist
// through upstreams.save and come back redacted from upstreams.list (docs/parity/upstreams.md §6.1).
func TestRPCUpstreamsSaveNewFieldsRoundTrip(t *testing.T) {
	cfg := newMemConfig(&types.Config{})
	var out bytes.Buffer
	srv := NewServer(Deps{Config: cfg}, &out)

	payload := map[string]any{
		"id":             "magpie",
		"name":           "Magpie Relay",
		"enabled":        true,
		"authType":       string(types.AuthAPIKey),
		"protocols":      map[string]any{"chat": "https://relay.test/v1"},
		"apiKey":         "sk-secret-value",
		"userAgent":      "kettu-test/1.0",
		"passUserAgent":  true,
		"passHeaders":    []string{"X-Client-Marker", "X-Request-Id"},
		"replyHeaders":   []string{"X-Trace-Id"},
		"extraBody":      map[string]any{"temperature": 0.2},
		"authHeader":     "bearer",
		"firstTokenSec":  12,
		"maxConcurrency": 8,
		"maxRPM":         120,
		"note":           "test note",
		"category":       "relay",
		"keyHint":        "sk-...",
		"headerHints":    []string{"X-Api-Version"},
		"website":        "https://relay.test",
		"keysUrl":        "https://relay.test/keys",
		"retryPolicy":    map[string]any{"maxRetries": 2, "retryCodes": []int{429, 500}, "passCodes": []int{400}},
	}

	resp := callRPC(t, srv, "upstreams.save", payload)
	if resp.Error != nil {
		t.Fatalf("upstreams.save error: %+v", resp.Error)
	}
	var saved types.SaveUpstreamResult
	if err := json.Unmarshal(resp.Result, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Upstream.APIKey != types.Redacted {
		t.Fatalf("save did not redact apiKey, got %q", saved.Upstream.APIKey)
	}

	resp = callRPC(t, srv, "upstreams.list", nil)
	if resp.Error != nil {
		t.Fatalf("upstreams.list error: %+v", resp.Error)
	}
	var list types.UpstreamListResult
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatal(err)
	}
	var got *types.Upstream
	for i := range list.Upstreams {
		if list.Upstreams[i].ID == "magpie" {
			got = &list.Upstreams[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("saved upstream missing from list: %+v", list.Upstreams)
	}
	if got.APIKey != types.Redacted {
		t.Fatalf("list leaked apiKey: %q", got.APIKey)
	}
	if got.UserAgent != "kettu-test/1.0" || !got.PassUserAgent {
		t.Fatalf("user-agent fields lost: %+v", got)
	}
	if len(got.PassHeaders) != 2 || got.PassHeaders[0] != "X-Client-Marker" {
		t.Fatalf("passHeaders lost: %+v", got.PassHeaders)
	}
	if len(got.ReplyHeaders) != 1 || got.ReplyHeaders[0] != "X-Trace-Id" {
		t.Fatalf("replyHeaders lost: %+v", got.ReplyHeaders)
	}
	if string(got.ExtraBody["temperature"]) != "0.2" {
		t.Fatalf("extraBody lost: %+v", got.ExtraBody)
	}
	if got.AuthHeader != "bearer" || got.FirstTokenSec != 12 || got.MaxConcurrency != 8 || got.MaxRPM != 120 {
		t.Fatalf("numeric/enum fields lost: %+v", got)
	}
	if got.RetryPolicy == nil || got.RetryPolicy.MaxRetries != 2 || len(got.RetryPolicy.RetryCodes) != 2 || len(got.RetryPolicy.PassCodes) != 1 {
		t.Fatalf("retryPolicy lost: %+v", got.RetryPolicy)
	}
	if got.Category != "relay" || got.KeyHint != "sk-..." || got.Website != "https://relay.test" || got.KeysURL != "https://relay.test/keys" {
		t.Fatalf("metadata fields lost: %+v", got)
	}
}
