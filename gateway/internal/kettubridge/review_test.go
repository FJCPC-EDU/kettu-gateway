package kettubridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDamagedMigrationReportBlocksReplay(t *testing.T) {
	b := newTestBridge(t, nil)
	before := readSettingsPort(t, b)
	noop, _, _ := b.prepareMigration()
	noop.FinishedAt = noop.StartedAt
	legacy, err := json.Marshal(noop)
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyConfig(t, b, json.RawMessage(`{"version":1,"server":{"port":19191}}`))
	path := filepath.Join(b.DataDir(), migrationReport)
	for _, data := range []string{"", " \n", "null", "{", "{}", `{"ok":false}`, `{"version":1,"errors":["failed"]}`,
		strings.Replace(string(legacy), `"configFound":false`, `"configFound":null`, 1),
		strings.Replace(string(legacy), `"migrated":false,`, "", 1)} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := rpcCall(t, b, "bridge.migration", nil); err == nil || err.Code != CodeConflict {
			t.Fatalf("damaged marker accepted: %q", data)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != data || readSettingsPort(t, b) != before {
			t.Fatal("migration changed data before confirmation")
		}
	}
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := rpcCall(t, b, "bridge.migration", nil); err != nil || readSettingsPort(t, b) != 19191 {
		t.Fatal("a valid 0.3.1 no-op prevented the first import")
	}
}

func TestWriteStoreOwnership(t *testing.T) {
	for _, tc := range []struct {
		providers, settings bool
		paths               []string
	}{
		{false, true, []string{"settings/port", "settings/archive", "privacy-model", "image-reader", "agents/here", "usefor/hint", "window/quit", "window/ontop", "skydive/on", "skydive/prefs", "library/servers/hub-note", "library/servers/hub-tools", "library/servers/hub-code", "library/servers/no-track"}},
		{false, false, []string{"groups/like", "groups/preview", "plugin-pages/read", "plugin-pages/framed", "masking/preview", "masking/words/export"}},
		{false, false, []string{"provider/pushlook", "provider/pushupdate", "provider/libraryback", "provider/key", "provider/models", "provider/test", "provider/detect", "provider/teststop", "provider/list"}},
		{false, true, []string{"plugins/builtin", "usage/clear", "provider-keys", "caller-keys/add-key"}},
		{true, false, []string{"plugins/add", "plugins/remove", "plugins/batch-remove", "settings/search-api", "settings/search-keys"}},
		{false, false, []string{"plugins/check", "plugins/choose", "backup/look", "davsync/preview", "davsync/upload", "settings/search-key", "settings/search-quota"}},
		{true, true, []string{"backup/import", "autobackup/restore", "davsync/save", "davsync/now", "davsync/sync-previewed", "davsync/undo-sync", "davsync/follow-server", "davsync/take-parked", "davsync/restore", "davsync/undo", "davsync/follow"}},
		{true, false, []string{"groups/pin", "providers/arrange", "usage/deleted", "signin/import", "signin/claude-token", "plugin-signin"}},
		{true, true, []string{"provider/save", "groups/save", "login/forget", "login/forget-many", "provider/forget", "importapps", "groups/import", "groups/restore"}},
	} {
		for _, path := range tc.paths {
			req := httptest.NewRequest(http.MethodPost, "/api/"+path+"?test=1", nil)
			if p, s := writeStores(req); p != tc.providers || s != tc.settings {
				t.Errorf("POST %s: providers=%t settings=%t", path, p, s)
			}
			req.Method = http.MethodGet
			if p, s := writeStores(req); p || s {
				t.Errorf("GET %s took a write lock", path)
			}
		}
	}
}

