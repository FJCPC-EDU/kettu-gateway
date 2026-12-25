package types

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Roles of a message.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// PartKind is what a part of a message holds.
type PartKind string

const (
	PartText       PartKind = "text"
	PartThinking   PartKind = "thinking"
	PartImage      PartKind = "image"
	PartToolUse    PartKind = "tool_use"
	PartToolResult PartKind = "tool_result"
)

// Part is one piece of a message. Only the field that belongs to Kind is set.
type Part struct {
	Kind       PartKind    `json:"kind"`
	Text       string      `json:"text,omitempty"`
	Signature  string      `json:"signature,omitempty"`
	Image      *Image      `json:"image,omitempty"`
	ToolUse    *ToolUse    `json:"toolUse,omitempty"`
	ToolResult *ToolResult `json:"toolResult,omitempty"`
}

// Image is an image in a message: base64 Data or a URL.
type Image struct {
	MediaType string `json:"mediaType"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

// ToolUse is a model's call of a tool.
type ToolUse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
}

// ToolResult is the answer to a ToolUse.
type ToolResult struct {
	ToolUseID string `json:"toolUseId"`
	Content   []Part `json:"content"`
	IsError   bool   `json:"isError,omitempty"`
}

// Tool is a tool the model may call. Parameters is a JSON Schema object.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// ToolChoice says how the model has to use the tools.
type ToolChoice struct {
	// Mode is "auto", "none", "required" or "tool".
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
}

// Reasoning is what the request asks of a reasoning model.
type Reasoning struct {
	// Effort is "minimal", "low", "medium" or "high".
	Effort       string `json:"effort,omitempty"`
	BudgetTokens int    `json:"budgetTokens,omitempty"`
	Exclude      bool   `json:"exclude,omitempty"`
}

// ResponseFormat is the shape the answer has to have.
type ResponseFormat struct {
	// Type is "text", "json_object" or "json_schema".
	Type   string          `json:"type"`
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

// Message is one turn of the conversation.
type Message struct {
	Role  string `json:"role"`
	Parts []Part `json:"parts"`
}

// Request is a model request in the gateway's protocol-neutral form. The server fills it from the
// client's request; an adapter renders it in the protocol of the upstream it calls.
type Request struct {
	ID         string   `json:"id"`
	Model      string   `json:"model"`
	InProtocol Protocol `json:"inProtocol"`
	Stream     bool     `json:"stream"`
	// System holds the system prompt; a system message inside Messages is equivalent.
	System         []Message         `json:"system,omitempty"`
	Messages       []Message         `json:"messages"`
	Tools          []Tool            `json:"tools,omitempty"`
	ToolChoice     *ToolChoice       `json:"toolChoice,omitempty"`
	MaxTokens      int               `json:"maxTokens,omitempty"`
	Temperature    *float64          `json:"temperature,omitempty"`
	TopP           *float64          `json:"topP,omitempty"`
	Stop           []string          `json:"stop,omitempty"`
	Reasoning      *Reasoning        `json:"reasoning,omitempty"`
	ResponseFormat *ResponseFormat   `json:"responseFormat,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	// Raw is the client's original request body, kept for logging and troubleshooting.
	Raw json.RawMessage `json:"raw,omitempty"`
	// ClientHeaders are the inbound HTTP request headers, when the server has them. Adapters read
	// them for PassUserAgent and PassHeaders (docs/parity/upstreams.md §6.1); a nil value simply
	// means nothing to relay. It is transport metadata, never serialized with the request.
	ClientHeaders http.Header `json:"-"`
}

// Keys of Request.Metadata the server sets.
const (
	// MetadataSession is the conversation's id, from the X-Kettu-Session header.
	MetadataSession = "session"
	// MetadataTurn is the id of one turn, from the X-Kettu-Turn header.
	MetadataTurn = "turn"
	// MetadataKeyID is the id of the gateway key the client presented.
	MetadataKeyID = "keyId"
)

