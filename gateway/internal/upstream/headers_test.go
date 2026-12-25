package upstream_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/upstream"
)

func apiKeyUpstream(proto types.Protocol, base string) types.Upstream {
	u := types.Upstream{ID: "u", Name: "U", AuthType: types.AuthAPIKey, APIKey: "sk-test-key"}
	switch proto {
	case types.ProtocolChat:
		u.Protocols.Chat = base
	case types.ProtocolResponses:
		u.Protocols.Responses = base
	case types.ProtocolAnthropic:
		u.Protocols.Anthropic = base
	case types.ProtocolGemini:
		u.Protocols.Gemini = base
	}
	return u
}

func TestBuildHeadersAuthByProtocol(t *testing.T) {
	key := "sk-test-key"
	cases := []struct {
		name     string
		u        types.Upstream
		proto    types.Protocol
		wantAuth string
		wantXKey string
		wantGoog string
	}{
		{"chat", apiKeyUpstream(types.ProtocolChat, "https://api.openai.com/v1"), types.ProtocolChat, "Bearer " + key, "", ""},
		{"responses", apiKeyUpstream(types.ProtocolResponses, "https://api.openai.com/v1"), types.ProtocolResponses, "Bearer " + key, "", ""},
		{"anthropic-own", apiKeyUpstream(types.ProtocolAnthropic, "https://api.anthropic.com/v1"), types.ProtocolAnthropic, "", key, ""},
		{"anthropic-thirdparty-both", apiKeyUpstream(types.ProtocolAnthropic, "https://api.vendor.example/v1"), types.ProtocolAnthropic, "Bearer " + key, key, ""},
		{"gemini", apiKeyUpstream(types.ProtocolGemini, "https://generativelanguage.googleapis.com/v1beta"), types.ProtocolGemini, "", "", key},
	}
	for _, c := range cases {
		h := upstream.BuildHeaders(c.u, nil, simpleReq(c.proto, "m"), c.proto)
		if got := h.Get("Authorization"); got != c.wantAuth {
			t.Errorf("%s: Authorization = %q want %q", c.name, got, c.wantAuth)
		}
		if got := h.Get("x-api-key"); got != c.wantXKey {
			t.Errorf("%s: x-api-key = %q want %q", c.name, got, c.wantXKey)
		}
		if got := h.Get("x-goog-api-key"); got != c.wantGoog {
			t.Errorf("%s: x-goog-api-key = %q want %q", c.name, got, c.wantGoog)
		}
		if c.proto == types.ProtocolAnthropic && h.Get("anthropic-version") != types.AnthropicVersion {
			t.Errorf("%s: anthropic-version = %q want %q", c.name, h.Get("anthropic-version"), types.AnthropicVersion)
		}
	}
}

func TestBuildHeadersAnthropicAuthHeaderNarrowing(t *testing.T) {
	base := "https://api.vendor.example/v1"
	key := "sk-test-key"

	xOnly := apiKeyUpstream(types.ProtocolAnthropic, base)
	xOnly.AuthHeader = "x-api-key"
	h := upstream.BuildHeaders(xOnly, nil, simpleReq(types.ProtocolAnthropic, "m"), types.ProtocolAnthropic)
	if h.Get("x-api-key") != key || h.Get("Authorization") != "" {
		t.Fatalf("x-api-key narrowing: x-api-key=%q Authorization=%q", h.Get("x-api-key"), h.Get("Authorization"))
	}

	bearerOnly := apiKeyUpstream(types.ProtocolAnthropic, base)
	bearerOnly.AuthHeader = "bearer"
	h = upstream.BuildHeaders(bearerOnly, nil, simpleReq(types.ProtocolAnthropic, "m"), types.ProtocolAnthropic)
	if h.Get("Authorization") != "Bearer "+key || h.Get("x-api-key") != "" {
		t.Fatalf("bearer narrowing: Authorization=%q x-api-key=%q", h.Get("Authorization"), h.Get("x-api-key"))
	}
}

