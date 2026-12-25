package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/auth"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/config"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/oauth"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/protocol"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/proxy"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/router"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/rpc"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/upstream"
)

// Version is set at build time via -ldflags="-X main.Version=...".
var Version = "0.1.0"

// gatewayApp holds all wired components of a running Kettu Gateway instance.
type gatewayApp struct {
	Store       *config.Store
	Auth        *auth.Authenticator
	Logs        *obs.RingBuffer
	Stats       *obs.Stats
	OAuth       *oauth.Manager
	Adapters    types.AdapterRegistry
	Router      *router.Engine
	Pipeline    *proxy.Pipeline
	HTTPServer  *proxy.Server
	RPCServer   *rpc.Server
	EventSink   *lateEventSink
	httpClient  *http.Client
	startErr    error
	stderr      io.Writer
	shutdownOne sync.Once
}

// lateEventSink forwards EventSink notifications to an underlying sink once attached.
// It resolves the circular wiring between rpc.Server (which implements EventSink) and
// components like obs.RingBuffer, oauth.Manager, and proxy.Server that are passed into rpc.Server.
type lateEventSink struct {
	mu   sync.RWMutex
	sink types.EventSink
}

func (l *lateEventSink) Set(sink types.EventSink) {
	l.mu.Lock()
	l.sink = sink
	l.mu.Unlock()
}

func (l *lateEventSink) Emit(event string, data any) {
	l.mu.RLock()
	s := l.sink
	l.mu.RUnlock()
	if s != nil {
		s.Emit(event, data)
	}
}

// protocolCodec adapts internal/protocol functions to the proxy.Codec interface.
type protocolCodec struct{}

func (protocolCodec) DecodeRequest(proto types.Protocol, body []byte, modelHint string, streamHint bool) (*types.Request, error) {
	req, err := protocol.DecodeRequest(proto, modelHint, body)
	if err != nil {
		return nil, err
	}
	if streamHint && !req.Stream {
		req.Stream = true
	}
	return req, nil
}

func (protocolCodec) WriteResponse(w http.ResponseWriter, proto types.Protocol, _ *types.Request, resp *types.Response) error {
	return protocol.WriteClientResponse(w, proto, resp)
}

func (protocolCodec) WriteStream(ctx context.Context, w http.ResponseWriter, proto types.Protocol, req *types.Request, events <-chan types.StreamEvent) error {
	model := ""
	if req != nil {
		model = req.Model
	}
	_, err := protocol.WriteClientStream(ctx, w, proto, model, events)
	return err
}

func (protocolCodec) WriteError(w http.ResponseWriter, proto types.Protocol, status int, errType, message string) {
	protocol.WriteClientError(w, proto, status, errType, message)
}

// proxyAuthAdapter adapts *auth.Authenticator to proxy.Authenticator, supporting
// both model-request authorization (key + model whitelist + RPM/daily quota) and
// model-listing authentication (empty model string).
type proxyAuthAdapter struct {
	auth *auth.Authenticator
}

func (a proxyAuthAdapter) Authenticate(_ context.Context, r *http.Request, _ types.Protocol, model string) (types.GatewayKey, error) {
	headers := r.Header
	// Support Gemini ?key=... query parameter fallback for clients that pass the key in URL.
	if auth.ExtractKey(headers) == "" {
		if qk := r.URL.Query().Get("key"); qk != "" {
			cloned := headers.Clone()
			cloned.Set("X-Goog-Api-Key", qk)
			headers = cloned
		}
	}

	key, err := a.auth.Authenticate(headers)
	if err != nil {
		return types.GatewayKey{}, &proxy.AuthError{
			Status:  http.StatusUnauthorized,
			Code:    "authentication_error",
			Message: "invalid or missing gateway key",
			Err:     types.ErrUnauthorized,
		}
	}

	if model != "" {
		if !a.auth.AllowsModel(key, model) {
			return types.GatewayKey{}, &proxy.AuthError{
				Status:  http.StatusForbidden,
				Code:    "permission_error",
				Message: "model not allowed for this gateway key",
				Err:     auth.ErrForbidden,
			}
		}
		if err := a.auth.CheckLimits(key); err != nil {
			code := "rate_limit_error"
			if errors.Is(err, auth.ErrDailyTokenLimitExceeded) {
				code = "quota_exceeded"
			}
			return types.GatewayKey{}, &proxy.AuthError{
				Status:  http.StatusTooManyRequests,
				Code:    code,
				Message: err.Error(),
				Err:     err,
			}
		}
	}

	return key, nil
}

