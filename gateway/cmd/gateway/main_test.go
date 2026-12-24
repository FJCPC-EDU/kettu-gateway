package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// pickFreePort reserves an ephemeral localhost TCP port and immediately releases it.
func pickFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pickFreePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// rpcCall invokes a single JSON-RPC 2.0 request line against rpcSrv and decodes the result into out.
func rpcCall(t *testing.T, app *gatewayApp, id int, method string, params any, out any) {
	t.Helper()
	reqObj := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		reqObj["params"] = params
	}
	line, err := json.Marshal(reqObj)
	if err != nil {
		t.Fatalf("marshal rpc %s: %v", method, err)
	}
	resp := app.RPCServer.HandleLine(context.Background(), line)
	if resp == nil {
		t.Fatalf("rpc %s returned nil response", method)
	}
	if resp.Error != nil {
		t.Fatalf("rpc %s failed: code=%d msg=%s data=%v", method, resp.Error.Code, resp.Error.Message, resp.Error.Data)
	}
	if out != nil {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			t.Fatalf("unmarshal rpc %s result (%s): %v", method, string(resp.Result), err)
		}
	}
}

func TestGatewayEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Pre-seed config.json with a free port so parallel runs never collide on 18425.
	dataDir := t.TempDir()
	initialPort := pickFreePort(t)
	seedCfg := fmt.Sprintf(`{"version":1,"server":{"port":%d,"lanEnabled":false,"corsOrigins":[]},"upstreams":[],"groups":[],"gatewayKeys":[]}`, initialPort)
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), []byte(seedCfg), 0o600); err != nil {
		t.Fatalf("write seed config: %v", err)
	}

	// Mock Upstream 1: always returns 429 to trigger failover.
	var up1Hits atomic.Int32
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up1Hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded","type":"rate_limit_error"}}`))
	}))
	defer up1.Close()

	// Mock Upstream 2: OpenAI Chat Completions (both non-streaming and SSE streaming).
	var up2Hits atomic.Int32
	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up2Hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-upstream-two-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad upstream key"}}`))
			return
		}
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)

		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			chunks := []string{
				fmt.Sprintf(`{"id":"chatcmpl-e2e","object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"Hello "},"finish_reason":null}]}`, body.Model),
				fmt.Sprintf(`{"id":"chatcmpl-e2e","object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{"content":"from up2!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}`, body.Model),
			}
			for _, c := range chunks {
				_, _ = fmt.Fprintln(w, "data: "+c)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}
			_, _ = fmt.Fprintln(w, "data: [DONE]")
			_, _ = fmt.Fprintln(w)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-e2e-nonstream",
			"object":  "chat.completion",
			"created": 1700000000,
			"model":   body.Model,
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "Hello from up2 non-stream!",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     10,
				"completion_tokens": 6,
				"total_tokens":      16,
			},
		})
	}))
	defer up2.Close()

	// Start the full assembled gatewayApp.
	var rpcOut bytes.Buffer
	var stderr bytes.Buffer
	app, err := newGatewayApp(ctx, dataDir, &rpcOut, &stderr)
	if err != nil {
		t.Fatalf("newGatewayApp: %v", err)
	}
	app.Start(ctx)
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		app.Shutdown(shutCtx)
	}()

	// Verify initial event.gateway.state was pushed to stdout.
	if !strings.Contains(rpcOut.String(), `"method":"event.gateway.state"`) {
		t.Fatalf("expected initial event.gateway.state notification, got: %s", rpcOut.String())
	}

	// 1. JSON-RPC: gateway.status
	var status types.GatewayState
	rpcCall(t, app, 1, "gateway.status", nil, &status)
	if !status.Running || status.Port != initialPort {
		t.Fatalf("unexpected gateway.status: %+v", status)
	}
	baseURL := status.BaseURL

	// 1b. JSON-RPC: upstreams.save (primary returns 429, backup succeeds) -> verify apiKey redaction
	var saveUp1 types.SaveUpstreamResult
	rpcCall(t, app, 2, "upstreams.save", map[string]any{
		"id":       "up1",
		"name":     "Primary RateLimited",
		"enabled":  true,
		"authType": "api_key",
		"apiKey":   "sk-upstream-one-secret",
		"protocols": map[string]string{
			"chat": up1.URL + "/v1",
		},
		"models": []map[string]any{
			{"id": "gpt-4o", "name": "GPT-4o"},
		},
	}, &saveUp1)
	if !saveUp1.Created || saveUp1.Upstream.APIKey != types.Redacted {
		t.Fatalf("expected up1 created with redacted apiKey, got: %+v", saveUp1)
	}

	var saveUp2 types.SaveUpstreamResult
	rpcCall(t, app, 3, "upstreams.save", map[string]any{
		"id":       "up2",
		"name":     "Backup OpenAI",
		"enabled":  true,
		"authType": "api_key",
		"apiKey":   "sk-upstream-two-secret",
		"protocols": map[string]string{
			"chat": up2.URL + "/v1",
		},
		"models": []map[string]any{
			{"id": "gpt-4o", "name": "GPT-4o"},
		},
	}, &saveUp2)
	if !saveUp2.Created || saveUp2.Upstream.APIKey != types.Redacted {
		t.Fatalf("expected up2 created with redacted apiKey, got: %+v", saveUp2)
	}

	// 1c. JSON-RPC: groups.save (sequential order failover: up1/gpt-4o -> up2/gpt-4o)
	var saveGrp types.SaveGroupResult
	rpcCall(t, app, 4, "groups.save", map[string]any{
		"id":          "smart-gpt",
		"name":        "Smart GPT Failover",
		"enabled":     true,
		"strategy":    "order",
		"cooldownSec": 60,
		"members": []map[string]any{
			{"target": "up1/gpt-4o", "weight": 1, "enabled": true},
			{"target": "up2/gpt-4o", "weight": 1, "enabled": true},
		},
	}, &saveGrp)
	if !saveGrp.Created || saveGrp.Group.ID != "smart-gpt" {
		t.Fatalf("unexpected groups.save result: %+v", saveGrp)
	}

	// 1d. JSON-RPC: keys.create -> obtain one-time plaintext sk-kmr-...
	var createdKey types.CreateKeyResult
	rpcCall(t, app, 5, "keys.create", map[string]any{
		"name":          "E2E Test Key",
		"allowedModels": []string{"*"},
	}, &createdKey)
	if !strings.HasPrefix(createdKey.Key, types.GatewayKeyPrefix) {
		t.Fatalf("expected plaintext key with prefix %q, got %q", types.GatewayKeyPrefix, createdKey.Key)
	}
	clientKey := createdKey.Key
	httpClient := &http.Client{Timeout: 10 * time.Second}

	// 2. HTTP GET /v1/models: unauthenticated -> 401; authenticated -> 200 with group/smart-gpt
	resp401, err := httpClient.Get(baseURL + "/v1/models")
	if err != nil {
		t.Fatalf("GET /v1/models without key: %v", err)
	}
	_ = resp401.Body.Close()
	if resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", resp401.StatusCode)
	}

	modelsReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+clientKey)
	modelsResp, err := httpClient.Do(modelsReq)
	if err != nil {
		t.Fatalf("GET /v1/models with key: %v", err)
	}
	defer modelsResp.Body.Close()
	if modelsResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /v1/models, got %d", modelsResp.StatusCode)
	}
	var modelsPayload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(modelsResp.Body).Decode(&modelsPayload); err != nil {
		t.Fatalf("decode /v1/models: %v", err)
	}
	foundGroup := false
	for _, m := range modelsPayload.Data {
		if m.ID == "group/smart-gpt" {
			foundGroup = true
			break
		}
	}
	if !foundGroup {
		t.Fatalf("expected group/smart-gpt in /v1/models, got %+v", modelsPayload.Data)
	}

	// 3a. HTTP POST /v1/chat/completions (non-streaming) -> triggers 429 failover from up1 to up2
	chatBody := `{"model":"group/smart-gpt","messages":[{"role":"user","content":"hi"}],"stream":false}`
	chatReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/chat/completions", strings.NewReader(chatBody))
	chatReq.Header.Set("Authorization", "Bearer "+clientKey)
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp, err := httpClient.Do(chatReq)
	if err != nil {
		t.Fatalf("POST /v1/chat/completions non-stream: %v", err)
	}
	chatRespBody, _ := io.ReadAll(chatResp.Body)
	_ = chatResp.Body.Close()
	if chatResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 non-stream chat, got %d: %s", chatResp.StatusCode, string(chatRespBody))
	}
	if !strings.Contains(string(chatRespBody), "Hello from up2 non-stream!") {
		t.Fatalf("unexpected non-stream chat body: %s", string(chatRespBody))
	}
	if up1Hits.Load() < 1 || up2Hits.Load() < 1 {
		t.Fatalf("expected failover up1->up2, hits up1=%d up2=%d", up1Hits.Load(), up2Hits.Load())
	}

	// 3b. HTTP POST /v1/chat/completions (streaming SSE) -> returns full streamed content
	// Reset group cooldown by testing directly with a fresh group or using same group (up1 is now in cooldown, up2 serves immediately).
	chatStreamBody := `{"model":"group/smart-gpt","messages":[{"role":"user","content":"stream hi"}],"stream":true}`
	chatStreamReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/chat/completions", strings.NewReader(chatStreamBody))
	chatStreamReq.Header.Set("Authorization", "Bearer "+clientKey)
	chatStreamReq.Header.Set("Content-Type", "application/json")
	chatStreamResp, err := httpClient.Do(chatStreamReq)
	if err != nil {
		t.Fatalf("POST /v1/chat/completions stream: %v", err)
	}
	streamBytes, _ := io.ReadAll(chatStreamResp.Body)
	_ = chatStreamResp.Body.Close()
	if chatStreamResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 stream chat, got %d: %s", chatStreamResp.StatusCode, string(streamBytes))
	}
	streamStr := string(streamBytes)
	if !strings.Contains(streamStr, "Hello ") || !strings.Contains(streamStr, "from up2!") || !strings.Contains(streamStr, "[DONE]") {
		t.Fatalf("unexpected chat SSE output: %s", streamStr)
	}

	// 4a. HTTP POST /v1/messages (Anthropic inbound non-streaming -> cross-protocol OpenAI Chat upstream)
	anthBody := `{"model":"group/smart-gpt","max_tokens":64,"messages":[{"role":"user","content":"hello anthropic"}]}`
	anthReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", strings.NewReader(anthBody))
	anthReq.Header.Set("x-api-key", clientKey)
	anthReq.Header.Set("anthropic-version", "2023-06-01")
	anthReq.Header.Set("Content-Type", "application/json")
	anthResp, err := httpClient.Do(anthReq)
	if err != nil {
		t.Fatalf("POST /v1/messages non-stream: %v", err)
	}
	anthRespBytes, _ := io.ReadAll(anthResp.Body)
	_ = anthResp.Body.Close()
	if anthResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /v1/messages, got %d: %s", anthResp.StatusCode, string(anthRespBytes))
	}
	var anthParsed struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(anthRespBytes, &anthParsed); err != nil {
		t.Fatalf("decode Anthropic response (%s): %v", string(anthRespBytes), err)
	}
	if anthParsed.Type != "message" || anthParsed.Role != "assistant" || len(anthParsed.Content) == 0 || anthParsed.Content[0].Text != "Hello from up2 non-stream!" {
		t.Fatalf("unexpected Anthropic response: %+v", anthParsed)
	}

	// 4b. HTTP POST /v1/messages (Anthropic inbound streaming SSE -> cross-protocol OpenAI Chat upstream)
	anthStreamBody := `{"model":"group/smart-gpt","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"stream anthropic"}]}`
	anthStreamReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", strings.NewReader(anthStreamBody))
	anthStreamReq.Header.Set("x-api-key", clientKey)
	anthStreamReq.Header.Set("anthropic-version", "2023-06-01")
	anthStreamReq.Header.Set("Content-Type", "application/json")
	anthStreamResp, err := httpClient.Do(anthStreamReq)
	if err != nil {
		t.Fatalf("POST /v1/messages stream: %v", err)
	}
	anthStreamBytes, _ := io.ReadAll(anthStreamResp.Body)
	_ = anthStreamResp.Body.Close()
	if anthStreamResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /v1/messages stream, got %d: %s", anthStreamResp.StatusCode, string(anthStreamBytes))
	}
	anthStreamStr := string(anthStreamBytes)
	if !strings.Contains(anthStreamStr, "event: message_start") ||
		!strings.Contains(anthStreamStr, "event: content_block_delta") ||
		!strings.Contains(anthStreamStr, "Hello ") ||
		!strings.Contains(anthStreamStr, "from up2!") ||
		!strings.Contains(anthStreamStr, "event: message_stop") {
		t.Fatalf("unexpected Anthropic SSE stream: %s", anthStreamStr)
	}

	// 5. JSON-RPC: gateway.updateServer hot-switches port and new port serves /health
	newPort := pickFreePort(t)
	var updatedState types.GatewayState
	rpcCall(t, app, 6, "gateway.updateServer", map[string]any{
		"port": newPort,
	}, &updatedState)
	if !updatedState.Running || updatedState.Port != newPort {
		t.Fatalf("expected hot-switched port %d, got %+v", newPort, updatedState)
	}
	healthResp, err := httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d/health", newPort))
	if err != nil {
		t.Fatalf("GET /health on new port %d: %v", newPort, err)
	}
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on new port /health, got %d", healthResp.StatusCode)
	}

	// 6. JSON-RPC: logs.recent, stats.summary, kettu.exportInfo
	var logsRes types.LogsResult
	rpcCall(t, app, 7, "logs.recent", map[string]any{"limit": 20}, &logsRes)
	if len(logsRes.Entries) < 4 {
		t.Fatalf("expected at least 4 log entries, got %d", len(logsRes.Entries))
	}
	sawFailoverLog := false
	for _, e := range logsRes.Entries {
		if e.Kind == types.LogFailover {
			sawFailoverLog = true
			break
		}
	}
	if !sawFailoverLog {
		t.Fatalf("expected a failover log entry in logs.recent, got: %+v", logsRes.Entries)
	}

	var statsRes types.StatsSummary
	rpcCall(t, app, 8, "stats.summary", map[string]any{"window": "day"}, &statsRes)
	if statsRes.Requests < 4 || statsRes.Errors != 0 {
		t.Fatalf("unexpected stats.summary: %+v", statsRes)
	}
	if statsRes.InputTokens == 0 || statsRes.OutputTokens == 0 {
		t.Fatalf("expected non-zero token counts in stats.summary, got: %+v", statsRes)
	}

	var exportRes types.ExportInfo
	rpcCall(t, app, 9, "kettu.exportInfo", map[string]any{"protocol": "anthropic"}, &exportRes)
	if !strings.HasPrefix(exportRes.LoopbackKey, types.GatewayKeyPrefix) {
		t.Fatalf("expected loopbackKey with prefix %q, got %q", types.GatewayKeyPrefix, exportRes.LoopbackKey)
	}
	if exportRes.Provider.BaseURL != fmt.Sprintf("http://127.0.0.1:%d", newPort) {
		t.Fatalf("expected export baseURL on new port %d, got %q", newPort, exportRes.Provider.BaseURL)
	}
	for _, proto := range []types.Protocol{types.ProtocolAnthropic, types.ProtocolChat, types.ProtocolResponses, types.ProtocolGemini} {
		link := exportRes.ImportLinks[proto]
		if !strings.HasPrefix(link, "kettu://provider/import?") {
			t.Fatalf("expected kettu://provider/import? link for %s, got %q", proto, link)
		}
	}

	// Verify run() cleanly exits 0 on stdin EOF.
	pr, pw := io.Pipe()
	var runOut, runErr bytes.Buffer
	doneCh := make(chan int, 1)
	go func() {
		doneCh <- run(ctx, t.TempDir(), pr, &runOut, &runErr)
	}()
	// Send one gateway.status request then close stdin.
	_, _ = fmt.Fprintln(pw, `{"jsonrpc":"2.0","id":1,"method":"gateway.status"}`)
	_ = pw.Close()

	select {
	case code := <-doneCh:
		if code != 0 {
			t.Fatalf("expected exit code 0 on stdin EOF, got %d (stderr=%s)", code, runErr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run() did not exit after stdin EOF")
	}

	scanner := bufio.NewScanner(&runOut)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if len(lines) < 2 {
		t.Fatalf("expected initial state event + rpc response on stdout, got %d lines: %v", len(lines), lines)
	}
}
