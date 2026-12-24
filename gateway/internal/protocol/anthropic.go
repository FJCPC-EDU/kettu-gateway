package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type anthropicRequestWire struct {
	Model         string                  `json:"model"`
	System        json.RawMessage         `json:"system,omitempty"`
	Messages      []anthropicMessageWire  `json:"messages"`
	Tools         []anthropicToolWire     `json:"tools,omitempty"`
	ToolChoice    json.RawMessage         `json:"tool_choice,omitempty"`
	MaxTokens     int                     `json:"max_tokens"`
	Temperature   *float64                `json:"temperature,omitempty"`
	TopP          *float64                `json:"top_p,omitempty"`
	StopSequences []string                `json:"stop_sequences,omitempty"`
	Stream        bool                    `json:"stream,omitempty"`
	Thinking      *anthropicThinkingWire  `json:"thinking,omitempty"`
}

type anthropicThinkingWire struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type anthropicMessageWire struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicBlockWire struct {
	Type      string               `json:"type"`
	Text      string               `json:"text,omitempty"`
	Thinking  string               `json:"thinking,omitempty"`
	Signature string               `json:"signature,omitempty"`
	ID        string               `json:"id,omitempty"`
	Name      string               `json:"name,omitempty"`
	Input     json.RawMessage      `json:"input,omitempty"`
	ToolUseID string               `json:"tool_use_id,omitempty"`
	Content   json.RawMessage      `json:"content,omitempty"`
	IsError   bool                 `json:"is_error,omitempty"`
	Source    *anthropicSourceWire `json:"source,omitempty"`
}

type anthropicSourceWire struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

type anthropicToolWire struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

func decodeAnthropicRequest(body []byte) (*types.Request, error) {
	var wire anthropicRequestWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode anthropic request: %w", err)
	}
	req := &types.Request{
		Model:       wire.Model,
		Stream:      wire.Stream,
		MaxTokens:   wire.MaxTokens,
		Temperature: wire.Temperature,
		TopP:        wire.TopP,
		Stop:        wire.StopSequences,
	}
	if wire.Thinking != nil && wire.Thinking.Type == "enabled" {
		req.Reasoning = &types.Reasoning{
			Effort:       budgetToEffort(wire.Thinking.BudgetTokens),
			BudgetTokens: wire.Thinking.BudgetTokens,
		}
	}
	if len(wire.System) > 0 {
		parts := decodeAnthropicBlocks(wire.System)
		if len(parts) > 0 {
			req.System = append(req.System, types.Message{Role: types.RoleSystem, Parts: parts})
		}
	}
	for _, t := range wire.Tools {
		if t.Name == "" {
			continue
		}
		req.Tools = append(req.Tools, types.Tool{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.InputSchema,
		})
	}
	if len(wire.ToolChoice) > 0 {
		var tc struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(wire.ToolChoice, &tc); err == nil {
			switch tc.Type {
			case "auto":
				req.ToolChoice = &types.ToolChoice{Mode: "auto"}
			case "any":
				req.ToolChoice = &types.ToolChoice{Mode: "required"}
			case "none":
				req.ToolChoice = &types.ToolChoice{Mode: "none"}
			case "tool":
				req.ToolChoice = &types.ToolChoice{Mode: "tool", Name: tc.Name}
			}
		}
	}
	for _, m := range wire.Messages {
		parts := decodeAnthropicBlocks(m.Content)
		req.Messages = append(req.Messages, types.Message{
			Role:  m.Role,
			Parts: parts,
		})
	}
	return req, nil
}

