package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// JSON-RPC 2.0 error codes used by the gateway.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32000
	CodeConflict       = -32001
	CodeNotFound       = -32002
	CodeUpstream       = -32003
	CodeOAuth          = -32004
)

// Errors a caller can test for with errors.Is. The control plane maps them to the codes above.
var (
	// ErrNotFound: an id names nothing.
	ErrNotFound = errors.New("not found")
	// ErrConflict: the change would break something else, or a port is taken.
	ErrConflict = errors.New("conflict")
	// ErrNoRoute: no candidate is left for the request.
	ErrNoRoute = errors.New("no route")
	// ErrUnsupported: no implementation for the requested kind.
	ErrUnsupported = errors.New("unsupported")
	// ErrUnauthorized: the request carried no usable gateway key.
	ErrUnauthorized = errors.New("unauthorized")
)

// Reasons of an OAuthError.
const (
	OAuthReasonExpired            = "expired"
	OAuthReasonDenied             = "denied"
	OAuthReasonCancelled          = "cancelled"
	OAuthReasonStateMismatch      = "state_mismatch"
	OAuthReasonPortBusy           = "port_busy"
	OAuthReasonNoLocalCredentials = "no_local_credentials"
	OAuthReasonUpstream           = "upstream"
)

// Issue is one problem found in a request's parameters. Path names the field, such as
// "members[0].target".
type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationError lists everything wrong with the parameters; nothing was changed.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Issues))
	for i, issue := range e.Issues {
		parts[i] = issue.Path + ": " + issue.Message
	}
	return "invalid: " + strings.Join(parts, "; ")
}

// UpstreamError is an upstream's refusal or failure. Status is its HTTP status, 0 when there was
// no response; Body is a redacted excerpt of what it said.
type UpstreamError struct {
	UpstreamID string
	AccountID  string
	Status     int
	Body       string
	Err        error
}

func (e *UpstreamError) Error() string {
	what := fmt.Sprintf("upstream %s answered %d", e.UpstreamID, e.Status)
	if e.Body != "" {
		what += ": " + e.Body
	}
	if e.Err != nil {
		what += ": " + e.Err.Error()
	}
	return what
}

func (e *UpstreamError) Unwrap() error { return e.Err }

// Retryable says whether the failure is about the upstream rather than about the request: there
// was no response, it timed out, it rate limited the request or it failed on its side. Any other
// 4xx is about the request or the credential and is not retryable.
func (e *UpstreamError) Retryable() bool {
	if e.Status == 0 || e.Status == 408 || e.Status == 429 || e.Status >= 500 {
		return true
	}
	return false
}

// OAuthError is a failed login flow. Reason is one of the OAuthReason* constants.
type OAuthError struct {
	Reason  string
	Message string
}

func (e *OAuthError) Error() string {
	if e.Message == "" {
		return "oauth: " + e.Reason
	}
	return "oauth: " + e.Reason + ": " + e.Message
}

// RPCRequest is a request line on the gateway's standard input. ID is null for a notification.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse is a response line on the gateway's standard output. Exactly one of Result and
// Error is set.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is the error member of a response.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// RPCNotification is an event line on the gateway's standard output.
type RPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// Names of the events the gateway pushes.
const (
	EventGatewayState  = "event.gateway.state"
	EventLogEntry      = "event.log.entry"
	EventOAuthFinished = "event.oauth.completed"
)

// TargetKind is what a target names.
type TargetKind string

const (
	TargetUpstream TargetKind = "upstream"
	TargetGroup    TargetKind = "group"
	TargetAuto     TargetKind = "auto"
)

// Reserved upstream ids: they are the prefixes of the two other target forms.
const (
	GroupTargetPrefix = "group/"
	AutoTargetPrefix  = "auto/"
)

// Target is a parsed routing target. Upstream targets name the upstream and the model as the
// upstream calls it (an alias is already resolved); the other kinds name a group or a model.
type Target struct {
	Kind       TargetKind `json:"kind"`
	UpstreamID string     `json:"upstreamId,omitempty"`
	Model      string     `json:"model,omitempty"`
	GroupID    string     `json:"groupId,omitempty"`
}

