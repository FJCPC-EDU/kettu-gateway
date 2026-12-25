package types

import (
	"context"
	"fmt"
	"net/http"
)

// The interfaces in this file are the seams between the gateway's packages: each has one
// implementation and one or more consumers, and every implementation is safe for concurrent use.
// A package depends on the interface named here, never on the package that implements it.

// ConfigStore owns the configuration: it loads it at start, hands out snapshots and replaces it
// as a whole.
type ConfigStore interface {
	// Load reads the configuration from disk, creating a default one when there is none. It is
	// called once, before anything else uses the store.
	Load(ctx context.Context) error
	// Snapshot returns the current configuration. The caller must not modify it.
	Snapshot() *Config
	// Update lets change edit a copy of the current configuration and makes the result current.
	// The result is validated first: a *ValidationError means nothing changed. An error returned
	// by change is passed through unchanged, and nothing changes either.
	Update(ctx context.Context, change func(*Config) error) error
}

// InternalKeyStore keeps the plaintext of the gateway key with ID InternalKeyID, which
// kettu.exportInfo hands to the plugin. It is the only place that plaintext is kept; the
// configuration holds the key's hash.
type InternalKeyStore interface {
	// InternalKey returns the key, creating it on first use. The same value is returned for the
	// life of the data directory.
	InternalKey(ctx context.Context) (string, error)
}

// Router turns a request into the candidates to try, in order, and remembers how each one fared.
type Router interface {
	// Route resolves the requested model and returns the candidates in the order to try them;
	// the first is the one to use. tried lists the targets already attempted for this request
	// and they are left out. It calls no upstream. It returns ErrNoRoute when nothing is left.
	Route(ctx context.Context, req *Request, tried []string) (*RouteDecision, error)
	// Report records the outcome of an attempt, which moves cooldowns and the health and latency
	// figures later decisions are based on.
	Report(attempt Attempt)
	// MemberStates returns the runtime state of a group's members, by target. Members without a
	// recorded state are left out.
	MemberStates(groupID string) map[string]MemberState
}

// UpstreamAdapter talks to upstreams of one authentication type.
//
// An adapter is stateless between calls: everything it needs about the upstream is passed in, and
// the credential it uses is the one in the Account it is given. When it renews a credential it
// calls CredentialWriter.WriteCredential, which is the only way a credential changes.
type UpstreamAdapter interface {
	// AuthType is the type of upstream this adapter serves.
	AuthType() AuthType
	// Send sends the request and waits for the whole answer. A failure of the upstream is an
	// *UpstreamError; a failure to reach it wraps the transport's error.
	Send(ctx context.Context, call UpstreamCall) (*Response, error)
	// Stream sends the request and reports the answer as it comes. It closes events before it
	// returns, also when it returns an error.
	Stream(ctx context.Context, call UpstreamCall, events chan<- StreamEvent) error
	// FetchModels asks the upstream which models it offers. A nil account means the upstream's
	// own API key.
	FetchModels(ctx context.Context, upstream Upstream, account *Account) ([]Model, error)
	// Protocols returns the protocols the upstream can be called with, most preferred first, and
	// the endpoint of each. An upstream's own Protocols field overrides the adapter's endpoints.
	Protocols(upstream Upstream) []ProtocolEndpoint
}

// UpstreamCall is one call to one upstream: which upstream, which account, which protocol and
// model, and the request to send. Target is the request's target, for logging.
type UpstreamCall struct {
	Target   Target   `json:"target"`
	Upstream Upstream `json:"upstream"`
	// Account is the credential to use; nil means the upstream's own API key.
	Account *Account `json:"account,omitempty"`
	// Protocol is the protocol to speak, one of UpstreamAdapter.Protocols.
	Protocol Protocol `json:"protocol"`
	// Model is the model as the upstream calls it.
	Model   string   `json:"model"`
	Request *Request `json:"request"`
	// ClientHeaders are the inbound client's request headers, when the server has them. An adapter
	// uses them for PassUserAgent and PassHeaders; a nil value simply means nothing to relay.
	ClientHeaders http.Header `json:"-"`
}

