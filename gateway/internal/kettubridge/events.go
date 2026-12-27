package kettubridge

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// eventPriority is the order pending events are flushed when several are
// waiting in the same 100 ms slot. At most one event leaves per slot, so the
// bridge never emits more than 10 events per second in total.
var eventPriority = []string{"migration.done", "plugin.install", "state", "usage"}

type eventEmitter struct {
	mu      sync.Mutex
	pending map[string]any
	send    func(name string, data any) error
}

func newEventEmitter() *eventEmitter {
	return &eventEmitter{pending: make(map[string]any)}
}

func (e *eventEmitter) setSend(fn func(name string, data any) error) {
	e.mu.Lock()
	e.send = fn
	e.mu.Unlock()
}

// publish stores the latest data for an event name; a newer publish of the
// same event before the next slot replaces the older one (coalescing).
func (e *eventEmitter) publish(name string, data any) {
	e.mu.Lock()
	e.pending[name] = data
	e.mu.Unlock()
}

func (e *eventEmitter) flushOne() {
	e.mu.Lock()
	var name string
	var data any
	for _, n := range eventPriority {
		if d, ok := e.pending[n]; ok {
			name, data = n, d
			delete(e.pending, n)
			break
		}
	}
	send := e.send
	e.mu.Unlock()
	if name == "" || send == nil {
		return
	}
	_ = send("event."+name, data)
}

func (e *eventEmitter) run(ctx context.Context) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.flushOne()
		}
	}
}

// eventStateData is the payload of event.state.
type eventStateData = GatewayState

type pluginEventItem struct {
	Spec    string `json:"spec"`
	Package string `json:"package"`
	Off     bool   `json:"off"`
}

type pluginEventData struct {
	At      int64             `json:"at"`
	Count   int               `json:"count"`
	Plugins []pluginEventItem `json:"plugins"`
}

type usageEventData struct {
	At     int64        `json:"at"`
	Record usage.Record `json:"record"`
}

// startEvents starts the event emitter and the watchers that synthesize state,
// usage and plugin.install events. The returned stop function ends them and
// unregisters the usage observer.
func (b *Bridge) startEvents(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	b.emit.setSend(b.emitNotification)
	go b.emit.run(ctx)

	// usage: the gateway's own observer point sees every ledger row.
	removeObserver := usage.Observe(usageObserver{b: b})

	// state + plugin watchers poll cheap file stamps; they never call the
	// heavier /api/state themselves.
	go b.watchState(ctx)
	go b.watchPlugins(ctx)

	// initial state event, written at once so the page/Tier2 never waits a tick.
	b.publishStateNow()

	return func() {
		cancel()
		removeObserver()
	}
}

type usageObserver struct{ b *Bridge }

func (usageObserver) Serve() (stop func())            { return func() {} }
func (usageObserver) Bodies() usage.Bodies            { return usage.NoBodies }
func (usageObserver) Begin(usage.Request) usage.Watch { return nil }
func (o usageObserver) Ledger(rec usage.Record) {
	o.b.emit.publish("usage", usageEventData{At: time.Now().UnixMilli(), Record: rec})
}

func fileStamp(paths ...string) string {
	h := sha1.New()
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			h.Write([]byte(p + "\x00missing\x00"))
			continue
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write([]byte(fi.ModTime().UTC().Format(time.RFC3339Nano)))
		h.Write([]byte{0})
		h.Write([]byte(itoa64(fi.Size())))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (b *Bridge) watchState(ctx context.Context) {
	paths := []string{
		settings.Path(),
		provider.Path(),
		plugin.ListPath(),
		settings.Dir() + string(os.PathSeparator) + "gateway.json",
	}
	last := fileStamp(paths...)
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := fileStamp(paths...)
			if now == last {
				continue
			}
			last = now
			b.publishState()
		}
	}
}

func (b *Bridge) watchPlugins(ctx context.Context) {
	listPath := plugin.ListPath()
	dir := plugin.Dir()
	last := fileStamp(listPath, dir)
	t := time.NewTicker(700 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := fileStamp(listPath, dir)
			if now == last {
				continue
			}
			last = now
			b.emit.publish("plugin.install", b.pluginSnapshot())
		}
	}
}

func (b *Bridge) pluginSnapshot() pluginEventData {
	list := plugin.Load()
	items := make([]pluginEventItem, 0, len(list.Plugins))
	for _, e := range list.Plugins {
		items = append(items, pluginEventItem{Spec: e.Spec, Package: plugin.PackageName(e.Spec), Off: e.Off})
	}
	return pluginEventData{At: time.Now().UnixMilli(), Count: len(items), Plugins: items}
}
