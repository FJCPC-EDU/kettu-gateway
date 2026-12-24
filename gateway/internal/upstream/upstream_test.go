package upstream_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/upstream"
)

type stubCredWriter struct {
	mu      sync.Mutex
	written map[string]types.Account
}

func (w *stubCredWriter) WriteCredential(_ context.Context, upstreamID, accountID string, token types.TokenData, expiresAt int64) (types.Account, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.written == nil {
		w.written = map[string]types.Account{}
	}
	acc := types.Account{
		ID:        accountID,
		Enabled:   true,
		Weight:    1,
		TokenData: token.Clone(),
		ExpiresAt: expiresAt,
	}
	w.written[upstreamID+"/"+accountID] = acc
	return acc, nil
}

func simpleReq(proto types.Protocol, model string) *types.Request {
	return &types.Request{
		Model:      model,
		InProtocol: proto,
		Messages: []types.Message{{
			Role:  types.RoleUser,
			Parts: []types.Part{{Kind: types.PartText, Text: "Hello"}},
		}},
	}
}

func TestRegistryContainsAllFiveAdapters(t *testing.T) {
	reg := upstream.NewRegistry(nil, nil, nil)
	for _, at := range []types.AuthType{
		types.AuthAPIKey,
		types.AuthOAuthCopilot,
		types.AuthOAuthOpenAICodex,
		types.AuthOAuthGemini,
		types.AuthCLIClaude,
	} {
		a, err := reg.For(types.Upstream{AuthType: at})
		if err != nil {
			t.Fatalf("missing adapter for %s: %v", at, err)
		}
		if a.AuthType() != at {
			t.Fatalf("adapter AuthType mismatch: got %s want %s", a.AuthType(), at)
		}
	}
}