func decodeAnthropicBlocks(raw json.RawMessage) []types.Part {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if s == "" {
			return nil
		}
		return []types.Part{{Kind: types.PartText, Text: s}}
	}
	var blocks []anthropicBlockWire
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	var parts []types.Part
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, types.Part{Kind: types.PartText, Text: b.Text})
		case "thinking":
			parts = append(parts, types.Part{Kind: types.PartThinking, Text: b.Thinking, Signature: b.Signature})
		case "image":
			if b.Source != nil {
				img := &types.Image{MediaType: b.Source.MediaType, Data: b.Source.Data, URL: b.Source.URL}
				parts = append(parts, types.Part{Kind: types.PartImage, Image: img})
			}
		case "tool_use":
			parts = append(parts, types.Part{
				Kind: types.PartToolUse,
				ToolUse: &types.ToolUse{
					ID:    b.ID,
					Name:  b.Name,
					Input: ensureJSONObject(b.Input),
				},
			})
		case "tool_result":
			parts = append(parts, types.Part{
				Kind: types.PartToolResult,
				ToolResult: &types.ToolResult{
					ToolUseID: b.ToolUseID,
					Content:   decodeAnthropicBlocks(b.Content),
					IsError:   b.IsError,
				},
			})
		}
	}
	return parts
}

func encodeAnthropicRequest(model string, req *types.Request, stream bool) (string, string, []byte, error) {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	wire := anthropicRequestWire{
		Model:         model,
		MaxTokens:     maxTokens,
		Temperature:   req.Temperature,
		TopP:          req.TopP,
		StopSequences: req.Stop,
		Stream:        stream,
	}
	if sys := collectSystemText(req); sys != "" {
		b, _ := json.Marshal(sys)
		wire.System = b
	}
	if req.Reasoning != nil {
		budget := req.Reasoning.BudgetTokens
		if budget <= 0 {
			budget = effortToBudget(req.Reasoning.Effort)
		}
		if budget > 0 {
			wire.Thinking = &anthropicThinkingWire{
				Type:         "enabled",
				BudgetTokens: budget,
			}
		}
	}
	for _, t := range req.Tools {
		wire.Tools = append(wire.Tools, anthropicToolWire{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: ensureJSONObject(t.Parameters),
		})
	}
	if req.ToolChoice != nil {
		switch req.ToolChoice.Mode {
		case "auto":
			wire.ToolChoice = json.RawMessage(`{"type":"auto"}`)
		case "required":
			wire.ToolChoice = json.RawMessage(`{"type":"any"}`)
		case "none":
			wire.ToolChoice = json.RawMessage(`{"type":"none"}`)
		case "tool":
			b, _ := json.Marshal(map[string]string{"type": "tool", "name": req.ToolChoice.Name})
			wire.ToolChoice = b
		}
	}

	for _, m := range req.Messages {
		if m.Role == types.RoleSystem {
			continue
		}
		role := m.Role
		if role == types.RoleTool {
			role = types.RoleUser
		}
		var blocks []anthropicBlockWire
		for _, p := range m.Parts {
			switch p.Kind {
			case types.PartText:
				blocks = append(blocks, anthropicBlockWire{Type: "text", Text: p.Text})
			case types.PartThinking:
				blocks = append(blocks, anthropicBlockWire{Type: "thinking", Thinking: p.Text, Signature: p.Signature})
			case types.PartImage:
				if p.Image != nil {
					src := &anthropicSourceWire{}
					if p.Image.Data != "" {
						src.Type = "base64"
						src.MediaType = p.Image.MediaType
						if src.MediaType == "" {
							src.MediaType = "image/png"
						}
						src.Data = p.Image.Data
					} else {
						src.Type = "url"
						src.URL = p.Image.URL
					}
					blocks = append(blocks, anthropicBlockWire{Type: "image", Source: src})
				}
			case types.PartToolUse:
				if p.ToolUse != nil {
					blocks = append(blocks, anthropicBlockWire{
						Type:  "tool_use",
						ID:    p.ToolUse.ID,
						Name:  p.ToolUse.Name,
						Input: ensureJSONObject(p.ToolUse.Input),
					})
				}
			case types.PartToolResult:
				if p.ToolResult != nil {
					cRaw, _ := json.Marshal(toolResultText(p.ToolResult))
					blocks = append(blocks, anthropicBlockWire{
						Type:      "tool_result",
						ToolUseID: p.ToolResult.ToolUseID,
						Content:   cRaw,
						IsError:   p.ToolResult.IsError,
					})
				}
			}
		}
		if len(blocks) == 0 {
			continue
		}
		// Merge consecutive messages with the same role (Anthropic requires alternating user/assistant).
		if n := len(wire.Messages); n > 0 && wire.Messages[n-1].Role == role {
			var prev []anthropicBlockWire
			if err := json.Unmarshal(wire.Messages[n-1].Content, &prev); err == nil {
				prev = append(prev, blocks...)
				merged, _ := json.Marshal(prev)
				wire.Messages[n-1].Content = merged
				continue
			}
		}
		rawBlocks, _ := json.Marshal(blocks)
		wire.Messages = append(wire.Messages, anthropicMessageWire{
			Role:    role,
			Content: rawBlocks,
		})
	}

	body, err := json.Marshal(wire)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode anthropic request: %w", err)
	}
	return "/messages", "application/json", body, nil
}

