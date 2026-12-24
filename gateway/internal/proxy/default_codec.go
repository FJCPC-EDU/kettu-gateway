package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// DefaultCodec is a lightweight, self-contained Codec implementation suitable for tests and
// basic operation when a full internal/protocol codec is not injected.
type DefaultCodec struct{}

// DecodeRequest decodes minimal OpenAI / Anthropic / Responses / Gemini JSON request bodies.
func (DefaultCodec) DecodeRequest(protocol types.Protocol, body []byte, modelHint string, streamHint bool) (*types.Request, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}

	req := &types.Request{
		InProtocol: protocol,
		Stream:     streamHint,
		Raw:        append(json.RawMessage(nil), body...),
	}

	if v, ok := raw["model"]; ok {
		var m string
		if err := json.Unmarshal(v, &m); err == nil {
			req.Model = m
		}
	}
	if req.Model == "" && modelHint != "" {
		req.Model = modelHint
	}
	if v, ok := raw["stream"]; ok {
		var s bool
		if err := json.Unmarshal(v, &s); err == nil {
			req.Stream = s
		}
	}
	if v, ok := raw["messages"]; ok {
		var msgs []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(v, &msgs); err == nil {
			for _, m := range msgs {
				var text string
				if err := json.Unmarshal(m.Content, &text); err == nil {
					req.Messages = append(req.Messages, types.Message{
						Role:  m.Role,
						Parts: []types.Part{{Kind: types.PartText, Text: text}},
					})
				}
			}
		}
	}
	if req.Model == "" {
		return nil, fmt.Errorf("missing model")
	}
	return req, nil
}

// WriteResponse writes a protocol-appropriate JSON response.
func (DefaultCodec) WriteResponse(w http.ResponseWriter, protocol types.Protocol, req *types.Request, resp *types.Response) error {
	text := collectText(resp.Parts)
	usage := resp.Usage.Normalized()

	w.Header().Set("Content-Type", "application/json")
	switch protocol {
	case types.ProtocolAnthropic:
		return json.NewEncoder(w).Encode(map[string]any{
			"id":          resp.ID,
			"type":        "message",
			"role":        "assistant",
			"model":       resp.Model,
			"content":     []map[string]any{{"type": "text", "text": text}},
			"stop_reason": string(resp.StopReason),
			"usage": map[string]any{
				"input_tokens":  usage.Input,
				"output_tokens": usage.Output,
			},
		})
	case types.ProtocolGemini:
		return json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"role":  "model",
						"parts": []map[string]any{{"text": text}},
					},
					"finishReason": "STOP",
				},
			},
			"usageMetadata": map[string]any{
				"promptTokenCount":     usage.Input,
				"candidatesTokenCount": usage.Output,
				"totalTokenCount":      usage.Total,
			},
		})
	case types.ProtocolResponses:
		return json.NewEncoder(w).Encode(map[string]any{
			"id":     resp.ID,
			"object": "response",
			"model":  resp.Model,
			"output": []map[string]any{
				{
					"type": "message",
					"role": "assistant",
					"content": []map[string]any{
						{"type": "output_text", "text": text},
					},
				},
			},
			"usage": map[string]any{
				"input_tokens":  usage.Input,
				"output_tokens": usage.Output,
				"total_tokens":  usage.Total,
			},
		})
	default: // chat
		return json.NewEncoder(w).Encode(map[string]any{
			"id":     resp.ID,
			"object": "chat.completion",
			"model":  resp.Model,
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": text,
					},
					"finish_reason": string(resp.StopReason),
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     usage.Input,
				"completion_tokens": usage.Output,
				"total_tokens":      usage.Total,
			},
		})
	}
}

// WriteStream writes SSE frames for each StreamEvent.
func (DefaultCodec) WriteStream(ctx context.Context, w http.ResponseWriter, protocol types.Protocol, req *types.Request, events <-chan types.StreamEvent) error {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-events:
			if !ok {
				if protocol == types.ProtocolChat || protocol == types.ProtocolResponses {
					_, _ = io.WriteString(w, "data: [DONE]"+string([]byte{10, 10}))
					if canFlush {
						flusher.Flush()
					}
				}
				return nil
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = io.WriteString(w, "data: "+string(b)+string([]byte{10, 10}))
			if canFlush {
				flusher.Flush()
			}
		}
	}
}

// WriteError writes a protocol-appropriate JSON error response.
func (DefaultCodec) WriteError(w http.ResponseWriter, protocol types.Protocol, status int, errType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	switch protocol {
	case types.ProtocolAnthropic:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    errType,
				"message": message,
			},
		})
	case types.ProtocolGemini:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"code":    status,
				"message": message,
				"status":  strings.ToUpper(errType),
			},
		})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":    errType,
				"message": message,
			},
		})
	}
}

func collectText(parts []types.Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Kind == types.PartText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}