func TestAPIKeyAdapterSendStreamFetchAndRedactedErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-test-key-123456" && r.Header.Get("x-api-key") != "sk-test-key-123456" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "gpt-5.2"}},
			})
		case "/v1/chat/completions":
			if r.Header.Get("X-Custom-Hdr") != "yes" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if reqBody["stream"] == true {
				w.Header().Set("Content-Type", "text/event-stream")
				const nl2 = string(byte(10)) + string(byte(10))
				_, _ = w.Write([]byte(`data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-5.2","choices":[{"index":0,"delta":{"content":"Hi!"}}]}` + nl2))
				_, _ = w.Write([]byte(`data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-5.2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + nl2))
				_, _ = w.Write([]byte(`data: [DONE]` + nl2))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "chat_1",
				"model": "gpt-5.2",
				"choices": []map[string]any{{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": "Hello back"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8},
			})
		case "/v1/messages":
			// Return 429 with secret in body to test UpstreamError + redaction + Retryable().
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("rate limited for Bearer sk-secret-abcdef1234567890 " + strings.Repeat("x", 600)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := upstream.NewAPIKeyAdapter(srv.Client())
	u := types.Upstream{
		ID:           "openai",
		AuthType:     types.AuthAPIKey,
		APIKey:       "sk-test-key-123456",
		Protocols:    types.Protocols{Chat: srv.URL + "/v1", Anthropic: srv.URL + "/v1"},
		ExtraHeaders: map[string]string{"X-Custom-Hdr": "yes"},
	}

	// FetchModels
	models, err := adapter.FetchModels(context.Background(), u, nil)
	if err != nil || len(models) != 1 || models[0].ID != "gpt-5.2" {
		t.Fatalf("FetchModels failed: models=%+v err=%v", models, err)
	}

	// Send
	resp, err := adapter.Send(context.Background(), types.UpstreamCall{
		Upstream: u,
		Protocol: types.ProtocolChat,
		Model:    "gpt-5.2",
		Request:  simpleReq(types.ProtocolChat, "gpt-5.2"),
	})
	if err != nil || len(resp.Parts) == 0 || resp.Parts[0].Text != "Hello back" {
		t.Fatalf("Send failed: resp=%+v err=%v", resp, err)
	}

	// Stream
	evCh := make(chan types.StreamEvent, 16)
	errCh := make(chan error, 1)
	go func() {
		errCh <- adapter.Stream(context.Background(), types.UpstreamCall{
			Upstream: u,
			Protocol: types.ProtocolChat,
			Model:    "gpt-5.2",
			Request:  simpleReq(types.ProtocolChat, "gpt-5.2"),
		}, evCh)
	}()
	var streamed strings.Builder
	for ev := range evCh {
		if ev.Kind == types.StreamText {
			streamed.WriteString(ev.Text)
		}
	}
	if err := <-errCh; err != nil || streamed.String() != "Hi!" {
		t.Fatalf("Stream failed: text=%q err=%v", streamed.String(), err)
	}

	// 429 error redaction & truncation
	_, err = adapter.Send(context.Background(), types.UpstreamCall{
		Upstream: u,
		Protocol: types.ProtocolAnthropic,
		Model:    "claude-sonnet-4",
		Request:  simpleReq(types.ProtocolAnthropic, "claude-sonnet-4"),
	})
	var ue *types.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *types.UpstreamError, got %T %v", err, err)
	}
	if ue.Status != http.StatusTooManyRequests || !ue.Retryable() {
		t.Fatalf("expected retryable 429, got status=%d", ue.Status)
	}
	if strings.Contains(ue.Body, "sk-secret-abcdef1234567890") {
		t.Fatalf("secret leaked in UpstreamError.Body: %s", ue.Body)
	}
	if len([]rune(ue.Body)) > 500 {
		t.Fatalf("UpstreamError.Body exceeds 500 runes: %d", len([]rune(ue.Body)))
	}
}

func TestCopilotCodexGeminiOAuthAdaptersAndConcurrentRefresh(t *testing.T) {
	var refreshHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/copilot/token":
			refreshHits.Add(1)
			time.Sleep(25 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "copilot_fresh_tok",
				"expires_at": time.Now().Add(30 * time.Minute).Unix(),
			})
		case "/copilot/chat/completions":
			if r.Header.Get("Authorization") != "Bearer copilot_fresh_tok" || r.Header.Get("Copilot-Integration-Id") != "vscode-chat" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "c1", "model": "gpt-4o",
				"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "copilot ok"}, "finish_reason": "stop"}},
			})
		case "/codex/responses":
			if r.Header.Get("Authorization") != "Bearer codex_at" || r.Header.Get("ChatGPT-Account-Id") != "acct_99" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "r1", "model": "gpt-5.2-codex", "status": "completed",
				"output": []map[string]any{{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "codex ok"}}}},
			})
		case "/gemini/models/gemini-2.5-pro:generateContent":
			if r.Header.Get("Authorization") != "Bearer gem_at" || r.Header.Get("x-goog-user-project") != "proj-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{"content": map[string]any{"role": "model", "parts": []map[string]any{{"text": "gemini ok"}}}, "finishReason": "STOP"}},
			})
		case "/claude/messages":
			if r.Header.Get("Authorization") != "Bearer sk-ant-oat-123" || r.Header.Get("anthropic-version") != types.AnthropicVersion {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "m1", "type": "message", "role": "assistant", "model": "claude-sonnet-4-6",
				"content": []map[string]any{{"type": "text", "text": "claude ok"}}, "stop_reason": "end_turn",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	writer := &stubCredWriter{}
	refresher := oauth.NewTokenRefresher(srv.Client(), writer, oauth.WithRefresherEndpoints(oauth.Endpoints{
		CopilotTokenURL: srv.URL + "/copilot/token",
	}))
	reg := upstream.NewRegistry(srv.Client(), writer, refresher)

	// 1. Copilot concurrent calls trigger only 1 singleflight token exchange.
	copilotAdapter, _ := reg.For(types.Upstream{AuthType: types.AuthOAuthCopilot})
	copilotUp := types.Upstream{
		ID:        "copilot",
		AuthType:  types.AuthOAuthCopilot,
		Protocols: types.Protocols{Chat: srv.URL + "/copilot"},
	}
	copilotAcc := &types.Account{
		ID: "gh1",
		TokenData: types.TokenData{
			AccessToken:      "ghu_token_123456789",
			CopilotToken:     "expired_tok",
			CopilotExpiresAt: time.Now().Add(5 * time.Second).UnixMilli(),
		},
	}
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := copilotAdapter.Send(context.Background(), types.UpstreamCall{
				Upstream: copilotUp,
				Account:  copilotAcc,
				Protocol: types.ProtocolChat,
				Model:    "gpt-4o",
				Request:  simpleReq(types.ProtocolChat, "gpt-4o"),
			})
			if err != nil {
				errs <- err
				return
			}
			if len(resp.Parts) == 0 || resp.Parts[0].Text != "copilot ok" {
				errs <- errors.New("unexpected copilot response")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("copilot concurrent send error: %v", err)
	}
	if refreshHits.Load() != 1 {
		t.Fatalf("expected 1 copilot token refresh via singleflight, got %d", refreshHits.Load())
	}

	// 2. Codex adapter
	codexAdapter, _ := reg.For(types.Upstream{AuthType: types.AuthOAuthOpenAICodex})
	codexResp, err := codexAdapter.Send(context.Background(), types.UpstreamCall{
		Upstream: types.Upstream{ID: "codex", AuthType: types.AuthOAuthOpenAICodex, Protocols: types.Protocols{Responses: srv.URL + "/codex"}},
		Account:  &types.Account{ID: "c1", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), TokenData: types.TokenData{AccessToken: "codex_at", AccountID: "acct_99"}},
		Protocol: types.ProtocolResponses,
		Model:    "gpt-5.2-codex",
		Request:  simpleReq(types.ProtocolResponses, "gpt-5.2-codex"),
	})
	if err != nil || len(codexResp.Parts) == 0 || codexResp.Parts[0].Text != "codex ok" {
		t.Fatalf("codex send failed: resp=%+v err=%v", codexResp, err)
	}

	// 3. Gemini OAuth adapter
	gemAdapter, _ := reg.For(types.Upstream{AuthType: types.AuthOAuthGemini})
	gemResp, err := gemAdapter.Send(context.Background(), types.UpstreamCall{
		Upstream: types.Upstream{ID: "gem", AuthType: types.AuthOAuthGemini, Protocols: types.Protocols{Gemini: srv.URL + "/gemini"}},
		Account:  &types.Account{ID: "g1", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), TokenData: types.TokenData{AccessToken: "gem_at", ProjectID: "proj-1"}},
		Protocol: types.ProtocolGemini,
		Model:    "gemini-2.5-pro",
		Request:  simpleReq(types.ProtocolGemini, "gemini-2.5-pro"),
	})
	if err != nil || len(gemResp.Parts) == 0 || gemResp.Parts[0].Text != "gemini ok" {
		t.Fatalf("gemini send failed: resp=%+v err=%v", gemResp, err)
	}

	// 4. CLIClaude adapter (OAuth token HTTP mode + builtin FetchModels)
	claudeAdapter, _ := reg.For(types.Upstream{AuthType: types.AuthCLIClaude})
	claudeResp, err := claudeAdapter.Send(context.Background(), types.UpstreamCall{
		Upstream: types.Upstream{ID: "claude", AuthType: types.AuthCLIClaude, Protocols: types.Protocols{Anthropic: srv.URL + "/claude"}},
		Account:  &types.Account{ID: "cl1", TokenData: types.TokenData{AccessToken: "sk-ant-oat-123"}},
		Protocol: types.ProtocolAnthropic,
		Model:    "claude-sonnet-4-6",
		Request:  simpleReq(types.ProtocolAnthropic, "claude-sonnet-4-6"),
	})
	if err != nil || len(claudeResp.Parts) == 0 || claudeResp.Parts[0].Text != "claude ok" {
		t.Fatalf("claude send failed: resp=%+v err=%v", claudeResp, err)
	}
	models, err := claudeAdapter.FetchModels(context.Background(), types.Upstream{ID: "claude", AuthType: types.AuthCLIClaude}, nil)
	if err != nil || len(models) == 0 {
		t.Fatalf("claude FetchModels failed: models=%+v err=%v", models, err)
	}
}