// newGatewayApp constructs and wires all gateway components rooted at dataDir.
func newGatewayApp(ctx context.Context, dataDir string, rpcOut, stderr io.Writer) (*gatewayApp, error) {
	if stderr == nil {
		stderr = os.Stderr
	}

	store := config.NewStore(dataDir)
	if err := store.Load(ctx); err != nil {
		return nil, fmt.Errorf("load config store: %w", err)
	}

	sink := &lateEventSink{}
	logs := obs.NewRingBuffer(sink)
	stats := obs.NewStats()

	authenticator := auth.NewAuthenticator(store)

	httpClient := &http.Client{
		Timeout: 5 * time.Minute,
	}
	oauthHTTPClient := &http.Client{
		Timeout: 30 * time.Second,
	}

	refresher := oauth.NewTokenRefresher(oauthHTTPClient, store)
	oauthMgr := oauth.NewManager(store, store, sink, oauth.WithHTTPClient(oauthHTTPClient))
	adapters := upstream.NewRegistry(httpClient, store, refresher)

	routerEngine := router.New(store, router.WithAdapters(adapters))
	passthrough := proxy.NewHTTPPassthrough(httpClient)

	pipeline := proxy.NewPipeline(proxy.PipelineDeps{
		Config:   store,
		Router:   routerEngine,
		Adapters: adapters,
		Logs:     logs,
		Stats:    stats,
		Accounter: func(ctx context.Context, keyID string, tokens int64, _ int64) error {
			return authenticator.RecordTokens(ctx, keyID, tokens)
		},
		Passthrough: passthrough,
		// First-token failover: a streaming candidate that has not produced content within the
		// resolved upstream's firstTokenSec is abandoned for the next candidate (Magpie
		// Provider.FirstToken). The timeout is resolved per decision from the leading candidate's
		// upstream; 0 (or an upstream without firstTokenSec) leaves the current behavior.
		FirstToken: func(_ *types.Request, decision *types.RouteDecision) time.Duration {
			if decision == nil || len(decision.Candidates) == 0 {
				return 0
			}
			snap := store.Snapshot()
			if snap == nil {
				return 0
			}
			want := decision.Candidates[0].UpstreamID
			for i := range snap.Upstreams {
				if snap.Upstreams[i].ID == want {
					if sec := snap.Upstreams[i].FirstTokenSec; sec > 0 {
						return time.Duration(sec) * time.Second
					}
					return 0
				}
			}
			return 0
		},
	})

	httpSrv := proxy.NewServer(proxy.ServerDeps{
		Version:  Version,
		Config:   store,
		Pipeline: pipeline,
		Auth:     proxyAuthAdapter{auth: authenticator},
		Codec:    protocolCodec{},
		Logs:     logs,
		Events:   sink,
	})

	rpcSrv := rpc.NewServer(rpc.Deps{
		Config:      store,
		InternalKey: store,
		Router:      routerEngine,
		Adapters:    adapters,
		OAuth:       oauthMgr,
		Logs:        logs,
		Stats:       stats,
		Server:      httpSrv,
		HTTPClient:  httpClient,
	}, rpcOut)

	sink.Set(rpcSrv)

	return &gatewayApp{
		Store:      store,
		Auth:       authenticator,
		Logs:       logs,
		Stats:      stats,
		OAuth:      oauthMgr,
		Adapters:   adapters,
		Router:     routerEngine,
		Pipeline:   pipeline,
		HTTPServer: httpSrv,
		RPCServer:  rpcSrv,
		EventSink:  sink,
		httpClient: httpClient,
		stderr:     stderr,
	}, nil
}

// Start starts the HTTP data-plane server and emits the initial event.gateway.state notification.
// If the configured port is busy, the error is logged clearly to stderr so the control plane
// stays alive and can switch ports via gateway.updateServer.
func (a *gatewayApp) Start(ctx context.Context) {
	if err := a.HTTPServer.Start(ctx); err != nil {
		a.startErr = err
		_, _ = fmt.Fprintln(a.stderr, "[kettu-gateway] failed to start HTTP server:", err, "(control plane remains active; call gateway.updateServer to switch port)")
	}
	a.emitInitialState()
}

func (a *gatewayApp) emitInitialState() {
	state := a.HTTPServer.Status()
	models := proxy.ExposedModelIDs(a.Store.Snapshot())
	a.RPCServer.Emit(types.EventGatewayState, types.StateEvent{
		GatewayState: state,
		ModelCount:   len(models),
		Models:       models,
	})
}

// Shutdown gracefully closes the HTTP server and any active OAuth callback listeners.
func (a *gatewayApp) Shutdown(ctx context.Context) {
	a.shutdownOne.Do(func() {
		a.OAuth.Close()
		if err := a.HTTPServer.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_, _ = fmt.Fprintln(a.stderr, "[kettu-gateway] HTTP shutdown error:", err)
		}
		if a.httpClient != nil {
			a.httpClient.CloseIdleConnections()
		}
	})
}

func run(ctx context.Context, dataDir string, stdin io.Reader, stdout, stderr io.Writer) int {
	app, err := newGatewayApp(ctx, dataDir, stdout, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "[kettu-gateway] initialization failed:", err)
		return 1
	}

	app.Start(ctx)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		app.Shutdown(shutCtx)
	}()

	if err := app.RPCServer.Serve(ctx, stdin); err != nil && !errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(stderr, "[kettu-gateway] RPC serve error:", err)
		return 1
	}
	return 0
}

func main() {
	dataDir := flag.String("data", ".", "directory for config.json and internal.key")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(run(ctx, *dataDir, os.Stdin, os.Stdout, os.Stderr))
}
