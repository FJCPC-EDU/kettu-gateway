package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

const defaultAnthropicBaseURL = "https://api.anthropic.com/v1"

// CLIClaudeAdapter serves types.AuthCLIClaude upstreams.
// When the account holds an AccessToken, it calls the Anthropic Messages HTTP API directly.
// Otherwise, it invokes the local non-interactive `claude` CLI subprocess with context cancellation.
type CLIClaudeAdapter struct {
	doer      baseHTTPDoer
	claudeBin string
}

var _ types.UpstreamAdapter = (*CLIClaudeAdapter)(nil)

// NewCLIClaudeAdapter creates an adapter for types.AuthCLIClaude upstreams.
// claudeBin may be empty to default to "claude" on PATH.
func NewCLIClaudeAdapter(client *http.Client, claudeBin string) *CLIClaudeAdapter {
	if claudeBin == "" {
		claudeBin = "claude"
	}
	return &CLIClaudeAdapter{
		doer:      baseHTTPDoer{client: client},
		claudeBin: claudeBin,
	}
}

func (a *CLIClaudeAdapter) AuthType() types.AuthType {
	return types.AuthCLIClaude
}

func (a *CLIClaudeAdapter) Protocols(u types.Upstream) []types.ProtocolEndpoint {
	anthURL := u.Protocols.Anthropic
	if anthURL == "" {
		anthURL = defaultAnthropicBaseURL
	}
	return []types.ProtocolEndpoint{
		{Protocol: types.ProtocolAnthropic, BaseURL: anthURL},
	}
}

func (a *CLIClaudeAdapter) hasHTTPAuth(call types.UpstreamCall) (string, bool) {
	if call.Account != nil && call.Account.TokenData.AccessToken != "" {
		return call.Account.TokenData.AccessToken, true
	}
	if call.Upstream.APIKey != "" {
		return call.Upstream.APIKey, true
	}
	return "", false
}

func applyClaudeTokenHeaders(h http.Header, token string) {
	h.Set("anthropic-version", types.AnthropicVersion)
	if strings.HasPrefix(token, "sk-ant-oat") {
		h.Set("Authorization", "Bearer "+token)
		h.Set("anthropic-beta", "oauth-2025-04-20")
	} else {
		h.Set("x-api-key", token)
	}
}

func (a *CLIClaudeAdapter) Send(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	if _, ok := a.hasHTTPAuth(call); ok {
		baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
		if err != nil {
			return nil, err
		}
		return a.doer.send(ctx, call, baseURL, func(h http.Header) {
			mergeBuiltHeaders(h, call.Upstream, call.Account, call.Request, call.Protocol, call.ClientHeaders)
		})
	}
	return a.sendViaCLI(ctx, call)
}

func (a *CLIClaudeAdapter) Stream(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	defer close(events)
	if _, ok := a.hasHTTPAuth(call); ok {
		baseURL, err := findEndpoint(a.Protocols(call.Upstream), call.Protocol)
		if err != nil {
			return err
		}
		return a.doer.stream(ctx, call, baseURL, func(h http.Header) {
			mergeBuiltHeaders(h, call.Upstream, call.Account, call.Request, call.Protocol, call.ClientHeaders)
		}, events)
	}
	return a.streamViaCLI(ctx, call, events)
}

func (a *CLIClaudeAdapter) FetchModels(_ context.Context, _ types.Upstream, _ *types.Account) ([]types.Model, error) {
	return oauth.BuiltinModelsFor(types.AuthCLIClaude), nil
}

func (a *CLIClaudeAdapter) buildCLICommand(ctx context.Context, call types.UpstreamCall) *exec.Cmd {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if call.Model != "" {
		args = append(args, "--model", call.Model)
	}
	prompt := flattenRequestToPrompt(call.Request)
	cmd := exec.CommandContext(ctx, a.claudeBin, args...)
	cmd.Stdin = strings.NewReader(prompt)
	return cmd
}

