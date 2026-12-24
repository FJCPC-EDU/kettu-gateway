package protocol_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/protocol"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

func allProtocols() []types.Protocol {
	return []types.Protocol{
		types.ProtocolChat,
		types.ProtocolResponses,
		types.ProtocolAnthropic,
		types.ProtocolGemini,
	}
}

func sampleNeutralRequest() *types.Request {
	temp := 0.5
	topP := 0.9
	return &types.Request{
		Model:       "test-model",
		MaxTokens:   512,
		Temperature: &temp,
		TopP:        &topP,
		Stop:        []string{"END"},
		Reasoning:   &types.Reasoning{Effort: "medium", BudgetTokens: 4096},
		System: []types.Message{{
			Role:  types.RoleSystem,
			Parts: []types.Part{{Kind: types.PartText, Text: "You are a helpful assistant."}},
		}},
		Tools: []types.Tool{{
			Name:        "get_weather",
			Description: "Get weather for city",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
		}},
		ToolChoice: &types.ToolChoice{Mode: "auto"},
		Messages: []types.Message{
			{
				Role: types.RoleUser,
				Parts: []types.Part{
					{Kind: types.PartText, Text: "What is the weather in Tokyo?"},
					{Kind: types.PartImage, Image: &types.Image{MediaType: "image/png", Data: "iVBORw0KGgo="}},
				},
			},
			{
				Role: types.RoleAssistant,
				Parts: []types.Part{
					{Kind: types.PartToolUse, ToolUse: &types.ToolUse{
						ID:    "call_1",
						Name:  "get_weather",
						Input: json.RawMessage(`{"city":"Tokyo"}`),
					}},
				},
			},
			{
				Role: types.RoleTool,
				Parts: []types.Part{
					{Kind: types.PartToolResult, ToolResult: &types.ToolResult{
						ToolUseID: "call_1",
						Content:   []types.Part{{Kind: types.PartText, Text: "Sunny 24C"}},
					}},
				},
			},
		},
	}
}

func TestRequestMatrix4x4(t *testing.T) {
	base := sampleNeutralRequest()

	for _, inProto := range allProtocols() {
		_, _, wireBody, err := protocol.EncodeUpstreamRequest(inProto, "model-in", base, false)
		if err != nil {
			t.Fatalf("encode %s: %v", inProto, err)
		}
		decoded, err := protocol.DecodeRequest(inProto, "model-in", wireBody)
		if err != nil {
			t.Fatalf("decode %s: %v", inProto, err)
		}
		if decoded.Model != "model-in" {
			t.Fatalf("%s: expected model-in, got %q", inProto, decoded.Model)
		}
		if len(decoded.Tools) != 1 || decoded.Tools[0].Name != "get_weather" {
			t.Fatalf("%s: tools lost: %+v", inProto, decoded.Tools)
		}
		if len(decoded.Raw) == 0 {
			t.Fatalf("%s: req.Raw should be preserved", inProto)
		}
		feat := decoded.Features()
		if !feat.HasImages {
			t.Fatalf("%s: expected HasImages=true", inProto)
		}
		if !strings.Contains(feat.SystemText, "helpful assistant") {
			t.Fatalf("%s: system text lost: %q", inProto, feat.SystemText)
		}

		for _, outProto := range allProtocols() {
			path, ct, outBody, err := protocol.EncodeUpstreamRequest(outProto, "model-out", decoded, false)
			if err != nil {
				t.Fatalf("%s -> %s encode failed: %v", inProto, outProto, err)
			}
			if ct != "application/json" || path == "" || !json.Valid(outBody) {
				t.Fatalf("%s -> %s invalid output: path=%q ct=%q valid=%v", inProto, outProto, path, ct, json.Valid(outBody))
			}
			redecoded, err := protocol.DecodeRequest(outProto, "model-out", outBody)
			if err != nil {
				t.Fatalf("%s -> %s re-decode failed: %v", inProto, outProto, err)
			}
			if len(redecoded.Tools) != 1 || redecoded.Tools[0].Name != "get_weather" {
				t.Fatalf("%s -> %s tool not preserved: %+v", inProto, outProto, redecoded.Tools)
			}
		}
	}
}

