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

type responsesRequestWire struct {
	Model           string                `json:"model"`
	Instructions    string                `json:"instructions,omitempty"`
	Input           json.RawMessage       `json:"input"`
	Tools           []responsesToolWire   `json:"tools,omitempty"`
	ToolChoice      json.RawMessage       `json:"tool_choice,omitempty"`
	MaxOutputTokens int                   `json:"max_output_tokens,omitempty"`
	Temperature     *float64              `json:"temperature,omitempty"`
	TopP            *float64              `json:"top_p,omitempty"`
	Stream          bool                  `json:"stream,omitempty"`
	Reasoning       *responsesReasonWire  `json:"reasoning,omitempty"`
	Text            *responsesTextCfgWire `json:"text,omitempty"`
}

type responsesReasonWire struct {
	Effort string `json:"effort,omitempty"`
}

type responsesTextCfgWire struct {
	Format *responsesFormatWire `json:"format,omitempty"`
}

type responsesFormatWire struct {
	Type   string          `json:"type"`
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

type responsesToolWire struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type responsesInputItemWire struct {
	Type      string          `json:"type,omitempty"`
	Role      string          `json:"role,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	Output    string          `json:"output,omitempty"`
}

type responsesContentPartWire struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

func decodeResponsesRequest(body []byte) (*types.Request, error) {
	var wire responsesRequestWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode responses request: %w", err)
	}
	req := &types.Request{
		Model:       wire.Model,
		Stream:      wire.Stream,
		MaxTokens:   wire.MaxOutputTokens,
		Temperature: wire.Temperature,
		TopP:        wire.TopP,
	}
	if wire.Instructions != "" {
		req.System = append(req.System, types.Message{
			Role:  types.RoleSystem,
			Parts: []types.Part{{Kind: types.PartText, Text: wire.Instructions}},
		})
	}
	if wire.Reasoning != nil && wire.Reasoning.Effort != "" {
		req.Reasoning = &types.Reasoning{Effort: wire.Reasoning.Effort}
	}
	if wire.Text != nil && wire.Text.Format != nil {
		req.ResponseFormat = &types.ResponseFormat{
			Type:   wire.Text.Format.Type,
			Name:   wire.Text.Format.Name,
			Schema: wire.Text.Format.Schema,
		}
	}
	for _, t := range wire.Tools {
		if t.Name == "" {
			continue
		}
		req.Tools = append(req.Tools, types.Tool{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		})
	}
	if len(wire.ToolChoice) > 0 {
		req.ToolChoice = decodeResponsesToolChoice(wire.ToolChoice)
	}

	if len(wire.Input) > 0 {
		var textInput string
		if err := json.Unmarshal(wire.Input, &textInput); err == nil {
			if textInput != "" {
				req.Messages = append(req.Messages, types.Message{
					Role:  types.RoleUser,
					Parts: []types.Part{{Kind: types.PartText, Text: textInput}},
				})
			}
		} else {
			var items []responsesInputItemWire
			if err := json.Unmarshal(wire.Input, &items); err == nil {
				for _, item := range items {
					switch item.Type {
					case "function_call":
						req.Messages = append(req.Messages, types.Message{
							Role: types.RoleAssistant,
							Parts: []types.Part{{
								Kind: types.PartToolUse,
								ToolUse: &types.ToolUse{
									ID:    item.CallID,
									Name:  item.Name,
									Input: ensureJSONObject(json.RawMessage(item.Arguments)),
								},
							}},
						})
					case "function_call_output":
						req.Messages = append(req.Messages, types.Message{
							Role: types.RoleTool,
							Parts: []types.Part{{
								Kind: types.PartToolResult,
								ToolResult: &types.ToolResult{
									ToolUseID: item.CallID,
									Content:   []types.Part{{Kind: types.PartText, Text: item.Output}},
								},
							}},
						})
					default:
						role := item.Role
						if role == "" {
							role = types.RoleUser
						}
						if role == "developer" {
							role = types.RoleSystem
						}
						parts := decodeResponsesContent(item.Content)
						if role == types.RoleSystem {
							req.System = append(req.System, types.Message{Role: types.RoleSystem, Parts: parts})
						} else {
							req.Messages = append(req.Messages, types.Message{Role: role, Parts: parts})
						}
					}
				}
			}
		}
	}
	return req, nil
}

func decodeResponsesContent(raw json.RawMessage) []types.Part {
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
	var arr []responsesContentPartWire
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	var parts []types.Part
	for _, p := range arr {
		switch p.Type {
		case "input_text", "output_text", "text":
			parts = append(parts, types.Part{Kind: types.PartText, Text: p.Text})
		case "input_image":
			if p.ImageURL != "" {
				parts = append(parts, types.Part{Kind: types.PartImage, Image: parseImageURL(p.ImageURL)})
			}
		}
	}
	return parts
}

func decodeResponsesToolChoice(raw json.RawMessage) *types.ToolChoice {
	var mode string
	if err := json.Unmarshal(raw, &mode); err == nil && mode != "" {
		return &types.ToolChoice{Mode: mode}
	}
	var obj struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.Name != "" {
		return &types.ToolChoice{Mode: "tool", Name: obj.Name}
	}
	return nil
}

func encodeResponsesRequest(model string, req *types.Request, stream bool) (string, string, []byte, error) {
	wire := responsesRequestWire{
		Model:           model,
		Instructions:    collectSystemText(req),
		MaxOutputTokens: req.MaxTokens,
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		Stream:          stream,
	}
	if req.Reasoning != nil && req.Reasoning.Effort != "" {
		wire.Reasoning = &responsesReasonWire{Effort: req.Reasoning.Effort}
	}
	if req.ResponseFormat != nil {
		wire.Text = &responsesTextCfgWire{
			Format: &responsesFormatWire{
				Type:   req.ResponseFormat.Type,
				Name:   req.ResponseFormat.Name,
				Schema: req.ResponseFormat.Schema,
			},
		}
	}
	for _, t := range req.Tools {
		wire.Tools = append(wire.Tools, responsesToolWire{
			Type:        "function",
			Name:        t.Name,
			Description: t.Description,
			Parameters:  ensureJSONObject(t.Parameters),
		})
	}
	if req.ToolChoice != nil {
		switch req.ToolChoice.Mode {
		case "tool":
			b, _ := json.Marshal(map[string]string{"type": "function", "name": req.ToolChoice.Name})
			wire.ToolChoice = b
		case "auto", "none", "required":
			b, _ := json.Marshal(req.ToolChoice.Mode)
			wire.ToolChoice = b
		}
	}

	var items []responsesInputItemWire
	for _, m := range req.Messages {
		if m.Role == types.RoleSystem {
			continue
		}
		var contentParts []responsesContentPartWire
		textType := "input_text"
		if m.Role == types.RoleAssistant {
			textType = "output_text"
		}
		flushMsg := func() {
			if len(contentParts) == 0 {
				return
			}
			b, _ := json.Marshal(contentParts)
			items = append(items, responsesInputItemWire{
				Type:    "message",
				Role:    m.Role,
				Content: b,
			})
			contentParts = nil
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case types.PartText:
				contentParts = append(contentParts, responsesContentPartWire{
					Type: textType,
					Text: p.Text,
				})
			case types.PartImage:
				if url := imageToURL(p.Image); url != "" {
					contentParts = append(contentParts, responsesContentPartWire{
						Type:     "input_image",
						ImageURL: url,
					})
				}
			case types.PartToolUse:
				flushMsg()
				if p.ToolUse != nil {
					items = append(items, responsesInputItemWire{
						Type:      "function_call",
						CallID:    p.ToolUse.ID,
						Name:      p.ToolUse.Name,
						Arguments: string(ensureJSONObject(p.ToolUse.Input)),
					})
				}
			case types.PartToolResult:
				flushMsg()
				if p.ToolResult != nil {
					items = append(items, responsesInputItemWire{
						Type:   "function_call_output",
						CallID: p.ToolResult.ToolUseID,
						Output: toolResultText(p.ToolResult),
					})
				}
			}
		}
		flushMsg()
	}
	if items == nil {
		items = []responsesInputItemWire{}
	}
	rawInput, err := json.Marshal(items)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode responses input: %w", err)
	}
	wire.Input = rawInput

	body, err := json.Marshal(wire)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode responses request: %w", err)
	}
	return "/responses", "application/json", body, nil
}

type responsesResponseWire struct {
	ID                string                    `json:"id"`
	Object            string                    `json:"object,omitempty"`
	Model             string                    `json:"model"`
	Status            string                    `json:"status,omitempty"`
	Output            []responsesOutputItemWire `json:"output"`
	Usage             *responsesUsageWire       `json:"usage,omitempty"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details,omitempty"`
}

type responsesOutputItemWire struct {
	ID        string                       `json:"id,omitempty"`
	Type      string                       `json:"type"`
	Role      string                       `json:"role,omitempty"`
	Status    string                       `json:"status,omitempty"`
	Content   []responsesOutputContentWire `json:"content,omitempty"`
	Summary   []responsesOutputContentWire `json:"summary,omitempty"`
	CallID    string                       `json:"call_id,omitempty"`
	Name      string                       `json:"name,omitempty"`
	Arguments string                       `json:"arguments,omitempty"`
}

type responsesOutputContentWire struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type responsesUsageWire struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details,omitempty"`
}