func (a *CLIClaudeAdapter) sendViaCLI(ctx context.Context, call types.UpstreamCall) (*types.Response, error) {
	evCh := make(chan types.StreamEvent, 32)
	var streamErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(evCh)
		streamErr = a.streamViaCLI(ctx, call, evCh)
	}()

	var textBuf strings.Builder
	var usage types.Usage
	stopReason := types.StopEndTurn
	for ev := range evCh {
		switch ev.Kind {
		case types.StreamText:
			textBuf.WriteString(ev.Text)
		case types.StreamUsage:
			if ev.Usage != nil {
				usage = ev.Usage.Normalized()
			}
		case types.StreamStop:
			if ev.StopReason != "" {
				stopReason = ev.StopReason
			}
		}
	}
	<-done
	if streamErr != nil {
		return nil, streamErr
	}
	return &types.Response{
		Model:      call.Model,
		Parts:      []types.Part{{Kind: types.PartText, Text: textBuf.String()}},
		StopReason: stopReason,
		Usage:      usage.Normalized(),
	}, nil
}

func (a *CLIClaudeAdapter) streamViaCLI(ctx context.Context, call types.UpstreamCall, events chan<- types.StreamEvent) error {
	cmd := a.buildCLICommand(ctx, call)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     0,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     0,
			Body:       RedactExcerpt(err.Error()),
			Err:        err,
		}
	}

	br := bufio.NewReaderSize(stdout, 32*1024)
	started := false
	sentText := false
	emit := func(ev types.StreamEvent) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case events <- ev:
			return nil
		}
	}

	const lf = byte(10)
	for {
		lineBytes, readErr := br.ReadBytes(lf)
		if len(lineBytes) > 0 {
			line := strings.TrimSpace(string(lineBytes))
			if line != "" {
				if !started {
					started = true
					if err := emit(types.StreamEvent{Kind: types.StreamStart}); err != nil {
						_ = cmd.Process.Kill()
						_ = cmd.Wait()
						return err
					}
				}
				parseCLILine(line, &sentText, emit)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return readErr
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		detail := strings.TrimSpace(stderrBuf.String())
		if detail == "" {
			detail = waitErr.Error()
		}
		return &types.UpstreamError{
			UpstreamID: call.Upstream.ID,
			AccountID:  accountIDOf(call.Account),
			Status:     http.StatusBadGateway,
			Body:       RedactExcerpt(detail),
			Err:        waitErr,
		}
	}

	if err := emit(types.StreamEvent{Kind: types.StreamStop, StopReason: types.StopEndTurn}); err != nil {
		return err
	}
	return nil
}

func parseCLILine(line string, sentText *bool, emit func(types.StreamEvent) error) {
	var msg struct {
		Type    string `json:"type"`
		Result  string `json:"result"`
		Message *struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		Usage *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		// Plain text fallback if CLI emits raw lines.
		*sentText = true
		_ = emit(types.StreamEvent{Kind: types.StreamText, Text: line})
		return
	}
	switch msg.Type {
	case "assistant":
		if msg.Message != nil {
			for _, c := range msg.Message.Content {
				if c.Type == "text" && c.Text != "" {
					*sentText = true
					_ = emit(types.StreamEvent{Kind: types.StreamText, Text: c.Text})
				}
			}
		}
	case "result":
		if msg.Result != "" && !*sentText {
			*sentText = true
			_ = emit(types.StreamEvent{Kind: types.StreamText, Text: msg.Result})
		}
		if msg.Usage != nil {
			u := types.Usage{
				Input:  msg.Usage.InputTokens,
				Output: msg.Usage.OutputTokens,
			}.Normalized()
			_ = emit(types.StreamEvent{Kind: types.StreamUsage, Usage: &u})
		}
	}
}

func flattenRequestToPrompt(req *types.Request) string {
	if req == nil {
		return ""
	}
	var sb strings.Builder
	const nl = string(byte(10))
	for _, m := range req.System {
		for _, p := range m.Parts {
			if p.Kind == types.PartText && p.Text != "" {
				sb.WriteString("System: ")
				sb.WriteString(p.Text)
				sb.WriteString(nl)
			}
		}
	}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.Kind == types.PartText && p.Text != "" {
				sb.WriteString(fmt.Sprintf("%s: %s%s", m.Role, p.Text, nl))
			}
		}
	}
	return strings.TrimSpace(sb.String())
}
