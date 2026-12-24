package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type chatRequestWire struct {
	Model               string              `json:"model"`
	Messages            []chatMessageWire   `json:"messages"`
	Tools               []chatToolWire      `json:"tools,omitempty"`
	ToolChoice          json.RawMessage     `json:"tool_choice,omitempty"`
	MaxTokens           int                 `json:"max_tokens,omitempty"`
	MaxCompletionTokens int                 `json:"max_completion_tokens,omitempty"`
	Temperature         *float64            `json:"temperature,omitempty"`
	TopP                *float64            `json:"top_p,omitempty"`
	Stop                json.RawMessage     `json:"stop,omitempty"`
	Stream              bool                `json:"stream,omitempty"`
	StreamOptions       *chatStreamOptsWire `json:"stream_options,omitempty"`
	ReasoningEffort     string              `json:"reasoning_effort,omitempty"`
	ResponseFormat      *chatRespFormatWire `json:"response_format,omitempty"`
}

type chatStreamOptsWire struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

type chatMessageWire struct {
	Role             string             `json:"role"`
	Content          json.RawMessage    `json:"content,omitempty"`
	ReasoningContent string             `json:"reasoning_content,omitempty"`
	ToolCalls        []chatToolCallWire `json:"tool_calls,omitempty"`
	ToolCallID       string             `json:"tool_call_id,omitempty"`
}

type chatContentPartWire struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	ImageURL *chatImageURLWire `json:"image_url,omitempty"`
}

type chatImageURLWire struct {
	URL string `json:"url"`
}

type chatToolWire struct {
	Type     string           `json:"type"`
	Function chatFunctionWire `json:"function"`
}

type chatFunctionWire struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type chatToolCallWire struct {
	Index    *int                 `json:"index,omitempty"`
	ID       string               `json:"id,omitempty"`
	Type     string               `json:"type,omitempty"`
	Function chatToolCallFuncWire `json:"function"`
}

type chatToolCallFuncWire struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type chatRespFormatWire struct {
	Type       string                `json:"type"`
	JSONSchema *chatJSONSchemaRFWire `json:"json_schema,omitempty"`
}

type chatJSONSchemaRFWire struct {
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

func decodeChatRequest(body []byte) (*types.Request, error) {
	var wire chatRequestWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode chat request: %w", err)
	}
	req := &types.Request{
		Model:       wire.Model,
		Stream:      wire.Stream,
		MaxTokens:   wire.MaxTokens,
		Temperature: wire.Temperature,
		TopP:        wire.TopP,
	}
	if req.MaxTokens == 0 && wire.MaxCompletionTokens > 0 {
		req.MaxTokens = wire.MaxCompletionTokens
	}
	if wire.ReasoningEffort != "" {
		req.Reasoning = &types.Reasoning{Effort: wire.ReasoningEffort}
	}
	if len(wire.Stop) > 0 {
		var single string
		if err := json.Unmarshal(wire.Stop, &single); err == nil && single != "" {
			req.Stop = []string{single}
		} else {
			var list []string
			if err := json.Unmarshal(wire.Stop, &list); err == nil {
				req.Stop = list
			}
		}
	}
	if wire.ResponseFormat != nil {
		rf := &types.ResponseFormat{Type: wire.ResponseFormat.Type}
		if wire.ResponseFormat.JSONSchema != nil {
			rf.Name = wire.ResponseFormat.JSONSchema.Name
			rf.Schema = wire.ResponseFormat.JSONSchema.Schema
		}
		req.ResponseFormat = rf
	}
	for _, t := range wire.Tools {
		if t.Function.Name == "" {
			continue
		}
		req.Tools = append(req.Tools, types.Tool{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Parameters:  t.Function.Parameters,
		})
	}
	if len(wire.ToolChoice) > 0 {
		req.ToolChoice = decodeChatToolChoice(wire.ToolChoice)
	}

	for _, m := range wire.Messages {
		parts := decodeChatContentParts(m.Content)
		if m.ReasoningContent != "" {
			parts = append([]types.Part{{Kind: types.PartThinking, Text: m.ReasoningContent}}, parts...)
		}
		role := m.Role
		if role == "developer" {
			role = types.RoleSystem
		}
		switch role {
		case types.RoleSystem:
			req.System = append(req.System, types.Message{Role: types.RoleSystem, Parts: parts})
		case types.RoleTool:
			req.Messages = append(req.Messages, types.Message{
				Role: types.RoleTool,
				Parts: []types.Part{{
					Kind: types.PartToolResult,
					ToolResult: &types.ToolResult{
						ToolUseID: m.ToolCallID,
						Content:   parts,
					},
				}},
			})
		default:
			for _, tc := range m.ToolCalls {
				parts = append(parts, types.Part{
					Kind: types.PartToolUse,
					ToolUse: &types.ToolUse{
						ID:    tc.ID,
						Name:  tc.Function.Name,
						Input: ensureJSONObject(json.RawMessage(tc.Function.Arguments)),
					},
				})
			}
			req.Messages = append(req.Messages, types.Message{Role: role, Parts: parts})
		}
	}
	return req, nil
}

