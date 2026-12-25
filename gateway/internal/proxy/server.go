package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

const maxRequestBodyBytes = 32 * 1024 * 1024 // 32 MiB

// ServerDeps configures the HTTP data-plane server.
type ServerDeps struct {
	Version  string
	Config   types.ConfigStore
	Pipeline types.Pipeline
	Auth     Authenticator
	Codec    Codec
	Logs     types.LogBuffer
	Events   types.EventSink
	Now      func() time.Time
}

// Server is the hot-swappable HTTP data-plane server implementing types.ServerControl.
type Server struct {
	version  string
	cfg      types.ConfigStore
	pipeline types.Pipeline
	auth     Authenticator
	codec    Codec
	logs     types.LogBuffer
	events   types.EventSink
	now      func() time.Time

	startedAt time.Time
	active    atomic.Int64

	mu         sync.RWMutex
	running    bool
	httpServer *http.Server
	listener   net.Listener
	port       int
	lanEnabled bool
	cors       []string
}

// NewServer constructs a Server. Call Start to bind and begin serving.
func NewServer(deps ServerDeps) *Server {
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	codec := deps.Codec
	if codec == nil {
		codec = DefaultCodec{}
	}
	version := deps.Version
	if version == "" {
		version = "0.1.0"
	}
	s := &Server{
		version:   version,
		cfg:       deps.Config,
		pipeline:  deps.Pipeline,
		auth:      deps.Auth,
		codec:     codec,
		logs:      deps.Logs,
		events:    deps.Events,
		now:       nowFn,
		startedAt: nowFn(),
	}
	if deps.Config != nil {
		if snap := deps.Config.Snapshot(); snap != nil {
			s.port = snap.Server.Port
			s.lanEnabled = snap.Server.LANEnabled
			s.cors = append([]string{}, snap.Server.CORSOrigins...)
		}
	}
	if s.port == 0 {
		s.port = types.DefaultPort
	}
	return s
}

// Handler returns the root HTTP handler (useful for httptest without binding a port).
func (s *Server) Handler() http.Handler {
	return s.withRecovery(s.withCORS(http.HandlerFunc(s.route)))
}

// Start binds the configured address and starts serving HTTP requests in a background goroutine.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return nil
	}
	if s.cfg != nil {
		if snap := s.cfg.Snapshot(); snap != nil {
			s.port = snap.Server.Port
			s.lanEnabled = snap.Server.LANEnabled
			s.cors = append([]string{}, snap.Server.CORSOrigins...)
		}
	}
	if s.port == 0 {
		s.port = types.DefaultPort
	}

	addr := fmt.Sprintf("%s:%d", listenHostFor(s.lanEnabled), s.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w: %w", addr, types.ErrConflict, err)
	}

	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.port = tcpAddr.Port
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	s.listener = ln
	s.httpServer = srv
	s.running = true
	s.startedAt = s.now()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpServer
	s.httpServer = nil
	s.listener = nil
	s.running = false
	s.mu.Unlock()

	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// Status returns the current GatewayState.
