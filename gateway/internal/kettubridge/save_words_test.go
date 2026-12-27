package kettubridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSaveWordsUsesNativeSelection(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "words.txt")
	picker := &fakeDialogs{savePath: dst}
	b := newNativeTestBridge(t, picker)
	params := map[string]string{"text": "one\ntwo\n", "defaultName": "words.txt", "path": dst + ".ignored"}
	for _, text := range []string{"one\ntwo\n", "replacement\n"} {
		params["text"] = text
		if _, err := rpcCall(t, b, "bridge.saveWords", params); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != text {
			t.Fatal("wrong word list or destination")
		}
	}
	picker.savePath = ""
	params["text"] = "canceled"
	out, err := rpcCall(t, b, "bridge.saveWords", params)
	var result struct{ Canceled bool }
	if err != nil || json.Unmarshal(out, &result) != nil || !result.Canceled {
		t.Fatal("missing picker cancellation")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "replacement\n" {
		t.Fatal("canceled picker changed file")
	}
}

func TestSaveWordsChangedDestination(t *testing.T) {
	for _, action := range []string{"create", "replace", "cancel"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			dst := filepath.Join(dir, "words.txt")
			b := newNativeTestBridge(t, &fakeDialogs{savePath: dst})
			if action != "create" {
				if err := os.WriteFile(dst, []byte("initial"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			// Hold just the commit, so the actual native call has already captured
			// its selection by the time the temporary file appears.
			func() {
				exportCommitMu.Lock()
				defer exportCommitMu.Unlock()
				go func() { _, err := b.handleSaveWords(ctx, []byte(`{"text":"stale"}`)); done <- err }()
				deadline := time.Now().Add(3 * time.Second)
				for {
					if files, _ := filepath.Glob(filepath.Join(dir, ".export-*.tmp")); len(files) == 1 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("word save did not reach staging")
					}
					time.Sleep(time.Millisecond)
				}
				if action == "cancel" {
					cancel()
					return
				}
				if err := os.WriteFile(dst, []byte("newer"), 0600); err != nil {
					t.Fatal(err)
				}
			}()
			if err := <-done; err == nil {
				t.Fatal("stale save succeeded")
			}
			want := "newer"
			if action == "cancel" {
				want = "initial"
			}
			if got, err := os.ReadFile(dst); err != nil || string(got) != want {
				t.Fatal("original or newer file was replaced")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
				t.Fatal("temporary file leaked")
			}
		})
	}
}

func TestPublishNewWithoutReplacement(t *testing.T) {
	dir := t.TempDir()
	path, tmp := filepath.Join(dir, "final"), filepath.Join(dir, "temp")
	if err := os.WriteFile(tmp, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishNew(tmp, path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// A hard link would leave the source name present before deferred cleanup.
		if _, err := os.Stat(tmp); !os.IsNotExist(err) {
			t.Fatal("Windows publication must move, not link")
		}
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishNew(other, path); !os.IsExist(err) {
		t.Fatalf("expected name collision, got %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "first" {
		t.Fatal("overwrote existing file")
	}
}