type anthropicResponseWire struct {
	ID         string               `json:"id"`
	Type       string               `json:"type"`
	Role       string               `json:"role"`
	Model      string               `json:"model"`
	Content    []anthropicBlockWire `json:"content"`
	StopReason string               `json:"stop_reason"`
	Usage      *anthropicUsageWire  `json:"usage,omitempty"`
}

type anthropicUsageWire struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
}

func decodeAnthropicResponse(body []byte) (*types.Response, error) {
	var wire anthropicResponseWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode anthropic response: %w", err)
	}
	resp := &types.Response{
		ID:         wire.ID,
		Model:      wire.Model,
		StopReason: anthropicStopToReason(wire.StopReason),
	}
	if wire.Usage != nil {
		resp.Usage = types.Usage{
			Input:      wire.Usage.InputTokens,
			Output:     wire.Usage.OutputTokens,
			CacheRead:  wire.Usage.CacheReadInputTokens,
			CacheWrite: wire.Usage.CacheCreationInputTokens,
		}.Normalized()
	}
	rawBlocks, _ := json.Marshal(wire.Content)
	resp.Parts = decodeAnthropicBlocks(rawBlocks)
	return resp, nil
}

func buildAnthropicResponse(resp *types.Response) anthropicResponseWire {
	id := resp.ID
	if id == "" {
		id = newID("msg_")
	}
	var blocks []anthropicBlockWire
	for _, p := range resp.Parts {
		switch p.Kind {
		case types.PartThinking:
			blocks = append(blocks, anthropicBlockWire{Type: "thinking", Thinking: p.Text, Signature: p.Signature})
		case types.PartText:
			blocks = append(blocks, anthropicBlockWire{Type: "text", Text: p.Text})
		case types.PartToolUse:
			if p.ToolUse != nil {
				blocks = append(blocks, anthropicBlockWire{
					Type:  "tool_use",
					ID:    p.ToolUse.ID,
					Name:  p.ToolUse.Name,
					Input: ensureJSONObject(p.ToolUse.Input),
				})
			}
		}
	}
	if blocks == nil {
		blocks = []anthropicBlockWire{}
	}
	u := resp.Usage.Normalized()
	return anthropicResponseWire{
		ID:         id,
		Type:       "message",
		Role:       types.RoleAssistant,
		Model:      resp.Model,
		Content:    blocks,
		StopReason: stopReasonToAnthropic(resp.StopReason),
		Usage: &anthropicUsageWire{
			InputTokens:              u.Input,
			OutputTokens:             u.Output,
			CacheReadInputTokens:     u.CacheRead,
			CacheCreationInputTokens: u.CacheWrite,
		},
	}
}

