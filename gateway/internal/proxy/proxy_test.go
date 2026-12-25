package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

// --- Test Fakes ---

type memConfigStore struct {
	mu  sync.RWMutex
	cfg *types.Config
}

func newMemConfigStore(cfg *types.Config) *memConfigStore {
	c := cfg.Clone()
	c.Normalize()
	return &memConfigStore{cfg: c}
}

func (m *memConfigStore) Load(context.Context) error { return nil }

func (m *memConfigStore) Snapshot() *types.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Clone()
}

func (m *memConfigStore) Update(_ context.Context, change func(*types.Config) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.cfg.Clone()
	if err := change(cp); err != nil {
		return err
	}
	cp.Normalize()
	m.cfg = cp
	return nil
}

type fakeRouter struct {
	mu       sync.Mutex
	decision *types.RouteDecision
	err      error
	reported []types.Attempt
}

func (r *fakeRouter) Route(context.Context, *types.Request, []string) (*types.RouteDecision, error) {
	if r.err != nil {
		return nil, r.err
	}
	cp := *r.decision
	return &cp, nil
}

func (r *fakeRouter) Report(attempt types.Attempt) {
	r.mu.Lock()
	r.reported = append(r.reported, attempt)
	r.mu.Unlock()
}

func (r *fakeRouter) MemberStates(string) map[string]types.MemberState {
	return map[string]types.MemberState{}
}