func decodeChatContentParts(raw json.RawMessage) []types.Part {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text == "" {
			return nil
		}
		return []types.Part{{Kind: types.PartText, Text: text}}
	}
	var arr []chatContentPartWire
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	var parts []types.Part
	for _, p := range arr {
		switch p.Type {
		case "text", "input_text", "output_text":
			parts = append(parts, types.Part{Kind: types.PartText, Text: p.Text})
		case "image_url":
			if p.ImageURL != nil && p.ImageURL.URL != "" {
				parts = append(parts, types.Part{
					Kind:  types.PartImage,
					Image: parseImageURL(p.ImageURL.URL),
				})
			}
		}
	}
	return parts
}

func decodeChatToolChoice(raw json.RawMessage) *types.ToolChoice {
	var mode string
	if err := json.Unmarshal(raw, &mode); err == nil && mode != "" {
		return &types.ToolChoice{Mode: mode}
	}
	var obj struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.Function.Name != "" {
		return &types.ToolChoice{Mode: "tool", Name: obj.Function.Name}
	}
	return nil
}

func encodeChatRequest(model string, req *types.Request, stream bool) (string, string, []byte, error) {
	wire := chatRequestWire{
		Model:       model,
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		Stream:      stream,
	}
	if stream {
		wire.StreamOptions = &chatStreamOptsWire{IncludeUsage: true}
	}
	if req.Reasoning != nil && req.Reasoning.Effort != "" {
		wire.ReasoningEffort = req.Reasoning.Effort
	}
	if len(req.Stop) > 0 {
		b, _ := json.Marshal(req.Stop)
		wire.Stop = b
	}
	if req.ResponseFormat != nil {
		rf := &chatRespFormatWire{Type: req.ResponseFormat.Type}
		if req.ResponseFormat.Type == "json_schema" {
			rf.JSONSchema = &chatJSONSchemaRFWire{
				Name:   req.ResponseFormat.Name,
				Schema: req.ResponseFormat.Schema,
			}
		}
		wire.ResponseFormat = rf
	}
	for _, t := range req.Tools {
		wire.Tools = append(wire.Tools, chatToolWire{
			Type: "function",
			Function: chatFunctionWire{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  ensureJSONObject(t.Parameters),
			},
		})
	}
	if req.ToolChoice != nil {
		switch req.ToolChoice.Mode {
		case "tool":
			b, _ := json.Marshal(map[string]any{
				"type":     "function",
				"function": map[string]string{"name": req.ToolChoice.Name},
			})
			wire.ToolChoice = b
		case "auto", "none", "required":
			b, _ := json.Marshal(req.ToolChoice.Mode)
			wire.ToolChoice = b
		}
	}

	if sysText := collectSystemText(req); sysText != "" {
		b, _ := json.Marshal(sysText)
		wire.Messages = append(wire.Messages, chatMessageWire{
			Role:    types.RoleSystem,
			Content: b,
		})
	}

	for _, m := range req.Messages {
		if m.Role == types.RoleSystem {
			continue
		}
		// Tool results become individual role="tool" messages in OpenAI Chat.
		var nonToolParts []types.Part
		var toolCalls []chatToolCallWire
		var toolResults []*types.ToolResult
		var reasoningParts []string

		for _, p := range m.Parts {
			switch p.Kind {
			case types.PartToolResult:
				if p.ToolResult != nil {
					toolResults = append(toolResults, p.ToolResult)
				}
			case types.PartToolUse:
				if p.ToolUse != nil {
					toolCalls = append(toolCalls, chatToolCallWire{
						ID:   p.ToolUse.ID,
						Type: "function",
						Function: chatToolCallFuncWire{
							Name:      p.ToolUse.Name,
							Arguments: string(ensureJSONObject(p.ToolUse.Input)),
						},
					})
				}
			case types.PartThinking:
				if p.Text != "" {
					reasoningParts = append(reasoningParts, p.Text)
				}
			default:
				nonToolParts = append(nonToolParts, p)
			}
		}

		if len(nonToolParts) > 0 || len(toolCalls) > 0 || len(reasoningParts) > 0 {
			cm := chatMessageWire{
				Role:             m.Role,
				ReasoningContent: strings.Join(reasoningParts, ""),
				ToolCalls:        toolCalls,
			}
			if len(nonToolParts) > 0 {
				cm.Content = encodeChatContent(nonToolParts)
			}
			wire.Messages = append(wire.Messages, cm)
		}
		for _, tr := range toolResults {
			b, _ := json.Marshal(toolResultText(tr))
			wire.Messages = append(wire.Messages, chatMessageWire{
				Role:       types.RoleTool,
				ToolCallID: tr.ToolUseID,
				Content:    b,
			})
		}
	}

	body, err := json.Marshal(wire)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode chat request: %w", err)
	}
	return "/chat/completions", "application/json", body, nil
}