func (s *Server) Status() types.GatewayState {
	s.mu.RLock()
	running := s.running
	port := s.port
	lanEnabled := s.lanEnabled
	cors := append([]string{}, s.cors...)
	startedAt := s.startedAt
	s.mu.RUnlock()

	if cors == nil {
		cors = []string{}
	}
	uptime := int64(s.now().Sub(startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	return types.GatewayState{
		Running:        running,
		Version:        s.version,
		StartedAt:      startedAt.UnixMilli(),
		Port:           port,
		LANEnabled:     lanEnabled,
		ListenHost:     listenHostFor(lanEnabled),
		LANAddresses:   LANAddresses(),
		BaseURL:        fmt.Sprintf("http://127.0.0.1:%d", port),
		CORSOrigins:    cors,
		ActiveRequests: int(s.active.Load()),
		UptimeSec:      uptime,
	}
}

// UpdateServer hot-swaps port, LANEnabled, and/or CORSOrigins without restarting the process.
// It binds the new listener before closing the old server so failures leave the old listener intact.
func (s *Server) UpdateServer(ctx context.Context, params types.UpdateServerParams) (types.GatewayState, error) {
	if params.Port == nil && params.LANEnabled == nil && params.CORSOrigins == nil {
		return s.Status(), &types.ValidationError{
			Issues: []types.Issue{{Path: "params", Message: "at least one of port, lanEnabled, or corsOrigins is required"}},
		}
	}

	s.mu.Lock()
	newPort := s.port
	newLAN := s.lanEnabled
	newCORS := append([]string{}, s.cors...)
	running := s.running
	oldSrv := s.httpServer

	if params.Port != nil {
		if *params.Port < 1024 || *params.Port > 65535 {
			s.mu.Unlock()
			return s.Status(), &types.ValidationError{
				Issues: []types.Issue{{Path: "port", Message: "port must be 1024..65535"}},
			}
		}
		newPort = *params.Port
	}
	if params.LANEnabled != nil {
		newLAN = *params.LANEnabled
	}
	if params.CORSOrigins != nil {
		for i, origin := range *params.CORSOrigins {
			if !isValidCORSOrigin(origin) {
				s.mu.Unlock()
				return s.Status(), &types.ValidationError{
					Issues: []types.Issue{{Path: fmt.Sprintf("corsOrigins[%d]", i), Message: "must be http(s)://host[:port] without path"}},
				}
			}
		}
		newCORS = append([]string{}, (*params.CORSOrigins)...)
	}

	needRebind := !running || newPort != s.port || newLAN != s.lanEnabled
	var newLn net.Listener
	if needRebind {
		addr := fmt.Sprintf("%s:%d", listenHostFor(newLAN), newPort)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			s.mu.Unlock()
			return s.Status(), fmt.Errorf("port_busy: %s: %w", addr, types.ErrConflict)
		}
		newLn = ln
	}

	// Persist to ConfigStore before finalizing the swap.
	if s.cfg != nil {
		err := s.cfg.Update(ctx, func(c *types.Config) error {
			c.Server.Port = newPort
			c.Server.LANEnabled = newLAN
			c.Server.CORSOrigins = append([]string{}, newCORS...)
			return nil
		})
		if err != nil {
			if newLn != nil {
				_ = newLn.Close()
			}
			s.mu.Unlock()
			return s.Status(), err
		}
	}

	s.port = newPort
	s.lanEnabled = newLAN
	s.cors = newCORS

	if needRebind && newLn != nil {
		if tcpAddr, ok := newLn.Addr().(*net.TCPAddr); ok {
			s.port = tcpAddr.Port
		}
		newSrv := &http.Server{
			Handler:           s.Handler(),
			ReadHeaderTimeout: 30 * time.Second,
		}
		s.listener = newLn
		s.httpServer = newSrv
		s.running = true
		go func() {
			_ = newSrv.Serve(newLn)
		}()
	}
	s.mu.Unlock()

	if needRebind && oldSrv != nil {
		go func(srv *http.Server) {
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
		}(oldSrv)
	}

	state := s.Status()
	if s.events != nil {
		models := []string{}
		if s.cfg != nil {
			models = ExposedModelIDs(s.cfg.Snapshot())
		}
		s.events.Emit(types.EventGatewayState, types.StateEvent{
			GatewayState: state,
			ModelCount:   len(models),
			Models:       models,
		})
	}
	return state, nil
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	if r.Method == http.MethodGet && path == "/health" {
		s.handleHealth(w, r)
		return
	}

	s.active.Add(1)
	defer s.active.Add(-1)

	switch {
	case r.Method == http.MethodGet && path == "/v1/models":
		s.handleListModelsOpenAI(w, r)
	case r.Method == http.MethodGet && path == "/v1beta/models":
		s.handleListModelsGemini(w, r)
	case r.Method == http.MethodPost && path == "/v1/messages":
		s.handleModelRequest(w, r, types.ProtocolAnthropic, "", false)
	case r.Method == http.MethodPost && (path == "/chat/completions" || path == "/v1/chat/completions"):
		s.handleModelRequest(w, r, types.ProtocolChat, "", false)
	case r.Method == http.MethodPost && (path == "/responses" || path == "/v1/responses"):
		s.handleModelRequest(w, r, types.ProtocolResponses, "", false)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v1beta/models/"):
		model, stream, ok := parseGeminiModelPath(path)
		if !ok {
			s.codec.WriteError(w, types.ProtocolGemini, http.StatusNotFound, "not_found", "unknown gemini endpoint")
			return
		}
		s.handleModelRequest(w, r, types.ProtocolGemini, model, stream)
	default:
		s.codec.WriteError(w, types.ProtocolChat, http.StatusNotFound, "not_found", "unknown endpoint")
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	uptime := int64(s.now().Sub(s.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":        true,
		"uptimeSec": uptime,
	})
}

func (s *Server) handleListModelsOpenAI(w http.ResponseWriter, r *http.Request) {
	proto := detectListProtocol(r)
	key, err := s.authenticate(r.Context(), r, proto, "")
	if err != nil {
		s.writeAuthError(w, proto, err)
		return
	}
	models := s.filteredModels(key)
	data := make([]map[string]any, 0, len(models))
	created := s.startedAt.Unix()
	for _, m := range models {
		item := map[string]any{
			"id":       m.ID,
			"object":   "model",
			"created":  created,
			"owned_by": "kettu-gateway",
		}
		if m.Name != "" {
			item["display_name"] = m.Name
		}
		data = append(data, item)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   data,
	})
}

func (s *Server) handleListModelsGemini(w http.ResponseWriter, r *http.Request) {
	key, err := s.authenticate(r.Context(), r, types.ProtocolGemini, "")
	if err != nil {
		s.writeAuthError(w, types.ProtocolGemini, err)
		return
	}
	models := s.filteredModels(key)
	list := make([]map[string]any, 0, len(models))
	for _, m := range models {
		displayName := m.Name
		if displayName == "" {
			displayName = m.ID
		}
		item := map[string]any{
			"name":                       "models/" + m.ID,
			"displayName":                displayName,
			"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent"},
		}
		if m.ContextWindow > 0 {
			item["inputTokenLimit"] = m.ContextWindow
		}
		if m.MaxOutputTokens > 0 {
			item["outputTokenLimit"] = m.MaxOutputTokens
		}
		list = append(list, item)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"models": list,
	})
}

