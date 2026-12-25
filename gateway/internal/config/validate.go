package config

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

var (
	reID          = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	rePresetID    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	reIconDataURL = regexp.MustCompile(`^data:image/(?:png|x-icon|vnd\.microsoft\.icon|svg\+xml|webp|jpeg);base64,[A-Za-z0-9+/=]+$`)
	reCORSOrigin  = regexp.MustCompile(`^https?://[^/]+$`)
	reNoSpace     = regexp.MustCompile(`^\S+$`)
	reHHMM        = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	reKeyPrefix   = regexp.MustCompile(`^sk-kgw-[0-9a-z]{6}$`)
	reKeyHash     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reKeyHint     = regexp.MustCompile(`^[0-9a-z]{4}$`)
	reUsageDay    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reTargetShape = regexp.MustCompile(`^(?:group/[a-z0-9][a-z0-9_-]{0,47}|auto/\S+|[a-z0-9][a-z0-9_-]{0,47}/\S+)$`)
	reHeaderName  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
)

// passHeadersNever are request headers a client's value is never relayed in, mirroring Magpie's
// requestheaders.go: the gateway's own credential, cookies, transport and its own X-Kettu-* headers.
var passHeadersNever = map[string]bool{
	"authorization": true, "x-api-key": true, "x-goog-api-key": true, "api-key": true,
	"cookie": true, "set-cookie": true, "host": true, "connection": true, "keep-alive": true,
	"te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "expect": true,
	"accept": true, "accept-encoding": true, "origin": true,
}

var passHeadersNeverPrefix = []string{"Content-", "Proxy-", "Sec-", "X-Magpie-", "X-Kettu-"}

const maxIconDataURLLen = 48 * 1024 // 48 KB limit to prevent config bloat

