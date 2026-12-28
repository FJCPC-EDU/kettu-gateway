// Package kettubridge is the in-process bridge between the Kettu Gateway
// plugin's Tier 2 script and the vendored Magpie core (upstream/magpie).
//
// The Kettu host launches cmd/kettugw and speaks line-delimited JSON-RPC 2.0
// on stdin/stdout. This package implements bridge contract v1:
//
//	http.request {method,path,query?,body?} -> {status,headers,body}
//	  (or {status,headers,chunked:true,transfer,bytes,chunks} when the serialized answer is
//	   larger than 700 KiB; http.chunk {transfer,seq} returns <=512 KiB base64)
//	http.chunk {transfer,seq} -> {transfer,seq,data,last,chunks,bytes}
//	bridge.exportInfo {protocol?} -> Kettu provider export (kettu.exportInfo shape)
//	bridge.uiState.get -> {state,updatedAt}
//	bridge.uiState.set {state} -> {ok,bytes,updatedAt}
//	bridge.icon {url} -> {ok,dataUrl,sourceUrl,detail}
//	bridge.migration {force?} -> {report,skipped?}
//	bridge.saveExport {route,query?,defaultName?,title?} -> {ok,path,bytes} or {canceled:true}
//
// Events are JSON-RPC notifications: method "event.state" / "event.usage" /
// "event.plugin.install" / "event.migration.done", params = the event's data
// (the Tier 2 script wraps them for the page as
// {type:"event",event:<name>,data:<params>}). Emissions are coalesced and
// limited to at most 10 per second across all event names.
package kettubridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

// Version is the bridge/kettugw version reported in state events and export
// info; cmd/kettugw sets it from its -ldflags build variable.
var Version = "dev"

// Options configures a Bridge.
type Options struct {
	// DataDir is Kettu Gateway's own data directory (the plugin's native data
	// folder). Magpie's files live in DataDir/magpie (XDG_CONFIG_HOME=DataDir),
	// its cache in DataDir/cache.
	DataDir string
	// Handler is gui.Handler(w, gw): the in-process Magpie JSON API.
	Handler http.Handler
	// ListenerAddr returns the current local listener address, or empty when down.
	ListenerAddr func() string
	// Version overrides Version when non-empty.
	Version string
	// StartedAt overrides the start time (tests); zero means now.
	StartedAt time.Time
	// Dialogs overrides the native folder picker (tests); nil uses
	// FolderPicker (the process Windows{} host: the system dialog).
	Dialogs Dialogs
}

// Bridge holds the bridge state for one kettugw process.
type Bridge struct {
	dataDir      string
	handler      http.Handler
	listenerAddr func() string
	version      string
	startedAt    time.Time

	out     io.Writer
	writeMu sync.Mutex

	emit      *eventEmitter
	transfers *transferStore
	icons     *iconCache

	dialogs    Dialogs
	revealPath func(string) error

	reqMu      sync.Mutex
	reqCancels map[string]context.CancelFunc

	uiMu sync.Mutex

	settingsMu  sync.Mutex
	providersMu sync.Mutex
	keyMu       sync.Mutex
	stateMu     sync.Mutex
	lastState   string
}

// New builds a Bridge. It does not start watchers or the gateway; Serve does
// the JSON-RPC loop and event polling.
func New(opts Options) (*Bridge, error) {
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		return nil, fmt.Errorf("data directory is required")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		return nil, fmt.Errorf("create Magpie config directory: %w", err)
	}
	version := opts.Version
	if version == "" {
		version = Version
	}
	started := opts.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	b := &Bridge{
		dataDir:      abs,
		handler:      opts.Handler,
		listenerAddr: opts.ListenerAddr,
		version:      version,
		startedAt:    started,
		emit:         newEventEmitter(),
		transfers:    newTransferStore(),
		icons:        newIconCache(128),
		dialogs:      opts.Dialogs,
		reqCancels:   map[string]context.CancelFunc{},
	}
	return b, nil
}

func (b *Bridge) setOut(w io.Writer) {
	b.writeMu.Lock()
	b.out = w
	b.writeMu.Unlock()
}

// DataDir is the resolved Kettu data directory.
func (b *Bridge) DataDir() string { return b.dataDir }

// MagpieDir is Magpie's config directory (DataDir/magpie with the env
// redirection cmd/kettugw installs).
func (b *Bridge) MagpieDir() string { return settings.Dir() }

// GatewayState is the payload of the state event and the gateway.status RPC.
type GatewayState struct {
	Running      bool     `json:"running"`
	Version      string   `json:"version"`
	StartedAt    int64    `json:"startedAt"`
	Port         int      `json:"port"`
	BaseURL      string   `json:"baseUrl"`
	LANEnabled   bool     `json:"lanEnabled"`
	ListenHost   string   `json:"listenHost"`
	LANAddresses []string `json:"lanAddresses"`
	LANUrls      []string `json:"lanUrls"`
	ModelCount   int      `json:"modelCount"`
	Models       []string `json:"models"`
	UptimeSec    int64    `json:"uptimeSec"`
	// Network (0.3.0) is this computer's LAN interfaces and addresses,
	// regardless of whether LAN sharing is on (LANAddresses/LANUrls are
	// populated only while sharing is on, as Magpie reports them).
	Network *LanNetwork `json:"network,omitempty"`
}