type fakeAdapter struct {
	authType types.AuthType
	sendFn   func(ctx context.Context, call types.UpstreamCall) (*types.Response, error)
	streamFn func(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error
}

func (a *fakeAdapter) AuthType() types.AuthType { return a.authType }

func (a *fakeAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	return a.sendFn(ctx, call)
}

func (a *fakeAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	return a.streamFn(ctx, call, events)
}

func (a *fakeAdapter) FetchModels(context.Context, types.Upstream, *types.Account) ([]types.Model, error) {
	return nil, nil
}

func (a *fakeAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	return []types.ProtocolEndpoint{{Protocol: types.ProtocolChat, BaseURL: u.Protocols.Chat}}
}

// --- Pipeline Tests ---

func TestPipelineCompleteFailoverAndAccounting(t *testing.T) {
	plainKey := "sk-kgw-0123456789abcdefghijklmnopqrstuvwxyz"[:39]
	prefix, hint := types.SplitGatewayKey(plainKey)
	cfgStore := newMemConfigStore(&types.Config{
		Upstreams: []types.Upstream{
			{ID: "u1", Name: "U1", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u1.test/v1"}, APIKey: "sk-u1-secret"},
			{ID: "u2", Name: "U2", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u2.test/v1"}, APIKey: "sk-u2-secret"},
		},
		GatewayKeys: []types.GatewayKey{
			{ID: "k1", Name: "Key 1", Prefix: prefix, KeyHash: types.HashGatewayKey(plainKey), PlainHint: hint, Enabled: true, AllowedModels: []string{"*"}},
		},
	})

	router := &fakeRouter{
		decision: &types.RouteDecision{
			Model:    "group/main",
			Resolved: "group/main",
			Candidates: []types.Candidate{
				{Target: "u1/gpt-5", UpstreamID: "u1", Model: "gpt-5", Protocol: types.ProtocolChat},
				{Target: "u2/gpt-5", UpstreamID: "u2", Model: "gpt-5", Protocol: types.ProtocolChat},
			},
		},
	}

	adapter := &fakeAdapter{
		authType: types.AuthAPIKey,
		sendFn: func(_ context.Context, call types.UpstreamCall) (*types.Response, error) {
			if call.Upstream.ID == "u1" {
				return nil, &types.UpstreamError{UpstreamID: "u1", Status: 429, Body: "rate limited"}
			}
			return &types.Response{
				ID:         "resp-1",
				Model:      call.Model,
				Parts:      []types.Part{{Kind: types.PartText, Text: "hello from u2"}},
				StopReason: types.StopEndTurn,
				Usage:      types.Usage{Input: 100, Output: 50},
			}, nil
		},
	}

	logs := obs.NewRingBuffer(nil)
	stats := obs.NewStats()

	pipe := NewPipeline(PipelineDeps{
		Config:   cfgStore,
		Router:   router,
		Adapters: types.AdapterRegistry{types.AuthAPIKey: adapter},
		Logs:     logs,
		Stats:    stats,
	})

	req := &types.Request{ID: "req-1", Model: "group/main", InProtocol: types.ProtocolChat}
	resp, err := pipe.Complete(context.Background(), req, cfgStore.Snapshot().GatewayKeys[0])
	if err != nil {
		t.Fatalf("expected failover success, got err: %v", err)
	}
	if resp.Parts[0].Text != "hello from u2" {
		t.Fatalf("unexpected response text: %q", resp.Parts[0].Text)
	}
	if len(router.reported) != 2 {
		t.Fatalf("expected 2 reported attempts, got %d", len(router.reported))
	}
	if router.reported[0].Outcome != types.OutcomeCooldown || router.reported[1].Outcome != types.OutcomeOK {
		t.Fatalf("unexpected outcomes: %+v", router.reported)
	}

	// Verify token accounting updated ConfigStore
	snap := cfgStore.Snapshot()
	if snap.GatewayKeys[0].UsedTokensToday != 150 {
		t.Fatalf("expected UsedTokensToday=150, got %d", snap.GatewayKeys[0].UsedTokensToday)
	}

	// Verify log and stats recorded
	recent := logs.Recent(10)
	if len(recent) != 1 || recent[0].Kind != types.LogFailover {
		t.Fatalf("expected 1 failover log entry, got %+v", recent)
	}
	sum := stats.Summary(types.StatsWindowAll)
	if sum.Requests != 1 || sum.Errors != 0 || sum.InputTokens != 100 || sum.OutputTokens != 50 {
		t.Fatalf("unexpected stats summary: %+v", sum)
	}
}

func TestPipelineStreamFailoverBeforeFirstEventOnly(t *testing.T) {
	cfgStore := newMemConfigStore(&types.Config{
		Upstreams: []types.Upstream{
			{ID: "u1", Name: "U1", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u1.test/v1"}, APIKey: "sk-u1"},
			{ID: "u2", Name: "U2", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u2.test/v1"}, APIKey: "sk-u2"},
		},
	})
	router := &fakeRouter{
		decision: &types.RouteDecision{
			Model: "group/main",
			Candidates: []types.Candidate{
				{Target: "u1/m", UpstreamID: "u1", Model: "m", Protocol: types.ProtocolChat},
				{Target: "u2/m", UpstreamID: "u2", Model: "m", Protocol: types.ProtocolChat},
			},
		},
	}

	// Case 1: u1 fails before emitting any event -> should failover to u2 seamlessly.
	adapter := &fakeAdapter{
		authType: types.AuthAPIKey,
		streamFn: func(_ context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
			if call.Upstream.ID == "u1" {
				return &types.UpstreamError{UpstreamID: "u1", Status: 503, Body: "overloaded"}
			}
			events <- types.StreamEvent{Kind: types.StreamText, Text: "chunk-1"}
			events <- types.StreamEvent{Kind: types.StreamUsage, Usage: &types.Usage{Input: 10, Output: 5}}
			events <- types.StreamEvent{Kind: types.StreamStop, StopReason: types.StopEndTurn}
			return nil
		},
	}

	pipe := NewPipeline(PipelineDeps{
		Config:   cfgStore,
		Router:   router,
		Adapters: types.AdapterRegistry{types.AuthAPIKey: adapter},
		Logs:     obs.NewRingBuffer(nil),
		Stats:    obs.NewStats(),
	})

	events := make(chan types.StreamEvent, 8)
	err := pipe.Stream(context.Background(), &types.Request{ID: "req-s1", Model: "group/main", Stream: true}, types.GatewayKey{ID: "k1"}, events)
	if err != nil {
		t.Fatalf("expected silent stream failover, got err: %v", err)
	}
	var got []types.StreamEvent
	for ev := range events {
		got = append(got, ev)
	}
	if len(got) != 3 || got[0].Text != "chunk-1" {
		t.Fatalf("unexpected stream events: %+v", got)
	}

	// Case 2: u1 emits first event and THEN errors -> must NOT failover to u2.
	u2Called := false
	adapter2 := &fakeAdapter{
		authType: types.AuthAPIKey,
		streamFn: func(_ context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
			if call.Upstream.ID == "u1" {
				events <- types.StreamEvent{Kind: types.StreamText, Text: "partial"}
				return &types.UpstreamError{UpstreamID: "u1", Status: 502, Body: "mid-stream reset"}
			}
			u2Called = true
			return nil
		},
	}
	pipe2 := NewPipeline(PipelineDeps{
		Config:   cfgStore,
		Router:   router,
		Adapters: types.AdapterRegistry{types.AuthAPIKey: adapter2},
	})
	events2 := make(chan types.StreamEvent, 8)
	err = pipe2.Stream(context.Background(), &types.Request{ID: "req-s2", Model: "group/main", Stream: true}, types.GatewayKey{ID: "k1"}, events2)
	if err == nil {
		t.Fatalf("expected mid-stream error")
	}
	if u2Called {
		t.Fatalf("must not failover after first event was sent to client")
	}
}

func TestPipelineStreamFirstTokenTimeoutFailover(t *testing.T) {
	cfgStore := newMemConfigStore(&types.Config{
		Upstreams: []types.Upstream{
			{ID: "u1", Name: "U1", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u1.test/v1"}, APIKey: "sk-u1"},
			{ID: "u2", Name: "U2", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://u2.test/v1"}, APIKey: "sk-u2"},
		},
	})
	router := &fakeRouter{decision: &types.RouteDecision{
		Model: "group/main",
		Candidates: []types.Candidate{
			{Target: "u1/m", UpstreamID: "u1", Model: "m", Protocol: types.ProtocolChat},
			{Target: "u2/m", UpstreamID: "u2", Model: "m", Protocol: types.ProtocolChat},
		},
	}}

	u2Called := false
	adapter := &fakeAdapter{
		authType: types.AuthAPIKey,
		streamFn: func(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
			if call.Upstream.ID == "u1" {
				// Never produce content: block until the pipeline cancels this candidate.
				<-ctx.Done()
				return ctx.Err()
			}
			u2Called = true
			events <- types.StreamEvent{Kind: types.StreamText, Text: "from-u2"}
			events <- types.StreamEvent{Kind: types.StreamUsage, Usage: &types.Usage{Input: 4, Output: 2}}
			events <- types.StreamEvent{Kind: types.StreamStop, StopReason: types.StopEndTurn}
			return nil
		},
	}

	pipe := NewPipeline(PipelineDeps{
		Config:   cfgStore,
		Router:   router,
		Adapters: types.AdapterRegistry{types.AuthAPIKey: adapter},
		FirstToken: func(*types.Request, *types.RouteDecision) time.Duration {
			return 60 * time.Millisecond
		},
	})

	events := make(chan types.StreamEvent, 8)
	err := pipe.Stream(context.Background(), &types.Request{ID: "req-ft", Model: "group/main", Stream: true}, types.GatewayKey{ID: "k1"}, events)
	if err != nil {
		t.Fatalf("expected silent failover after first-token timeout, got err: %v", err)
	}
	if !u2Called {
		t.Fatalf("expected failover to u2 after u1 first-token timeout")
	}
	var got []types.StreamEvent
	for ev := range events {
		got = append(got, ev)
	}
	if len(got) == 0 || got[0].Text != "from-u2" {
		t.Fatalf("expected first content from u2, got %+v", got)
	}
}

func TestHTTPPassthroughFastPathAndFailover(t *testing.T) {
	// Upstream 1 returns 429; Upstream 2 streams SSE with usage.
	u1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate_limit"}`))
	}))
	defer u1Srv.Close()

	var receivedModel string
	u2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		receivedModel, _ = m["model"].(string)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		nl := string([]byte{10, 10})
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"hi"}}]}`+nl)
		_, _ = io.WriteString(w, `data: {"usage":{"prompt_tokens":42,"completion_tokens":8,"total_tokens":50}}`+nl)
		_, _ = io.WriteString(w, `data: [DONE]`+nl)
	}))
	defer u2Srv.Close()

	cfgStore := newMemConfigStore(&types.Config{
		Upstreams: []types.Upstream{
			{ID: "u1", Name: "U1", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: u1Srv.URL + "/v1"}, APIKey: "k1"},
			{ID: "u2", Name: "U2", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: u2Srv.URL + "/v1"}, APIKey: "k2"},
		},
	})
	router := &fakeRouter{
		decision: &types.RouteDecision{
			Model: "group/main",
			Candidates: []types.Candidate{
				{Target: "u1/gpt-5", UpstreamID: "u1", Model: "gpt-5", Protocol: types.ProtocolChat},
				{Target: "u2/gpt-5-mini", UpstreamID: "u2", Model: "gpt-5-mini", Protocol: types.ProtocolChat},
			},
		},
	}

	stats := obs.NewStats()
	pipe := NewPipeline(PipelineDeps{
		Config:      cfgStore,
		Router:      router,
		Stats:       stats,
		Passthrough: NewHTTPPassthrough(u2Srv.Client()),
	})

	req := &types.Request{
		ID:         "req-pt",
		Model:      "group/main",
		InProtocol: types.ProtocolChat,
		Stream:     true,
		Raw:        []byte(`{"model":"group/main","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
	}

	rec := httptest.NewRecorder()
	handled, err := pipe.TryPassthrough(context.Background(), rec, req, types.GatewayKey{ID: "internal"})
	if !handled || err != nil {
		t.Fatalf("expected handled passthrough without error, got handled=%v err=%v", handled, err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if receivedModel != "gpt-5-mini" {
		t.Fatalf("expected rewritten upstream model gpt-5-mini, got %q", receivedModel)
	}
	if !strings.Contains(rec.Body.String(), `"content":"hi"`) {
		t.Fatalf("unexpected passthrough body: %s", rec.Body.String())
	}
	sum := stats.Summary(types.StatsWindowAll)
	if sum.InputTokens != 42 || sum.OutputTokens != 8 {
		t.Fatalf("expected sniffed usage 42/8, got %+v", sum)
	}
}

// --- HTTP Server & Hot-Swap Tests ---

func TestServerRoutesCORSHealthAndModels(t *testing.T) {
	plainKey := "sk-kgw-abcdef1234567890abcdef1234567890"
	prefix, hint := types.SplitGatewayKey(plainKey)
	limitedKey := "sk-kgw-9999991234567890abcdef1234567890"
	lPrefix, lHint := types.SplitGatewayKey(limitedKey)

	cfgStore := newMemConfigStore(&types.Config{
		Server: types.ServerConfig{
			Port:        18425,
			CORSOrigins: []string{"http://localhost:5173"},
		},
		Upstreams: []types.Upstream{
			{
				ID:       "openai",
				Name:     "OpenAI",
				Enabled:  true,
				AuthType: types.AuthAPIKey,
				Protocols: types.Protocols{
					Chat: "https://api.openai.com/v1",
				},
				APIKey: "sk-real",
				Models: []types.Model{{ID: "gpt-5", Name: "GPT-5", ContextWindow: 128000}},
			},
		},
		Groups: []types.RouteGroup{
			{ID: "main", Name: "Main", Enabled: true, Members: []types.Member{{Target: "openai/gpt-5", Weight: 1, Enabled: true}}},
		},
		GatewayKeys: []types.GatewayKey{
			{ID: "internal", Name: "Internal", Prefix: prefix, KeyHash: types.HashGatewayKey(plainKey), PlainHint: hint, Enabled: true, AllowedModels: []string{"*"}},
			{ID: "k-lim", Name: "Limited", Prefix: lPrefix, KeyHash: types.HashGatewayKey(limitedKey), PlainHint: lHint, Enabled: true, AllowedModels: []string{"group/main"}},
		},
	})

	router := &fakeRouter{
		decision: &types.RouteDecision{
			Model: "group/main",
			Candidates: []types.Candidate{
				{Target: "openai/gpt-5", UpstreamID: "openai", Model: "gpt-5", Protocol: types.ProtocolChat},
			},
		},
	}
	adapter := &fakeAdapter{
		authType: types.AuthAPIKey,
		sendFn: func(_ context.Context, call types.UpstreamCall) (*types.Response, error) {
			return &types.Response{
				ID:         "r-1",
				Model:      call.Model,
				Parts:      []types.Part{{Kind: types.PartText, Text: "pong"}},
				StopReason: types.StopEndTurn,
				Usage:      types.Usage{Input: 5, Output: 2},
			}, nil
		},
	}
	pipe := NewPipeline(PipelineDeps{
		Config:   cfgStore,
		Router:   router,
		Adapters: types.AdapterRegistry{types.AuthAPIKey: adapter},
	})
	srv := NewServer(ServerDeps{
		Config:   cfgStore,
		Pipeline: pipe,
	})
	h := srv.Handler()

	// 1. /health requires no auth
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected /health: %d %s", rec.Code, rec.Body.String())
	}

	// 2. CORS preflight
	optReq := httptest.NewRequest(http.MethodOptions, "/v1/models", nil)
	optReq.Header.Set("Origin", "http://localhost:5173")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, optReq)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("unexpected CORS preflight: %d %v", rec.Code, rec.Header())
	}

	// 3. /v1/models filtered by limited key
	mReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	mReq.Header.Set("Authorization", "Bearer "+limitedKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, mReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /v1/models, got %d", rec.Code)
	}
	var mList struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &mList)
	if mList.Object != "list" || len(mList.Data) != 1 || mList.Data[0].ID != "group/main" {
		t.Fatalf("expected filtered model list with only group/main, got %+v", mList)
	}

	// 4. /v1beta/models Gemini format
	gReq := httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
	gReq.Header.Set("x-goog-api-key", plainKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, gReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"models/group/main"`) {
		t.Fatalf("unexpected /v1beta/models: %d %s", rec.Code, rec.Body.String())
	}

	// 5. All 4 protocol POST routes
	routes := []struct {
		path   string
		header string
		value  string
		body   string
	}{
		{"/v1/messages", "x-api-key", plainKey, `{"model":"group/main","messages":[{"role":"user","content":"hi"}]}`},
		{"/chat/completions", "Authorization", "Bearer " + plainKey, `{"model":"group/main","messages":[{"role":"user","content":"hi"}]}`},
		{"/v1/chat/completions", "Authorization", "Bearer " + plainKey, `{"model":"group/main","messages":[{"role":"user","content":"hi"}]}`},
		{"/responses", "Authorization", "Bearer " + plainKey, `{"model":"group/main"}`},
		{"/v1/responses", "Authorization", "Bearer " + plainKey, `{"model":"group/main"}`},
		{"/v1beta/models/group/main:generateContent", "x-goog-api-key", plainKey, `{}`},
	}
	for _, tc := range routes {
		req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set(tc.header, tc.value)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("route %s failed: %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}

	// 6. Unauthorized returns 401; disallowed model returns 403
	unauth := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"group/main"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, unauth)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	forbid := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"openai/gpt-5"}`))
	forbid.Header.Set("Authorization", "Bearer "+limitedKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, forbid)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
}