// Validate checks cfg against docs/contracts/config-schema.json and rpc-protocol.md.
// Call cfg.Normalize() before Validate so zero-value defaults are populated.
// Returns nil if valid, or *types.ValidationError (or *GroupGraphError which embeds/unwraps to it).
func Validate(cfg *types.Config) error {
	if cfg == nil {
		return &types.ValidationError{
			Issues: []types.Issue{{Path: "", Message: "config is nil"}},
		}
	}

	var issues []types.Issue
	add := func(path, msg string) {
		issues = append(issues, types.Issue{Path: path, Message: msg})
	}

	if cfg.Version != types.ConfigVersion {
		add("version", fmt.Sprintf("must be %d", types.ConfigVersion))
	}

	// Server validation
	if cfg.Server.Port < 1024 || cfg.Server.Port > 65535 {
		add("server.port", "must be 1024..65535")
	}
	for i, origin := range cfg.Server.CORSOrigins {
		if !reCORSOrigin.MatchString(origin) {
			add(fmt.Sprintf("server.corsOrigins[%d]", i), "must match ^https?://[^/]+$")
		}
	}

	// Upstreams validation & index building
	upstreamMap := make(map[string]*types.Upstream, len(cfg.Upstreams))
	upstreamModels := make(map[string]map[string]bool, len(cfg.Upstreams)) // upstreamID -> model id or alias -> true
	allAutoModels := make(map[string]bool)

	for i := range cfg.Upstreams {
		u := &cfg.Upstreams[i]
		p := fmt.Sprintf("upstreams[%d]", i)

		if !reID.MatchString(u.ID) {
			add(p+".id", "must match ^[a-z0-9][a-z0-9_-]{0,47}$")
		} else if u.ID == "group" || u.ID == "auto" {
			add(p+".id", fmt.Sprintf("%q is a reserved target prefix", u.ID))
		} else if _, dup := upstreamMap[u.ID]; dup {
			add(p+".id", fmt.Sprintf("duplicate upstream id %q", u.ID))
		} else {
			upstreamMap[u.ID] = u
			upstreamModels[u.ID] = make(map[string]bool)
		}

		nameLen := utf8.RuneCountInString(u.Name)
		if nameLen < 1 || nameLen > 128 {
			add(p+".name", "length must be 1..128")
		}

		switch u.AuthType {
		case types.AuthAPIKey, types.AuthOAuthCopilot, types.AuthOAuthOpenAICodex, types.AuthOAuthGemini, types.AuthCLIClaude:
		default:
			add(p+".authType", fmt.Sprintf("unsupported authType %q", u.AuthType))
		}

		if u.PresetID != "" {
			if !rePresetID.MatchString(u.PresetID) {
				add(p+".presetId", "must match ^[a-z0-9][a-z0-9_-]{0,63}$")
			}
		}

		if u.IconDataURL != "" {
			if len(u.IconDataURL) > maxIconDataURLLen {
				add(p+".iconDataUrl", fmt.Sprintf("length must be at most %d bytes", maxIconDataURLLen))
			} else if !reIconDataURL.MatchString(u.IconDataURL) {
				add(p+".iconDataUrl", "must be a valid data:image/<type>;base64,<data> URL")
			}
		}

		protoCount := validateProtocols(u.Protocols, p+".protocols", add)
		if u.AuthType == types.AuthAPIKey {
			if protoCount == 0 {
				add(p+".protocols", "api_key upstream requires at least one protocol endpoint")
			}
			if u.APIKey == "" && len(u.Accounts) == 0 {
				add(p+".apiKey", "api_key upstream requires apiKey or at least one account")
			}
		}

		switch u.AccountStrategy {
		case types.StrategySmart, types.StrategyOrder, types.StrategyRotate, types.StrategyWeight:
		default:
			add(p+".accountStrategy", fmt.Sprintf("must be one of smart, order, rotate, weight (got %q)", u.AccountStrategy))
		}

		// v0.3 Magpie-parity fields.
		if utf8.RuneCountInString(u.UserAgent) > 512 {
			add(p+".userAgent", "length must be at most 512")
		}
		switch u.AuthHeader {
		case "", "x-api-key", "bearer":
		default:
			add(p+".authHeader", fmt.Sprintf("must be empty, \"x-api-key\" or \"bearer\" (got %q)", u.AuthHeader))
		}
		if u.FirstTokenSec < 0 || u.FirstTokenSec > 600 {
			add(p+".firstTokenSec", "must be 0..600 (0 = not set)")
		}
		if u.MaxConcurrency < 0 {
			add(p+".maxConcurrency", "must be >= 0")
		}
		if u.MaxRPM < 0 {
			add(p+".maxRPM", "must be >= 0")
		}
		switch u.Category {
		case "", "vendor", "relay", "local", "remote", "custom":
		default:
			add(p+".category", fmt.Sprintf("must be one of vendor, relay, local, remote, custom (got %q)", u.Category))
		}
		if utf8.RuneCountInString(u.Note) > 200 {
			add(p+".note", "length must be at most 200")
		}
		if utf8.RuneCountInString(u.KeyHint) > 512 {
			add(p+".keyHint", "length must be at most 512")
		}
		for j, hint := range u.HeaderHints {
			if utf8.RuneCountInString(hint) > 128 {
				add(fmt.Sprintf("%s.headerHints[%d]", p, j), "length must be at most 128")
			}
		}
		validateURLField(u.Website, p+".website", add)
		validateURLField(u.KeysURL, p+".keysUrl", add)
		validatePassHeaders(u.PassHeaders, p+".passHeaders", add)
		validateHeaderNames(u.ReplyHeaders, p+".replyHeaders", add)
		validateRetryPolicy(u.RetryPolicy, p+".retryPolicy", add)
		for name, raw := range u.ExtraBody {
			if name == "" || name == "!" {
				add(p+".extraBody", "field names must be non-empty (a leading \"!\" means overwrite)")
			}
			if !json.Valid(raw) {
				add(fmt.Sprintf("%s.extraBody[%q]", p, name), "value must be valid JSON")
			}
		}

		seenModelNames := make(map[string]bool, len(u.Models)*2)
		for j, m := range u.Models {
			mp := fmt.Sprintf("%s.models[%d]", p, j)
			idLen := utf8.RuneCountInString(m.ID)
			if idLen < 1 || idLen > 256 || !reNoSpace.MatchString(m.ID) {
				add(mp+".id", "must be 1..256 non-whitespace characters")
			} else {
				if seenModelNames[m.ID] {
					add(mp+".id", fmt.Sprintf("duplicate model id or alias %q in upstream %q", m.ID, u.ID))
				}
				seenModelNames[m.ID] = true
				if upstreamModels[u.ID] != nil {
					upstreamModels[u.ID][m.ID] = true
				}
				registerAutoModelForms(allAutoModels, m.ID)
			}

			if m.Alias != "" {
				aliasLen := utf8.RuneCountInString(m.Alias)
				if aliasLen < 1 || aliasLen > 256 || !reNoSpace.MatchString(m.Alias) {
					add(mp+".alias", "must be 1..256 non-whitespace characters")
				} else {
					if seenModelNames[m.Alias] {
						add(mp+".alias", fmt.Sprintf("duplicate model id or alias %q in upstream %q", m.Alias, u.ID))
					}
					seenModelNames[m.Alias] = true
					if upstreamModels[u.ID] != nil {
						upstreamModels[u.ID][m.Alias] = true
					}
					registerAutoModelForms(allAutoModels, m.Alias)
				}
			}
			if utf8.RuneCountInString(m.Name) > 128 {
				add(mp+".name", "length must be at most 128")
			}
			if m.ContextWindow < 0 {
				add(mp+".contextWindow", "must be >= 1 when set")
			}
			if m.MaxOutputTokens < 0 {
				add(mp+".maxOutputTokens", "must be >= 1 when set")
			}
		}

		seenAccounts := make(map[string]bool, len(u.Accounts))
		for j, acc := range u.Accounts {
			ap := fmt.Sprintf("%s.accounts[%d]", p, j)
			if !reID.MatchString(acc.ID) {
				add(ap+".id", "must match ^[a-z0-9][a-z0-9_-]{0,47}$")
			} else if seenAccounts[acc.ID] {
				add(ap+".id", fmt.Sprintf("duplicate account id %q", acc.ID))
			} else {
				seenAccounts[acc.ID] = true
			}
			if utf8.RuneCountInString(acc.Label) > 128 {
				add(ap+".label", "length must be at most 128")
			}
			if acc.Weight <= 0 {
				add(ap+".weight", "must be > 0")
			}
			if acc.ExpiresAt < 0 {
				add(ap+".expiresAt", "must be >= 0")
			}
			if acc.CooldownUntil < 0 {
				add(ap+".cooldownUntil", "must be >= 0")
			}
			if acc.TokenData.CopilotExpiresAt < 0 {
				add(ap+".tokenData.copilotExpiresAt", "must be >= 0")
			}
			if acc.TokenData.Source != "" {
				switch acc.TokenData.Source {
				case types.TokenSourceDeviceCode, types.TokenSourceBrowserPKCE, types.TokenSourceLocalImport, types.TokenSourceCLI:
				default:
					add(ap+".tokenData.source", fmt.Sprintf("unsupported token source %q", acc.TokenData.Source))
				}
			}
			if acc.QuotaInfo != nil {
				if acc.QuotaInfo.ObservedAt < 0 {
					add(ap+".quotaInfo.observedAt", "must be >= 0")
				}
				for k, w := range acc.QuotaInfo.Windows {
					wp := fmt.Sprintf("%s.quotaInfo.windows[%d]", ap, k)
					if w.Name == "" {
						add(wp+".name", "must not be empty")
					}
					if w.UsedPercent < 0 || w.UsedPercent > 100 {
						add(wp+".usedPercent", "must be 0..100")
					}
					if w.ResetsAt < 0 {
						add(wp+".resetsAt", "must be >= 0")
					}
				}
			}
		}
	}

	// Groups first pass: IDs & basic fields
	groupMap := make(map[string]*types.RouteGroup, len(cfg.Groups))
	groupIndex := make(map[string]int, len(cfg.Groups))
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		p := fmt.Sprintf("groups[%d]", i)
		if !reID.MatchString(g.ID) {
			add(p+".id", "must match ^[a-z0-9][a-z0-9_-]{0,47}$")
		} else if _, dupUp := upstreamMap[g.ID]; dupUp {
			add(p+".id", fmt.Sprintf("group id %q conflicts with upstream id", g.ID))
		} else if _, dup := groupMap[g.ID]; dup {
			add(p+".id", fmt.Sprintf("duplicate group id %q", g.ID))
		} else {
			groupMap[g.ID] = g
			groupIndex[g.ID] = i
		}

		nameLen := utf8.RuneCountInString(g.Name)
		if nameLen < 1 || nameLen > 128 {
			add(p+".name", "length must be 1..128")
		}
		switch g.Strategy {
		case types.StrategyOrder, types.StrategyWeight, types.StrategyRotate, types.StrategyFast, types.StrategySmart:
		default:
			add(p+".strategy", fmt.Sprintf("unsupported strategy %q", g.Strategy))
		}
		switch g.Sticky {
		case types.StickyOff, types.StickyTurn, types.StickySession:
		default:
			add(p+".sticky", fmt.Sprintf("unsupported sticky mode %q", g.Sticky))
		}
		if g.CooldownSec < 1 {
			add(p+".cooldownSec", "must be >= 1")
		}
	}

	// Helper to validate a target reference in groups
	validateTargetRef := func(targetStr, path string) {
		if !reTargetShape.MatchString(targetStr) {
			add(path, fmt.Sprintf("invalid target syntax %q", targetStr))
			return
		}
		t, err := types.ParseTarget(targetStr)
		if err != nil {
			add(path, err.Error())
			return
		}
		switch t.Kind {
		case types.TargetGroup:
			if _, ok := groupMap[t.GroupID]; !ok {
				add(path, fmt.Sprintf("referenced group %q does not exist", t.GroupID))
			}
		case types.TargetAuto:
			if !matchesAutoCatalog(allAutoModels, t.Model) {
				add(path, fmt.Sprintf("no upstream offers model %q for %s", t.Model, targetStr))
			}
		case types.TargetUpstream:
			models, ok := upstreamModels[t.UpstreamID]
			if !ok {
				add(path, fmt.Sprintf("referenced upstream %q does not exist", t.UpstreamID))
				return
			}
			if !models[t.Model] {
				add(path, fmt.Sprintf("upstream %q does not offer model %q", t.UpstreamID, t.Model))
			}
		}
	}

	// Groups second pass: members & rules
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		p := fmt.Sprintf("groups[%d]", i)
		for j, m := range g.Members {
			mp := fmt.Sprintf("%s.members[%d]", p, j)
			validateTargetRef(m.Target, mp+".target")
			if m.Weight <= 0 {
				add(mp+".weight", "must be > 0")
			}
		}
		seenRules := make(map[string]bool, len(g.Rules))
		for j, r := range g.Rules {
			rp := fmt.Sprintf("%s.rules[%d]", p, j)
			if !reID.MatchString(r.ID) {
				add(rp+".id", "must match ^[a-z0-9][a-z0-9_-]{0,47}$")
			} else if seenRules[r.ID] {
				add(rp+".id", fmt.Sprintf("duplicate rule id %q", r.ID))
			} else {
				seenRules[r.ID] = true
			}
			switch r.Action {
			case types.RulePrefer, types.RulePause:
			default:
				add(rp+".action", fmt.Sprintf("action must be prefer or pause (got %q)", r.Action))
			}
			validateTargetRef(r.Target, rp+".target")
			validateRuleMatch(r.Match, rp+".match", add)
		}
	}

	// Group cycle & max depth check (MaxGroupDepth = 8)
	var graphReason string
	checkGroupGraph(cfg.Groups, groupMap, groupIndex, func(path, msg, reason string) {
		add(path, msg)
		if graphReason == "" {
			graphReason = reason
		}
	})

	// GatewayKeys validation
	seenKeys := make(map[string]bool, len(cfg.GatewayKeys))
	for i, k := range cfg.GatewayKeys {
		kp := fmt.Sprintf("gatewayKeys[%d]", i)
		if !reID.MatchString(k.ID) {
			add(kp+".id", "must match ^[a-z0-9][a-z0-9_-]{0,47}$")
		} else if seenKeys[k.ID] {
			add(kp+".id", fmt.Sprintf("duplicate gatewayKey id %q", k.ID))
		} else {
			seenKeys[k.ID] = true
		}

		nameLen := utf8.RuneCountInString(k.Name)
		if nameLen < 1 || nameLen > 128 {
			add(kp+".name", "length must be 1..128")
		}
		if !reKeyPrefix.MatchString(k.Prefix) {
			add(kp+".prefix", "must match ^sk-kgw-[0-9a-z]{6}$")
		}
		if !reKeyHash.MatchString(k.KeyHash) {
			add(kp+".keyHash", "must be 64 lowercase hex characters")
		}
		if !reKeyHint.MatchString(k.PlainHint) {
			add(kp+".plainHint", "must match ^[0-9a-z]{4}$")
		}
		if len(k.AllowedModels) == 0 {
			add(kp+".allowedModels", "must have at least 1 entry")
		}
		for j, am := range k.AllowedModels {
			if am != "*" && !reTargetShape.MatchString(am) {
				add(fmt.Sprintf("%s.allowedModels[%d]", kp, j), fmt.Sprintf("invalid allowed model target %q", am))
			}
		}
		if k.RPMLimit != nil && *k.RPMLimit < 1 {
			add(kp+".rpmLimit", "must be >= 1")
		}
		if k.DailyTokenLimit != nil && *k.DailyTokenLimit < 1 {
			add(kp+".dailyTokenLimit", "must be >= 1")
		}
		if k.UsedTokensToday < 0 {
			add(kp+".usedTokensToday", "must be >= 0")
		}
		if k.UsageDay != "" && !reUsageDay.MatchString(k.UsageDay) {
			add(kp+".usageDay", "must match YYYY-MM-DD")
		}
		if k.LastUsedAt < 0 {
			add(kp+".lastUsedAt", "must be >= 0")
		}
		if k.ID == types.InternalKeyID && !k.Enabled {
			add(kp+".enabled", "internal key cannot be disabled")
		}
	}

	if len(issues) == 0 {
		return nil
	}
	verr := &types.ValidationError{Issues: issues}
	if graphReason != "" {
		return &GroupGraphError{
			ValidationError: verr,
			Reason:          graphReason,
		}
	}
	return verr
}

