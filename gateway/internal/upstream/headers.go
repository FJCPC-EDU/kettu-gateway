package upstream

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"runtime"
	"strings"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

// Versions and client identities mirrored from Magpie (account.go, codex_models.go, google.go).
const (
	gatewayVersion = "0.3.0"

	copilotEditorVersion = "vscode/1.140.0"
	copilotPluginVersion = "copilot-chat/0.68.0"
	copilotUserAgent     = "GitHubCopilotChat/0.68.0"
	copilotAPIVersion    = "2026-01-09"
	copilotModelsVersion = "2026-08-01"

	codexClientVersion = "0.169.1"
	geminiCLIVersion   = "0.61.0"
)

// Values of types.Upstream.AuthHeader for a third-party Anthropic endpoint.
const (
	AuthHeaderBoth    = ""
	AuthHeaderXAPIKey = "x-api-key"
	AuthHeaderBearer  = "bearer"
)

// BuildHeaders builds the request headers sent to an upstream: authentication for the protocol,
// the provider's default User-Agent (or the client's when PassUserAgent), the client headers in
// PassHeaders, and finally ExtraHeaders (which can override any default). inProtocol is the
// protocol being sent upstream. See docs/parity/upstreams.md §1.3 and §4.
func BuildHeaders(u types.Upstream, account *types.Account, req *types.Request, inProtocol types.Protocol) http.Header {
	return buildHeaders(u, account, req, inProtocol, nil)
}

// BuildHeadersWithClient is BuildHeaders with the inbound client's headers available for
// PassUserAgent and PassHeaders relaying.
func BuildHeadersWithClient(u types.Upstream, account *types.Account, req *types.Request, inProtocol types.Protocol, client http.Header) http.Header {
	return buildHeaders(u, account, req, inProtocol, client)
}

func buildHeaders(u types.Upstream, account *types.Account, req *types.Request, inProtocol types.Protocol, client http.Header) http.Header {
	h := http.Header{}
	model := ""
	if req != nil {
		model = req.Model
	}

	// 1. Authentication, by auth type and protocol.
	subscription := u.AuthType != types.AuthAPIKey
	switch u.AuthType {
	case types.AuthAPIKey:
		applyAPIKeyAuth(h, u, apiKeyOf(u, account), inProtocol)
	case types.AuthOAuthCopilot:
		applyCopilotHeadersInto(h, firstNonEmpty(tokenOf(account, "copilot"), tokenOf(account, "access")))
	case types.AuthOAuthOpenAICodex:
		applyCodexHeadersInto(h, account)
	case types.AuthOAuthGemini:
		applyGeminiOAuthHeadersInto(h, account)
	case types.AuthCLIClaude:
		tok := ""
		if account != nil {
			tok = account.TokenData.AccessToken
		}
		if tok == "" {
			tok = u.APIKey
		}
		applyClaudeTokenHeaders(h, tok)
	}

	// Anthropic always carries its version, and an api_key request keeps the client's own
	// anthropic-version / anthropic-beta so the vendor sees a faithful request.
	if inProtocol == types.ProtocolAnthropic {
		if client != nil && client.Get("anthropic-version") != "" && !subscription {
			h.Set("anthropic-version", client.Get("anthropic-version"))
		} else if h.Get("anthropic-version") == "" {
			h.Set("anthropic-version", types.AnthropicVersion)
		}
		if !subscription && client != nil {
			if beta := client.Get("anthropic-beta"); beta != "" {
				h.Set("anthropic-beta", beta)
			}
		}
	}

	// 2. User-Agent: explicit > client (PassUserAgent) > provider default.
	applyUserAgent(h, u, model, inProtocol, client)

	// 3. PassHeaders: relay the client's listed headers.
	applyPassHeaders(h, u, client)

	// 4. ExtraHeaders last: they may override any default. Subscription (signed-in) accounts
	// ignore the user's headers, as Magpie does.
	if !subscription {
		applyConfiguredHeaders(h, u, req, model)
	}
	return h
}

// apiKeyOf returns the key of an api_key upstream: the account's token when set, else the APIKey.
func apiKeyOf(u types.Upstream, account *types.Account) string {
	if account != nil && account.TokenData.AccessToken != "" {
		return account.TokenData.AccessToken
	}
	return u.APIKey
}

