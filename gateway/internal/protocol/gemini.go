package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type geminiRequestWire struct {
	SystemInstruction *geminiContentWire    `json:"systemInstruction,omitempty"`
	Contents          []geminiContentWire   `json:"contents"`
	Tools             []geminiToolGroupWire `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfigWire `json:"toolConfig,omitempty"`
	GenerationConfig  *geminiGenConfigWire  `json:"generationConfig,omitempty"`
}

type geminiContentWire struct {
	Role  string           `json:"role,omitempty"`
	Parts []geminiPartWire `json:"parts"`
}

type geminiPartWire struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	InlineData       *geminiInlineDataWire   `json:"inlineData,omitempty"`
	FileData         *geminiFileDataWire     `json:"fileData,omitempty"`
	FunctionCall     *geminiFuncCallWire     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFuncResponseWire `json:"functionResponse,omitempty"`
}

type geminiInlineDataWire struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFileDataWire struct {
	MimeType string `json:"mimeType,omitempty"`
	FileURI  string `json:"fileUri"`
}

type geminiFuncCallWire struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiFuncResponseWire struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

type geminiToolGroupWire struct {
	FunctionDeclarations []geminiFuncDeclWire `json:"functionDeclarations,omitempty"`
}

type geminiFuncDeclWire struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiToolConfigWire struct {
	FunctionCallingConfig *geminiFuncCallCfgWire `json:"functionCallingConfig,omitempty"`
}

type geminiFuncCallCfgWire struct {
	Mode                 string   `json:"mode"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

type geminiGenConfigWire struct {
	MaxOutputTokens  int                  `json:"maxOutputTokens,omitempty"`
	Temperature      *float64             `json:"temperature,omitempty"`
	TopP             *float64             `json:"topP,omitempty"`
	StopSequences    []string             `json:"stopSequences,omitempty"`
	ResponseMimeType string               `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage      `json:"responseSchema,omitempty"`
	ThinkingConfig   *geminiThinkingWire  `json:"thinkingConfig,omitempty"`
}

type geminiThinkingWire struct {
	ThinkingBudget  int  `json:"thinkingBudget,omitempty"`
	IncludeThoughts bool `json:"includeThoughts,omitempty"`
}

func decodeGeminiRequest(modelFromPath string, body []byte) (*types.Request, error) {
	var wire geminiRequestWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode gemini request: %w", err)
	}
	req := &types.Request{
		Model: strings.TrimPrefix(modelFromPath, "models/"),
	}
	if wire.GenerationConfig != nil {
		gc := wire.GenerationConfig
		req.MaxTokens = gc.MaxOutputTokens
		req.Temperature = gc.Temperature
		req.TopP = gc.TopP
		req.Stop = gc.StopSequences
		if gc.ThinkingConfig != nil {
			req.Reasoning = &types.Reasoning{
				Effort:       budgetToEffort(gc.ThinkingConfig.ThinkingBudget),
				BudgetTokens: gc.ThinkingConfig.ThinkingBudget,
			}
		}
		if gc.ResponseMimeType == "application/json" {
			rf := &types.ResponseFormat{Type: "json_object"}
			if len(gc.ResponseSchema) > 0 {
				rf.Type = "json_schema"
				rf.Schema = gc.ResponseSchema
			}
			req.ResponseFormat = rf
		}
	}
	if wire.SystemInstruction != nil {
		parts := decodeGeminiParts(wire.SystemInstruction.Parts)
		if len(parts) > 0 {
			req.System = append(req.System, types.Message{Role: types.RoleSystem, Parts: parts})
		}
	}
	for _, tg := range wire.Tools {
		for _, fd := range tg.FunctionDeclarations {
			req.Tools = append(req.Tools, types.Tool{
				Name:        fd.Name,
				Description: fd.Description,
				Parameters:  fd.Parameters,
			})
		}
	}
	if wire.ToolConfig != nil && wire.ToolConfig.FunctionCallingConfig != nil {
		cfg := wire.ToolConfig.FunctionCallingConfig
		switch strings.ToUpper(cfg.Mode) {
		case "AUTO":
			req.ToolChoice = &types.ToolChoice{Mode: "auto"}
		case "NONE":
			req.ToolChoice = &types.ToolChoice{Mode: "none"}
		case "ANY":
			if len(cfg.AllowedFunctionNames) == 1 {
				req.ToolChoice = &types.ToolChoice{Mode: "tool", Name: cfg.AllowedFunctionNames[0]}
			} else {
				req.ToolChoice = &types.ToolChoice{Mode: "required"}
			}
		}
	}
	for _, c := range wire.Contents {
		role := c.Role
		if role == "model" {
			role = types.RoleAssistant
		} else if role == "" {
			role = types.RoleUser
		}
		parts := decodeGeminiParts(c.Parts)
		req.Messages = append(req.Messages, types.Message{Role: role, Parts: parts})
	}
	return req, nil
}

func decodeGeminiParts(in []geminiPartWire) []types.Part {
	var parts []types.Part
	for _, p := range in {
		switch {
		case p.FunctionCall != nil:
			id := p.FunctionCall.ID
			if id == "" {
				id = p.FunctionCall.Name
			}
			parts = append(parts, types.Part{
				Kind: types.PartToolUse,
				ToolUse: &types.ToolUse{
					ID:    id,
					Name:  p.FunctionCall.Name,
					Input: ensureJSONObject(p.FunctionCall.Args),
				},
			})
		case p.FunctionResponse != nil:
			id := p.FunctionResponse.ID
			if id == "" {
				id = p.FunctionResponse.Name
			}
			var contentText string
			var obj map[string]any
			if err := json.Unmarshal(p.FunctionResponse.Response, &obj); err == nil {
				if r, ok := obj["result"].(string); ok {
					contentText = r
				} else {
					contentText = string(p.FunctionResponse.Response)
				}
			} else {
				contentText = string(p.FunctionResponse.Response)
			}
			parts = append(parts, types.Part{
				Kind: types.PartToolResult,
				ToolResult: &types.ToolResult{
					ToolUseID: id,
					Content:   []types.Part{{Kind: types.PartText, Text: contentText}},
				},
			})
		case p.InlineData != nil:
			parts = append(parts, types.Part{
				Kind: types.PartImage,
				Image: &types.Image{
					MediaType: p.InlineData.MimeType,
					Data:      p.InlineData.Data,
				},
			})
		case p.FileData != nil:
			parts = append(parts, types.Part{
				Kind: types.PartImage,
				Image: &types.Image{
					MediaType: p.FileData.MimeType,
					URL:       p.FileData.FileURI,
				},
			})
		case p.Text != "":
			if p.Thought {
				parts = append(parts, types.Part{Kind: types.PartThinking, Text: p.Text})
			} else {
				parts = append(parts, types.Part{Kind: types.PartText, Text: p.Text})
			}
		}
	}
	return parts
}

func encodeGeminiRequest(model string, req *types.Request, stream bool) (string, string, []byte, error) {
	wire := geminiRequestWire{}
	if sys := collectSystemText(req); sys != "" {
		wire.SystemInstruction = &geminiContentWire{
			Parts: []geminiPartWire{{Text: sys}},
		}
	}
	gc := &geminiGenConfigWire{
		MaxOutputTokens: req.MaxTokens,
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		StopSequences:   req.Stop,
	}
	hasGC := req.MaxTokens > 0 || req.Temperature != nil || req.TopP != nil || len(req.Stop) > 0
	if req.Reasoning != nil {
		budget := req.Reasoning.BudgetTokens
		if budget <= 0 {
			budget = effortToBudget(req.Reasoning.Effort)
		}
		gc.ThinkingConfig = &geminiThinkingWire{
			ThinkingBudget:  budget,
			IncludeThoughts: !req.Reasoning.Exclude,
		}
		hasGC = true
	}
	if req.ResponseFormat != nil && (req.ResponseFormat.Type == "json_object" || req.ResponseFormat.Type == "json_schema") {
		gc.ResponseMimeType = "application/json"
		if len(req.ResponseFormat.Schema) > 0 {
			gc.ResponseSchema = req.ResponseFormat.Schema
		}
		hasGC = true
	}
	if hasGC {
		wire.GenerationConfig = gc
	}

	if len(req.Tools) > 0 {
		decls := make([]geminiFuncDeclWire, 0, len(req.Tools))
		for _, t := range req.Tools {
			decls = append(decls, geminiFuncDeclWire{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  ensureJSONObject(t.Parameters),
			})
		}
		wire.Tools = []geminiToolGroupWire{{FunctionDeclarations: decls}}
	}
	if req.ToolChoice != nil {
		cfg := &geminiFuncCallCfgWire{}
		switch req.ToolChoice.Mode {
		case "auto":
			cfg.Mode = "AUTO"
		case "none":
			cfg.Mode = "NONE"
		case "required":
			cfg.Mode = "ANY"
		case "tool":
			cfg.Mode = "ANY"
			if req.ToolChoice.Name != "" {
				cfg.AllowedFunctionNames = []string{req.ToolChoice.Name}
			}
		}
		if cfg.Mode != "" {
			wire.ToolConfig = &geminiToolConfigWire{FunctionCallingConfig: cfg}
		}
	}

	// Map tool_use_id -> function name for Gemini FunctionResponse.
	toolIDToName := map[string]string{}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Kind == types.PartToolUse && p.ToolUse != nil {
				toolIDToName[p.ToolUse.ID] = p.ToolUse.Name
			}
		}
	}

	for _, m := range req.Messages {
		if m.Role == types.RoleSystem {
			continue
		}
		role := "user"
		if m.Role == types.RoleAssistant {
			role = "model"
		}
		var parts []geminiPartWire
		for _, p := range m.Parts {
			switch p.Kind {
			case types.PartText:
				parts = append(parts, geminiPartWire{Text: p.Text})
			case types.PartThinking:
				parts = append(parts, geminiPartWire{Text: p.Text, Thought: true})
			case types.PartImage:
				if p.Image != nil {
					if p.Image.Data != "" {
						mt := p.Image.MediaType
						if mt == "" {
							mt = "image/png"
						}
						parts = append(parts, geminiPartWire{
							InlineData: &geminiInlineDataWire{MimeType: mt, Data: p.Image.Data},
						})
					} else if p.Image.URL != "" {
						parts = append(parts, geminiPartWire{
							FileData: &geminiFileDataWire{MimeType: p.Image.MediaType, FileURI: p.Image.URL},
						})
					}
				}
			case types.PartToolUse:
				if p.ToolUse != nil {
					parts = append(parts, geminiPartWire{
						FunctionCall: &geminiFuncCallWire{
							ID:   p.ToolUse.ID,
							Name: p.ToolUse.Name,
							Args: ensureJSONObject(p.ToolUse.Input),
						},
					})
				}
			case types.PartToolResult:
				if p.ToolResult != nil {
					name := toolIDToName[p.ToolResult.ToolUseID]
					if name == "" {
						name = p.ToolResult.ToolUseID
					}
					respObj, _ := json.Marshal(map[string]any{"result": toolResultText(p.ToolResult)})
					parts = append(parts, geminiPartWire{
						FunctionResponse: &geminiFuncResponseWire{
							ID:       p.ToolResult.ToolUseID,
							Name:     name,
							Response: respObj,
						},
					})
				}
			}
		}
		if len(parts) > 0 {
			wire.Contents = append(wire.Contents, geminiContentWire{Role: role, Parts: parts})
		}
	}

	body, err := json.Marshal(wire)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode gemini request: %w", err)
	}
	cleanModel := strings.TrimPrefix(model, "models/")
	escaped := url.PathEscape(cleanModel)
	if stream {
		return "/models/" + escaped + ":streamGenerateContent?alt=sse", "application/json", body, nil
	}
	return "/models/" + escaped + ":generateContent", "application/json", body, nil
}

type geminiResponseWire struct {
	ResponseID    string                `json:"responseId,omitempty"`
	ModelVersion  string                `json:"modelVersion,omitempty"`
	Candidates    []geminiCandidateWire `json:"candidates"`
	UsageMetadata *geminiUsageWire      `json:"usageMetadata,omitempty"`
}

type geminiCandidateWire struct {
	Content      *geminiContentWire `json:"content,omitempty"`
	FinishReason string             `json:"finishReason,omitempty"`
	Index        int                `json:"index,omitempty"`
}

type geminiUsageWire struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
}

func decodeGeminiResponse(body []byte) (*types.Response, error) {
	var wire geminiResponseWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	resp := &types.Response{
		ID:         wire.ResponseID,
		Model:      wire.ModelVersion,
		StopReason: types.StopEndTurn,
	}
	if wire.UsageMetadata != nil {
		resp.Usage = types.Usage{
			Input:     wire.UsageMetadata.PromptTokenCount,
			Output:    wire.UsageMetadata.CandidatesTokenCount,
			CacheRead: wire.UsageMetadata.CachedContentTokenCount,
			Total:     wire.UsageMetadata.TotalTokenCount,
		}.Normalized()
	}
	if len(wire.Candidates) > 0 {
		cand := wire.Candidates[0]
		if cand.Content != nil {
			resp.Parts = decodeGeminiParts(cand.Content.Parts)
		}
		resp.StopReason = geminiFinishToStopReason(cand.FinishReason, resp.Parts)
	}
	return resp, nil
}

func buildGeminiResponse(resp *types.Response) geminiResponseWire {
	var parts []geminiPartWire
	for _, p := range resp.Parts {
		switch p.Kind {
		case types.PartThinking:
			parts = append(parts, geminiPartWire{Text: p.Text, Thought: true})
		case types.PartText:
			parts = append(parts, geminiPartWire{Text: p.Text})
		case types.PartToolUse:
			if p.ToolUse != nil {
				parts = append(parts, geminiPartWire{
					FunctionCall: &geminiFuncCallWire{
						ID:   p.ToolUse.ID,
						Name: p.ToolUse.Name,
						Args: ensureJSONObject(p.ToolUse.Input),
					},
				})
			}
		}
	}
	u := resp.Usage.Normalized()
	return geminiResponseWire{
		ResponseID:   resp.ID,
		ModelVersion: resp.Model,
		Candidates: []geminiCandidateWire{{
			Index: 0,
			Content: &geminiContentWire{
				Role:  "model",
				Parts: parts,
			},
			FinishReason: stopReasonToGeminiFinish(resp.StopReason),
		}},
		UsageMetadata: &geminiUsageWire{
			PromptTokenCount:        u.Input,
			CandidatesTokenCount:    u.Output,
			CachedContentTokenCount: u.CacheRead,
			TotalTokenCount:         u.Total,
		},
	}
}

func decodeGeminiStream(ctx context.Context, r io.Reader, events chan<- types.StreamEvent) error {
	reader := newSSEReader(r)
	started := false
	stopSent := false
	hasToolUse := false
	lastStopReason := types.StopEndTurn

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
		var chunk geminiResponseWire
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if !started {
			started = true
			if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamStart}); err != nil {
				return err
			}
		}
		if chunk.UsageMetadata != nil {
			u := types.Usage{
				Input:     chunk.UsageMetadata.PromptTokenCount,
				Output:    chunk.UsageMetadata.CandidatesTokenCount,
				CacheRead: chunk.UsageMetadata.CachedContentTokenCount,
				Total:     chunk.UsageMetadata.TotalTokenCount,
			}.Normalized()
			if err := sendEvent(ctx, events, types.StreamEvent{Kind: types.StreamUsage, Usage: &u}); err != nil {
				return err
			}
		}
		for _, cand := range chunk.Candidates {
			if cand.Content != nil {
				for idx, p := range cand.Content.Parts {
					switch {
					case p.FunctionCall != nil:
						hasToolUse = true
						id := p.FunctionCall.ID
						if id == "" {
							id = newID("call_")
						}
						if err := sendEvent(ctx, events, types.StreamEvent{
							Kind:  types.StreamToolUse,
							Index: idx,
							ToolUse: &types.ToolUse{
								ID:    id,
								Name:  p.FunctionCall.Name,
								Input: ensureJSONObject(p.FunctionCall.Args),
							},
						}); err != nil {
							return err
						}
					case p.Text != "":
						kind := types.StreamText
						if p.Thought {
							kind = types.StreamThinking
						}
						if err := sendEvent(ctx, events, types.StreamEvent{
							Kind:  kind,
							Index: idx,
							Text:  p.Text,
						}); err != nil {
							return err
						}
					}
				}
			}
			if cand.FinishReason != "" {
				lastStopReason = geminiFinishToStopReason(cand.FinishReason, nil)
				if hasToolUse && lastStopReason == types.StopEndTurn {
					lastStopReason = types.StopToolUse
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

	if !stopSent {
		if hasToolUse && lastStopReason == types.StopEndTurn {
			lastStopReason = types.StopToolUse
		}
		if err := sendEvent(ctx, events, types.StreamEvent{
			Kind:       types.StreamStop,
			StopReason: lastStopReason,
		}); err != nil {
			return err
		}
	}
	return nil
}

func writeGeminiStream(ctx context.Context, w http.ResponseWriter, model string, events <-chan types.StreamEvent) (types.Usage, error) {
	flusher := prepareSSEHeaders(w)
	var usage types.Usage
	stopSent := false

	for {
		select {
		case <-ctx.Done():
			return usage, ctx.Err()
		case ev, ok := <-events:
			if !ok {
				if !stopSent {
					u := usage.Normalized()
					_ = writeSSEData(w, flusher, "", geminiResponseWire{
						ModelVersion: model,
						Candidates: []geminiCandidateWire{{
							Index:        0,
							FinishReason: "STOP",
						}},
						UsageMetadata: &geminiUsageWire{
							PromptTokenCount:     u.Input,
							CandidatesTokenCount: u.Output,
							TotalTokenCount:      u.Total,
						},
					})
				}
				return usage.Normalized(), nil
			}
			switch ev.Kind {
			case types.StreamText:
				if err := writeSSEData(w, flusher, "", geminiResponseWire{
					ModelVersion: model,
					Candidates: []geminiCandidateWire{{
						Index: 0,
						Content: &geminiContentWire{
							Role:  "model",
							Parts: []geminiPartWire{{Text: ev.Text}},
						},
					}},
				}); err != nil {
					return usage, err
				}
			case types.StreamThinking:
				if err := writeSSEData(w, flusher, "", geminiResponseWire{
					ModelVersion: model,
					Candidates: []geminiCandidateWire{{
						Index: 0,
						Content: &geminiContentWire{
							Role:  "model",
							Parts: []geminiPartWire{{Text: ev.Text, Thought: true}},
						},
					}},
				}); err != nil {
					return usage, err
				}
			case types.StreamToolUse:
				if ev.ToolUse == nil {
					continue
				}
				if err := writeSSEData(w, flusher, "", geminiResponseWire{
					ModelVersion: model,
					Candidates: []geminiCandidateWire{{
						Index: 0,
						Content: &geminiContentWire{
							Role: "model",
							Parts: []geminiPartWire{{
								FunctionCall: &geminiFuncCallWire{
									ID:   ev.ToolUse.ID,
									Name: ev.ToolUse.Name,
									Args: ensureJSONObject(ev.ToolUse.Input),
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
				stopSent = true
				u := usage.Normalized()
				if err := writeSSEData(w, flusher, "", geminiResponseWire{
					ModelVersion: model,
					Candidates: []geminiCandidateWire{{
						Index:        0,
						FinishReason: stopReasonToGeminiFinish(ev.StopReason),
					}},
					UsageMetadata: &geminiUsageWire{
						PromptTokenCount:        u.Input,
						CandidatesTokenCount:    u.Output,
						CachedContentTokenCount: u.CacheRead,
						TotalTokenCount:         u.Total,
					},
				}); err != nil {
					return usage, err
				}
			}
		}
	}
}

func geminiFinishToStopReason(fr string, parts []types.Part) types.StopReason {
	for _, p := range parts {
		if p.Kind == types.PartToolUse {
			return types.StopToolUse
		}
	}
	switch strings.ToUpper(fr) {
	case "MAX_TOKENS":
		return types.StopLength
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT":
		return types.StopContentBlock
	default:
		return types.StopEndTurn
	}
}

func stopReasonToGeminiFinish(sr types.StopReason) string {
	switch sr {
	case types.StopLength:
		return "MAX_TOKENS"
	case types.StopContentBlock:
		return "SAFETY"
	default:
		return "STOP"
	}
}