func TestLegacyLANReadsTakeSettingsLockOnlyForMigration(t *testing.T) {
	b := newTestBridge(t, nil)
	for _, tc := range []struct {
		data  string
		write bool
	}{
		{`{}`, false}, {`{"lanKey":"fixture"}`, true}, {`{"lanKey":"fixture","lanKeyId":"migrated"}`, false},
	} {
		if err := os.WriteFile(filepath.Join(b.MagpieDir(), "settings.json"), []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/api/settings", "/api/caller-keys"} {
			if p, s := writeStores(httptest.NewRequest(http.MethodGet, path, nil)); p || s != tc.write {
				t.Errorf("GET %s: providers=%t settings=%t", path, p, s)
			}
		}
	}
}

func TestGroupLookupsDoNotBlockProviderSave(t *testing.T) {
	paths := []string{"/api/provider/pushlook", "/api/provider/pushupdate", "/api/provider/libraryback"}
	for _, action := range []string{"community", "updates", "preview", "like", "public", "publish", "unpublish", "passover", "plan", "replay", "patterns", "share"} {
		paths = append(paths, "/api/groups/"+action)
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			entered, release, saved := make(chan struct{}), make(chan struct{}), make(chan struct{})
			b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/provider/save" {
					close(saved)
					return
				}
				close(entered)
				<-release
			}))
			done := make(chan error, 2)
			call := func(path string) {
				_, err := b.serveHTTP(t.Context(), httpRequestParams{Method: "POST", Path: path})
				done <- err
			}
			go call(path)
			<-entered
			go call("/api/provider/save")
			select {
			case <-saved:
			case <-time.After(time.Second):
				t.Error("lookup blocked save")
			}
			close(release)
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSlowExportCannotReplaceNewerSave(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprint(exists), func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "chosen.json")
			const newer = `{"id":"new","request":{},"response":{}}`
			if exists {
				if err := os.WriteFile(dst, bytes.Repeat([]byte("x"), len(newer)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			started, release := make(chan struct{}), make(chan struct{})
			b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("id") == "old" {
					close(started)
					<-release
					io.WriteString(w, strings.Replace(newer, "new", "old", 1))
					return
				}
				io.WriteString(w, newer)
			}))
			b.dialogs = &fakeDialogs{savePath: dst}
			save := func(id string) error {
				_, err := b.handleSaveExport(t.Context(), []byte(`{"route":"/api/archive/file","query":"id=`+id+`"}`))
				return err
			}
			done := make(chan error, 1)
			go func() { done <- save("old") }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("first save failed: %v", err)
			}
			err := save("new")
			close(release)
			if oldErr := <-done; err != nil || oldErr == nil {
				t.Fatalf("new: %v, old: %v", err, oldErr)
			}
			if got, err := os.ReadFile(dst); err != nil || string(got) != newer {
				t.Fatal("newer export lost")
			}
		})
	}
}

func TestCanceledWordSavePreservesOriginal(t *testing.T) {
	b := newTestBridge(t, nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "words.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"path": path, "text": "new", "overwrite": true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.handleSaveFile(ctx, raw); err == nil {
		t.Fatal("expected cancellation before rename")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatal("replaced original")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("temporary file left behind")
	}
}

func TestListenerIPv6StatusAndExport(t *testing.T) {
	b := newTestBridge(t, nil)
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	defer ln.Close()
	addr := ln.Addr().String()
	b.listenerAddr = func() string { return addr }
	state := b.snapshotState()
	info, err := b.handleExportInfo(nil)
	if err != nil || state.ListenHost != "::1" || state.BaseURL != "http://"+addr || info.Provider.BaseURL != state.BaseURL {
		t.Fatal("lost IPv6 endpoint")
	}
	addr = net.JoinHostPort("::", fmt.Sprint(state.Port))
	if got := b.snapshotState(); !got.LANEnabled || got.BaseURL != fmt.Sprintf("http://127.0.0.1:%d", state.Port) {
		t.Fatal("wildcard not normalized")
	}
}