func validateProtocols(p types.Protocols, basePath string, add func(string, string)) int {
	count := 0
	check := func(name, raw string) {
		if raw == "" {
			return
		}
		count++
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add(basePath+"."+name, "must be a valid http:// or https:// URL")
		}
	}
	check("chat", p.Chat)
	check("responses", p.Responses)
	check("anthropic", p.Anthropic)
	check("gemini", p.Gemini)
	return count
}

func validateRuleMatch(m types.RuleMatch, basePath string, add func(string, string)) {
	condCount := 0
	if m.MinTokens != 0 {
		condCount++
		if m.MinTokens < 0 {
			add(basePath+".minTokens", "must be >= 0")
		}
	}
	if m.HasImages != nil {
		condCount++
	}
	if m.Reasoning != nil {
		condCount++
	}
	if m.TimeRange != nil {
		condCount++
		if !reHHMM.MatchString(m.TimeRange.Start) {
			add(basePath+".timeRange.start", "must match HH:MM (00:00..23:59)")
		}
		if !reHHMM.MatchString(m.TimeRange.End) {
			add(basePath+".timeRange.end", "must match HH:MM (00:00..23:59)")
		}
		if m.TimeRange.TZ != "" {
			if _, err := time.LoadLocation(m.TimeRange.TZ); err != nil {
				add(basePath+".timeRange.tz", fmt.Sprintf("invalid IANA timezone %q: %v", m.TimeRange.TZ, err))
			}
		}
	}
	if len(m.DaysOfWeek) > 0 {
		condCount++
		seenDays := make(map[int]bool, len(m.DaysOfWeek))
		for i, d := range m.DaysOfWeek {
			if d < 0 || d > 6 {
				add(fmt.Sprintf("%s.daysOfWeek[%d]", basePath, i), "must be 0..6")
			} else if seenDays[d] {
				add(fmt.Sprintf("%s.daysOfWeek[%d]", basePath, i), "duplicate day of week")
			} else {
				seenDays[d] = true
			}
		}
	}
	if m.ModelPattern != "" {
		condCount++
		if utf8.RuneCountInString(m.ModelPattern) > 256 {
			add(basePath+".modelPattern", "length must be 1..256")
		}
	}
	if m.SystemRegex != "" {
		condCount++
		if _, err := regexp.Compile(m.SystemRegex); err != nil {
			add(basePath+".systemRegex", fmt.Sprintf("invalid RE2 regex: %v", err))
		}
	}
	if condCount == 0 {
		add(basePath, "must specify at least one match condition")
	}
}