func (b *Bridge) handleGatewayStatus() GatewayState {
	return b.snapshotState()
}

func (b *Bridge) listening() string {
	if b.listenerAddr == nil {
		return ""
	}
	return b.listenerAddr()
}

// Never infer ownership by probing a port: another process may answer it.
func (b *Bridge) endpoint() (running bool, port int, lan bool, host string) {
	addr := b.listening()
	if addr == "" {
		addr = gateway.Addr()
		lan = settings.Load().LAN
	} else {
		running = true
	}
	host, _, _ = net.SplitHostPort(addr)
	return running, portFromAddr(addr), lan || host == "" || net.ParseIP(host).IsUnspecified(), host
}

func endpointURL(host string, port int) string {
	if host == "" || net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}
	return (&url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port))}).String()
}

func (b *Bridge) snapshotState() GatewayState {
	now := time.Now()
	running, port, lan, listenHost := b.endpoint()
	lanAddrs := gateway.LANHosts()
	if lanAddrs == nil {
		lanAddrs = []string{}
	}
	lanURLs := []string{}
	if lan {
		for _, h := range lanAddrs {
			lanURLs = append(lanURLs, "http://"+net.JoinHostPort(h, strconv.Itoa(port)))
		}
	}
	models := exposedModelIDs()
	if listenHost == "" {
		listenHost = "0.0.0.0"
	}
	network := buildLanNetwork(strconv.Itoa(port), lan)
	return GatewayState{
		Running:      running,
		Version:      b.version,
		StartedAt:    b.startedAt.UnixMilli(),
		Port:         port,
		BaseURL:      endpointURL(listenHost, port),
		LANEnabled:   lan,
		ListenHost:   listenHost,
		LANAddresses: lanAddrs,
		LANUrls:      lanURLs,
		ModelCount:   len(models),
		Models:       models,
		UptimeSec:    int64(now.Sub(b.startedAt).Seconds()),
		Network:      &network,
	}
}

// stateFingerprint is snap without the parts that change every look.
func stateFingerprint(snap GatewayState) string {
	snap.UptimeSec = 0
	raw, _ := json.Marshal(snap)
	return string(raw)
}

// publishState emits a state event when the snapshot changed since the last
// one, so file watcher ticks and repeated status reads do not flood the
// event queue.
func (b *Bridge) publishState() {
	snap := b.snapshotState()
	fp := stateFingerprint(snap)
	b.stateMu.Lock()
	changed := b.lastState != fp
	if changed {
		b.lastState = fp
	}
	b.stateMu.Unlock()
	if changed {
		b.emit.publish("state", snap)
	}
}

// publishStateNow writes the initial state notification directly (the event
// ticker coalesces later changes).
func (b *Bridge) publishStateNow() {
	snap := b.snapshotState()
	fp := stateFingerprint(snap)
	b.stateMu.Lock()
	b.lastState = fp
	b.stateMu.Unlock()
	_ = b.emitNotification("event.state", snap)
}

func portFromAddr(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return settings.DefaultPort
	}
	n, err := strconv.Atoi(p)
	if err != nil || n <= 0 {
		return settings.DefaultPort
	}
	return n
}

func (b *Bridge) baseOrigin() string {
	port := gateway.Port()
	if port == "" {
		port = strconv.Itoa(settings.DefaultPort)
	}
	return "http://" + net.JoinHostPort("127.0.0.1", port)
}

// --- small shared helpers ---

func decodeParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return invalidParams("params", "invalid params: "+err.Error())
	}
	return nil
}

func validProtocol(p string) bool {
	switch p {
	case "anthropic", "chat", "responses", "gemini":
		return true
	}
	return false
}

func queryFromAny(v any) (url.Values, error) {
	out := url.Values{}
	switch q := v.(type) {
	case nil:
		return out, nil
	case string:
		s := strings.TrimPrefix(strings.TrimSpace(q), "?")
		if s == "" {
			return out, nil
		}
		parsed, err := url.ParseQuery(s)
		if err != nil {
			return nil, invalidParams("query", "invalid query string: "+err.Error())
		}
		return parsed, nil
	case map[string]any:
		for k, val := range q {
			addQueryValue(out, k, val)
		}
		return out, nil
	default:
		// Numbers/arrays/etc. are not a query object.
		return nil, invalidParams("query", "query must be a string or an object")
	}
}

func addQueryValue(out url.Values, key string, val any) {
	switch v := val.(type) {
	case nil:
	case string:
		out.Add(key, v)
	case bool:
		out.Add(key, strconv.FormatBool(v))
	case float64:
		out.Add(key, strconv.FormatFloat(v, 'f', -1, 64))
	case []any:
		for _, item := range v {
			addQueryValue(out, key, item)
		}
	case []string:
		for _, item := range v {
			out.Add(key, item)
		}
	default:
		out.Add(key, fmt.Sprint(v))
	}
}
