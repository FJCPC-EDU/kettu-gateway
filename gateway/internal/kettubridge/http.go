package kettubridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

const (
	// httpInlineLimit is the largest serialized {status,headers,body} answer
	// returned inline. Larger bodies go through the chunked transfer path so
	// no single JSON-RPC frame approaches the host's 1 MiB per-message limit.
	httpInlineLimit = 700 * 1024
	// httpChunkRaw is the raw byte size of one chunk. base64 of 384 KiB is
	// exactly 512 KiB, satisfying "each http.chunk <= 512 KiB base64".
	httpChunkRaw = 384 * 1024
	// httpMaxResponseBytes caps a recorded response to keep memory bounded.
	httpMaxResponseBytes = 64 << 20
	// httpRequestTimeout bounds one in-process API request.
	httpRequestTimeout = 10 * time.Minute
)

type httpRequestParams struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   json.RawMessage   `json:"query"`
	Body    json.RawMessage   `json:"body"`
	Headers map[string]string `json:"headers"`
}

type httpInlineResponse struct {
	Status     int               `json:"status"`
	StatusText string            `json:"statusText,omitempty"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	BodyBase64 string            `json:"bodyBase64,omitempty"`
}

type httpChunkedResponse struct {
	Status     int               `json:"status"`
	StatusText string            `json:"statusText"`
	Headers    map[string]string `json:"headers"`
	Chunked    bool              `json:"chunked"`
	Transfer   string            `json:"transfer"`
	Bytes      int               `json:"bytes"`
	Chunks     int               `json:"chunks"`
}

type httpChunkParams struct {
	Transfer string `json:"transfer"`
	Seq      int    `json:"seq"`
}

type httpChunkResult struct {
	Transfer string `json:"transfer"`
	Seq      int    `json:"seq"`
	Data     string `json:"data"`
	Last     bool   `json:"last"`
	Chunks   int    `json:"chunks"`
	Bytes    int    `json:"bytes"`
}

// responseRecorder is the recording http.ResponseWriter handed to
// gui.Handler. It implements http.Flusher so streaming handlers (SSE) can
// flush without a type assertion failing; the bytes are still collected.
type responseRecorder struct {
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
	tooLarge    bool
	sink        io.Writer // Native exports only.
	writeErr    error
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{header: make(http.Header)}
}

func (r *responseRecorder) Header() http.Header { return r.header }

func (r *responseRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	if r.sink != nil {
		if r.writeErr != nil {
			return 0, r.writeErr
		}
		var n int
		n, r.writeErr = r.sink.Write(p)
		return n, r.writeErr
	}
	if r.body.Len()+len(p) > httpMaxResponseBytes {
		r.tooLarge = true
		// Report success for the part that fits so handlers don't spin on a
		// write error; the caller turns tooLarge into an RPC error.
		room := httpMaxResponseBytes - r.body.Len()
		if room > 0 {
			r.body.Write(p[:room])
		}
		return len(p), nil
	}
	return r.body.Write(p)
}

func (r *responseRecorder) Flush() {}

func (r *responseRecorder) statusCode() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

func isPluginPicker(p httpRequestParams) bool {
	return strings.EqualFold(strings.TrimSpace(p.Method), "POST") && strings.TrimPrefix(strings.SplitN(strings.TrimSpace(p.Path), "?", 2)[0], "/") == "api/plugins/choose"
}

func (b *Bridge) handleHTTPRequest(ctx context.Context, raw json.RawMessage) (any, error) {
	var p httpRequestParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, invalidParams("params", "invalid http.request params: "+err.Error())
	}
	if isPluginPicker(p) {
		return b.pluginsChoose(ctx)
	}
	rec, err := b.serveHTTP(ctx, p)
	if err != nil {
		return nil, err
	}
	body := rec.body.Bytes()
	inline := httpInlineResponse{
		Status:     rec.statusCode(),
		StatusText: http.StatusText(rec.statusCode()),
		Headers:    flattenHeaders(rec.header),
	}
	if len(body) <= httpInlineLimit {
		if isBinaryHTTPBody(rec.header.Get("Content-Type"), body) {
			// JSON strings cannot carry arbitrary bytes (invalid UTF-8 becomes
			// U+FFFD). Binary responses (built-in PNG/JPEG/WebP icons, ...) go as
			// base64 so the Tier 2 bridge can rebuild the exact bytes.
			inline.BodyBase64 = base64.StdEncoding.EncodeToString(body)
		} else {
			inline.Body = string(body)
		}
		encoded, err := json.Marshal(inline)
		if err != nil {
			return nil, rpcError(CodeInternal, "encode response: "+err.Error(), nil)
		}
		if len(encoded) <= httpInlineLimit {
			return inline, nil
		}
	}
	id := b.transfers.put(body)
	chunks := (len(body) + httpChunkRaw - 1) / httpChunkRaw
	return httpChunkedResponse{Status: inline.Status, StatusText: inline.StatusText, Headers: inline.Headers, Chunked: true, Transfer: id, Bytes: len(body), Chunks: chunks}, nil
}

func (b *Bridge) serveHTTP(ctx context.Context, p httpRequestParams) (*responseRecorder, error) {
	return b.serveHTTPTo(ctx, p, nil)
}

func (b *Bridge) serveHTTPTo(ctx context.Context, p httpRequestParams, sink io.Writer) (*responseRecorder, error) {
	method := strings.ToUpper(strings.TrimSpace(p.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !validHTTPMethod(method) {
		return nil, invalidParams("method", "invalid HTTP method: "+method)
	}
	path := strings.TrimSpace(p.Path)
	if path == "" {
		return nil, invalidParams("path", "path is required")
	}
	if strings.Contains(path, "://") || strings.ContainsAny(path, "\r\n\x00") {
		return nil, invalidParams("path", "path must be an absolute path such as /api/state")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	// Split a query embedded in path; merge with the explicit query param.
	var qparts []string
	if i := strings.IndexByte(path, '?'); i >= 0 {
		if q := path[i+1:]; q != "" {
			qparts = append(qparts, q)
		}
		path = path[:i]
	}
	if len(p.Query) > 0 && string(p.Query) != "null" {
		var qv any
		if err := json.Unmarshal(p.Query, &qv); err != nil {
			return nil, invalidParams("query", "invalid query: "+err.Error())
		}
		vals, err := queryFromAny(qv)
		if err != nil {
			return nil, err
		}
		if enc := vals.Encode(); enc != "" {
			qparts = append(qparts, enc)
		}
	}
	target := b.baseOrigin() + path
	if len(qparts) > 0 {
		target += "?" + strings.Join(qparts, "&")
	}

	var bodyBytes []byte
	if len(p.Body) > 0 && string(p.Body) != "null" {
		trimmed := bytes.TrimSpace(p.Body)
		if len(trimmed) > 0 && trimmed[0] == '"' {
			// A JSON string body is the raw request body (the UI sends
			// JSON.stringify(payload) or a plain string).
			var s string
			if err := json.Unmarshal(trimmed, &s); err != nil {
				return nil, invalidParams("body", "invalid string body: "+err.Error())
			}
			bodyBytes = []byte(s)
		} else {
			// Any other JSON value is sent as its JSON encoding.
			bodyBytes = trimmed
		}
	}

	req, err := newInProcessRequest(method, target, bodyBytes)
	if err != nil {
		return nil, invalidParams("path", "invalid request target: "+err.Error())
	}
	req.RequestURI = req.URL.RequestURI()
	origin := b.baseOrigin()
	port := gatewayPort()
	req.Host = "127.0.0.1:" + port
	req.RemoteAddr = "127.0.0.1:42317"
	// Mirror the Magpie desktop page's same-origin fetch headers so the
	// noFramedAPI guard (internal/gui/pluginpage.go: apiFramed) lets the
	// request through: it rejects Origin: null, frame destinations and
	// cross-site non-document requests.
	for k, v := range p.Headers {
		if k == "" || isHopHeader(k) {
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json, text/plain, */*")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "KettuGateway/"+b.version)
	}
	if len(bodyBytes) > 0 && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}

	if b.handler == nil {
		return nil, rpcError(CodeInternal, "Magpie API handler is not mounted", nil)
	}
	rctx, cancel := context.WithTimeout(ctx, httpRequestTimeout)
	defer cancel()
	req = req.WithContext(rctx)

	rec := newResponseRecorder()
	rec.sink = sink
	var panicVal any
	func() {
		defer func() {
			if v := recover(); v != nil {
				// A handler panic must not take the control plane down.
				panicVal = v
			}
		}()
		providers, settings := writeStores(req)
		// Migration takes both locks in the same order. Protect each upstream
		// read-modify-write, but let the Save overlay park them during a probe.
		lock := func() {
			if providers {
				b.providersMu.Lock()
			}
			if settings {
				b.settingsMu.Lock()
			}
		}
		unlock := func() {
			if settings {
				b.settingsMu.Unlock()
			}
			if providers {
				b.providersMu.Unlock()
			}
		}
		lock()
		defer unlock()
		if providers && settings && req.URL.Path == "/api/provider/save" {
			req = req.WithContext(providerSaveContext{Context: rctx, lock: lock, unlock: unlock})
		}
		if rctx.Err() == nil {
			b.handler.ServeHTTP(rec, req)
		}
	}()
	if panicVal != nil {
		return nil, rpcError(CodeInternal, fmt.Sprintf("handler panic: %v", panicVal), nil)
	}
	if rec.writeErr != nil {
		return nil, rec.writeErr
	}
	if rec.tooLarge {
		return nil, rpcError(CodeInternal, fmt.Sprintf("response exceeds %d bytes", httpMaxResponseBytes), nil)
	}
	if rctx.Err() != nil {
		return nil, rpcError(CodeInternal, "request timed out or cancelled: "+rctx.Err().Error(), nil)
	}

	return rec, nil
}

// The pinned GUI overlay invokes this only between the local Save phases.
// A probe can publish results via local before the handler resumes locked.
type providerSaveContext struct {
	context.Context
	lock, unlock func()
}

func (c providerSaveContext) KettuProviderSaveProbe(probe func(local func(func()))) {
	c.unlock()
	defer c.lock()
	probe(func(commit func()) {
		c.lock()
		defer c.unlock()
		commit()
	})
}

// The GUI stores groups and providers together. Some model preferences and
// cross-store operations also rewrite settings. Do not serialize probes or drafts.
func writeStores(req *http.Request) (providers, prefs bool) {
	path := req.URL.Path
	// These two reads can migrate a legacy LAN key and rewrite settings.
	if req.Method == http.MethodGet && (path == "/api/settings" || path == "/api/caller-keys") {
		s := settings.Shared()
		return false, s.LANKey != "" && s.LANKeyID == ""
	}
	if req.Method != http.MethodPost {
		return false, false
	}
	switch path {
	case "/api/provider/test", "/api/provider/detect", "/api/provider/models":
		// Only the local learning commits take the provider transaction; vendor
		// requests must not hold the bridge lock.
		return false, false
	// Remote update and library operations do not edit either local store.
	case "/api/provider/pushlook", "/api/provider/pushupdate", "/api/provider/libraryback", "/api/provider/key",
		"/api/provider/teststop", "/api/provider/list",
		"/api/provider/peekcert", "/api/provider/balance", "/api/proxies/test",
		"/api/plugin-pages/read", "/api/plugin-pages/framed",
		"/api/settings/search-key", "/api/settings/search-quota",
		"/api/groups/draft", "/api/groups/replay", "/api/groups/plan", "/api/groups/patterns", "/api/groups/share":
		return false, false
	// Community metadata uses shared-groups.json, not providers.json. Import
	// still needs the provider lock because it calls provider.ImportShared.
	case "/api/groups/community", "/api/groups/updates", "/api/groups/preview", "/api/groups/like",
		"/api/groups/public", "/api/groups/publish", "/api/groups/unpublish", "/api/groups/passover":
		return false, false
	// Account removal also clears warm-up/reset preferences. Replacing a
	// group can relist model picks; app import can fold their settings.
	case "/api/login/forget", "/api/login/forget-many", "/api/provider/forget",
		"/api/groups/restore", "/api/groups/import", "/api/importapps",
		"/api/provider/name", "/api/provider/save", "/api/provider/images", "/api/provider/efforts",
		"/api/provider/delete", "/api/providers/delete", "/api/groups/save", "/api/groups/delete":
		return true, true
	case "/api/provider-keys", "/api/usage/clear", "/api/plugins/builtin",
		"/api/providers/groups", "/api/providers/groups/fold", "/api/groups/defaults",
		"/api/privacy-model", "/api/image-reader", "/api/agents/here", "/api/usefor/hint",
		"/api/window/quit", "/api/window/ontop", "/api/skydive/on", "/api/skydive/prefs",
		"/api/library/servers/hub-note", "/api/library/servers/hub-tools", "/api/library/servers/hub-code", "/api/library/servers/no-track",
		"/api/settings", "/api/set", "/api/masking/import", "/api/masking/allow", "/api/gateway/restart",
		"/api/plugins/mirror", "/api/plugins/registry", "/api/usage/arrange", "/api/model-price", "/api/nav/fold",
		"/api/agents-off", "/api/agent-fast", "/api/agents/arrange", "/api/usefor", "/api/usefor/show":
		return false, true
	// Restores and applied sync plans can replace both stores and restore
	// plugin picks. Preview and upload-only operations do not apply a plan.
	case "/api/backup/import", "/api/autobackup/restore",
		"/api/davsync/save", "/api/davsync/now", "/api/davsync/sync-previewed", "/api/davsync/undo-sync",
		"/api/davsync/follow-server", "/api/davsync/take-parked", "/api/davsync/restore", "/api/davsync/undo", "/api/davsync/follow":
		return true, true
	// setAside/takeBackLeft and search API edits rewrite providers.json.
	case "/api/plugins/add", "/api/plugins/remove", "/api/plugins/batch-remove",
		"/api/settings/search-api", "/api/settings/search-keys",
		"/api/signin/import", "/api/signin/claude-token", "/api/plugin-signin", "/api/usage/deleted":
		return true, false
	}
	family, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/"), "/")
	switch family {
	case "provider", "providers", "groups", "keys", "login":
		return true, false
	case "settings", "caller-keys", "plugin-pages", "proxies", "appearance", "agent-models":
		return false, true
	}
	return false, false
}

// newInProcessRequest builds the server-side request httptest.NewRequest
// would, but reports an invalid target as an error instead of panicking:
// httptest panics on targets http.ReadRequest rejects (spaces, bad escapes),
// and a panic there would run before the handler panic guard.
func newInProcessRequest(method, target string, body []byte) (req *http.Request, err error) {
	defer func() {
		if v := recover(); v != nil {
			req, err = nil, fmt.Errorf("%v", v)
		}
	}()
	return httptest.NewRequest(method, target, bytes.NewReader(body)), nil
}

func (b *Bridge) handleHTTPChunk(raw json.RawMessage) (any, error) {
	var p httpChunkParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, invalidParams("params", "invalid http.chunk params: "+err.Error())
	}
	if strings.TrimSpace(p.Transfer) == "" {
		return nil, invalidParams("transfer", "transfer is required")
	}
	body, ok := b.transfers.get(p.Transfer)
	if !ok {
		return nil, rpcError(CodeNotFound, "transfer not found or expired: "+p.Transfer, nil)
	}
	chunks := (len(body) + httpChunkRaw - 1) / httpChunkRaw
	if p.Seq < 0 || p.Seq >= chunks {
		return nil, invalidParams("seq", fmt.Sprintf("chunk seq %d out of range 0..%d", p.Seq, chunks-1))
	}
	start := p.Seq * httpChunkRaw
	end := start + httpChunkRaw
	if end > len(body) {
		end = len(body)
	}
	return httpChunkResult{
		Transfer: p.Transfer,
		Seq:      p.Seq,
		Data:     base64.StdEncoding.EncodeToString(body[start:end]),
		Last:     p.Seq == chunks-1,
		Chunks:   chunks,
		Bytes:    len(body),
	}, nil
}

// isBinaryHTTPBody reports whether a response body must travel as base64:
// a non-textual Content-Type (images, archives, ...) or bytes that are not
// valid UTF-8. JSON, HTML, JavaScript, XML, SVG and other text stay strings.
func isBinaryHTTPBody(contentType string, body []byte) bool {
	ct := normalizeContentType(contentType)
	switch {
	case ct == "":
		return !utf8.Valid(body)
	case strings.HasPrefix(ct, "text/"),
		strings.HasSuffix(ct, "+json"),
		strings.HasSuffix(ct, "+xml"):
		return false
	}
	switch ct {
	case "application/json", "application/javascript", "application/x-javascript",
		"application/xml", "application/x-www-form-urlencoded", "image/svg+xml":
		return false
	}
	return true
}

func validHTTPMethod(m string) bool {
	if m == "" {
		return false
	}
	for i := 0; i < len(m); i++ {
		c := m[i]
		if !(c >= 'A' && c <= 'Z') && c != '-' {
			return false
		}
	}
	return true
}

func isHopHeader(k string) bool {
	switch strings.ToLower(k) {
	case "host", "content-length", "connection", "keep-alive", "transfer-encoding",
		"upgrade", "proxy-connection", "te", "trailer":
		return true
	}
	return false
}

// flattenHeaders returns lower-cased header names with values joined by ", ".
func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vals := h[k]
		if len(vals) == 0 {
			continue
		}
		key := strings.ToLower(k)
		if key == "set-cookie" {
			out[key] = strings.Join(vals, "\n")
			continue
		}
		out[key] = strings.Join(vals, ", ")
	}
	return out
}

func gatewayPort() string {
	if p := gateway.Port(); p != "" {
		return p
	}
	return strconv.Itoa(DefaultPort)
}

// --- transfer store ---

type transferEntry struct {
	body      []byte
	createdAt time.Time
}

type transferStore struct {
	mu      sync.Mutex
	entries map[string]*transferEntry
	order   []string
	bytes   int
	timer   *time.Timer
}

const (
	transferBudget = 128 << 20
	transferMax    = 32
	transferTTL    = 10 * time.Minute
)

func newTransferStore() *transferStore {
	return &transferStore{entries: make(map[string]*transferEntry)}
}

func (s *transferStore) put(body []byte) string {
	id := newTransferID()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(now)
	s.bytes += cap(body)
	if s.timer == nil {
		s.timer = time.AfterFunc(transferTTL, s.expire)
	}
	s.entries[id] = &transferEntry{body: body, createdAt: now}
	s.order = append(s.order, id)
	for len(s.order) > transferMax || s.bytes > transferBudget {
		old := s.order[0]
		s.order = s.order[1:]
		s.bytes -= cap(s.entries[old].body)
		delete(s.entries, old)
	}
	return id
}

func (s *transferStore) get(id string) ([]byte, bool) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(now)
	e, ok := s.entries[id]
	if !ok {
		return nil, false
	}
	return e.body, true
}

func (s *transferStore) gcLocked(now time.Time) {
	kept := s.order[:0]
	for _, id := range s.order {
		e, ok := s.entries[id]
		if !ok {
			continue
		}
		if now.Sub(e.createdAt) >= transferTTL {
			s.bytes -= cap(e.body)
			delete(s.entries, id)
			continue
		}
		kept = append(kept, id)
	}
	s.order = kept
}

func (s *transferStore) expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(time.Now())
	if len(s.order) == 0 {
		s.timer = nil
		return
	}
	s.timer.Reset(time.Until(s.entries[s.order[0]].createdAt.Add(transferTTL)))
}

func newTransferID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf[:])
}