func decodeAnthropicStream(ctx context.Context, r io.Reader, events chan<- types.StreamEvent) error {
	reader := newSSEReader(r)
	started := false
	stopSent := false
	lastStopReason := types.StopEndTurn
	var usage types.Usage

	type activeTool struct {
		id   string
		name string
		buf  strings.Builder
	}
	activeTools := map[int]*activeTool{}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		frame, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		data := strings.TrimSpace(frame.Data)
		if data == "" {
			continue
		}
		var ev struct {
			Type         string              `json:"type"`
			Index        int                 `json:"index"`
			Message      *anthropicResponseWire `json:"message"`
			ContentBlock *anthropicBlockWire `json:"content_block"`
			Delta        *struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage *anthropicUsageWire `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		evType := ev.Type
		if evType == "" {
			evType = frame.Event
		}

		switch evType {
		case "message_start":
			if !started {
				started = true
				if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStart}); err != nil {
					return err
				}
			}
			if ev.Message != nil && ev.Message.Usage != nil {
				usage.Input = ev.Message.Usage.InputTokens
				usage.CacheRead = ev.Message.Usage.CacheReadInputTokens
				usage.CacheWrite = ev.Message.Usage.CacheCreationInputTokens
			}
		case "content_block_start":
			if !started {
				started = true
				if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStart}); err != nil {
					return err
				}
			}
			if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
				at := &activeTool{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
				if len(ev.ContentBlock.Input) > 0 && string(ev.ContentBlock.Input) != "{}" {
					at.buf.Write(ev.ContentBlock.Input)
				}
				activeTools[ev.Index] = at
			}
		case "content_block_delta":
			if ev.Delta == nil {
				continue
			}
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					if err := sendEvent(ctx, events, types.StreamEvent{
						Kind:  types.StreamText,
						Index: ev.Index,
						Text:  ev.Delta.Text,
					}); err != nil {
						return err
					}
				}
			case "thinking_delta":
				if ev.Delta.Thinking != "" {
					if err := sendEvent(ctx, events, types.StreamEvent{
						Kind:  types.StreamThinking,
						Index: ev.Index,
						Text:  ev.Delta.Thinking,
					}); err != nil {
						return err
					}
				}
			case "input_json_delta":
				if at, ok := activeTools[ev.Index]; ok {
					at.buf.WriteString(ev.Delta.PartialJSON)
				}
			}
		case "content_block_stop":
			if at, ok := activeTools[ev.Index]; ok {
				id := at.id
				if id == "" {
					id = newID("toolu_")
				}
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamToolUse,
					Index: ev.Index,
					ToolUse: &types.ToolUse{
						ID:    id,
						Name:  at.name,
						Input: ensureJSONObject(json.RawMessage(at.buf.String())),
					},
				}); err != nil {
					return err
				}
				delete(activeTools, ev.Index)
			}
		case "message_delta":
			if ev.Delta != nil && ev.Delta.StopReason != "" {
				lastStopReason = anthropicStopToReason(ev.Delta.StopReason)
			}
			if ev.Usage != nil {
				if ev.Usage.OutputTokens > 0 {
					usage.Output = ev.Usage.OutputTokens
				}
				if ev.Usage.InputTokens > 0 {
					usage.Input = ev.Usage.InputTokens
				}
				u := usage.Normalized()
				if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamUsage, Usage: &u}); err != nil {
					return err
				}
			}
		case "message_stop":
			stopSent = true
			if err := sendEvent(ctx, events, types.StreamEvent{
				Kind:       types.StreamStop,
				StopReason: lastStopReason,
			}); err != nil {
				return err
			}
		}
	}

	if !stopSent {
		if err := sendEvent(ctx, events, types.StreamEvent{
			Kind:       types.StreamStop,
			StopReason: lastStopReason,
		}); err != nil {
			return err
		}
	}
	return nil
}

func writeAnthropicStream(ctx context.Context, w http.ResponseWriter, model string, events <-chan types.StreamEvent) (types.Usage, error) {
	flusher := prepareSSEHeaders(w)
	msgID := newID("msg_")
	var usage types.Usage
	started := false
	stopped := false
	blockIdx := 0
	openBlockKind := "" // "", "text", "thinking"

	emitStart := func() error {
		if started {
			return nil
		}
		started = true
		return writeSSEData(w, flusher, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":          msgID,
				"type":        "message",
				"role":        types.RoleAssistant,
				"model":       model,
				"content":     []any{},
				"stop_reason": nil,
				"usage": map[string]int{
					"input_tokens":  usage.Input,
					"output_tokens": 0,
				},
			},
		})
	}

	closeOpenBlock := func() error {
		if openBlockKind == "" {
			return nil
		}
		err := writeSSEData(w, flusher, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": blockIdx,
		})
		blockIdx++
		openBlockKind = ""
		return err
	}

	ensureBlock := func(kind string) error {
		if openBlockKind == kind {
			return nil
		}
		if err := closeOpenBlock(); err != nil {
			return err
		}
		openBlockKind = kind
		cb := map[string]any{"type": kind}
		if kind == "text" {
			cb["text"] = ""
		} else if kind == "thinking" {
			cb["thinking"] = ""
		}
		return writeSSEData(w, flusher, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         blockIdx,
			"content_block": cb,
		})
	}

	finishMessage := func(sr types.StopReason) error {
		if err := emitStart(); err != nil {
			return err
		}
		if err := closeOpenBlock(); err != nil {
			return err
		}
		u := usage.Normalized()
		if err := writeSSEData(w, flusher, "message_delta", map[string]any{
			"type": "message_delta",
			"delta": map[string]any{
				"stop_reason":   stopReasonToAnthropic(sr),
				"stop_sequence": nil,
			},
			"usage": map[string]int{
				"output_tokens": u.Output,
			},
		}); err != nil {
			return err
		}
		return writeSSEData(w, flusher, "message_stop", map[string]any{
			"type": "message_stop",
		})
	}

	for {
		select {
		case <-ctx.Done():
			return usage, ctx.Err()
		case ev, ok := <-events:
			if !ok {
				if !stopped {
					_ = finishMessage(types.StopEndTurn)
				}
				return usage.Normalized(), nil
			}
			switch ev.Kind {
			case types.StreamStart:
				if err := emitStart(); err != nil {
					return usage, err
				}
			case types.StreamText:
				if err := emitStart(); err != nil {
					return usage, err
				}
				if err := ensureBlock("text"); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": blockIdx,
					"delta": map[string]string{
						"type": "text_delta",
						"text": ev.Text,
					},
				}); err != nil {
					return usage, err
				}
			case types.StreamThinking:
				if err := emitStart(); err != nil {
					return usage, err
				}
				if err := ensureBlock("thinking"); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": blockIdx,
					"delta": map[string]string{
						"type":     "thinking_delta",
						"thinking": ev.Text,
					},
				}); err != nil {
					return usage, err
				}
			case types.StreamToolUse:
				if ev.ToolUse == nil {
					continue
				}
				if err := emitStart(); err != nil {
					return usage, err
				}
				if err := closeOpenBlock(); err != nil {
					return usage, err
				}
				idx := blockIdx
				blockIdx++
				if err := writeSSEData(w, flusher, "content_block_start", map[string]any{
					"type":  "content_block_start",
					"index": idx,
					"content_block": map[string]any{
						"type":  "tool_use",
						"id":    ev.ToolUse.ID,
						"name":  ev.ToolUse.Name,
						"input": map[string]any{},
					},
				}); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": idx,
					"delta": map[string]string{
						"type":         "input_json_delta",
						"partial_json": string(ensureJSONObject(ev.ToolUse.Input)),
					},
				}); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "content_block_stop", map[string]any{
					"type":  "content_block_stop",
					"index": idx,
				}); err != nil {
					return usage, err
				}
			case types.StreamUsage:
				if ev.Usage != nil {
					usage = ev.Usage.Normalized()
				}
			case types.StreamStop:
				stopped = true
				if err := finishMessage(ev.StopReason); err != nil {
					return usage, err
				}
			}
		}
	}
}

func anthropicStopToReason(sr string) types.StopReason {
	switch sr {
	case "max_tokens":
		return types.StopLength
	case "tool_use":
		return types.StopToolUse
	case "refusal":
		return types.StopContentBlock
	default:
		return types.StopEndTurn
	}
}

func stopReasonToAnthropic(sr types.StopReason) string {
	switch sr {
	case types.StopLength:
		return "max_tokens"
	case types.StopToolUse:
		return "tool_use"
	case types.StopContentBlock:
		return "refusal"
	default:
		return "end_turn"
	}
}

func effortToBudget(effort string) int {
	switch effort {
	case "minimal":
		return 1024
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	default:
		return 4096
	}
}

func budgetToEffort(budget int) string {
	switch {
	case budget <= 1024:
		return "minimal"
	case budget <= 4096:
		return "low"
	case budget <= 10240:
		return "medium"
	default:
		return "high"
	}
}