func (s *Server) handleModelRequest(w http.ResponseWriter, r *http.Request, proto types.Protocol, modelHint string, streamHint bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		s.codec.WriteError(w, proto, http.StatusBadRequest, "invalid_request", "failed to read request body")
		return
	}
	if len(body) > maxRequestBodyBytes {
		s.codec.WriteError(w, proto, http.StatusRequestEntityTooLarge, "invalid_request", "request body too large")
		return
	}

	req, err := s.codec.DecodeRequest(proto, body, modelHint, streamHint)
	if err != nil {
		s.codec.WriteError(w, proto, http.StatusBadRequest, "invalid_request", obs.RedactText(err.Error(), obs.MaxExcerptLen))
		return
	}
	req.InProtocol = proto
	// Carry the inbound headers so adapters can honor PassUserAgent/PassHeaders
	// (docs/parity/upstreams.md §6.1).
	req.ClientHeaders = r.Header.Clone()
	if len(req.Raw) == 0 {
		req.Raw = body
	}
	if req.ID == "" {
		req.ID = newRequestID()
	}

	key, err := s.authenticate(r.Context(), r, proto, req.Model)
	if err != nil {
		s.writeAuthError(w, proto, err)
		return
	}

	if req.Metadata == nil {
		req.Metadata = make(map[string]string, 3)
	}
	if v := r.Header.Get(types.HeaderSession); v != "" {
		req.Metadata[types.MetadataSession] = v
	}
	if v := r.Header.Get(types.HeaderTurn); v != "" {
		req.Metadata[types.MetadataTurn] = v
	}
	if key.ID != "" {
		req.Metadata[types.MetadataKeyID] = key.ID
	}

	// Fast-path passthrough if the Pipeline supports it.
	if p, ok := s.pipeline.(*Pipeline); ok {
		handled, ptErr := p.TryPassthrough(r.Context(), w, req, key)
		if handled {
			if ptErr != nil {
				// Only write an error if passthrough did not already write headers.
				// When headers were already written, TryPassthrough already flushed them.
				var ue *types.UpstreamError
				if errors.As(ptErr, &ue) && ue.Status >= 400 {
					s.writePipelineError(w, proto, ptErr)
				}
			}
			return
		}
	}

	if req.Stream {
		events := make(chan types.StreamEvent, 32)
		errCh := make(chan error, 1)
		go func() {
			errCh <- s.pipeline.Stream(r.Context(), req, key, events)
		}()

		// Peek the first event so that if the pipeline fails before emitting anything,
		// we can still return a proper HTTP error status instead of 200 text/event-stream.
		firstEv, hasFirst := <-events
		if !hasFirst {
			pipeErr := <-errCh
			if pipeErr != nil {
				s.writePipelineError(w, proto, pipeErr)
				return
			}
			// Empty stream with no error: write empty SSE.
			closedCh := make(chan types.StreamEvent)
			close(closedCh)
			_ = s.codec.WriteStream(r.Context(), w, proto, req, closedCh)
			return
		}

		// Re-inject firstEv into a forwarded channel for WriteStream.
		fwd := make(chan types.StreamEvent, 32)
		fwd <- firstEv
		go func() {
			defer close(fwd)
			for ev := range events {
				fwd <- ev
			}
		}()

		_ = s.codec.WriteStream(r.Context(), w, proto, req, fwd)
		<-errCh
		return
	}

	resp, err := s.pipeline.Complete(r.Context(), req, key)
	if err != nil {
		s.writePipelineError(w, proto, err)
		return
	}
	// Relay the upstream response headers the upstream named in ReplyHeaders
	// (docs/parity/upstreams.md §6.1). WriteResponse only sets Content-Type, so these survive.
	if resp != nil {
		for name, value := range resp.ReplyHeaders {
			w.Header().Set(name, value)
		}
	}
	_ = s.codec.WriteResponse(w, proto, req, resp)
}