// checkGroupGraph detects cycles and nesting deeper than types.MaxGroupDepth (8).
// A single non-nested group has depth 1 (root group -> leaf upstream member).
// Group1 -> Group2 -> ... -> Group8 -> Upstream has 8 group expansion layers (depth 8, allowed);
// Group1 -> ... -> Group9 -> Upstream exceeds MaxGroupDepth (depth 9, rejected with "too_deep").
func checkGroupGraph(
	groups []types.RouteGroup,
	groupMap map[string]*types.RouteGroup,
	groupIndex map[string]int,
	report func(path, msg, reason string),
) {
	for i := range groups {
		root := &groups[i]
		if root.ID == "" {
			continue
		}
		stack := map[string]bool{root.ID: true}
		var dfs func(g *types.RouteGroup, depth int, entryEdgePath string) bool
		dfs = func(g *types.RouteGroup, depth int, entryEdgePath string) bool {
			edges := collectChildGroupEdges(g, groupIndex[g.ID])
			for _, edge := range edges {
				child, ok := groupMap[edge.childID]
				if !ok {
					continue
				}
				reportPath := entryEdgePath
				if reportPath == "" {
					reportPath = edge.path
				}
				if stack[edge.childID] {
					report(reportPath, fmt.Sprintf("nested group cycle involving %q", edge.childID), "cycle")
					return false
				}
				if depth+1 > types.MaxGroupDepth {
					report(reportPath, fmt.Sprintf("nested group depth exceeds maximum of %d", types.MaxGroupDepth), "too_deep")
					return false
				}
				stack[edge.childID] = true
				okSub := dfs(child, depth+1, reportPath)
				delete(stack, edge.childID)
				if !okSub {
					return false
				}
			}
			return true
		}
		dfs(root, 1, "")
	}
}

