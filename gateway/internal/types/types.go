package types

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Fixed values of the contract.
const (
	ConfigVersion = 1

	DefaultPort        = 18425
	DefaultCooldownSec = 60
	MaxGroupDepth      = 8

	LogRingCapacity = 200
	MaxLogLimit     = 200

	// InternalKeyID is the reserved gateway key the plugin's Kettu provider authenticates with.
	InternalKeyID    = "internal"
	GatewayKeyPrefix = "sk-kgw-"

	// ProviderName is the display name of the Kettu provider the plugin registers.
	ProviderName = "Kettu Gateway"
	// LoopbackKeySetting and GatewayOriginSetting name, in the Kettu host, the plugin's secret
	// setting that holds the gateway's internal key and the url setting that lets the host accept
	// the gateway's loopback address.
	LoopbackKeySetting   = "loopbackKey"
	GatewayOriginSetting = "gatewayOrigin"

	MaxExportModels  = 500
	AnthropicVersion = "2023-06-01"
	MaxIconBytes     = 32 * 1024
)

// Redacted replaces a secret in anything the gateway sends to the plugin.
const Redacted = "***"

// ProviderID returns the id of the Kettu provider for a protocol, "kettu-gateway-<protocol>". The
// host keeps a provider under its id for good, so the id is derived from the protocol alone.
func ProviderID(protocol Protocol) string {
	return "kettu-gateway-" + string(protocol)
}

// Config is the whole gateway configuration, as stored in config.json.
type Config struct {
	Version     int          `json:"version"`
	Server      ServerConfig `json:"server"`
	Upstreams   []Upstream   `json:"upstreams"`
	Groups      []RouteGroup `json:"groups"`
	GatewayKeys []GatewayKey `json:"gatewayKeys"`
}

// ServerConfig is the HTTP listener's configuration.
type ServerConfig struct {
	Port        int      `json:"port"`
	LANEnabled  bool     `json:"lanEnabled"`
	CORSOrigins []string `json:"corsOrigins"`
}

// AuthType is how an upstream authenticates.
type AuthType string

const (
	AuthAPIKey           AuthType = "api_key"
	AuthOAuthCopilot     AuthType = "oauth_copilot"
	AuthOAuthOpenAICodex AuthType = "oauth_openai_codex"
	AuthOAuthGemini      AuthType = "oauth_gemini"
	AuthCLIClaude        AuthType = "cli_claude"
)

// Protocol is a wire protocol of a model API.
type Protocol string

const (
	ProtocolChat      Protocol = "chat"
	ProtocolResponses Protocol = "responses"
	ProtocolAnthropic Protocol = "anthropic"
	ProtocolGemini    Protocol = "gemini"
)

// Protocols maps each protocol an upstream speaks to its endpoint root, up to and including the
// version segment (https://api.openai.com/v1). An empty string means the upstream does not speak it.
type Protocols struct {
	Chat      string `json:"chat,omitempty"`
	Responses string `json:"responses,omitempty"`
	Anthropic string `json:"anthropic,omitempty"`
	Gemini    string `json:"gemini,omitempty"`
}

// IsZero says an upstream speaks no protocol of its own, which leaves the field out of the JSON.
func (p Protocols) IsZero() bool {
	return p == Protocols{}
}

// Strategy selects among several members or accounts.
type Strategy string

const (
	StrategyOrder  Strategy = "order"
	StrategyWeight Strategy = "weight"
	StrategyRotate Strategy = "rotate"
	StrategyFast   Strategy = "fast"
	StrategySmart  Strategy = "smart"
)

// StickyMode says how long a successful target is preferred for the same conversation.
type StickyMode string

const (
	StickyOff     StickyMode = "off"
	StickyTurn    StickyMode = "turn"
	StickySession StickyMode = "session"
)