func (s *Server) authenticate(ctx context.Context, r *http.Request, proto types.Protocol, model string) (types.GatewayKey, error) {
	if s.auth != nil {
		return s.auth.Authenticate(ctx, r, proto, model)
	}
	// Default built-in key check when no external Authenticator is injected.
	token := extractRequestKey(r, proto)
	if token == "" {
		return types.GatewayKey{}, &AuthError{
			Status:  http.StatusUnauthorized,
			Code:    "unauthorized",
			Message: "missing gateway key",
			Err:     types.ErrUnauthorized,
		}
	}
	if s.cfg == nil {
		return types.GatewayKey{}, &AuthError{
			Status:  http.StatusUnauthorized,
			Code:    "unauthorized",
			Message: "invalid gateway key",
			Err:     types.ErrUnauthorized,
		}
	}
	hash := types.HashGatewayKey(token)
	snap := s.cfg.Snapshot()
	for _, k := range snap.GatewayKeys {
		if k.KeyHash == hash {
			if !k.Enabled {
				return types.GatewayKey{}, &AuthError{
					Status:  http.StatusUnauthorized,
					Code:    "unauthorized",
					Message: "gateway key is disabled",
					Err:     types.ErrUnauthorized,
				}
			}
			if model != "" && !ModelAllowed(k, model) {
				return types.GatewayKey{}, &AuthError{
					Status:  http.StatusForbidden,
					Code:    "forbidden",
					Message: "model not allowed for this gateway key",
				}
			}
			return k.Clone(), nil
		}
	}
	return types.GatewayKey{}, &AuthError{
		Status:  http.StatusUnauthorized,
		Code:    "unauthorized",
		Message: "invalid gateway key",
		Err:     types.ErrUnauthorized,
	}
}