func TestServerHotSwapPortAndConflictPreservesOldListener(t *testing.T) {
	// Find two free ports
	p1 := pickFreePort(t)
	p2 := pickFreePort(t)
	// Occupy a third port to test conflict handling
	busyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busyLn.Close()
	busyPort := busyLn.Addr().(*net.TCPAddr).Port

	cfgStore := newMemConfigStore(&types.Config{
		Server: types.ServerConfig{Port: p1, LANEnabled: false},
	})
	srv := NewServer(ServerDeps{Config: cfgStore})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer srv.Shutdown(context.Background())

	// Verify p1 responds
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", p1))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected p1 healthy, got err=%v", err)
	}
	resp.Body.Close()

	// Attempt to switch to busyPort -> must fail with ErrConflict and keep p1 serving!
	_, err = srv.UpdateServer(context.Background(), types.UpdateServerParams{Port: &busyPort})
	if !errors.Is(err, types.ErrConflict) {
		t.Fatalf("expected ErrConflict on busy port, got: %v", err)
	}
	resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", p1))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("old listener on p1 should still be serving after conflict: err=%v", err)
	}
	resp.Body.Close()

	// Hot-swap to p2 -> must succeed and serve on p2
	state, err := srv.UpdateServer(context.Background(), types.UpdateServerParams{Port: &p2})
	if err != nil {
		t.Fatalf("hot-swap to p2 failed: %v", err)
	}
	if state.Port != p2 || state.BaseURL != fmt.Sprintf("http://127.0.0.1:%d", p2) {
		t.Fatalf("unexpected state after hot-swap: %+v", state)
	}
	resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", p2))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected p2 healthy after hot-swap, got err=%v", err)
	}
	resp.Body.Close()

	// Wait briefly for old listener shutdown
	time.Sleep(50 * time.Millisecond)
	if cfgStore.Snapshot().Server.Port != p2 {
		t.Fatalf("expected ConfigStore port=%d, got %d", p2, cfgStore.Snapshot().Server.Port)
	}
}

func pickFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// TestServerThreadsClientHeadersAndRelaysReplyHeaders verifies the v0.3 parity wiring: the inbound
// client headers reach the adapter (for PassUserAgent/PassHeaders) and the upstream's ReplyHeaders
// are relayed back onto the client response.
func TestServerThreadsClientHeadersAndRelaysReplyHeaders(t *testing.T) {
	plainKey := "sk-hdr-0123456789abcdefghijklmnopqrstuv"
	prefix, hint := types.SplitGatewayKey(plainKey)

	cfgStore := newMemConfigStore(&types.Config{
		Upstreams: []types.Upstream{
			{
				ID:        "openai",
				Name:      "OpenAI",
				Enabled:   true,
				AuthType:  types.AuthAPIKey,
				Protocols: types.Protocols{Chat: "https://api.openai.com/v1"},
				APIKey:    "sk-real",
				Models:    []types.Model{{ID: "gpt-5", Name: "GPT-5"}},
			},
		},
		Groups: []types.RouteGroup{
			{ID: "main", Name: "Main", Enabled: true, Members: []types.Member{{Target: "openai/gpt-5", Weight: 1, Enabled: true}}},
		},
		GatewayKeys: []types.GatewayKey{
			{ID: "k1", Name: "K1", Prefix: prefix, KeyHash: types.HashGatewayKey(plainKey), PlainHint: hint, Enabled: true, AllowedModels: []string{"*"}},
		},
	})

	var seen http.Header
	adapter := &fakeAdapter{
		authType: types.AuthAPIKey,
		sendFn: func(_ context.Context, call types.UpstreamCall) (*types.Response, error) {
			seen = call.ClientHeaders
			return &types.Response{
				ID:           "r-hdr",
				Model:        call.Model,
				Parts:        []types.Part{{Kind: types.PartText, Text: "pong"}},
				StopReason:   types.StopEndTurn,
				Usage:        types.Usage{Input: 3, Output: 1},
				ReplyHeaders: map[string]string{"X-Trace-Id": "trace-123"},
			}, nil
		},
	}
	pipe := NewPipeline(PipelineDeps{
		Config: cfgStore,
		Router: &fakeRouter{decision: &types.RouteDecision{
			Model:      "group/main",
			Candidates: []types.Candidate{{Target: "openai/gpt-5", UpstreamID: "openai", Model: "gpt-5", Protocol: types.ProtocolChat}},
		}},
		Adapters: types.AdapterRegistry{types.AuthAPIKey: adapter},
	})
	srv := NewServer(ServerDeps{Config: cfgStore, Pipeline: pipe})
	h := srv.Handler()

	body := `{"model":"group/main","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+plainKey)
	req.Header.Set("X-Client-Marker", "hello-from-client")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if seen == nil || seen.Get("X-Client-Marker") != "hello-from-client" {
		t.Fatalf("client headers not threaded to adapter, got %v", seen)
	}
	if got := rec.Header().Get("X-Trace-Id"); got != "trace-123" {
		t.Fatalf("reply header not relayed, got %q", got)
	}
}
