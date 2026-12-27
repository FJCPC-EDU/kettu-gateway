package kettubridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/usage"
)

func TestMigrationRetryOnceAndForce(t *testing.T) {
	b := newTestBridge(t, nil)
	run := func(force bool) MigrationReport {
		t.Helper()
		raw, err := rpcCall(t, b, "bridge.migration", map[string]bool{"force": force})
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ Report MigrationReport }
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result.Report
	}
	if run(false).Port.Written {
		t.Fatal("re-saved existing settings without legacy data")
	}
	if _, err := os.Stat(filepath.Join(b.DataDir(), migrationReport)); !os.IsNotExist(err) {
		t.Fatal("no-op migration wrote report")
	}
	writeLegacyConfig(t, b, "bad")
	if run(false).OK {
		t.Fatal("invalid legacy config accepted")
	}
	writeLegacyConfig(t, b, json.RawMessage(`{"version":1,"server":{"port":19191},"upstreams":[{"id":"mock","name":"Mock","authType":"api_key","protocols":{"chat":"http://127.0.0.1:19192/v1"},"apiKey":"fixture"}],"groups":[{"id":"demo","name":"Demo","members":[{"target":"mock/model"}]}]}`))
	if r := run(false); !r.OK || r.Counts.UpstreamsMigrated != 1 || r.Counts.GroupsMigrated != 1 {
		t.Fatalf("retry failed: %+v", r.Counts)
	}
	providers := filepath.Join(b.MagpieDir(), "providers.json")
	deleted := []byte(`{"providers":[],"groups":[]}`)
	if err := os.WriteFile(providers, deleted, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.MagpieDir(), "settings.json"), []byte(`{"port":19193}`), 0600); err != nil {
		t.Fatal(err)
	}
	legacy, err := os.ReadFile(filepath.Join(b.DataDir(), legacyConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyConfig(t, b, "bad")
	if run(true).OK {
		t.Fatal("forced failure not returned")
	}
	writeLegacyConfig(t, b, json.RawMessage(legacy))
	run(false)
	if data, err := os.ReadFile(providers); err != nil || !bytes.Equal(data, deleted) || readSettingsPort(t, b) != 19193 {
		t.Fatal("replayed deleted providers, groups or port")
	}
	if !run(true).OK || readSettingsPort(t, b) != 19191 || len(readProvidersJSON(t, b)["providers"].([]any)) != 1 {
		t.Fatal("force did not reimport")
	}
}

func TestSharedWriteTransactions(t *testing.T) {
	for _, paths := range [][2]string{
		{"/api/settings/port", "/api/settings/cors"}, {"/api/provider/save", "/api/groups/save"},
		{"/api/settings/port", "/api/login/forget"},
		{"/api/settings/port", "/api/login/forget-many"},
		{"/api/settings/port", "/api/provider/forget"},
		{"/api/settings/port", "/api/groups/import"},
		{"/api/settings/port", "/api/groups/restore"},
		{"/api/settings/port", "/api/importapps"},
		{"/api/provider/test", "/api/groups/pin"},
		{"/api/provider/detect", "/api/groups/pin"},
		{"/api/plugins/add", "/api/groups/pin"},
		{"/api/plugins/remove", "/api/groups/pin"},
		{"/api/plugins/batch-remove", "/api/groups/pin"},
		{"/api/backup/import", "/api/groups/pin"},
		{"/api/davsync/restore", "/api/settings/port"},
		{"/api/settings/search-api", "/api/groups/pin"},
		{"/api/settings/search-keys", "/api/groups/pin"},
		{"/api/settings/port", "/api/privacy-model"},
		{"/api/settings/port", "/api/image-reader"},
		{"/api/settings/archive", "/api/providers/groups"},
		{"/api/settings/archive", "/api/providers/groups/fold"},
		{"/api/settings/archive", "/api/groups/defaults"},
	} {
		t.Run(paths[0]+paths[1], func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			second := make(chan struct{})
			b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					return
				}
				switch r.URL.Path {
				case paths[0]:
					close(entered)
					<-release
				case paths[1]:
					close(second)
				}
			}))
			call := func(method, path string) {
				_, err := b.serveHTTP(t.Context(), httpRequestParams{Method: method, Path: path, Body: json.RawMessage(`{"id":"saved"}`)})
				if err != nil {
					t.Error(err)
				}
			}
			var wg sync.WaitGroup
			wg.Go(func() { call("POST", paths[0]) })
			<-entered
			wg.Go(func() { call("POST", paths[1]) })
			fast := make(chan struct{})
			wg.Go(func() {
				call("GET", "/api/settings")
				call("GET", "/api/privacy-model")
				call("GET", "/api/image-reader")
				call("GET", "/api/plugins")
				call("GET", "/api/plugins/scan")
				call("POST", "/api/plugins/check")
				call("POST", "/api/backup/look")
				call("POST", "/api/davsync/preview")
				call("POST", "/api/groups/like")
				call("POST", "/api/groups/draft")
				call("POST", "/api/provider/teststop")
				call("POST", "/api/provider/list")
				close(fast)
			})
			select {
			case <-fast:
			case <-time.After(time.Second):
				t.Error("reads or probes blocked by unrelated write")
			}
			select {
			case <-second:
				t.Error("overlapping writes to same store")
			case <-time.After(30 * time.Millisecond):
			}
			close(release)
			wg.Wait()
		})
	}
}