func tokenOf(account *types.Account, which string) string {
	if account == nil {
		return ""
	}
	switch which {
	case "copilot":
		return account.TokenData.CopilotToken
	default:
		return account.TokenData.AccessToken
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// applyAPIKeyAuth sets the credential header(s) an api_key upstream's key goes in for proto.
func applyAPIKeyAuth(h http.Header, u types.Upstream, key string, proto types.Protocol) {
	if key == "" {
		if proto == types.ProtocolAnthropic {
			h.Set("anthropic-version", types.AnthropicVersion)
		}
		return
	}
	switch proto {
	case types.ProtocolAnthropic:
		// Anthropic's own host and Bedrock take x-api-key alone; a third-party endpoint takes both
		// by default and can narrow to one with AuthHeader.
		if isAnthropicOwnHost(u.Protocols.Anthropic) {
			h.Set("x-api-key", key)
		} else {
			switch u.AuthHeader {
			case AuthHeaderXAPIKey:
				h.Set("x-api-key", key)
			case AuthHeaderBearer:
				h.Set("Authorization", "Bearer "+key)
			default:
				h.Set("x-api-key", key)
				h.Set("Authorization", "Bearer "+key)
			}
		}
		h.Set("anthropic-version", types.AnthropicVersion)
	case types.ProtocolGemini:
		h.Set("x-goog-api-key", key)
	default: // chat & responses
		h.Set("Authorization", "Bearer "+key)
	}
}

// isAnthropicOwnHost reports whether base is Anthropic's own API (or Bedrock/Azure/Vertex), where
// the key always goes in x-api-key alone.
func isAnthropicOwnHost(base string) bool {
	b := strings.ToLower(base)
	return strings.Contains(b, "api.anthropic.com") ||
		strings.Contains(b, "amazonaws.com") || // bedrock-runtime
		strings.Contains(b, "openai.azure.com") ||
		strings.Contains(b, "aiplatform.googleapis.com") ||
		strings.Contains(b, "bedrock-mantle")
}

// applyCopilotHeadersInto sets GitHub Copilot's editor-identity headers.
func applyCopilotHeadersInto(h http.Header, token string) {
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	h.Set("Editor-Version", copilotEditorVersion)
	h.Set("Editor-Plugin-Version", copilotPluginVersion)
	h.Set("Copilot-Integration-Id", "vscode-chat")
	h.Set("User-Agent", copilotUserAgent)
	h.Set("X-GitHub-Api-Version", copilotAPIVersion)
	h.Set("Openai-Intent", "conversation-panel")
}

// applyCodexHeadersInto sets Codex CLI's identity headers. It never sends OpenAI-Beta (Magpie's
// Codex HTTP does not).
func applyCodexHeadersInto(h http.Header, account *types.Account) {
	if account != nil && account.TokenData.AccessToken != "" {
		h.Set("Authorization", "Bearer "+account.TokenData.AccessToken)
	}
	if account != nil && account.TokenData.AccountID != "" {
		h.Set("ChatGPT-Account-Id", account.TokenData.AccountID)
	}
	h.Set("version", codexClientVersion)
	h.Set("originator", "codex_cli_rs")
	h.Set("User-Agent", codexUserAgent())
}

// applyGeminiOAuthHeadersInto sets Gemini CLI's identity headers for a signed-in account.
func applyGeminiOAuthHeadersInto(h http.Header, account *types.Account) {
	if account == nil {
		return
	}
	if account.TokenData.AccessToken != "" {
		h.Set("Authorization", "Bearer "+account.TokenData.AccessToken)
	}
	if account.TokenData.ProjectID != "" {
		h.Set("x-goog-user-project", account.TokenData.ProjectID)
	}
}

// applyUserAgent sets the User-Agent unless the provider fixes one. Precedence: a User-Agent in
// ExtraHeaders (applied later) > PassUserAgent's client value > UserAgent > provider default.
func applyUserAgent(h http.Header, u types.Upstream, model string, proto types.Protocol, client http.Header) {
	if u.UserAgent != "" {
		h.Set("User-Agent", u.UserAgent)
		return
	}
	if u.PassUserAgent {
		if client != nil && client.Get("User-Agent") != "" {
			h.Set("User-Agent", client.Get("User-Agent"))
			return
		}
	}
	ua, extra := defaultUserAgent(u, model, proto)
	if ua != "" {
		// A subscription adapter may already have set a provider-specific UA.
		if h.Get("User-Agent") == "" {
			h.Set("User-Agent", ua)
		}
	}
	for name, value := range extra {
		if h.Get(name) == "" {
			h.Set(name, value)
		}
	}
}

func defaultUserAgent(u types.Upstream, model string, proto types.Protocol) (string, map[string]string) {
	switch u.AuthType {
	case types.AuthOAuthCopilot:
		return copilotUserAgent, nil
	case types.AuthOAuthOpenAICodex:
		return codexUserAgent(), nil
	case types.AuthOAuthGemini:
		return geminiCLIUserAgent(model), nil
	case types.AuthCLIClaude:
		return "", nil
	}
	// api_key
	if proto == types.ProtocolGemini {
		return geminiCLIUserAgent(model) + " google-api-nodejs-client/10.3.0",
			map[string]string{"X-Goog-Api-Client": "gl-node/22.21.1"}
	}
	return "kettu-gateway/" + gatewayVersion, nil
}

// applyPassHeaders relays the client's listed request headers upstream. Forbidden headers are
// skipped even if a config slipped them through.
func applyPassHeaders(h http.Header, u types.Upstream, client http.Header) {
	if client == nil || len(u.PassHeaders) == 0 {
		return
	}
	for _, name := range u.PassHeaders {
		name = strings.TrimSpace(name)
		if name == "" || forbiddenPassHeader(name) {
			continue
		}
		canon := http.CanonicalHeaderKey(name)
		if values, ok := client[canon]; ok && len(values) > 0 {
			h.Set(canon, strings.Join(values, ", "))
		}
	}
}

// passHeadersNever are request headers a client's value is never relayed in, mirroring Magpie's
// requestheaders.go.
var passHeadersNever = map[string]bool{
	"authorization": true, "x-api-key": true, "x-goog-api-key": true, "api-key": true,
	"cookie": true, "set-cookie": true, "host": true, "connection": true, "keep-alive": true,
	"te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "expect": true,
	"accept": true, "accept-encoding": true, "origin": true,
}

var passHeadersNeverPrefix = []string{"Content-", "Proxy-", "Sec-", "X-Magpie-", "X-Kettu-"}

// forbiddenPassHeader reports whether a client header may never be relayed upstream.
func forbiddenPassHeader(name string) bool {
	canon := http.CanonicalHeaderKey(strings.TrimSpace(name))
	if passHeadersNever[strings.ToLower(canon)] {
		return true
	}
	for _, prefix := range passHeadersNeverPrefix {
		if strings.HasPrefix(canon, prefix) {
			return true
		}
	}
	return false
}

// applyConfiguredHeaders merges ExtraHeaders into h, substituting placeholders and appending an
// anthropic-beta list to whatever the request already carries.
func applyConfiguredHeaders(h http.Header, u types.Upstream, req *types.Request, model string) {
	for name, raw := range u.ExtraHeaders {
		if name == "" {
			continue
		}
		value := substitutePlaceholders(raw, req, model)
		if http.CanonicalHeaderKey(name) == "Anthropic-Beta" {
			h.Set("anthropic-beta", appendCommaList(h.Get("anthropic-beta"), value))
			continue
		}
		h.Set(name, value)
	}
}

// appendCommaList appends extra (a comma list) after base (a comma list), de-duplicating.
func appendCommaList(base, extra string) string {
	seen := map[string]bool{}
	var out []string
	add := func(list string) {
		for _, part := range strings.Split(list, ",") {
			part = strings.TrimSpace(part)
			if part == "" || seen[part] {
				continue
			}
			seen[part] = true
			out = append(out, part)
		}
	}
	add(base)
	add(extra)
	return strings.Join(out, ",")
}

// substitutePlaceholders replaces ${sessionId}, ${threadId}, ${subagentId}, ${modelProvider} and
// ${modelName} in a header value.
func substitutePlaceholders(value string, req *types.Request, model string) string {
	if !strings.Contains(value, "${") {
		return value
	}
	session := ""
	turn := ""
	if req != nil {
		if req.Metadata != nil {
			session = req.Metadata[types.MetadataSession]
			turn = req.Metadata[types.MetadataTurn]
		}
		if model == "" {
			model = req.Model
		}
	}
	if session == "" {
		session = "magpie-" + randomLetters(12)
	}
	thread := turn
	if thread == "" {
		thread = session
	}
	provider, name := splitModel(model)
	replacer := strings.NewReplacer(
		"${sessionId}", session,
		"${threadId}", thread,
		"${subagentId}", session,
		"${modelProvider}", provider,
		"${modelName}", name,
	)
	return replacer.Replace(value)
}

// splitModel splits an upstream model id at the first "/" into provider and name.
func splitModel(model string) (provider, name string) {
	if i := strings.IndexByte(model, '/'); i >= 0 {
		return model[:i], model[i+1:]
	}
	return "", model
}

const letterAlphabet = "abcdefghijklmnopqrstuvwxyz"

func randomLetters(n int) string {
	out := make([]byte, n)
	if _, err := rand.Read(out); err != nil {
		for i := range out {
			out[i] = letterAlphabet[i%len(letterAlphabet)]
		}
		return string(out)
	}
	for i := range out {
		out[i] = letterAlphabet[int(out[i])%len(letterAlphabet)]
	}
	return string(out)
}

func codexUserAgent() string {
	osName, arch := codexSystem()
	term := map[string]string{"darwin": "Apple_Terminal/455", "windows": "WindowsTerminal"}[runtime.GOOS]
	if term == "" {
		term = "xterm-256color"
	}
	return fmt.Sprintf("codex_cli_rs/%s (%s; %s) %s", codexClientVersion, osName, arch, term)
}

func codexSystem() (string, string) {
	osName := map[string]string{
		"darwin":  "Mac OS 26.6.0",
		"windows": "Windows 10.0.26100",
	}[runtime.GOOS]
	if osName == "" {
		osName = "Linux 6.8.0"
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		arch = runtime.GOARCH
	}
	return osName, arch
}

func geminiCLIUserAgent(model string) string {
	if model == "" {
		model = "gemini-2.5-pro"
	}
	platform := map[string]string{"darwin": "darwin", "windows": "win32", "linux": "linux"}[runtime.GOOS]
	if platform == "" {
		platform = "linux"
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		arch = runtime.GOARCH
	}
	return fmt.Sprintf("GeminiCLI/%s/%s (%s; %s; terminal)", geminiCLIVersion, model, platform, arch)
}