func TestBuildHeadersUserAgent(t *testing.T) {
	// Default api_key UA.
	u := apiKeyUpstream(types.ProtocolChat, "https://api.openai.com/v1")
	h := upstream.BuildHeaders(u, nil, simpleReq(types.ProtocolChat, "m"), types.ProtocolChat)
	if !strings.HasPrefix(h.Get("User-Agent"), "kettu-gateway/") {
		t.Fatalf("default UA = %q, want kettu-gateway/<version>", h.Get("User-Agent"))
	}

	// Explicit UserAgent.
	u.UserAgent = "my-agent/1.0"
	h = upstream.BuildHeaders(u, nil, simpleReq(types.ProtocolChat, "m"), types.ProtocolChat)
	if h.Get("User-Agent") != "my-agent/1.0" {
		t.Fatalf("explicit UA = %q", h.Get("User-Agent"))
	}

	// PassUserAgent relays the client's UA.
	u2 := apiKeyUpstream(types.ProtocolChat, "https://api.openai.com/v1")
	u2.PassUserAgent = true
	client := http.Header{"User-Agent": {"client-agent/2.0"}}
	h = upstream.BuildHeadersWithClient(u2, nil, simpleReq(types.ProtocolChat, "m"), types.ProtocolChat, client)
	if h.Get("User-Agent") != "client-agent/2.0" {
		t.Fatalf("pass-through UA = %q", h.Get("User-Agent"))
	}

	// ExtraHeaders' User-Agent overrides everything (applied last).
	u3 := apiKeyUpstream(types.ProtocolChat, "https://api.openai.com/v1")
	u3.UserAgent = "explicit/1.0"
	u3.ExtraHeaders = map[string]string{"User-Agent": "header-wins/9"}
	h = upstream.BuildHeaders(u3, nil, simpleReq(types.ProtocolChat, "m"), types.ProtocolChat)
	if h.Get("User-Agent") != "header-wins/9" {
		t.Fatalf("ExtraHeaders UA did not win: %q", h.Get("User-Agent"))
	}

	// Gemini api_key gets the node client UA plus x-goog-api-client.
	ug := apiKeyUpstream(types.ProtocolGemini, "https://generativelanguage.googleapis.com/v1beta")
	h = upstream.BuildHeaders(ug, nil, simpleReq(types.ProtocolGemini, "gemini-2.5-pro"), types.ProtocolGemini)
	if !strings.Contains(h.Get("User-Agent"), "google-api-nodejs-client/10.3.0") {
		t.Fatalf("gemini UA = %q", h.Get("User-Agent"))
	}
	if h.Get("X-Goog-Api-Client") != "gl-node/22.21.1" {
		t.Fatalf("x-goog-api-client = %q", h.Get("X-Goog-Api-Client"))
	}
}

func TestBuildHeadersExtraHeadersBetaAppendAndOverride(t *testing.T) {
	u := apiKeyUpstream(types.ProtocolAnthropic, "https://api.vendor.example/v1")
	u.ExtraHeaders = map[string]string{
		"anthropic-beta": "extra-beta",
		"X-Override":     "yes",
	}
	client := http.Header{"Anthropic-Beta": {"client-beta"}}
	h := upstream.BuildHeadersWithClient(u, nil, simpleReq(types.ProtocolAnthropic, "m"), types.ProtocolAnthropic, client)
	if got := h.Get("anthropic-beta"); got != "client-beta,extra-beta" {
		t.Fatalf("anthropic-beta = %q, want appended list", got)
	}
	if h.Get("X-Override") != "yes" {
		t.Fatalf("extra header not applied")
	}
}