// Upstream is one provider the gateway sends requests to.
type Upstream struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"`
	AuthType AuthType `json:"authType"`
	// PresetID records the preset identifier (e.g. "openai", "anthropic", "deepseek", "openrouter")
	// so the UI can render the matching built-in brand SVG icon.
	PresetID string `json:"presetId,omitempty"`
	// IconDataURL is an optional cached data URL ("data:image/...;base64,...") for custom upstreams,
	// limited to 32 KB. Preserved verbatim by Clone and Redacted.
	IconDataURL string `json:"iconDataUrl,omitempty"`
	// Protocols is required for api_key upstreams; the subscription types fall back to the
	// adapter's own endpoints when it is empty, and then it is left out of the JSON.
	Protocols    Protocols         `json:"protocols,omitzero"`
	APIKey       string            `json:"apiKey,omitempty"`
	ExtraHeaders map[string]string `json:"extraHeaders"`
	Models       []Model           `json:"models"`
	// Accounts is the credential pool. Empty for an api_key upstream that authenticates with APIKey.
	Accounts        []Account `json:"accounts"`
	AccountStrategy Strategy  `json:"accountStrategy"`

	// The fields below are the v0.3 Magpie-parity additions (docs/parity/upstreams.md §6.1). They
	// are optional metadata and request-shaping knobs: none changes the meaning of the fields above.

	// UserAgent pins the User-Agent sent upstream (max 512 chars). Precedence: a User-Agent header in
	// ExtraHeaders > UserAgent > PassUserAgent/default.
	UserAgent string `json:"userAgent,omitempty"`
	// PassUserAgent, when true, sends the client's own User-Agent upstream (Magpie Provider.PassesUserAgent).
	PassUserAgent bool `json:"passUserAgent,omitempty"`
	// PassHeaders lists client request headers to relay upstream (case-insensitive). Credential,
	// cookie, content, transport and X-Magpie-* headers are never relayed.
	PassHeaders []string `json:"passHeaders,omitempty"`
	// ReplyHeaders lists upstream response headers to relay back to the client.
	ReplyHeaders []string `json:"replyHeaders,omitempty"`
	// ExtraBody holds JSON fields merged into the request body. A key prefixed with "!" overwrites.
	ExtraBody map[string]json.RawMessage `json:"extraBody,omitempty"`
	// AuthHeader narrows the key header for a third-party Anthropic endpoint: "" (both), "x-api-key"
	// or "bearer". It has no effect on Anthropic's own host, Bedrock, Azure or subscription accounts.
	AuthHeader string `json:"authHeader,omitempty"`
	// FirstTokenSec is the "slow to start" threshold in seconds, 0 meaning not set.
	FirstTokenSec int `json:"firstTokenSec,omitempty"`
	// MaxConcurrency caps concurrent in-flight requests to this upstream (0 = unlimited).
	MaxConcurrency int `json:"maxConcurrency,omitempty"`
	// MaxRPM caps requests per minute to this upstream (0 = unlimited).
	MaxRPM int `json:"maxRPM,omitempty"`
	// RetryPolicy overrides the gateway's retry behavior for this upstream.
	RetryPolicy *RetryPolicy `json:"retryPolicy,omitempty"`
	// Note is a one-line UI description (max 200 chars).
	Note string `json:"note,omitempty"`
	// Category groups the upstream in the picker: vendor, relay, local, remote or custom.
	Category string `json:"category,omitempty"`
	// NoKey marks a local server whose key is optional.
	NoKey bool `json:"noKey,omitempty"`
	// KeyHint is the key field's placeholder for a preset.
	KeyHint string `json:"keyHint,omitempty"`
	// HeaderHints names optional request headers a vendor documents.
	HeaderHints []string `json:"headerHints,omitempty"`
	// Website is the vendor's site, used by the UI's link.
	Website string `json:"website,omitempty"`
	// KeysURL is where the vendor issues API keys.
	KeysURL string `json:"keysUrl,omitempty"`
}