func (s *Server) writeAuthError(w http.ResponseWriter, proto types.Protocol, err error) {
	var ae *AuthError
	if errors.As(err, &ae) {
		status := ae.Status
		if status == 0 {
			status = http.StatusUnauthorized
		}
		code := ae.Code
		if code == "" {
			code = "authentication_error"
		}
		s.codec.WriteError(w, proto, status, code, obs.RedactText(ae.Error(), obs.MaxExcerptLen))
		return
	}
	if errors.Is(err, types.ErrUnauthorized) {
		s.codec.WriteError(w, proto, http.StatusUnauthorized, "authentication_error", "unauthorized")
		return
	}
	s.codec.WriteError(w, proto, http.StatusUnauthorized, "authentication_error", obs.RedactText(err.Error(), obs.MaxExcerptLen))
}

func (s *Server) writePipelineError(w http.ResponseWriter, proto types.Protocol, err error) {
	var ue *types.UpstreamError
	if errors.As(err, &ue) {
		status := ue.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		s.codec.WriteError(w, proto, status, "upstream_error", obs.RedactText(ue.Error(), obs.MaxExcerptLen))
		return
	}
	if errors.Is(err, types.ErrNoRoute) {
		s.codec.WriteError(w, proto, http.StatusServiceUnavailable, "no_route", "no available upstream candidate for model")
		return
	}
	s.codec.WriteError(w, proto, http.StatusBadGateway, "gateway_error", obs.RedactText(err.Error(), obs.MaxExcerptLen))
}

func (s *Server) filteredModels(key types.GatewayKey) []types.ProviderModel {
	if s.cfg == nil {
		return []types.ProviderModel{}
	}
	all := ExposedModels(s.cfg.Snapshot())
	out := make([]types.ProviderModel, 0, len(all))
	for _, m := range all {
		if ModelAllowed(key, m.ID) {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, x-api-key, x-goog-api-key, anthropic-version, X-Kettu-Session, X-Kettu-Turn")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) originAllowed(origin string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, allowed := range s.cors {
		if allowed == origin {
			return true
		}
	}
	return false
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if s.logs != nil {
					s.logs.Append(types.LogEntry{
						Level:   types.LogError,
						Kind:    types.LogSystem,
						Message: fmt.Sprintf("http handler panic recovered: %v", rec),
					})
				}
				s.codec.WriteError(w, types.ProtocolChat, http.StatusInternalServerError, "internal_error", "internal gateway error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func parseGeminiModelPath(path string) (model string, stream bool, ok bool) {
	rest := strings.TrimPrefix(path, "/v1beta/models/")
	if rest == "" {
		return "", false, false
	}
	if strings.HasSuffix(rest, ":streamGenerateContent") {
		m := strings.TrimSuffix(rest, ":streamGenerateContent")
		if m != "" {
			return m, true, true
		}
	}
	if strings.HasSuffix(rest, ":generateContent") {
		m := strings.TrimSuffix(rest, ":generateContent")
		if m != "" {
			return m, false, true
		}
	}
	return "", false, false
}

func detectListProtocol(r *http.Request) types.Protocol {
	if r.Header.Get("x-api-key") != "" || r.Header.Get("anthropic-version") != "" {
		return types.ProtocolAnthropic
	}
	if r.Header.Get("x-goog-api-key") != "" {
		return types.ProtocolGemini
	}
	return types.ProtocolChat
}

func extractRequestKey(r *http.Request, proto types.Protocol) string {
	switch proto {
	case types.ProtocolAnthropic:
		if k := strings.TrimSpace(r.Header.Get("x-api-key")); k != "" {
			return k
		}
		return bearerToken(r.Header.Get("Authorization"))
	case types.ProtocolGemini:
		if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
			return k
		}
		if k := strings.TrimSpace(r.URL.Query().Get("key")); k != "" {
			return k
		}
		return bearerToken(r.Header.Get("Authorization"))
	default:
		return bearerToken(r.Header.Get("Authorization"))
	}
}

func bearerToken(header string) string {
	if len(header) > 7 && strings.EqualFold(header[:7], "Bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return ""
}

func listenHostFor(lanEnabled bool) string {
	if lanEnabled {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

func isValidCORSOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return false
	}
	return true
}

func newRequestID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "req-" + hex.EncodeToString(b[:])
}