func TestBuildHeadersPassHeaders(t *testing.T) {
	u := apiKeyUpstream(types.ProtocolChat, "https://api.openai.com/v1")
	u.PassHeaders = []string{"X-Tenant-Id", "Authorization", "X-Api-Key"}
	client := http.Header{
		"X-Tenant-Id":   {"tenant-1"},
		"Authorization": {"Bearer client-should-not-pass"},
		"X-Api-Key":     {"client-should-not-pass"},
	}
	h := upstream.BuildHeadersWithClient(u, nil, simpleReq(types.ProtocolChat, "m"), types.ProtocolChat, client)
	if h.Get("X-Tenant-Id") != "tenant-1" {
		t.Fatalf("pass header not relayed: %q", h.Get("X-Tenant-Id"))
	}
	// Authorization must remain the gateway's key, never the client's.
	if h.Get("Authorization") != "Bearer sk-test-key" {
		t.Fatalf("Authorization wrongly relayed: %q", h.Get("Authorization"))
	}
	if h.Get("X-Api-Key") != "" {
		t.Fatalf("X-Api-Key should never be relayed: %q", h.Get("X-Api-Key"))
	}
}

func TestBuildHeadersPlaceholders(t *testing.T) {
	u := apiKeyUpstream(types.ProtocolChat, "https://api.openai.com/v1")
	u.ExtraHeaders = map[string]string{
		"X-Session":  "${sessionId}",
		"X-Provider": "${modelProvider}",
		"X-Model":    "${modelName}",
	}
	req := simpleReq(types.ProtocolChat, "openai/gpt-5.2")
	req.Metadata = map[string]string{types.MetadataSession: "sess-123"}
	h := upstream.BuildHeaders(u, nil, req, types.ProtocolChat)
	if h.Get("X-Session") != "sess-123" {
		t.Fatalf("sessionId = %q", h.Get("X-Session"))
	}
	if h.Get("X-Provider") != "openai" || h.Get("X-Model") != "gpt-5.2" {
		t.Fatalf("model placeholders = provider %q model %q", h.Get("X-Provider"), h.Get("X-Model"))
	}

	// No session: a random magpie-<12 letters> id.
	req2 := simpleReq(types.ProtocolChat, "gpt-5.2")
	h = upstream.BuildHeaders(u, nil, req2, types.ProtocolChat)
	if !regexp.MustCompile(`^magpie-[a-z]{12}$`).MatchString(h.Get("X-Session")) {
		t.Fatalf("random session = %q", h.Get("X-Session"))
	}
}

func TestBuildHeadersCopilotAndCodexDefaults(t *testing.T) {
	acc := &types.Account{ID: "a1", TokenData: types.TokenData{AccessToken: "at", CopilotToken: "ct", AccountID: "acct_9"}}
	copilot := types.Upstream{ID: "cp", AuthType: types.AuthOAuthCopilot, Protocols: types.Protocols{Chat: "https://api.githubcopilot.com"}}
	h := upstream.BuildHeaders(copilot, acc, simpleReq(types.ProtocolChat, "gpt-4o"), types.ProtocolChat)
	if h.Get("User-Agent") != "GitHubCopilotChat/0.68.0" {
		t.Fatalf("copilot UA = %q", h.Get("User-Agent"))
	}
	if h.Get("Editor-Version") != "vscode/1.140.0" || h.Get("Copilot-Integration-Id") != "vscode-chat" {
		t.Fatalf("copilot editor headers missing")
	}
	if h.Get("Authorization") != "Bearer ct" {
		t.Fatalf("copilot auth = %q", h.Get("Authorization"))
	}

	codex := types.Upstream{ID: "cx", AuthType: types.AuthOAuthOpenAICodex, Protocols: types.Protocols{Responses: "https://chatgpt.com/backend-api/codex"}}
	h = upstream.BuildHeaders(codex, acc, simpleReq(types.ProtocolResponses, "gpt-5.2-codex"), types.ProtocolResponses)
	if !strings.HasPrefix(h.Get("User-Agent"), "codex_cli_rs/0.169.1") {
		t.Fatalf("codex UA = %q", h.Get("User-Agent"))
	}
	if h.Get("ChatGPT-Account-Id") != "acct_9" || h.Get("originator") != "codex_cli_rs" {
		t.Fatalf("codex headers missing")
	}
	if h.Get("OpenAI-Beta") != "" {
		t.Fatalf("codex must not send OpenAI-Beta")
	}
}