// RetryPolicy overrides how the gateway retries a call to an upstream.
type RetryPolicy struct {
	MaxRetries int   `json:"maxRetries,omitempty"`
	RetryCodes []int `json:"retryCodes,omitempty"`
	// PassCodes are status codes returned to the client as-is instead of being retried or failed over.
	PassCodes []int `json:"passCodes,omitempty"`
	// RetryInPlaceOff disables retrying at the same upstream and fails over instead.
	RetryInPlaceOff bool `json:"retryInPlaceOff,omitempty"`
}

// Model is one model an upstream offers.
type Model struct {
	ID              string `json:"id"`
	Alias           string `json:"alias,omitempty"`
	Name            string `json:"name,omitempty"`
	ContextWindow   int    `json:"contextWindow,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	Reasoning       bool   `json:"reasoning,omitempty"`
}

// Account is one credential of an upstream's pool.
type Account struct {
	ID            string     `json:"id"`
	Label         string     `json:"label"`
	Enabled       bool       `json:"enabled"`
	Weight        float64    `json:"weight"`
	TokenData     TokenData  `json:"tokenData"`
	ExpiresAt     int64      `json:"expiresAt,omitempty"`
	CooldownUntil int64      `json:"cooldownUntil,omitempty"`
	QuotaInfo     *QuotaInfo `json:"quotaInfo,omitempty"`
}

// TokenSource is where an account's credential came from.
type TokenSource string

const (
	TokenSourceDeviceCode  TokenSource = "device_code"
	TokenSourceBrowserPKCE TokenSource = "browser_pkce"
	TokenSourceLocalImport TokenSource = "local_import"
	TokenSourceCLI         TokenSource = "cli"
)

// TokenData is an account's credential. Fields an auth type adds beyond the ones named here are
// kept in Extra and written back unchanged.
type TokenData struct {
	AccessToken      string                     `json:"accessToken,omitempty"`
	RefreshToken     string                     `json:"refreshToken,omitempty"`
	IDToken          string                     `json:"idToken,omitempty"`
	TokenType        string                     `json:"tokenType,omitempty"`
	Scope            string                     `json:"scope,omitempty"`
	AccountID        string                     `json:"accountId,omitempty"`
	ProjectID        string                     `json:"projectId,omitempty"`
	CopilotToken     string                     `json:"copilotToken,omitempty"`
	CopilotExpiresAt int64                      `json:"copilotExpiresAt,omitempty"`
	Source           TokenSource                `json:"source,omitempty"`
	Extra            map[string]json.RawMessage `json:"-"`
}

var tokenDataFields = []string{
	"accessToken", "refreshToken", "idToken", "tokenType", "scope", "accountId", "projectId",
	"copilotToken", "copilotExpiresAt", "source",
}

// UnmarshalJSON keeps the fields this type does not name.
func (t *TokenData) UnmarshalJSON(data []byte) error {
	type plain TokenData
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var rest map[string]json.RawMessage
	if err := json.Unmarshal(data, &rest); err != nil {
		return err
	}
	for _, name := range tokenDataFields {
		delete(rest, name)
	}
	*t = TokenData(p)
	t.Extra = nil
	if len(rest) > 0 {
		t.Extra = rest
	}
	return nil
}

// MarshalJSON writes the named fields and then the ones in Extra.
func (t TokenData) MarshalJSON() ([]byte, error) {
	type plain TokenData
	base, err := json.Marshal(plain(t))
	if err != nil || len(t.Extra) == 0 {
		return base, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(base, &all); err != nil {
		return nil, err
	}
	for name, value := range t.Extra {
		if _, named := all[name]; !named {
			all[name] = value
		}
	}
	return json.Marshal(all)
}

// QuotaInfo is what is known of an account's subscription quota.
type QuotaInfo struct {
	Plan       string        `json:"plan,omitempty"`
	Windows    []QuotaWindow `json:"windows"`
	ObservedAt int64         `json:"observedAt,omitempty"`
}

// QuotaWindow is one window of a subscription quota.
type QuotaWindow struct {
	Name        string `json:"name"`
	UsedPercent int    `json:"usedPercent"`
	ResetsAt    int64  `json:"resetsAt,omitempty"`
}

// RouteGroup is a set of targets served under the model ID "group/<id>".
type RouteGroup struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Enabled  bool       `json:"enabled"`
	Strategy Strategy   `json:"strategy"`
	Sticky   StickyMode `json:"sticky"`
	// CooldownSec is how long a member is left alone after it failed. The least value is 1, so
	// Normalize reads 0 as "not set" and makes it DefaultCooldownSec.
	CooldownSec int         `json:"cooldownSec"`
	Members     []Member    `json:"members"`
	Rules       []RouteRule `json:"rules"`
}

// Member is one target of a group: "<upstreamId>/<model>", "group/<id>" or "auto/<model>".
type Member struct {
	Target  string  `json:"target"`
	Weight  float64 `json:"weight"`
	Enabled bool    `json:"enabled"`
}

// RuleAction is what a matched rule does to its target.
type RuleAction string

const (
	RulePrefer RuleAction = "prefer"
	RulePause  RuleAction = "pause"
)

// RouteRule promotes or skips a target for the requests that match.
type RouteRule struct {
	ID      string     `json:"id"`
	Enabled bool       `json:"enabled"`
	Match   RuleMatch  `json:"match"`
	Action  RuleAction `json:"action"`
	Target  string     `json:"target"`
}

// RuleMatch is a set of conditions that all have to hold. An empty field is not a condition.
type RuleMatch struct {
	MinTokens    int        `json:"minTokens,omitempty"`
	HasImages    *bool      `json:"hasImages,omitempty"`
	Reasoning    *bool      `json:"reasoning,omitempty"`
	TimeRange    *TimeRange `json:"timeRange,omitempty"`
	DaysOfWeek   []int      `json:"daysOfWeek,omitempty"`
	ModelPattern string     `json:"modelPattern,omitempty"`
	SystemRegex  string     `json:"systemRegex,omitempty"`
}

// TimeRange is a span of the day, "HH:MM" to "HH:MM". Start after end spans midnight.
type TimeRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
	// TZ is an IANA zone name; empty means the gateway host's local zone.
	TZ string `json:"tz,omitempty"`
}

// GatewayKey is a key clients present to the gateway. The plaintext is never stored.
type GatewayKey struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Prefix is the first 13 characters of the plaintext, PlainHint its last 4.
	Prefix    string `json:"prefix"`
	KeyHash   string `json:"keyHash"`
	PlainHint string `json:"plainHint"`
	Enabled   bool   `json:"enabled"`
	// AllowedModels is "*" or targets in the form of Member.Target.
	AllowedModels   []string `json:"allowedModels"`
	RPMLimit        *int     `json:"rpmLimit,omitempty"`
	DailyTokenLimit *int64   `json:"dailyTokenLimit,omitempty"`
	UsedTokensToday int64    `json:"usedTokensToday"`
	// UsageDay is the local date UsedTokensToday belongs to; it resets when the date changes.
	UsageDay   string `json:"usageDay,omitempty"`
	LastUsedAt int64  `json:"lastUsedAt,omitempty"`
}

// Normalize fills the defaults the zero value cannot tell from "absent" and turns nil lists and
// maps into empty ones, so the config marshals in the shape the schema describes. A ConfigStore
// calls it after loading and before saving.
func (c *Config) Normalize() {
	if c == nil {
		return
	}
	c.Version = ConfigVersion
	if c.Server.Port == 0 {
		c.Server.Port = DefaultPort
	}
	c.Server.CORSOrigins = emptyStrings(c.Server.CORSOrigins)
	if c.Upstreams == nil {
		c.Upstreams = []Upstream{}
	}
	for i := range c.Upstreams {
		u := &c.Upstreams[i]
		if u.ExtraHeaders == nil {
			u.ExtraHeaders = map[string]string{}
		}
		if u.Models == nil {
			u.Models = []Model{}
		}
		if u.Accounts == nil {
			u.Accounts = []Account{}
		}
		if u.AccountStrategy == "" {
			u.AccountStrategy = StrategySmart
		}
		if u.PassHeaders == nil {
			u.PassHeaders = []string{}
		}
		if u.ReplyHeaders == nil {
			u.ReplyHeaders = []string{}
		}
		if u.HeaderHints == nil {
			u.HeaderHints = []string{}
		}
		for j := range u.Accounts {
			u.Accounts[j].normalize()
		}
	}
	if c.Groups == nil {
		c.Groups = []RouteGroup{}
	}
	for i := range c.Groups {
		g := &c.Groups[i]
		if g.Strategy == "" {
			g.Strategy = StrategyOrder
		}
		if g.Sticky == "" {
			g.Sticky = StickyOff
		}
		if g.CooldownSec == 0 {
			g.CooldownSec = DefaultCooldownSec
		}
		if g.Members == nil {
			g.Members = []Member{}
		}
		if g.Rules == nil {
			g.Rules = []RouteRule{}
		}
		for j := range g.Members {
			if g.Members[j].Weight == 0 {
				g.Members[j].Weight = 1
			}
		}
	}
	if c.GatewayKeys == nil {
		c.GatewayKeys = []GatewayKey{}
	}
	for i := range c.GatewayKeys {
		k := &c.GatewayKeys[i]
		if k.AllowedModels == nil {
			k.AllowedModels = []string{}
		}
	}
}

func (a *Account) normalize() {
	if a.Weight == 0 {
		a.Weight = 1
	}
	if a.QuotaInfo != nil && a.QuotaInfo.Windows == nil {
		a.QuotaInfo.Windows = []QuotaWindow{}
	}
}

// Clone returns a deep copy that shares nothing with the receiver.
func (c *Config) Clone() *Config {
	if c == nil {
		return nil
	}
	out := *c
	out.Server.CORSOrigins = append([]string{}, c.Server.CORSOrigins...)
	out.Upstreams = make([]Upstream, len(c.Upstreams))
	for i := range c.Upstreams {
		out.Upstreams[i] = c.Upstreams[i].Clone()
	}
	out.Groups = make([]RouteGroup, len(c.Groups))
	for i := range c.Groups {
		out.Groups[i] = c.Groups[i].Clone()
	}
	out.GatewayKeys = make([]GatewayKey, len(c.GatewayKeys))
	for i := range c.GatewayKeys {
		out.GatewayKeys[i] = c.GatewayKeys[i].Clone()
	}
	return &out
}

// Clone returns a deep copy.
func (u Upstream) Clone() Upstream {
	out := u
	out.ExtraHeaders = make(map[string]string, len(u.ExtraHeaders))
	for name, value := range u.ExtraHeaders {
		out.ExtraHeaders[name] = value
	}
	out.Models = append([]Model{}, u.Models...)
	out.Accounts = make([]Account, len(u.Accounts))
	for i := range u.Accounts {
		out.Accounts[i] = u.Accounts[i].Clone()
	}
	out.PassHeaders = append([]string{}, u.PassHeaders...)
	out.ReplyHeaders = append([]string{}, u.ReplyHeaders...)
	out.HeaderHints = append([]string{}, u.HeaderHints...)
	if u.ExtraBody != nil {
		out.ExtraBody = make(map[string]json.RawMessage, len(u.ExtraBody))
		for name, value := range u.ExtraBody {
			cp := make([]byte, len(value))
			copy(cp, value)
			out.ExtraBody[name] = json.RawMessage(cp)
		}
	}
	if u.RetryPolicy != nil {
		rp := *u.RetryPolicy
		rp.RetryCodes = append([]int{}, u.RetryPolicy.RetryCodes...)
		rp.PassCodes = append([]int{}, u.RetryPolicy.PassCodes...)
		out.RetryPolicy = &rp
	}
	return out
}

// Clone returns a deep copy.
func (a Account) Clone() Account {
	out := a
	out.TokenData = a.TokenData.Clone()
	if a.QuotaInfo != nil {
		q := *a.QuotaInfo
		q.Windows = append([]QuotaWindow{}, a.QuotaInfo.Windows...)
		out.QuotaInfo = &q
	}
	return out
}

// Clone returns a deep copy.
func (t TokenData) Clone() TokenData {
	out := t
	if t.Extra != nil {
		out.Extra = make(map[string]json.RawMessage, len(t.Extra))
		for name, value := range t.Extra {
			out.Extra[name] = value
		}
	}
	return out
}

// Clone returns a deep copy.
func (g RouteGroup) Clone() RouteGroup {
	out := g
	out.Members = append([]Member{}, g.Members...)
	out.Rules = make([]RouteRule, len(g.Rules))
	for i := range g.Rules {
		out.Rules[i] = g.Rules[i].Clone()
	}
	return out
}

// Clone returns a deep copy.
func (r RouteRule) Clone() RouteRule {
	out := r
	out.Match = r.Match.Clone()
	return out
}

// Clone returns a deep copy.
func (m RuleMatch) Clone() RuleMatch {
	out := m
	if m.HasImages != nil {
		v := *m.HasImages
		out.HasImages = &v
	}
	if m.Reasoning != nil {
		v := *m.Reasoning
		out.Reasoning = &v
	}
	if m.TimeRange != nil {
		tr := *m.TimeRange
		out.TimeRange = &tr
	}
	out.DaysOfWeek = append([]int{}, m.DaysOfWeek...)
	return out
}

// Clone returns a deep copy.
func (k GatewayKey) Clone() GatewayKey {
	out := k
	out.AllowedModels = append([]string{}, k.AllowedModels...)
	if k.RPMLimit != nil {
		v := *k.RPMLimit
		out.RPMLimit = &v
	}
	if k.DailyTokenLimit != nil {
		v := *k.DailyTokenLimit
		out.DailyTokenLimit = &v
	}
	return out
}

// Redacted returns a copy in which every secret is masked, for sending to the plugin. In
// TokenData only accountId, projectId, source, tokenType, scope and copilotExpiresAt survive; each
// token is "***" when it is set and absent when it is not, and Extra is dropped because it may
// hold secrets.
func (u Upstream) Redacted() Upstream {
	out := u.Clone()
	if out.APIKey != "" {
		out.APIKey = Redacted
	}
	for i := range out.Accounts {
		out.Accounts[i].TokenData = out.Accounts[i].TokenData.Redacted()
	}
	return out
}

// Redacted returns a copy with the credential masked.
func (t TokenData) Redacted() TokenData {
	return TokenData{
		AccessToken:      mask(t.AccessToken),
		RefreshToken:     mask(t.RefreshToken),
		IDToken:          mask(t.IDToken),
		TokenType:        t.TokenType,
		Scope:            t.Scope,
		AccountID:        t.AccountID,
		ProjectID:        t.ProjectID,
		CopilotToken:     mask(t.CopilotToken),
		CopilotExpiresAt: t.CopilotExpiresAt,
		Source:           t.Source,
	}
}

// mask returns Redacted for a secret that is set and "" for one that is not.
func mask(secret string) string {
	if secret == "" {
		return ""
	}
	return Redacted
}

// HashGatewayKey returns the lowercase hex SHA-256 of a gateway key's plaintext.
func HashGatewayKey(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// SplitGatewayKey returns the prefix and the hint stored beside the hash of a plaintext key.
func SplitGatewayKey(plain string) (prefix, hint string) {
	if len(plain) <= len(GatewayKeyPrefix)+10 {
		return plain, ""
	}
	return plain[:len(GatewayKeyPrefix)+6], plain[len(plain)-4:]
}

func emptyStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