func TestQueuedPickerCancellationRepliesOnce(t *testing.T) {
	busy, release := make(chan struct{}, 32), make(chan struct{})
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { busy <- struct{}{}; <-release }))
	b.dialogs = &fakeDialogs{savePath: "unused"}
	in, send := io.Pipe()
	out := make(frameSink, 128)
	done := make(chan error, 1)
	go func() { done <- b.Serve(t.Context(), in, out) }()
	for i := range 32 {
		fmt.Fprintf(send, `{"jsonrpc":"2.0","id":%d,"method":"http.request","params":{"path":"/api/test"}}`+"\n", i)
	}
	for range 32 {
		<-busy
	}
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":101,"method":"bridge.saveDialog"}`)
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":102,"method":"http.request","params":{"method":"POST","path":"/api/plugins/choose"}}`)
	for _, id := range []int{101, 102} {
		fmt.Fprintf(send, `{"jsonrpc":"2.0","method":"cancel","params":{"id":%d}}`+"\n", id)
	}
	seen := map[string]int{}
	check := func(line string) {
		var msg rpcResponse
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Error(err)
			return
		}
		id := string(msg.ID)
		if id == "" {
			return
		}
		seen[id]++
		switch id {
		case "101":
			var pick struct {
				Path     string
				Canceled bool
			}
			if json.Unmarshal(msg.Result, &pick) != nil || !pick.Canceled || pick.Path != "" {
				t.Error("missing canceled dialog result")
			}
		case "102":
			var result httpInlineResponse
			if json.Unmarshal(msg.Result, &result) != nil || result.Status != 200 || result.Body != `{"dir":""}` {
				t.Error("missing canceled directory result")
			}
		}
	}
	deadline := time.After(2 * time.Second)
wait:
	for len(seen) < 2 {
		select {
		case line := <-out:
			check(line)
		case <-deadline:
			t.Error("cancel waited for free slot")
			break wait
		}
	}
	close(release)
	send.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for len(out) > 0 {
		check(<-out)
	}
	if len(seen) != 34 || seen["101"] != 1 || seen["102"] != 1 {
		t.Fatalf("unexpected replies: %v", seen)
	}
}

func TestStreamLargeArchive(t *testing.T) {
	const prefix = `{"id":"test","request":{"body":"`
	const suffix = `"},"response":{}}`
	block := bytes.Repeat([]byte("a"), 32<<10)
	complete := true
	dst := filepath.Join(t.TempDir(), "large.json")
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, prefix)
		for range httpMaxResponseBytes / len(block) {
			if _, err := w.Write(block); err != nil {
				return
			}
		}
		if complete {
			io.WriteString(w, suffix)
		}
	}))
	b.dialogs = &fakeDialogs{savePath: dst}
	save := func() error {
		_, err := b.handleSaveExport(t.Context(), []byte(`{"route":"/api/archive/file"}`))
		return err
	}
	if err := save(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dst)
	if err != nil || before.Size() != httpMaxResponseBytes+int64(len(prefix+suffix)) || len(b.transfers.entries) != 0 {
		t.Fatal("large archive incomplete or cached")
	}
	complete = false
	if save() == nil {
		t.Fatal("truncated archive accepted")
	}
	if after, err := os.Stat(dst); err != nil || after.Size() != before.Size() || !os.SameFile(before, after) {
		t.Fatal("lost completed archive")
	}
}

func TestArchiveValidation(t *testing.T) {
	const prefix = `{"id":"example","request":{"body":"0123456789abcdef`
	const suffix = `"},"response":{}}`
	for _, bad := range []string{`\q`, `\u123X`, "\n", "\xff", `\`} {
		if validArchive(t.Context(), strings.NewReader(prefix+bad+suffix)) {
			t.Errorf("accepted malformed string: %q", bad)
		}
	}
	good := prefix + `中文\n\u00ff\"` + suffix
	if !validArchive(t.Context(), strings.NewReader(good)) || validArchive(t.Context(), strings.NewReader(good+"{}")) {
		t.Error("expected one complete archive")
	}
}
