package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/gateway/internal/kettubridge"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gui"
)

// gatewayRunner owns the gateway listener this process serves so the
// Gateway page's Restart button can stop the running gateway and start a
// fresh one in place.
//
// The vendored GUI restarts its own gateway through the unexported
// served/servedRun the desktop app fills in. kettugw starts the gateway
// itself and only hands the pointer to gui.Handler, so that restart path
// started a second listener on the held port, failed to bind, cleared the
// GUI's served pointer and left the page saying another gateway served it.
// Restart goes through this runner instead (see gatewayRestartHandler).
type gatewayRunner struct {
	mu      sync.Mutex
	parent  context.Context
	win     kettubridge.Windows
	current atomic.Pointer[gateway.Server]
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool
}

func newGatewayRunner(parent context.Context, win kettubridge.Windows, gw *gateway.Server) *gatewayRunner {
	r := &gatewayRunner{parent: parent, win: win}
	if gw != nil {
		r.current.Store(gw)
		ctx, cancel := context.WithCancel(parent)
		done := make(chan struct{})
		r.cancel, r.done = cancel, done
		go func() {
			defer close(done)
			defer r.current.CompareAndSwap(gw, nil)
			if err := gw.ListenAndServe(ctx); err != nil {
				// A bind error leaves the control plane alive, as the old
				// gateway did: the UI can still read state and change the port.
				log.Printf("[kettugw] gateway: %v", err)
			}
		}()
	}
	return r
}

func (r *gatewayRunner) Addr() string {
	if gw := r.current.Load(); gw != nil && r.parent.Err() == nil {
		if addr := gw.Addr(); r.current.Load() == gw {
			return addr
		}
	}
	return ""
}

// Stop ends the gateway this runner serves and waits for it, up to timeout.
func (r *gatewayRunner) Stop(timeout time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	return r.stopLocked(timeout)
}

func (r *gatewayRunner) stopLocked(timeout time.Duration) bool {
	if r.cancel == nil {
		return true
	}
	// Shutdown stops accepting before it finishes draining existing calls.
	r.current.Store(nil)
	r.cancel()
	select {
	case <-r.done:
		r.cancel, r.done = nil, nil
		return true
	case <-time.After(timeout):
		return false
	}
}

// Restart stops the gateway this runner serves and starts a fresh one on
// the saved address, answering in the shape the Gateway page's status card
// reads ({ok, reason, error, port}).
func (r *gatewayRunner) Restart() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped || r.parent.Err() != nil {
		return map[string]any{"ok": false, "reason": "error", "error": "gateway is shutting down"}
	}
	if !r.stopLocked(15 * time.Second) {
		return map[string]any{"ok": false, "reason": "error", "error": "the running gateway did not stop in time"}
	}
	gw := gateway.New()
	ctx, cancel := context.WithCancel(r.parent)
	done := make(chan struct{})
	errCh := make(chan error, 1)
	r.current.Store(gw)
	r.cancel, r.done = cancel, done
	r.registerServed(gw)
	go func() {
		defer close(done)
		defer r.current.CompareAndSwap(gw, nil)
		errCh <- gw.ListenAndServe(ctx)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-errCh:
			cancel()
			<-done
			out := map[string]any{"ok": false, "reason": "taken", "port": gateway.Port()}
			if err != nil {
				out["error"] = err.Error()
			}
			return out
		default:
		}
		if r.Addr() != "" {
			break
		}
		if time.Now().After(deadline) {
			r.stopLocked(2 * time.Second)
			return map[string]any{"ok": false, "reason": "taken", "port": gateway.Port(), "error": "the gateway did not answer after restarting"}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return map[string]any{"ok": true}
}

// registerServed updates the vendored GUI's served gateway pointer. There is
// no exported setter upstream, and calling gui.Handler with the new server
// stores it (internal/gui/api.go Handler: if gw != nil { served.Store(gw) }),
// so the status, recent calls, lanes and port changes follow the new server.
func (r *gatewayRunner) registerServed(gw *gateway.Server) {
	if gw != nil {
		gui.Handler(r.win, gw)
	}
}

// gatewayRestartHandler answers POST /api/gateway/restart for the embedded
// gateway. A successful port change can also recover a failed initial bind.
func gatewayRestartHandler(next http.Handler, runner *gatewayRunner) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/gateway/restart" {
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(runner.Restart())
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/settings/port" && runner.Addr() == "" {
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			if rec.Code/100 == 2 && runner.Addr() == "" {
				if result := runner.Restart(); result["ok"] != true {
					http.Error(rw, "Gateway could not bind the selected port", http.StatusConflict)
					return
				}
			}
			for k, v := range rec.Header() {
				rw.Header()[k] = v
			}
			rw.WriteHeader(rec.Code)
			_, _ = rw.Write(rec.Body.Bytes())
			return
		}
		next.ServeHTTP(rw, r)
	})
}