func TestUIStateParallelKeys(t *testing.T) {
	b := newTestBridge(t, nil)
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			_, err := b.handleUIStateSet([]byte(fmt.Sprintf(`{"key":"k%d","value":%d}`, i, i)))
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	doc, err := b.loadUIStateLocked()
	var values map[string]int
	if err != nil || json.Unmarshal(doc.State, &values) != nil || len(values) != 24 {
		t.Fatalf("lost key updates: %d", len(values))
	}
}

func TestSaveExportOnlyVerifiedBytes(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "chosen.json")
	dialog := &fakeDialogs{savePath: dst}
	route, mime, body, code := "/api/archive/file", "application/json", "", 200
	calls := 0
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != route || r.URL.Query().Get("id") != "example" {
			t.Error("wrong request")
		}
		w.Header().Set("Content-Type", mime)
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	b.dialogs = dialog
	save := func(wantErr bool) {
		t.Helper()
		out, err := rpcCall(t, b, "bridge.saveExport", map[string]string{"route": route, "query": "id=example"})
		if (err != nil) != wantErr || len(out) > 1024 {
			t.Fatalf("unexpected result: %d bytes, %v", len(out), err)
		}
	}
	check := func(want string) {
		t.Helper()
		data, err := os.ReadFile(dst)
		if err != nil || string(data) != want {
			t.Fatal("destination changed or incomplete")
		}
	}
	if err := os.WriteFile(dst, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, code = range []int{404, 500, 200} {
		body = `{"error":"not an archive"}`
		save(true)
		check("before")
	}
	body = `{"id":"day/example","request":{"body":"` + strings.Repeat("a", 2<<20) + `"},"response":{}}`
	save(false)
	check(body)
	if len(b.transfers.entries) != 0 {
		t.Error("export went through transfer cache")
	}
	route, mime = "/api/usage/requests.csv", "text/csv; charset=utf-8"
	before := body
	body = "unavailable"
	save(true)
	check(before)
	var csv bytes.Buffer
	if err := usage.WriteCSV(&csv, nil); err != nil {
		t.Fatal(err)
	}
	body = csv.String()
	code = 500
	save(true)
	check(before)
	code = 200
	save(false)
	check(body)
	prior := calls
	dialog.savePath = ""
	save(false)
	route = "/api/state"
	save(true)
	if calls != prior {
		t.Error("canceled or arbitrary export reached handler")
	}
	check(body)
}