func encodeChatContent(parts []types.Part) json.RawMessage {
	hasImage := false
	for _, p := range parts {
		if p.Kind == types.PartImage {
			hasImage = true
			break
		}
	}
	if !hasImage {
		var sb strings.Builder
		for _, p := range parts {
			if p.Kind == types.PartText {
				sb.WriteString(p.Text)
			}
		}
		b, _ := json.Marshal(sb.String())
		return b
	}
	var out []chatContentPartWire
	for _, p := range parts {
		switch p.Kind {
		case types.PartText:
			out = append(out, chatContentPartWire{Type: "text", Text: p.Text})
		case types.PartImage:
			if url := imageToURL(p.Image); url != "" {
				out = append(out, chatContentPartWire{
					Type:     "image_url",
					ImageURL: &chatImageURLWire{URL: url},
				})
			}
		}
	}
	b, _ := json.Marshal(out)
	return b
}

type chatResponseWire struct {
	ID      string           `json:"id"`
	Object  string           `json:"object,omitempty"`
	Created int64            `json:"created,omitempty"`
	Model   string           `json:"model"`
	Choices []chatChoiceWire `json:"choices"`
	Usage   *chatUsageWire   `json:"usage,omitempty"`
}

type chatChoiceWire struct {
	Index        int             `json:"index"`
	Message      chatMessageWire `json:"message"`
	FinishReason string          `json:"finish_reason"`
}

type chatUsageWire struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details,omitempty"`
}

func decodeChatResponse(body []byte) (*types.Response, error) {
	var wire chatResponseWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode chat response: %w", err)
	}
	resp := &types.Response{
		ID:         wire.ID,
		Model:      wire.Model,
		StopReason: types.StopEndTurn,
	}
	if wire.Usage != nil {
		resp.Usage = types.Usage{
			Input:  wire.Usage.PromptTokens,
			Output: wire.Usage.CompletionTokens,
			Total:  wire.Usage.TotalTokens,
		}
		if wire.Usage.PromptTokensDetails != nil {
			resp.Usage.CacheRead = wire.Usage.PromptTokensDetails.CachedTokens
		}
		resp.Usage = resp.Usage.Normalized()
	}
	if len(wire.Choices) > 0 {
		ch := wire.Choices[0]
		resp.StopReason = chatFinishToStopReason(ch.FinishReason)
		if ch.Message.ReasoningContent != "" {
			resp.Parts = append(resp.Parts, types.Part{Kind: types.PartThinking, Text: ch.Message.ReasoningContent})
		}
		resp.Parts = append(resp.Parts, decodeChatContentParts(ch.Message.Content)...)
		for _, tc := range ch.Message.ToolCalls {
			resp.Parts = append(resp.Parts, types.Part{
				Kind: types.PartToolUse,
				ToolUse: &types.ToolUse{
					ID:    tc.ID,
					Name:  tc.Function.Name,
					Input: ensureJSONObject(json.RawMessage(tc.Function.Arguments)),
				},
			})
		}
	}
	return resp, nil
}