func decodeResponsesResponse(body []byte) (*types.Response, error) {
	var wire responsesResponseWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode responses response: %w", err)
	}
	resp := &types.Response{
		ID:         wire.ID,
		Model:      wire.Model,
		StopReason: types.StopEndTurn,
	}
	if wire.Usage != nil {
		resp.Usage = types.Usage{
			Input:  wire.Usage.InputTokens,
			Output: wire.Usage.OutputTokens,
			Total:  wire.Usage.TotalTokens,
		}
		if wire.Usage.InputTokensDetails != nil {
			resp.Usage.CacheRead = wire.Usage.InputTokensDetails.CachedTokens
		}
		resp.Usage = resp.Usage.Normalized()
	}
	hasToolUse := false
	for _, item := range wire.Output {
		switch item.Type {
		case "reasoning":
			for _, s := range item.Summary {
				if s.Text != "" {
					resp.Parts = append(resp.Parts, types.Part{Kind: types.PartThinking, Text: s.Text})
				}
			}
		case "message":
			for _, c := range item.Content {
				if c.Text != "" {
					resp.Parts = append(resp.Parts, types.Part{Kind: types.PartText, Text: c.Text})
				}
			}
		case "function_call":
			hasToolUse = true
			resp.Parts = append(resp.Parts, types.Part{
				Kind: types.PartToolUse,
				ToolUse: &types.ToolUse{
					ID:    item.CallID,
					Name:  item.Name,
					Input: ensureJSONObject(json.RawMessage(item.Arguments)),
				},
			})
		}
	}
	if wire.Status == "incomplete" && wire.IncompleteDetails != nil {
		switch wire.IncompleteDetails.Reason {
		case "max_output_tokens":
			resp.StopReason = types.StopLength
		case "content_filter":
			resp.StopReason = types.StopContentBlock
		}
	} else if hasToolUse {
		resp.StopReason = types.StopToolUse
	}
	return resp, nil
}