func TestServeCancelOpenInput(t *testing.T) {
	started, aborted := make(chan struct{}), make(chan struct{})
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done(); close(aborted) }))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	in, send := io.Pipe()
	defer send.Close()
	done := make(chan error, 1)
	go func() { done <- b.Serve(ctx, in, io.Discard) }()
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":"draft","method":"http.request","params":{"method":"POST","path":"/api/groups/draft"}}`)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("draft not started")
	}
	fmt.Fprintln(send, `{"jsonrpc":"2.0","method":"cancel","params":{"id":"draft"}}`)
	select {
	case <-aborted:
	case <-time.After(time.Second):
		t.Fatal("cancel not propagated")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("open stdin blocked shutdown")
	}
}

func TestChunkStatusBudgetAndIdleExpiry(t *testing.T) {
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for _, h := range []string{"Tag", "Same", "Delta"} {
			w.Header().Set("X-Magpie-"+h, "present")
		}
		w.WriteHeader(422)
		io.WriteString(w, strings.Repeat("x", httpInlineLimit+1))
	}))
	raw, err := rpcCall(t, b, "http.request", map[string]string{"path": "/api/state"})
	if err != nil {
		t.Fatal(err)
	}
	var meta httpChunkedResponse
	if json.Unmarshal(raw, &meta) != nil || !meta.Chunked || meta.Status != 422 || meta.Headers["content-type"] != "application/json" {
		t.Fatal("lost chunk metadata")
	}
	for _, h := range []string{"tag", "same", "delta"} {
		if meta.Headers["x-magpie-"+h] != "present" {
			t.Fatal(h)
		}
	}
	s := b.transfers
	// Reuse a backing array so exercising the byte budget doesn't require 128 MiB.
	part := make([]byte, 5<<20)
	var last string
	for range 26 {
		last = s.put(part)
	}
	if s.bytes > transferBudget || len(s.order) >= 26 {
		t.Fatal("byte budget not applied")
	}
	for range 2 {
		if _, ok := s.get(last); !ok {
			t.Fatal("retry lost")
		}
	}
	s.mu.Lock()
	for _, entry := range s.entries {
		entry.createdAt = time.Now().Add(-transferTTL)
	}
	s.timer.Reset(time.Millisecond)
	s.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		empty := len(s.entries) == 0 && s.bytes == 0 && s.timer == nil
		s.mu.Unlock()
		if empty {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("idle transfers not released")
}

func TestForeignListenerCannotBeRegistered(t *testing.T) {
	b := newTestBridge(t, nil)
	foreign, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	t.Setenv("MAGPIE_ADDR", foreign.Addr().String())
	own := ""
	b.listenerAddr = func() string { return own }
	if b.snapshotState().Running {
		t.Fatal("other process counted as our gateway")
	}
	if _, err := rpcCall(t, b, "bridge.exportInfo", nil); err == nil || err.Code != CodeConflict {
		t.Fatal("sync accepted while stopped")
	} else if data, ok := err.Data.(map[string]bool); !ok || !data["listenerDown"] {
		t.Fatal("missing listener-specific conflict marker")
	}
	own = "127.0.0.1:19555"
	state := b.snapshotState()
	info, err := b.handleExportInfo(nil)
	if err != nil || !state.Running || state.Port != 19555 || state.Network.GatewayPort != 19555 || info.Provider.BaseURL != state.BaseURL {
		t.Fatal("wrong listener after recovery")
	}
	own = ""
	if b.snapshotState().Running {
		t.Fatal("stale listener after failed restart")
	}
}

func TestServeBoundedWhenHandlerIgnoresCancel(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	b := newTestBridge(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(started); <-release }))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	in, send := io.Pipe()
	defer send.Close()
	done := make(chan error, 1)
	go func() { done <- b.Serve(ctx, in, io.Discard) }()
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":"slow","method":"http.request","params":{"path":"/api/slow"}}`)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2500 * time.Millisecond):
		t.Fatal("stuck waiting for a handler")
	}
}