// ParseTarget splits a target string. A group or auto target without its name is an error.
func ParseTarget(s string) (Target, error) {
	switch {
	case strings.HasPrefix(s, GroupTargetPrefix):
		id := s[len(GroupTargetPrefix):]
		if id == "" {
			return Target{}, fmt.Errorf("target %q names no group: %w", s, ErrInvalidTarget)
		}
		return Target{Kind: TargetGroup, GroupID: id}, nil
	case strings.HasPrefix(s, AutoTargetPrefix):
		model := s[len(AutoTargetPrefix):]
		if model == "" {
			return Target{}, fmt.Errorf("target %q names no model: %w", s, ErrInvalidTarget)
		}
		return Target{Kind: TargetAuto, Model: model}, nil
	}
	upstreamID, model, found := strings.Cut(s, "/")
	if !found || upstreamID == "" || model == "" {
		return Target{}, fmt.Errorf("target %q is not <upstreamId>/<model>: %w", s, ErrInvalidTarget)
	}
	return Target{Kind: TargetUpstream, UpstreamID: upstreamID, Model: model}, nil
}

// ErrInvalidTarget marks a target string that is not one of the three forms.
var ErrInvalidTarget = errors.New("invalid target")

// String returns the target's text form.
func (t Target) String() string {
	switch t.Kind {
	case TargetGroup:
		return GroupTargetPrefix + t.GroupID
	case TargetAuto:
		return AutoTargetPrefix + t.Model
	default:
		return t.UpstreamID + "/" + t.Model
	}
}

// Candidate is one target to try, with the account and protocol chosen for it.
type Candidate struct {
	Target     string   `json:"target"`
	UpstreamID string   `json:"upstreamId"`
	Model      string   `json:"model"`
	AccountID  string   `json:"accountId,omitempty"`
	Protocol   Protocol `json:"protocol"`
	Weight     float64  `json:"weight"`
	Reason     string   `json:"reason,omitempty"`
}

// RouteDecision is how a request was routed: the candidates in the order to try them and what
// put them in that order.
type RouteDecision struct {
	// Model is what the client asked for; Resolved is what it was resolved to, such as
	// "group/main" or "<upstreamId>/<model>".
	Model      string      `json:"model"`
	Resolved   string      `json:"resolved"`
	GroupID    string      `json:"groupId,omitempty"`
	Strategy   Strategy    `json:"strategy,omitempty"`
	Candidates []Candidate `json:"candidates"`
	// Rules lists the ids of the rules that matched, in the order they were applied.
	Rules []string `json:"rules"`
	// Sticky is set when a remembered target was preferred.
	Sticky bool `json:"sticky"`
	// Reason explains the outcome when there are no candidates.
	Reason string `json:"reason,omitempty"`
	// Attempts lists what became of the candidates this request tried, in order.
	Attempts []Attempt `json:"attempts,omitempty"`
}

// AttemptOutcome is what became of one attempt.
type AttemptOutcome string

const (
	OutcomeOK       AttemptOutcome = "ok"
	OutcomeCooldown AttemptOutcome = "cooldown"
	OutcomeFailover AttemptOutcome = "failover"
	OutcomeSkipped  AttemptOutcome = "skipped"
)

// Attempt is the record of one call to one upstream for one request. Status is the upstream's
// HTTP status, 0 when there was none.
type Attempt struct {
	RequestID  string         `json:"requestId,omitempty"`
	Target     string         `json:"target"`
	UpstreamID string         `json:"upstreamId,omitempty"`
	AccountID  string         `json:"accountId,omitempty"`
	Protocol   Protocol       `json:"protocol,omitempty"`
	Status     int            `json:"status"`
	LatencyMs  int64          `json:"latencyMs"`
	Tokens     Usage          `json:"tokens"`
	Error      string         `json:"error,omitempty"`
	Outcome    AttemptOutcome `json:"outcome"`
	At         int64          `json:"at"`
}

// MemberState is what the router remembers about one member of a group.
type MemberState struct {
	CooldownUntil int64  `json:"cooldownUntil"`
	LastLatencyMs int64  `json:"lastLatencyMs"`
	LastError     string `json:"lastError"`
	Healthy       bool   `json:"healthy"`
}