type groupEdge struct {
	childID string
	path    string
}

func collectChildGroupEdges(g *types.RouteGroup, idx int) []groupEdge {
	var out []groupEdge
	p := fmt.Sprintf("groups[%d]", idx)
	for j, m := range g.Members {
		if strings.HasPrefix(m.Target, types.GroupTargetPrefix) {
			id := m.Target[len(types.GroupTargetPrefix):]
			if id != "" {
				out = append(out, groupEdge{
					childID: id,
					path:    fmt.Sprintf("%s.members[%d].target", p, j),
				})
			}
		}
	}
	for j, r := range g.Rules {
		if strings.HasPrefix(r.Target, types.GroupTargetPrefix) {
			id := r.Target[len(types.GroupTargetPrefix):]
			if id != "" {
				out = append(out, groupEdge{
					childID: id,
					path:    fmt.Sprintf("%s.rules[%d].target", p, j),
				})
			}
		}
	}
	return out
}

// NormalizeModelBase strips an optional vendor prefix (e.g. "deepseek/deepseek-chat" -> "deepseek-chat")
// in lowercase for cross-upstream auto/<model> matching.
func NormalizeModelBase(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 && idx+1 < len(m) {
		return m[idx+1:]
	}
	return m
}

func registerAutoModelForms(catalog map[string]bool, name string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return
	}
	catalog[lower] = true
	catalog[NormalizeModelBase(lower)] = true
}