// Headers a client may send to the gateway.
const (
	HeaderSession = "X-Kettu-Session"
	HeaderTurn    = "X-Kettu-Turn"
)

// Features is what the routing rules match a request against.
type Features struct {
	Model           string `json:"model"`
	EstimatedTokens int    `json:"estimatedTokens"`
	HasImages       bool   `json:"hasImages"`
	Reasoning       bool   `json:"reasoning"`
	SystemText      string `json:"systemText,omitempty"`
}

const (
	bytesPerToken      = 4
	imageTokenEstimate = 1000
)

// Features derives the rule inputs from the request. The token count is an estimate: one token
// per four bytes of text, and a fixed count per image.
func (r *Request) Features() Features {
	f := Features{Model: r.Model, Reasoning: r.Reasoning != nil}
	var system strings.Builder
	var count func(parts []Part)
	count = func(parts []Part) {
		for _, p := range parts {
			switch p.Kind {
			case PartText, PartThinking:
				f.EstimatedTokens += tokenEstimate(p.Text)
			case PartImage:
				f.HasImages = true
				f.EstimatedTokens += imageTokenEstimate
			case PartToolUse:
				if p.ToolUse != nil {
					f.EstimatedTokens += tokenEstimate(string(p.ToolUse.Input))
				}
			case PartToolResult:
				if p.ToolResult != nil {
					count(p.ToolResult.Content)
				}
			}
		}
	}
	systemText := func(parts []Part) {
		for _, p := range parts {
			if p.Kind != PartText {
				continue
			}
			if system.Len() > 0 {
				system.WriteByte('\n')
			}
			system.WriteString(p.Text)
		}
	}
	for _, m := range r.System {
		count(m.Parts)
		systemText(m.Parts)
	}
	for _, m := range r.Messages {
		count(m.Parts)
		if m.Role == RoleSystem {
			systemText(m.Parts)
		}
	}
	f.SystemText = system.String()
	return f
}

func tokenEstimate(text string) int {
	return (utf8.RuneCountInString(text) + bytesPerToken - 1) / bytesPerToken
}

// StopReason says why the model stopped.
type StopReason string

const (
	StopEndTurn      StopReason = "stop"
	StopLength       StopReason = "length"
	StopToolUse      StopReason = "tool_use"
	StopContentBlock StopReason = "content_filter"
	StopError        StopReason = "error"
)

// Usage is the token use of one request.
type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Total      int `json:"total"`
}

// Normalized returns the usage with Total filled in when the upstream left it out.
func (u Usage) Normalized() Usage {
	if u.Total == 0 {
		u.Total = u.Input + u.Output + u.CacheRead + u.CacheWrite
	}
	return u
}

// Response is a complete answer in the protocol-neutral form.
type Response struct {
	ID         string     `json:"id"`
	Model      string     `json:"model"`
	Parts      []Part     `json:"parts"`
	StopReason StopReason `json:"stopReason"`
	Usage      Usage      `json:"usage"`
	// ReplyHeaders holds the upstream response headers named by an upstream's ReplyHeaders, so the
	// server can relay them back to the client.
	ReplyHeaders map[string]string `json:"replyHeaders,omitempty"`
}

// StreamEventKind is what a streaming event carries.
type StreamEventKind string

const (
	StreamStart    StreamEventKind = "start"
	StreamText     StreamEventKind = "text"
	StreamThinking StreamEventKind = "thinking"
	StreamToolUse  StreamEventKind = "tool_use"
	StreamUsage    StreamEventKind = "usage"
	StreamStop     StreamEventKind = "stop"
)

// StreamEvent is one step of a streaming answer. Text and Thinking events carry a delta; a
// ToolUse event carries the whole call once its input is complete.
type StreamEvent struct {
	Kind       StreamEventKind `json:"kind"`
	Index      int             `json:"index"`
	Text       string          `json:"text,omitempty"`
	ToolUse    *ToolUse        `json:"toolUse,omitempty"`
	Usage      *Usage          `json:"usage,omitempty"`
	StopReason StopReason      `json:"stopReason,omitempty"`
}