// GroupState is the runtime state of one group.
type GroupState struct {
	MemberStates map[string]MemberState `json:"memberStates"`
}

// LogLevel is the severity of a log entry.
type LogLevel string

const (
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

// LogKind is what a log entry is about.
type LogKind string

const (
	LogRoute    LogKind = "route"
	LogConvert  LogKind = "convert"
	LogFailover LogKind = "failover"
	LogAuth     LogKind = "auth"
	LogOAuth    LogKind = "oauth"
	LogSystem   LogKind = "system"
)

// LogEntry is one line of the gateway's in-memory log. It never holds a credential, and Message
// and the errors of its attempts are redacted excerpts of at most 500 characters.
type LogEntry struct {
	ID          string         `json:"id"`
	TS          int64          `json:"ts"`
	Level       LogLevel       `json:"level"`
	Kind        LogKind        `json:"kind"`
	RequestID   string         `json:"requestId,omitempty"`
	Model       string         `json:"model,omitempty"`
	InProtocol  Protocol       `json:"inProtocol,omitempty"`
	OutProtocol Protocol       `json:"outProtocol,omitempty"`
	Decision    *RouteDecision `json:"decision,omitempty"`
	LatencyMs   int64          `json:"latencyMs,omitempty"`
	Tokens      *Usage         `json:"tokens,omitempty"`
	Message     string         `json:"message"`
}

// GatewayState is the state of the HTTP server.
type GatewayState struct {
	Running    bool   `json:"running"`
	Version    string `json:"version"`
	StartedAt  int64  `json:"startedAt"`
	Port       int    `json:"port"`
	LANEnabled bool   `json:"lanEnabled"`
	// ListenHost is 127.0.0.1, or 0.0.0.0 when LANEnabled.
	ListenHost string `json:"listenHost"`
	// LANAddresses are this computer's addresses on the local networks, without the loopback.
	LANAddresses   []string `json:"lanAddresses"`
	BaseURL        string   `json:"baseUrl"`
	CORSOrigins    []string `json:"corsOrigins"`
	ActiveRequests int      `json:"activeRequests"`
	UptimeSec      int64    `json:"uptimeSec"`
}

// StateEvent is the payload of EventGatewayState: the server's state plus the model catalogue.
type StateEvent struct {
	GatewayState
	ModelCount int      `json:"modelCount"`
	Models     []string `json:"models"`
}

// OAuthFlowKind is how a login flow runs.
type OAuthFlowKind string

const (
	FlowDeviceCode  OAuthFlowKind = "device_code"
	FlowBrowserPKCE OAuthFlowKind = "browser_pkce"
	FlowLocalImport OAuthFlowKind = "local_import"
)

// OAuthFlowState is where a login flow stands.
type OAuthFlowState string

const (
	FlowPending   OAuthFlowState = "pending"
	FlowCompleted OAuthFlowState = "completed"
	FlowFailed    OAuthFlowState = "failed"
	FlowExpired   OAuthFlowState = "expired"
)

// OAuthStartParams begins a login flow. When Path is set the flow imports that credential file;
// otherwise the flow is the one of AuthType.
type OAuthStartParams struct {
	UpstreamID string   `json:"upstreamId"`
	AuthType   AuthType `json:"authType,omitempty"`
	AccountID  string   `json:"accountId,omitempty"`
	Label      string   `json:"label,omitempty"`
	// Path is the credential file of oauth.discoverLocal, for a local import.
	Path string `json:"path,omitempty"`
	// ProjectID is the Cloud Project of an oauth_gemini account.
	ProjectID string `json:"projectId,omitempty"`
}

// OAuthStartResult tells the user what to do next. VerificationURI and UserCode come with a
// device flow, AuthURL with a browser flow; ExpiresIn and Interval are in seconds.
type OAuthStartResult struct {
	FlowID          string        `json:"flowId"`
	Kind            OAuthFlowKind `json:"kind"`
	AuthURL         string        `json:"authUrl,omitempty"`
	VerificationURI string        `json:"verificationUri,omitempty"`
	UserCode        string        `json:"userCode,omitempty"`
	ExpiresIn       int           `json:"expiresIn"`
	Interval        int           `json:"interval"`
}

// OAuthPollResult is the state of one flow. A finished flow keeps reporting its final state.
type OAuthPollResult struct {
	FlowID          string         `json:"flowId"`
	Kind            OAuthFlowKind  `json:"kind"`
	UpstreamID      string         `json:"upstreamId"`
	State           OAuthFlowState `json:"state"`
	StartedAt       int64          `json:"startedAt"`
	AuthURL         string         `json:"authUrl,omitempty"`
	VerificationURI string         `json:"verificationUri,omitempty"`
	UserCode        string         `json:"userCode,omitempty"`
	ExpiresIn       int            `json:"expiresIn,omitempty"`
	Interval        int            `json:"interval,omitempty"`
	AccountID       string         `json:"accountId,omitempty"`
	Account         *Account       `json:"account,omitempty"`
	Reason          string         `json:"reason,omitempty"`
	Message         string         `json:"message,omitempty"`
}

// OAuthFlowSummary is one unfinished flow, for listing.
type OAuthFlowSummary struct {
	FlowID     string         `json:"flowId"`
	Kind       OAuthFlowKind  `json:"kind"`
	UpstreamID string         `json:"upstreamId"`
	State      OAuthFlowState `json:"state"`
	StartedAt  int64          `json:"startedAt"`
	ExpiresIn  int            `json:"expiresIn"`
}

// OAuthStatusResult is the outcome of oauth.status.
type OAuthStatusResult struct {
	Flows []OAuthFlowSummary `json:"flows"`
}

// CancelledResult is the outcome of oauth.cancel.
type CancelledResult struct {
	Cancelled bool `json:"cancelled"`
}

// OAuthFinishedEvent is the payload of EventOAuthFinished.
type OAuthFinishedEvent struct {
	FlowID     string         `json:"flowId"`
	UpstreamID string         `json:"upstreamId"`
	AccountID  string         `json:"accountId,omitempty"`
	State      OAuthFlowState `json:"state"`
	Reason     string         `json:"reason,omitempty"`
	Message    string         `json:"message,omitempty"`
}

// LocalCredential is a credential file of a CLI logged in on this computer, described without
// its secret.
type LocalCredential struct {
	AuthType   AuthType `json:"authType"`
	Path       string   `json:"path"`
	Label      string   `json:"label"`
	Plan       string   `json:"plan,omitempty"`
	ExpiresAt  int64    `json:"expiresAt,omitempty"`
	Importable bool     `json:"importable"`
	Reason     string   `json:"reason,omitempty"`
}

// DiscoverLocalResult is the outcome of oauth.discoverLocal.
type DiscoverLocalResult struct {
	Found []LocalCredential `json:"found"`
}

// UpstreamTestResult is the outcome of upstreams.test.
type UpstreamTestResult struct {
	OK        bool     `json:"ok"`
	LatencyMs int64    `json:"latencyMs"`
	Protocol  Protocol `json:"protocol"`
	AccountID string   `json:"accountId,omitempty"`
	Model     string   `json:"model"`
	Status    int      `json:"status"`
	Detail    string   `json:"detail"`
}

// SaveUpstreamResult is the outcome of upstreams.save; Upstream is redacted.
type SaveUpstreamResult struct {
	Upstream Upstream `json:"upstream"`
	Created  bool     `json:"created"`
}

// UpstreamListResult is the outcome of upstreams.list; every upstream is redacted.
type UpstreamListResult struct {
	Upstreams []Upstream `json:"upstreams"`
}

// DeletedResult is the outcome of upstreams.delete and groups.delete.
type DeletedResult struct {
	Deleted bool `json:"deleted"`
}

// FetchModelsResult is the outcome of upstreams.fetchModels.
type FetchModelsResult struct {
	Models []Model `json:"models"`
	Source string  `json:"source"`
}

// FetchIconParams is the request for upstreams.fetchIcon.
type FetchIconParams struct {
	URL string `json:"url"`
}

// FetchIconResult is the outcome of upstreams.fetchIcon.
type FetchIconResult struct {
	OK          bool   `json:"ok"`
	IconDataURL string `json:"iconDataUrl,omitempty"`
	SourceURL   string `json:"sourceUrl,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// Sources of upstreams.fetchModels.
const (
	ModelsFromUpstream = "upstream"
	ModelsFromBuiltin  = "builtin"
)

// GroupListResult is the outcome of groups.list.
type GroupListResult struct {
	Groups []RouteGroup          `json:"groups"`
	States map[string]GroupState `json:"states"`
}

// SaveGroupResult is the outcome of groups.save.
type SaveGroupResult struct {
	Group   RouteGroup `json:"group"`
	Created bool       `json:"created"`
}

// CreateKeyResult is the outcome of keys.create. Key is the plaintext and this is the only time
// it is returned; GatewayKey is the stored record, which holds only its hash.
type CreateKeyResult struct {
	Key        string     `json:"key"`
	GatewayKey GatewayKey `json:"gatewayKey"`
}

// KeyListResult is the outcome of keys.list.
type KeyListResult struct {
	Keys []GatewayKey `json:"keys"`
}

// KeyResult is the outcome of keys.update.
type KeyResult struct {
	Key GatewayKey `json:"key"`
}

// RevokedResult is the outcome of keys.revoke.
type RevokedResult struct {
	Revoked bool `json:"revoked"`
}

// LogsResult is the outcome of logs.recent, newest first.
type LogsResult struct {
	Entries []LogEntry `json:"entries"`
}

// Windows of stats.summary.
const (
	StatsWindowHour = "hour"
	StatsWindowDay  = "day"
	StatsWindowAll  = "all"
)

// StatSample is one finished request.
type StatSample struct {
	At         int64
	Model      string
	UpstreamID string
	KeyID      string
	LatencyMs  int64
	Failed     bool
	Usage      Usage
}

// ModelStat totals the requests of one model.
type ModelStat struct {
	Model       string `json:"model"`
	Requests    int    `json:"requests"`
	Errors      int    `json:"errors"`
	TotalTokens int64  `json:"totalTokens"`
}

// UpstreamStat totals the requests of one upstream.
type UpstreamStat struct {
	UpstreamID   string `json:"upstreamId"`
	Requests     int    `json:"requests"`
	Errors       int    `json:"errors"`
	AvgLatencyMs int64  `json:"avgLatencyMs"`
}

// KeyStat totals the requests of one gateway key.
type KeyStat struct {
	KeyID       string `json:"keyId"`
	Requests    int    `json:"requests"`
	TotalTokens int64  `json:"totalTokens"`
}

// StatsSummary is the outcome of stats.summary. The By* lists are sorted by their key.
type StatsSummary struct {
	Window       string         `json:"window"`
	Requests     int            `json:"requests"`
	Errors       int            `json:"errors"`
	InputTokens  int64          `json:"inputTokens"`
	OutputTokens int64          `json:"outputTokens"`
	AvgLatencyMs int64          `json:"avgLatencyMs"`
	ByModel      []ModelStat    `json:"byModel"`
	ByUpstream   []UpstreamStat `json:"byUpstream"`
	ByKey        []KeyStat      `json:"byKey"`
}

// ProviderModel is a model as Kettu's provider registration takes it.
type ProviderModel struct {
	ID              string `json:"id"`
	Name            string `json:"name,omitempty"`
	ContextWindow   int    `json:"contextWindow,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	Reasoning       bool   `json:"reasoning,omitempty"`
}

// ProviderRegistration is what providers.register takes. KeySetting names the plugin's secret
// setting that holds the gateway's internal key.
type ProviderRegistration struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Protocol   Protocol        `json:"protocol"`
	BaseURL    string          `json:"baseUrl"`
	Models     []ProviderModel `json:"models"`
	KeySetting string          `json:"keySetting"`
	Auth       string          `json:"auth"`
}

// ExportInfo is the outcome of kettu.exportInfo. LoopbackKey is the internal key's plaintext and
// the import links carry it: all are secrets.
type ExportInfo struct {
	Provider    ProviderRegistration `json:"provider"`
	LoopbackKey string               `json:"loopbackKey"`
	ImportLinks map[Protocol]string  `json:"importLinks"`
	LANUrls     []string             `json:"lanUrls"`
}