func TestAPIKeyGemini401SwitchesToBearer(t *testing.T) {
	var bearerHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer sk-test-key" {
			bearerHits++
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
			return
		}
		if r.Header.Get("x-goog-api-key") == "sk-test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"use bearer"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	adapter := upstream.NewAPIKeyAdapter(srv.Client())
	u := apiKeyUpstream(types.ProtocolGemini, srv.URL+"/v1beta")
	resp, err := adapter.Send(context.Background(), types.UpstreamCall{
		Upstream: u,
		Protocol: types.ProtocolGemini,
		Model:    "gemini-2.5-pro",
		Request:  simpleReq(types.ProtocolGemini, "gemini-2.5-pro"),
	})
	if err != nil || len(resp.Parts) == 0 || resp.Parts[0].Text != "ok" {
		t.Fatalf("gemini bearer retry failed: resp=%+v err=%v bearerHits=%d", resp, err, bearerHits)
	}
	// A second call should go straight to Bearer (remembered), so still one server round that hits
	// the bearer branch but never the 401 again.
	if _, err := adapter.Send(context.Background(), types.UpstreamCall{
		Upstream: u,
		Protocol: types.ProtocolGemini,
		Model:    "gemini-2.5-pro",
		Request:  simpleReq(types.ProtocolGemini, "gemini-2.5-pro"),
	}); err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if bearerHits < 2 {
		t.Fatalf("expected bearer used on both calls, hits=%d", bearerHits)
	}
}

func TestAPIKeyExtraBodyMergeAndReplyHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		if string(body["x_extra"]) != `"added"` {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if string(body["temperature"]) != `0.01` {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Trace-Id", "trace-42")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "c1", "model": "gpt-5.2",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "hi"}, "finish_reason": "stop"}},
		})
	}))
	defer srv.Close()

	adapter := upstream.NewAPIKeyAdapter(srv.Client())
	u := apiKeyUpstream(types.ProtocolChat, srv.URL+"/v1")
	u.ExtraBody = map[string]json.RawMessage{
		"x_extra":      json.RawMessage(`"added"`),
		"!temperature": json.RawMessage(`0.01`),
	}
	u.ReplyHeaders = []string{"X-Trace-Id"}
	resp, err := adapter.Send(context.Background(), types.UpstreamCall{
		Upstream: u,
		Protocol: types.ProtocolChat,
		Model:    "gpt-5.2",
		Request:  simpleReq(types.ProtocolChat, "gpt-5.2"),
	})
	if err != nil {
		t.Fatalf("send failed: %v", err)
	}
	if len(resp.Parts) == 0 || resp.Parts[0].Text != "hi" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.ReplyHeaders["X-Trace-Id"] != "trace-42" {
		t.Fatalf("reply header not relayed: %+v", resp.ReplyHeaders)
	}
}

func TestPresetsInventory(t *testing.T) {
	presets := upstream.Presets()
	if len(presets) < 70 {
		t.Fatalf("expected at least 70 presets, got %d", len(presets))
	}
	anthropic, ok := upstream.PresetByID("anthropic")
	if !ok {
		t.Fatal("anthropic preset missing")
	}
	if !strings.HasSuffix(anthropic.Anthropic, "/v1") {
		t.Fatalf("anthropic endpoint not normalized to /v1: %q", anthropic.Anthropic)
	}
	google, ok := upstream.PresetByID("google")
	if !ok || google.Gemini == "" {
		t.Fatalf("google preset missing Gemini endpoint: %+v", google)
	}
	// A region-carrying preset kept its regions.
	if zhipu, ok := upstream.PresetByID("zhipu"); !ok || len(zhipu.Regions) < 2 {
		t.Fatalf("zhipu regions missing: %+v", zhipu)
	}
}
