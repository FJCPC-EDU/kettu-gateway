package oauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

type localCandidate struct {
	authType types.AuthType
	path     string
	kind     string // "codex", "claude_creds", "claude_cli", "gemini", "copilot"
}

func (m *Manager) allowedLocalCandidates() []localCandidate {
	home := m.homeDir()
	var list []localCandidate

	// 1. OpenAI Codex: $CODEX_HOME/auth.json or ~/.codex/auth.json
	if codexHome := os.Getenv("CODEX_HOME"); codexHome != "" {
		list = append(list, localCandidate{
			authType: types.AuthOAuthOpenAICodex,
			path:     filepath.Join(codexHome, "auth.json"),
			kind:     "codex",
		})
	}
	if home != "" {
		codexDefault := filepath.Join(home, ".codex", "auth.json")
		if len(list) == 0 || !samePath(list[0].path, codexDefault) {
			list = append(list, localCandidate{
				authType: types.AuthOAuthOpenAICodex,
				path:     codexDefault,
				kind:     "codex",
			})
		}

		// 2. Claude Code credentials
		list = append(list,
			localCandidate{
				authType: types.AuthCLIClaude,
				path:     filepath.Join(home, ".claude", ".credentials.json"),
				kind:     "claude_creds",
			},
			localCandidate{
				authType: types.AuthCLIClaude,
				path:     filepath.Join(home, ".claude", "credentials.json"),
				kind:     "claude_creds",
			},
		)

		// 3. Gemini CLI credentials
		list = append(list, localCandidate{
			authType: types.AuthOAuthGemini,
			path:     filepath.Join(home, ".gemini", "oauth_creds.json"),
			kind:     "gemini",
		})

		// 4. GitHub Copilot hosts/apps
		if runtime.GOOS == "windows" {
			list = append(list,
				localCandidate{
					authType: types.AuthOAuthCopilot,
					path:     filepath.Join(home, "AppData", "Local", "github-copilot", "hosts.json"),
					kind:     "copilot",
				},
				localCandidate{
					authType: types.AuthOAuthCopilot,
					path:     filepath.Join(home, "AppData", "Local", "github-copilot", "apps.json"),
					kind:     "copilot",
				},
			)
		}
		list = append(list,
			localCandidate{
				authType: types.AuthOAuthCopilot,
				path:     filepath.Join(home, ".config", "github-copilot", "hosts.json"),
				kind:     "copilot",
			},
			localCandidate{
				authType: types.AuthOAuthCopilot,
				path:     filepath.Join(home, ".config", "github-copilot", "apps.json"),
				kind:     "copilot",
			},
		)
	}

	// 5. Claude CLI executable on PATH
	if m.lookPath != nil {
		if claudeBin, err := m.lookPath("claude"); err == nil && claudeBin != "" {
			list = append(list, localCandidate{
				authType: types.AuthCLIClaude,
				path:     claudeBin,
				kind:     "claude_cli",
			})
		}
	}
	return list
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// DiscoverLocal scans well-known local CLI credential paths and returns metadata only (no secrets).
func (m *Manager) DiscoverLocal(ctx context.Context) ([]types.LocalCredential, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	candidates := m.allowedLocalCandidates()
	found := make([]types.LocalCredential, 0)
	seen := map[string]bool{}

	for _, c := range candidates {
		norm := filepath.Clean(c.path)
		key := norm
		if runtime.GOOS == "windows" {
			key = strings.ToLower(norm)
		}
		if seen[key] {
			continue
		}
		seen[key] = true

		if c.kind == "claude_cli" {
			found = append(found, types.LocalCredential{
				AuthType:   types.AuthCLIClaude,
				Path:       norm,
				Label:      "claude CLI",
				Importable: true,
			})
			continue
		}

		info, err := os.Stat(norm)
		if err != nil || info.IsDir() {
			continue
		}

		cred, err := inspectLocalFile(c)
		if err != nil {
			found = append(found, types.LocalCredential{
				AuthType:   c.authType,
				Path:       norm,
				Label:      defaultLabelForAuth(c.authType),
				Importable: false,
				Reason:     "unreadable_or_invalid",
			})
			continue
		}
		found = append(found, cred)
	}
	return found, nil
}

func inspectLocalFile(c localCandidate) (types.LocalCredential, error) {
	data, err := os.ReadFile(c.path)
	if err != nil {
		return types.LocalCredential{}, err
	}
	parsed, err := parseLocalCredentialFile(c.kind, data)
	if err != nil {
		return types.LocalCredential{}, err
	}
	label := parsed.label
	if label == "" {
		label = defaultLabelForAuth(c.authType)
	}
	return types.LocalCredential{
		AuthType:   c.authType,
		Path:       filepath.Clean(c.path),
		Label:      label,
		Plan:       parsed.plan,
		ExpiresAt:  parsed.expiresAt,
		Importable: true,
	}, nil
}

type parsedLocalCred struct {
	tokenData types.TokenData
	expiresAt int64
	label     string
	plan      string
}

func parseLocalCredentialFile(kind string, data []byte) (*parsedLocalCred, error) {
	switch kind {
	case "codex":
		return parseCodexAuthFile(data)
	case "claude_creds":
		return parseClaudeCredsFile(data)
	case "gemini":
		return parseGeminiCredsFile(data)
	case "copilot":
		return parseCopilotHostsFile(data)
	default:
		return nil, fmt.Errorf("unknown local credential kind %q", kind)
	}
}

func parseCodexAuthFile(data []byte) (*parsedLocalCred, error) {
	var raw struct {
		OpenAIAPIKey string `json:"OPENAI_API_KEY"`
		Tokens       *struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			IDToken      string `json:"id_token"`
			AccountID    string `json:"account_id"`
		} `json:"tokens"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		AccountID    string `json:"account_id"`
		ExpiresAt    int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	td := types.TokenData{Source: types.TokenSourceLocalImport}
	if raw.Tokens != nil {
		td.AccessToken = raw.Tokens.AccessToken
		td.RefreshToken = raw.Tokens.RefreshToken
		td.IDToken = raw.Tokens.IDToken
		td.AccountID = raw.Tokens.AccountID
	}
	if td.AccessToken == "" {
		td.AccessToken = raw.AccessToken
	}
	if td.RefreshToken == "" {
		td.RefreshToken = raw.RefreshToken
	}
	if td.IDToken == "" {
		td.IDToken = raw.IDToken
	}
	if td.AccountID == "" {
		td.AccountID = raw.AccountID
	}
	if td.AccessToken == "" && raw.OpenAIAPIKey != "" {
		td.AccessToken = raw.OpenAIAPIKey
	}
	if td.AccessToken == "" && td.RefreshToken == "" {
		return nil, fmt.Errorf("no codex tokens found")
	}
	email, plan, jwtExp := extractJWTClaims(td.IDToken)
	if email == "" {
		e2, p2, exp2 := extractJWTClaims(td.AccessToken)
		if email == "" {
			email = e2
		}
		if plan == "" {
			plan = p2
		}
		if jwtExp == 0 {
			jwtExp = exp2
		}
	}
	exp := normalizeMillis(raw.ExpiresAt)
	if exp == 0 {
		exp = jwtExp
	}
	return &parsedLocalCred{
		tokenData: td,
		expiresAt: exp,
		label:     email,
		plan:      plan,
	}, nil
}

func parseClaudeCredsFile(data []byte) (*parsedLocalCred, error) {
	var raw struct {
		ClaudeAiOauth *struct {
			AccessToken      string `json:"accessToken"`
			RefreshToken     string `json:"refreshToken"`
			ExpiresAt        int64  `json:"expiresAt"`
			SubscriptionType string `json:"subscriptionType"`
		} `json:"claudeAiOauth"`
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		ExpiresAt    int64  `json:"expiresAt"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	td := types.TokenData{Source: types.TokenSourceLocalImport}
	var exp int64
	var plan string
	if raw.ClaudeAiOauth != nil {
		td.AccessToken = raw.ClaudeAiOauth.AccessToken
		td.RefreshToken = raw.ClaudeAiOauth.RefreshToken
		exp = normalizeMillis(raw.ClaudeAiOauth.ExpiresAt)
		plan = raw.ClaudeAiOauth.SubscriptionType
	}
	if td.AccessToken == "" {
		td.AccessToken = raw.AccessToken
		td.RefreshToken = raw.RefreshToken
		if exp == 0 {
			exp = normalizeMillis(raw.ExpiresAt)
		}
	}
	if td.AccessToken == "" {
		return nil, fmt.Errorf("no claude access token found")
	}
	return &parsedLocalCred{
		tokenData: td,
		expiresAt: exp,
		label:     "Claude Code",
		plan:      plan,
	}, nil
}

func parseGeminiCredsFile(data []byte) (*parsedLocalCred, error) {
	var raw struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiryDate   int64  `json:"expiry_date"`
		ProjectID    string `json:"project_id"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.AccessToken == "" && raw.RefreshToken == "" {
		return nil, fmt.Errorf("no gemini tokens found")
	}
	email, _, _ := extractJWTClaims(raw.IDToken)
	return &parsedLocalCred{
		tokenData: types.TokenData{
			AccessToken:  raw.AccessToken,
			RefreshToken: raw.RefreshToken,
			IDToken:      raw.IDToken,
			TokenType:    raw.TokenType,
			Scope:        raw.Scope,
			ProjectID:    raw.ProjectID,
			Source:       types.TokenSourceLocalImport,
		},
		expiresAt: normalizeMillis(raw.ExpiryDate),
		label:     email,
	}, nil
}

func parseCopilotHostsFile(data []byte) (*parsedLocalCred, error) {
	var hosts map[string]struct {
		User       string `json:"user"`
		OAuthToken string `json:"oauth_token"`
	}
	if err := json.Unmarshal(data, &hosts); err != nil {
		return nil, err
	}
	for host, entry := range hosts {
		if entry.OAuthToken == "" {
			continue
		}
		label := entry.User
		if label == "" {
			label = host
		}
		return &parsedLocalCred{
			tokenData: types.TokenData{
				AccessToken: entry.OAuthToken,
				Source:      types.TokenSourceLocalImport,
			},
			label: label,
		}, nil
	}
	return nil, fmt.Errorf("no github copilot oauth_token found")
}

func extractJWTClaims(token string) (email, plan string, expMs int64) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", "", 0
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", 0
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", "", 0
	}
	if v, ok := claims["email"].(string); ok {
		email = v
	}
	if exp, ok := claims["exp"].(float64); ok && exp > 0 {
		expMs = int64(exp) * 1000
	}
	if auth, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
		if p, ok := auth["chatgpt_plan_type"].(string); ok {
			plan = p
		}
	}
	return email, plan, expMs
}

func normalizeMillis(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	if ts < 1_000_000_000_000 {
		return ts * 1000
	}
	return ts
}

func defaultLabelForAuth(authType types.AuthType) string {
	switch authType {
	case types.AuthOAuthCopilot:
		return "GitHub Copilot"
	case types.AuthOAuthOpenAICodex:
		return "OpenAI Codex"
	case types.AuthOAuthGemini:
		return "Gemini CLI"
	case types.AuthCLIClaude:
		return "Claude Code"
	default:
		return string(authType)
	}
}

func defaultLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

func defaultHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func (m *Manager) validateLocalImportPath(path string, authType types.AuthType) (*localCandidate, error) {
	if path == "" {
		return nil, &types.OAuthError{Reason: types.OAuthReasonNoLocalCredentials, Message: "empty credential path"}
	}
	clean := filepath.Clean(path)
	for _, c := range m.allowedLocalCandidates() {
		if samePath(c.path, clean) {
			if authType != "" && c.authType != authType {
				continue
			}
			cCopy := c
			return &cCopy, nil
		}
	}
	return nil, &types.OAuthError{
		Reason:  types.OAuthReasonNoLocalCredentials,
		Message: "path is not an allowed local credential location",
	}
}

func (m *Manager) runLocalImport(ctx context.Context, flow *oauthFlow, params types.OAuthStartParams, authType types.AuthType) error {
	var cand *localCandidate
	var err error
	if params.Path != "" {
		cand, err = m.validateLocalImportPath(params.Path, authType)
		if err != nil {
			return err
		}
	} else if authType == types.AuthCLIClaude {
		// Auto-pick first existing Claude credential or CLI binary.
		for _, c := range m.allowedLocalCandidates() {
			if c.authType != types.AuthCLIClaude {
				continue
			}
			if c.kind == "claude_cli" {
				cCopy := c
				cand = &cCopy
				break
			}
			if info, statErr := os.Stat(c.path); statErr == nil && !info.IsDir() {
				cCopy := c
				cand = &cCopy
				break
			}
		}
		if cand == nil {
			return &types.OAuthError{Reason: types.OAuthReasonNoLocalCredentials, Message: "no local claude credentials or CLI found"}
		}
	} else {
		return &types.OAuthError{Reason: types.OAuthReasonNoLocalCredentials, Message: "missing local credential path"}
	}

	var td types.TokenData
	var expiresAt int64
	label := params.Label

	if cand.kind == "claude_cli" {
		td = types.TokenData{
			Source: types.TokenSourceCLI,
		}
		if label == "" {
			label = "claude CLI"
		}
	} else {
		data, readErr := os.ReadFile(cand.path)
		if readErr != nil {
			return &types.OAuthError{Reason: types.OAuthReasonNoLocalCredentials, Message: readErr.Error()}
		}
		parsed, parseErr := parseLocalCredentialFile(cand.kind, data)
		if parseErr != nil {
			return &types.OAuthError{Reason: types.OAuthReasonNoLocalCredentials, Message: parseErr.Error()}
		}
		td = parsed.tokenData
		expiresAt = parsed.expiresAt
		if label == "" {
			label = parsed.label
		}
		if params.ProjectID != "" && td.ProjectID == "" {
			td.ProjectID = params.ProjectID
		}
		// If Copilot token imported, proactively exchange for short-lived copilotToken when possible.
		if authType == types.AuthOAuthCopilot && td.AccessToken != "" && td.CopilotToken == "" {
			if tok, expMs, exErr := exchangeCopilotToken(ctx, m.httpClient, m.endpoints.CopilotTokenURL, td.AccessToken); exErr == nil {
				td.CopilotToken = tok
				td.CopilotExpiresAt = expMs
				expiresAt = expMs
			}
		}
	}

	if label == "" {
		label = defaultLabelForAuth(authType)
	}
	acc, err := m.saveAccount(ctx, params.UpstreamID, authType, params.AccountID, label, td, expiresAt)
	if err != nil {
		return err
	}
	m.completeFlow(flow, acc)
	_ = time.Now()
	return nil
}