func TestRewriteModelInRawJSON(t *testing.T) {
	raw := []byte(`{"model":"old-model","messages":[{"role":"user","content":"hi"}],"vendor_ext":{"keep":true}}`)
	rewritten, ok := protocol.RewriteModelInRawJSON(types.ProtocolChat, raw, "new-model")
	if !ok {
		t.Fatal("expected RewriteModelInRawJSON to succeed")
	}
	var obj map[string]any
	if err := json.Unmarshal(rewritten, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["model"] != "new-model" {
		t.Fatalf("expected new-model, got %v", obj["model"])
	}
	ext, ok := obj["vendor_ext"].(map[string]any)
	if !ok || ext["keep"] != true {
		t.Fatalf("vendor_ext was not preserved: %v", obj["vendor_ext"])
	}

	// Gemini keeps raw unchanged.
	gemRaw := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	gemOut, ok := protocol.RewriteModelInRawJSON(types.ProtocolGemini, gemRaw, "gemini-2.5-pro")
	if !ok || !bytes.Equal(gemOut, gemRaw) {
		t.Fatalf("gemini raw should remain unchanged, got %s", string(gemOut))
	}
}

func TestResponseRoundTrip4x4WithToolUse(t *testing.T) {
	orig := &types.Response{
		ID:         "resp_123",
		Model:      "test-model",
		StopReason: types.StopToolUse,
		Usage:      types.Usage{Input: 100, Output: 40, Total: 140},
		Parts: []types.Part{
			{Kind: types.PartThinking, Text: "Let me check the weather."},
			{Kind: types.PartText, Text: "Calling weather tool."},
			{Kind: types.PartToolUse, ToolUse: &types.ToolUse{
				ID:    "call_abc",
				Name:  "get_weather",
				Input: json.RawMessage(`{"city":"Paris"}`),
			}},
		},
	}

	for _, p := range allProtocols() {
		rec := httptest.NewRecorder()
		if err := protocol.WriteClientResponse(rec, p, orig); err != nil {
			t.Fatalf("WriteClientResponse(%s): %v", p, err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d", p, rec.Code)
		}
		got, err := protocol.DecodeUpstreamResponse(p, rec.Body.Bytes())
		if err != nil {
			t.Fatalf("DecodeUpstreamResponse(%s): %v", p, err)
		}
		var hasText, hasTool bool
		for _, part := range got.Parts {
			if part.Kind == types.PartText && strings.Contains(part.Text, "Calling weather tool.") {
				hasText = true
			}
			if part.Kind == types.PartToolUse && part.ToolUse != nil && part.ToolUse.Name == "get_weather" {
				hasTool = true
			}
		}
		if !hasText || !hasTool {
			t.Fatalf("%s roundtrip missing parts: hasText=%v hasTool=%v parts=%+v", p, hasText, hasTool, got.Parts)
		}
		if got.Usage.Input != 100 || got.Usage.Output != 40 {
			t.Fatalf("%s usage mismatch: %+v", p, got.Usage)
		}
	}
}

func TestStream4x4AndLongLineOver64KB(t *testing.T) {
	// Create a >80KB JSON argument payload to verify bufio.Scanner 64KB limit is bypassed.
	hugeText := strings.Repeat("A", 80*1024)
	hugeArgs, _ := json.Marshal(map[string]string{"payload": hugeText})

	for _, outProto := range allProtocols() {
		// Serve SSE via httptest.Server using WriteClientStream, then decode via DecodeUpstreamStream.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			evCh := make(chan types.StreamEvent, 8)
			evCh <- types.StreamEvent{Kind: types.StreamStart}
			evCh <- types.StreamEvent{Kind: types.StreamThinking, Text: "step1"}
			evCh <- types.StreamEvent{Kind: types.StreamText, Text: "Hello "}
			evCh <- types.StreamEvent{Kind: types.StreamText, Text: "World"}
			evCh <- types.StreamEvent{
				Kind: types.StreamToolUse,
				ToolUse: &types.ToolUse{
					ID:    "call_big",
					Name:  "upload_blob",
					Input: hugeArgs,
				},
			}
			u := types.Usage{Input: 50, Output: 25, Total: 75}
			evCh <- types.StreamEvent{Kind: types.StreamUsage, Usage: &u}
			evCh <- types.StreamEvent{Kind: types.StreamStop, StopReason: types.StopToolUse}
			close(evCh)

			if _, err := protocol.WriteClientStream(r.Context(), w, outProto, "stream-model", evCh); err != nil {
				t.Errorf("WriteClientStream(%s): %v", outProto, err)
			}
		}))

		resp, err := http.Get(srv.URL)
		if err != nil {
			srv.Close()
			t.Fatalf("GET %s: %v", outProto, err)
		}

		decodedCh := make(chan types.StreamEvent, 32)
		errCh := make(chan error, 1)
		go func() {
			defer close(decodedCh)
			errCh <- protocol.DecodeUpstreamStream(context.Background(), outProto, resp.Body, decodedCh)
		}()

		var textBuf strings.Builder
		var gotTool *types.ToolUse
		var gotStop bool
		for ev := range decodedCh {
			switch ev.Kind {
			case types.StreamText:
				textBuf.WriteString(ev.Text)
			case types.StreamToolUse:
				gotTool = ev.ToolUse
			case types.StreamStop:
				gotStop = true
			}
		}
		resp.Body.Close()
		srv.Close()

		if err := <-errCh; err != nil {
			t.Fatalf("DecodeUpstreamStream(%s): %v", outProto, err)
		}
		if textBuf.String() != "Hello World" {
			t.Fatalf("%s: expected 'Hello World', got %q", outProto, textBuf.String())
		}
		if gotTool == nil || gotTool.Name != "upload_blob" {
			t.Fatalf("%s: missing big tool_use: %+v", outProto, gotTool)
		}
		var parsed map[string]string
		if err := json.Unmarshal(gotTool.Input, &parsed); err != nil {
			t.Fatalf("%s: big tool_use input invalid json: %v", outProto, err)
		}
		if len(parsed["payload"]) != len(hugeText) {
			t.Fatalf("%s: big tool_use payload truncated: got %d want %d", outProto, len(parsed["payload"]), len(hugeText))
		}
		if !gotStop {
			t.Fatalf("%s: missing StreamStop event", outProto)
		}
	}
}

func TestWriteClientError(t *testing.T) {
	for _, p := range allProtocols() {
		rec := httptest.NewRecorder()
		protocol.WriteClientError(rec, p, http.StatusTooManyRequests, "rate_limit_error", "slow down")
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s: expected 429, got %d", p, rec.Code)
		}
		if !json.Valid(rec.Body.Bytes()) {
			t.Fatalf("%s: invalid error json: %s", p, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "slow down") {
			t.Fatalf("%s: missing message in %s", p, rec.Body.String())
		}
	}
}
