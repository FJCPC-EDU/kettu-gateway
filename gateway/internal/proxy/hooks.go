package proxy

import (
	"context"
	"net/http"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// Authenticator validates an incoming HTTP request's gateway key, model access, and rate/quota
// limits. It is injected by cmd/gateway/main.go (e.g. from internal/auth).
type Authenticator interface {
	// Authenticate extracts and verifies the gateway key for the given protocol and requested
	// model. On failure it should return an *AuthError (or types.ErrUnauthorized).
	Authenticate(ctx context.Context, r *http.Request, protocol types.Protocol, model string) (types.GatewayKey, error)
}

// AuthError describes an HTTP-level authentication or quota failure (401, 403, 429).
type AuthError struct {
	Status  int
	Code    string
	Message string
	Err     error
}

func (e *AuthError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return http.StatusText(e.Status)
}

func (e *AuthError) Unwrap() error { return e.Err }

// TokenAccounter records token usage against a gateway key after a request finishes.
// When nil, Pipeline falls back to updating ConfigStore directly.
type TokenAccounter func(ctx context.Context, keyID string, tokens int64, atMs int64) error

// Codec translates between an inbound wire protocol's HTTP payloads and the gateway's
// protocol-neutral types.Request / types.Response / types.StreamEvent.
// cmd/gateway/main.go injects the full implementation from internal/protocol.
type Codec interface {
	// DecodeRequest parses an HTTP request body for the given inbound protocol.
	// modelHint is non-empty for Gemini URL paths where the model lives in the path.
	// streamHint is true for Gemini :streamGenerateContent paths.
	DecodeRequest(protocol types.Protocol, body []byte, modelHint string, streamHint bool) (*types.Request, error)

	// WriteResponse writes a complete non-streaming response to w in the given protocol.
	WriteResponse(w http.ResponseWriter, protocol types.Protocol, req *types.Request, resp *types.Response) error

	// WriteStream writes streaming events from events to w (usually SSE) in the given protocol.
	// It returns after events is closed or ctx is cancelled.
	WriteStream(ctx context.Context, w http.ResponseWriter, protocol types.Protocol, req *types.Request, events <-chan types.StreamEvent) error

	// WriteError writes an error response formatted for the given inbound protocol.
	WriteError(w http.ResponseWriter, protocol types.Protocol, status int, errType, message string)
}

// PassthroughResult summarizes a completed same-protocol passthrough call.
type PassthroughResult struct {
	Status       int
	Usage        types.Usage
	FirstByteMs  int64
	BytesWritten int64
	// HeaderWritten is true once any response headers/body have been flushed to the client.
	// When false and an error is returned, the pipeline may safely fail over to the next candidate.
	HeaderWritten bool
}

// PassthroughHook is an optional fast-path hook for same-protocol HTTP upstreams.
// When CanPassthrough returns true (e.g. req.InProtocol == candidate.Protocol and standard HTTP
// api_key upstream), Passthrough streams the upstream HTTP response directly to w using a pooled
// 32 KiB buffer while sniffing usage/TTFB on the side.
// If the upstream returns a retryable status (408/429/5xx) before writing to w, the hook returns
// HeaderWritten=false and a *types.UpstreamError so the pipeline fails over cleanly.
type PassthroughHook interface {
	CanPassthrough(req *types.Request, call types.UpstreamCall) bool
	Passthrough(ctx context.Context, w http.ResponseWriter, call types.UpstreamCall, rawBody []byte) (PassthroughResult, error)
}