func buildChatResponse(resp *types.Response) chatResponseWire {
	id := resp.ID
	if id == "" {
		id = newID("chatcmpl-")
	}
	var textBuf strings.Builder
	var thinkingBuf strings.Builder
	var toolCalls []chatToolCallWire
	for _, p := range resp.Parts {
		switch p.Kind {
		case types.PartText:
			textBuf.WriteString(p.Text)
		case types.PartThinking:
			thinkingBuf.WriteString(p.Text)
		case types.PartToolUse:
			if p.ToolUse != nil {
				toolCalls = append(toolCalls, chatToolCallWire{
					ID:   p.ToolUse.ID,
					Type: "function",
					Function: chatToolCallFuncWire{
						Name:      p.ToolUse.Name,
						Arguments: string(ensureJSONObject(p.ToolUse.Input)),
					},
				})
			}
		}
	}
	var contentRaw json.RawMessage
	if textBuf.Len() > 0 || len(toolCalls) == 0 {
		contentRaw, _ = json.Marshal(textBuf.String())
	} else {
		contentRaw = json.RawMessage("null")
	}
	u := resp.Usage.Normalized()
	return chatResponseWire{
		ID:      id,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   resp.Model,
		Choices: []chatChoiceWire{{
			Index: 0,
			Message: chatMessageWire{
				Role:             types.RoleAssistant,
				Content:          contentRaw,
				ReasoningContent: thinkingBuf.String(),
				ToolCalls:        toolCalls,
			},
			FinishReason: stopReasonToChatFinish(resp.StopReason),
		}},
		Usage: &chatUsageWire{
			PromptTokens:     u.Input,
			CompletionTokens: u.Output,
			TotalTokens:      u.Total,
		},
	}
}

type chatStreamChunkWire struct {
	ID      string                  `json:"id"`
	Object  string                  `json:"object"`
	Created int64                   `json:"created"`
	Model   string                  `json:"model"`
	Choices []chatStreamChoiceWire  `json:"choices"`
	Usage   *chatUsageWire          `json:"usage,omitempty"`
}

type chatStreamChoiceWire struct {
	Index        int                  `json:"index"`
	Delta        chatStreamDeltaWire  `json:"delta"`
	FinishReason *string              `json:"finish_reason"`
}

type chatStreamDeltaWire struct {
	Role             string             `json:"role,omitempty"`
	Content          string             `json:"content,omitempty"`
	ReasoningContent string             `json:"reasoning_content,omitempty"`
	ToolCalls        []chatToolCallWire `json:"tool_calls,omitempty"`
}