func buildResponsesResponse(resp *types.Response) responsesResponseWire {
	id := resp.ID
	if id == "" {
		id = newID("resp_")
	}
	var output []responsesOutputItemWire
	var textContent []responsesOutputContentWire
	var reasoningSummary []responsesOutputContentWire

	for _, p := range resp.Parts {
		switch p.Kind {
		case types.PartThinking:
			if p.Text != "" {
				reasoningSummary = append(reasoningSummary, responsesOutputContentWire{Type: "summary_text", Text: p.Text})
			}
		case types.PartText:
			textContent = append(textContent, responsesOutputContentWire{Type: "output_text", Text: p.Text})
		case types.PartToolUse:
			if p.ToolUse != nil {
				output = append(output, responsesOutputItemWire{
					ID:        newID("fc_"),
					Type:      "function_call",
					Status:    "completed",
					CallID:    p.ToolUse.ID,
					Name:      p.ToolUse.Name,
					Arguments: string(ensureJSONObject(p.ToolUse.Input)),
				})
			}
		}
	}
	if len(reasoningSummary) > 0 {
		output = append([]responsesOutputItemWire{{
			ID:      newID("rs_"),
			Type:    "reasoning",
			Summary: reasoningSummary,
		}}, output...)
	}
	if len(textContent) > 0 || len(output) == 0 {
		output = append([]responsesOutputItemWire{{
			ID:      newID("msg_"),
			Type:    "message",
			Role:    types.RoleAssistant,
			Status:  "completed",
			Content: textContent,
		}}, output...)
	}
	status := "completed"
	if resp.StopReason == types.StopLength || resp.StopReason == types.StopContentBlock {
		status = "incomplete"
	}
	u := resp.Usage.Normalized()
	return responsesResponseWire{
		ID:     id,
		Object: "response",
		Model:  resp.Model,
		Status: status,
		Output: output,
		Usage: &responsesUsageWire{
			InputTokens:  u.Input,
			OutputTokens: u.Output,
			TotalTokens:  u.Total,
		},
	}
}