func matchesAutoCatalog(catalog map[string]bool, requested string) bool {
	lower := strings.ToLower(strings.TrimSpace(requested))
	if lower == "" {
		return false
	}
	return catalog[lower] || catalog[NormalizeModelBase(lower)]
}

func validateURLField(raw, path string, add func(string, string)) {
	if raw == "" {
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		add(path, "must be a valid http:// or https:// URL")
	}
}

func validateHeaderNames(list []string, path string, add func(string, string)) {
	for i, name := range list {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			add(fmt.Sprintf("%s[%d]", path, i), "must not be empty")
			continue
		}
		if !reHeaderName.MatchString(trimmed) {
			add(fmt.Sprintf("%s[%d]", path, i), "must be a valid HTTP header name")
		}
	}
}

func validatePassHeaders(list []string, path string, add func(string, string)) {
	for i, name := range list {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			add(fmt.Sprintf("%s[%d]", path, i), "must not be empty")
			continue
		}
		if !reHeaderName.MatchString(trimmed) {
			add(fmt.Sprintf("%s[%d]", path, i), "must be a valid HTTP header name")
			continue
		}
		if forbiddenPassHeader(trimmed) {
			add(fmt.Sprintf("%s[%d]", path, i), fmt.Sprintf("header %q may never be relayed to an upstream", trimmed))
		}
	}
}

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

func validateRetryPolicy(rp *types.RetryPolicy, path string, add func(string, string)) {
	if rp == nil {
		return
	}
	if rp.MaxRetries < 0 {
		add(path+".maxRetries", "must be >= 0")
	}
	for i, code := range rp.RetryCodes {
		if code < 100 || code > 599 {
			add(fmt.Sprintf("%s.retryCodes[%d]", path, i), "must be a 100..599 status code")
		}
	}
	for i, code := range rp.PassCodes {
		if code < 100 || code > 599 {
			add(fmt.Sprintf("%s.passCodes[%d]", path, i), "must be a 100..599 status code")
		}
	}
}