func decodeChatStream(ctx context.Context, r io.Reader, events chan<- types.StreamEvent) error {
	reader := newSSEReader(r)
	started := false
	stopSent := false
	lastStopReason := types.StopEndTurn

	type pendingTool struct {
		id   string
		name string
		args strings.Builder
	}
	tools := map[int]*pendingTool{}

	flushTools := func() error {
		if len(tools) == 0 {
			return nil
		}
		keys := make([]int, 0, len(tools))
		for k := range tools {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		for _, k := range keys {
			pt := tools[k]
			id := pt.id
			if id == "" {
				id = newID("call_")
			}
			if err := sendEvent(ctx, events, types.StreamEvent{
				Kind:  types.StreamToolUse,
				Index: k,
				ToolUse: &types.ToolUse{
					ID:    id,
					Name:  pt.name,
					Input: ensureJSONObject(json.RawMessage(pt.args.String())),
				},
			}); err != nil {
				return err
			}
			delete(tools, k)
		}
		return nil
	}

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
		if data == "[DONE]" {
			break
		}
		var chunk chatStreamChunkWire
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if !started {
			started = true
			if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStart}); err != nil {
				return err
			}
		}
		if chunk.Usage != nil {
			u := types.Usage{
				Input:  chunk.Usage.PromptTokens,
				Output: chunk.Usage.CompletionTokens,
				Total:  chunk.Usage.TotalTokens,
			}
			if chunk.Usage.PromptTokensDetails != nil {
				u.CacheRead = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			u = u.Normalized()
			if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamUsage, Usage: &u}); err != nil {
				return err
			}
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != "" {
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamThinking,
					Index: ch.Index,
					Text:  ch.Delta.ReasoningContent,
				}); err != nil {
					return err
				}
			}
			if ch.Delta.Content != "" {
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamText,
					Index: ch.Index,
					Text:  ch.Delta.Content,
				}); err != nil {
					return err
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				idx := 0
				if tc.Index != nil {
					idx = *tc.Index
				}
				pt, ok := tools[idx]
				if !ok {
					pt = &pendingTool{}
					tools[idx] = pt
				}
				if tc.ID != "" {
					pt.id = tc.ID
				}
				if tc.Function.Name != "" {
					pt.name = tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					pt.args.WriteString(tc.Function.Arguments)
				}
			}
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				lastStopReason = chatFinishToStopReason(*ch.FinishReason)
				if err := flushTools(); err != nil {
					return err
				}
				stopSent = true
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:       types.StreamStop,
					StopReason: lastStopReason,
				}); err != nil {
					return err
				}
			}
		}
	}

	if err := flushTools(); err != nil {
		return err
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

func writeChatStream(ctx context.Context, w http.ResponseWriter, model string, events <-chan types.StreamEvent) (types.Usage, error) {
	flusher := prepareSSEHeaders(w)
	id := newID("chatcmpl-")
	created := time.Now().Unix()
	var usage types.Usage
	sentRole := false
	sentStop := false
	toolIdx := 0

	emitRole := func() error {
		if sentRole {
			return nil
		}
		sentRole = true
		return writeSSEData(w, flusher, "", chatStreamChunkWire{
			ID:      id,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []chatStreamChoiceWire{{
				Index: 0,
				Delta: chatStreamDeltaWire{Role: types.RoleAssistant},
			}},
		})
	}

	for {
		select {
		case <-ctx.Done():
			return usage, ctx.Err()
		case ev, ok := <-events:
			if !ok {
				if !sentStop {
					fr := "stop"
					_ = writeSSEData(w, flusher, "", chatStreamChunkWire{
						ID:      id,
						Object:  "chat.completion.chunk",
						Created: created,
						Model:   model,
						Choices: []chatStreamChoiceWire{{Index: 0, FinishReason: &fr}},
					})
				}
				_ = writeSSEData(w, flusher, "", "[DONE]")
				return usage.Normalized(), nil
			}
			switch ev.Kind {
			case types.StreamStart:
				if err := emitRole(); err != nil {
					return usage, err
				}
			case types.StreamText:
				if err := emitRole(); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "", chatStreamChunkWire{
					ID:      id,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []chatStreamChoiceWire{{
						Index: 0,
						Delta: chatStreamDeltaWire{Content: ev.Text},
					}},
				}); err != nil {
					return usage, err
				}
			case types.StreamThinking:
				if err := emitRole(); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "", chatStreamChunkWire{
					ID:      id,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []chatStreamChoiceWire{{
						Index: 0,
						Delta: chatStreamDeltaWire{ReasoningContent: ev.Text},
					}},
				}); err != nil {
					return usage, err
				}
			case types.StreamToolUse:
				if ev.ToolUse == nil {
					continue
				}
				if err := emitRole(); err != nil {
					return usage, err
				}
				idx := toolIdx
				toolIdx++
				if err := writeSSEData(w, flusher, "", chatStreamChunkWire{
					ID:      id,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []chatStreamChoiceWire{{
						Index: 0,
						Delta: chatStreamDeltaWire{
							ToolCalls: []chatToolCallWire{{
								Index: &idx,
								ID:    ev.ToolUse.ID,
								Type:  "function",
								Function: chatToolCallFuncWire{
									Name:      ev.ToolUse.Name,
									Arguments: string(ensureJSONObject(ev.ToolUse.Input)),
								},
							}},
						},
					}},
				}); err != nil {
					return usage, err
				}
			case types.StreamUsage:
				if ev.Usage != nil {
					usage = ev.Usage.Normalized()
				}
			case types.StreamStop:
				if err := emitRole(); err != nil {
					return usage, err
				}
				fr := stopReasonToChatFinish(ev.StopReason)
				sentStop = true
				chunk := chatStreamChunkWire{
					ID:      id,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []chatStreamChoiceWire{{
						Index:        0,
						FinishReason: &fr,
					}},
				}
				if usage.Total > 0 || usage.Input > 0 || usage.Output > 0 {
					u := usage.Normalized()
					chunk.Usage = &chatUsageWire{
						PromptTokens:     u.Input,
						CompletionTokens: u.Output,
						TotalTokens:      u.Total,
					}
				}
				if err := writeSSEData(w, flusher, "", chunk); err != nil {
					return usage, err
				}
			}
		}
	}
}

func chatFinishToStopReason(fr string) types.StopReason {
	switch fr {
	case "length":
		return types.StopLength
	case "tool_calls", "function_call":
		return types.StopToolUse
	case "content_filter":
		return types.StopContentBlock
	default:
		return types.StopEndTurn
	}
}

func stopReasonToChatFinish(sr types.StopReason) string {
	switch sr {
	case types.StopLength:
		return "length"
	case types.StopToolUse:
		return "tool_calls"
	case types.StopContentBlock:
		return "content_filter"
	default:
		return "stop"
	}
}