func decodeResponsesStream(ctx context.Context, r io.Reader, events chan<- types.StreamEvent) error {
	reader := newSSEReader(r)
	started := false
	stopSent := false
	hasToolUse := false

	type pendingCall struct {
		callID string
		name   string
		args   strings.Builder
		emitted bool
	}
	callsByItemID := map[string]*pendingCall{}
	callsByIndex := map[int]*pendingCall{}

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
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev struct {
			Type        string                   `json:"type"`
			ItemID      string                   `json:"item_id"`
			OutputIndex int                      `json:"output_index"`
			Delta       string                   `json:"delta"`
			Arguments   string                   `json:"arguments"`
			CallID      string                   `json:"call_id"`
			Name        string                   `json:"name"`
			Item        *responsesOutputItemWire `json:"item"`
			Response    *responsesResponseWire   `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		evType := ev.Type
		if evType == "" {
			evType = frame.Event
		}
		if !started {
			started = true
			if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStart}); err != nil {
				return err
			}
		}

		switch evType {
		case "response.output_text.delta":
			if ev.Delta != "" {
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamText,
					Index: ev.OutputIndex,
					Text:  ev.Delta,
				}); err != nil {
					return err
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if ev.Delta != "" {
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamThinking,
					Index: ev.OutputIndex,
					Text:  ev.Delta,
				}); err != nil {
					return err
				}
			}
		case "response.output_item.added":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				pc := &pendingCall{callID: ev.Item.CallID, name: ev.Item.Name}
				if ev.Item.Arguments != "" {
					pc.args.WriteString(ev.Item.Arguments)
				}
				if ev.Item.ID != "" {
					callsByItemID[ev.Item.ID] = pc
				}
				callsByIndex[ev.OutputIndex] = pc
			}
		case "response.function_call_arguments.delta":
			pc := callsByItemID[ev.ItemID]
			if pc == nil {
				pc = callsByIndex[ev.OutputIndex]
			}
			if pc == nil {
				pc = &pendingCall{callID: ev.CallID, name: ev.Name}
				if ev.ItemID != "" {
					callsByItemID[ev.ItemID] = pc
				}
				callsByIndex[ev.OutputIndex] = pc
			}
			pc.args.WriteString(ev.Delta)
		case "response.function_call_arguments.done":
			pc := callsByItemID[ev.ItemID]
			if pc == nil {
				pc = callsByIndex[ev.OutputIndex]
			}
			if pc == nil {
				pc = &pendingCall{callID: ev.CallID, name: ev.Name}
			}
			if ev.Arguments != "" && pc.args.Len() == 0 {
				pc.args.WriteString(ev.Arguments)
			}
			if !pc.emitted {
				pc.emitted = true
				hasToolUse = true
				id := pc.callID
				if id == "" {
					id = newID("call_")
				}
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamToolUse,
					Index: ev.OutputIndex,
					ToolUse: &types.ToolUse{
						ID:    id,
						Name:  pc.name,
						Input: ensureJSONObject(json.RawMessage(pc.args.String())),
					},
				}); err != nil {
					return err
				}
			}
		case "response.output_item.done":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				pc := callsByItemID[ev.Item.ID]
				if pc == nil {
					pc = callsByIndex[ev.OutputIndex]
				}
				if pc != nil && pc.emitted {
					continue
				}
				args := ev.Item.Arguments
				if args == "" && pc != nil {
					args = pc.args.String()
				}
				hasToolUse = true
				id := ev.Item.CallID
				if id == "" {
					id = newID("call_")
				}
				if pc != nil {
					pc.emitted = true
				}
				if err := sendEvent(ctx, events, types.StreamEvent{
					Kind:  types.StreamToolUse,
					Index: ev.OutputIndex,
					ToolUse: &types.ToolUse{
						ID:    id,
						Name:  ev.Item.Name,
						Input: ensureJSONObject(json.RawMessage(args)),
					},
				}); err != nil {
					return err
				}
			}
		case "response.completed", "response.incomplete":
			stopReason := types.StopEndTurn
			if hasToolUse {
				stopReason = types.StopToolUse
			}
			if ev.Response != nil {
				if ev.Response.Usage != nil {
					u := types.Usage{
						Input:  ev.Response.Usage.InputTokens,
						Output: ev.Response.Usage.OutputTokens,
						Total:  ev.Response.Usage.TotalTokens,
					}
					if ev.Response.Usage.InputTokensDetails != nil {
						u.CacheRead = ev.Response.Usage.InputTokensDetails.CachedTokens
					}
					u = u.Normalized()
					if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamUsage, Usage: &u}); err != nil {
						return err
					}
				}
				if ev.Response.IncompleteDetails != nil {
					switch ev.Response.IncompleteDetails.Reason {
					case "max_output_tokens":
						stopReason = types.StopLength
					case "content_filter":
						stopReason = types.StopContentBlock
					}
				}
			}
			stopSent = true
			if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStop, StopReason: stopReason}); err != nil {
				return err
			}
		}
	}

	if !stopSent {
		sr := types.StopEndTurn
		if hasToolUse {
			sr = types.StopToolUse
		}
		if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStop, StopReason: sr}); err != nil {
			return err
		}
	}
	return nil
}

func writeResponsesStream(ctx context.Context, w http.ResponseWriter, model string, events <-chan types.StreamEvent) (types.Usage, error) {
	flusher := prepareSSEHeaders(w)
	respID := newID("resp_")
	msgID := newID("msg_")
	var usage types.Usage
	createdSent := false
	textItemAdded := false
	outputIdx := 0
	var fullText strings.Builder
	var outputItems []responsesOutputItemWire

	emitCreated := func() error {
		if createdSent {
			return nil
		}
		createdSent = true
		return writeSSEData(w, flusher, "response.created", map[string]any{
			"type": "response.created",
			"response": map[string]any{
				"id":     respID,
				"object": "response",
				"status": "in_progress",
				"model":  model,
				"output": []any{},
			},
		})
	}

	ensureTextItem := func() error {
		if textItemAdded {
			return nil
		}
		textItemAdded = true
		return writeSSEData(w, flusher, "response.output_item.added", map[string]any{
			"type":         "response.output_item.added",
			"output_index": outputIdx,
			"item": map[string]any{
				"id":      msgID,
				"type":    "message",
				"role":    types.RoleAssistant,
				"status":  "in_progress",
				"content": []any{},
			},
		})
	}

	finishCompleted := func(sr types.StopReason) error {
		if err := emitCreated(); err != nil {
			return err
		}
		if textItemAdded {
			outputItems = append(outputItems, responsesOutputItemWire{
				ID:     msgID,
				Type:   "message",
				Role:   types.RoleAssistant,
				Status: "completed",
				Content: []responsesOutputContentWire{{
					Type: "output_text",
					Text: fullText.String(),
				}},
			})
		}
		u := usage.Normalized()
		status := "completed"
		if sr == types.StopLength || sr == types.StopContentBlock {
			status = "incomplete"
		}
		return writeSSEData(w, flusher, "response.completed", map[string]any{
			"type": "response.completed",
			"response": responsesResponseWire{
				ID:     respID,
				Object: "response",
				Model:  model,
				Status: status,
				Output: outputItems,
				Usage: &responsesUsageWire{
					InputTokens:  u.Input,
					OutputTokens: u.Output,
					TotalTokens:  u.Total,
				},
			},
		})
	}

	completedSent := false
	for {
		select {
		case <-ctx.Done():
			return usage, ctx.Err()
		case ev, ok := <-events:
			if !ok {
				if !completedSent {
					_ = finishCompleted(types.StopEndTurn)
				}
				return usage.Normalized(), nil
			}
			switch ev.Kind {
			case types.StreamStart:
				if err := emitCreated(); err != nil {
					return usage, err
				}
			case types.StreamText:
				if err := emitCreated(); err != nil {
					return usage, err
				}
				if err := ensureTextItem(); err != nil {
					return usage, err
				}
				fullText.WriteString(ev.Text)
				if err := writeSSEData(w, flusher, "response.output_text.delta", map[string]any{
					"type":          "response.output_text.delta",
					"item_id":       msgID,
					"output_index":  outputIdx,
					"content_index": 0,
					"delta":         ev.Text,
				}); err != nil {
					return usage, err
				}
			case types.StreamThinking:
				if err := emitCreated(); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "response.reasoning_summary_text.delta", map[string]any{
					"type":         "response.reasoning_summary_text.delta",
					"output_index": outputIdx,
					"delta":        ev.Text,
				}); err != nil {
					return usage, err
				}
			case types.StreamToolUse:
				if ev.ToolUse == nil {
					continue
				}
				if err := emitCreated(); err != nil {
					return usage, err
				}
				if textItemAdded {
					outputIdx++
				}
				fcID := newID("fc_")
				args := string(ensureJSONObject(ev.ToolUse.Input))
				if err := writeSSEData(w, flusher, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": outputIdx,
					"item": map[string]any{
						"id":        fcID,
						"type":      "function_call",
						"status":    "in_progress",
						"call_id":   ev.ToolUse.ID,
						"name":      ev.ToolUse.Name,
						"arguments": "",
					},
				}); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "response.function_call_arguments.delta", map[string]any{
					"type":         "response.function_call_arguments.delta",
					"item_id":      fcID,
					"output_index": outputIdx,
					"delta":        args,
				}); err != nil {
					return usage, err
				}
				if err := writeSSEData(w, flusher, "response.function_call_arguments.done", map[string]any{
					"type":         "response.function_call_arguments.done",
					"item_id":      fcID,
					"output_index": outputIdx,
					"arguments":    args,
				}); err != nil {
					return usage, err
				}
				outputItems = append(outputItems, responsesOutputItemWire{
					ID:        fcID,
					Type:      "function_call",
					Status:    "completed",
					CallID:    ev.ToolUse.ID,
					Name:      ev.ToolUse.Name,
					Arguments: args,
				})
				outputIdx++
			case types.StreamUsage:
				if ev.Usage != nil {
					usage = ev.Usage.Normalized()
				}
			case types.StreamStop:
				completedSent = true
				if err := finishCompleted(ev.StopReason); err != nil {
					return usage, err
				}
			}
		}
	}
}