// ProtocolEndpoint is a protocol an upstream can be called with and the address to call.
type ProtocolEndpoint struct {
	Protocol Protocol `json:"protocol"`
	BaseURL  string   `json:"baseUrl"`
}

// CredentialWriter stores a renewed credential. It is called by adapters when a token is
// refreshed or exchanged, and by the OAuth manager when a login finishes.
type CredentialWriter interface {
	// WriteCredential replaces the account's TokenData and ExpiresAt and stores the config.
	// It returns the stored account. It returns ErrNotFound when the upstream or account is gone.
	WriteCredential(ctx context.Context, upstreamID, accountID string, token TokenData, expiresAt int64) (Account, error)
}

// AdapterRegistry holds one adapter per authentication type.
type AdapterRegistry map[AuthType]UpstreamAdapter

// For returns the adapter that serves the upstream.
func (r AdapterRegistry) For(upstream Upstream) (UpstreamAdapter, error) {
	adapter, ok := r[upstream.AuthType]
	if !ok {
		return nil, fmt.Errorf("no adapter for auth type %q: %w", upstream.AuthType, ErrUnsupported)
	}
	return adapter, nil
}

// Pipeline executes a model request: it routes the request, calls the chosen upstream, moves on
// to the next candidate when one fails, and records what happened: a LogEntry and a StatSample
// for every request, and the tokens it used against its key through the ConfigStore.
type Pipeline interface {
	// Complete answers the request in full.
	Complete(ctx context.Context, req *Request, key GatewayKey) (*Response, error)
	// Stream answers the request as it comes. It closes events before it returns, also when it
	// returns an error.
	Stream(ctx context.Context, req *Request, key GatewayKey, events chan<- StreamEvent) error
}

// OAuthManager runs the subscription login flows and writes the accounts they produce into the
// configuration.
type OAuthManager interface {
	// Start begins a flow. When params.Path is set the flow imports that credential file;
	// otherwise the flow is the one of the authentication type.
	Start(ctx context.Context, params OAuthStartParams) (*OAuthStartResult, error)
	// Poll returns the state of a flow. A finished flow keeps reporting its final state.
	Poll(ctx context.Context, flowID string) (*OAuthPollResult, error)
	// Status lists unfinished flows (or the single flow named by flowID, even after it finished).
	Status(ctx context.Context, flowID string) ([]OAuthFlowSummary, error)
	// Cancel ends a flow and discards it. An unknown flow is not an error.
	Cancel(ctx context.Context, flowID string) error
	// DiscoverLocal lists the credentials of the CLIs logged in on this computer, without
	// reading their secrets.
	DiscoverLocal(ctx context.Context) ([]LocalCredential, error)
}

// LogBuffer keeps the most recent log entries in memory.
type LogBuffer interface {
	// Append adds an entry, dropping the oldest when the buffer is full.
	Append(entry LogEntry)
	// Recent returns up to limit entries, newest first.
	Recent(limit int) []LogEntry
}

// StatsRecorder takes a sample of every finished request.
type StatsRecorder interface {
	Record(sample StatSample)
}

// StatsReader summarizes the samples of a window: StatsWindowHour, StatsWindowDay or
// StatsWindowAll.
type StatsReader interface {
	Summary(window string) StatsSummary
}

// EventSink pushes events to the plugin. event is one of the Event* constants; data is the
// event's payload, which must be JSON.
type EventSink interface {
	Emit(event string, data any)
}

// ServerControl is the HTTP server as the control plane sees it.
type ServerControl interface {
	// Status returns the server's current state.
	Status() GatewayState
	// UpdateServer applies the given settings and returns the new state. On error nothing
	// changed.
	UpdateServer(ctx context.Context, params UpdateServerParams) (GatewayState, error)
}

// UpdateServerParams are the server settings to change. A nil field is left as it is.
type UpdateServerParams struct {
	Port        *int      `json:"port,omitempty"`
	LANEnabled  *bool     `json:"lanEnabled,omitempty"`
	CORSOrigins *[]string `json:"corsOrigins,omitempty"`
}
