package kettubridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

func TestProviderProbeStores(t *testing.T) {
	for _, tc := range []struct {
		action, body string
		writes       bool
	}{
		{"test", `{"id":"saved"}`, true},
		{"test", `{"id":"saved","typed":true,"test":["model"]}`, true},
		{"test", `{"id":"draft","new":true,"copyOf":"saved"}`, false},
		{"test", `{"new":true}`, false},
		{"teststop", `{"run":"stop"}`, false},
		{"list", `{"id":"saved"}`, false},
		{"detect", `{"new":true}`, false},
		{"detect", `{"new":true,"copyOf":"saved"}`, true},
		{"detect", `{"id":"saved","decide":"mock"}`, false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/provider/"+tc.action, nil)
		if p, s := writeStores(req, []byte(tc.body)); p != tc.writes || s {
			t.Errorf("%s %s: providers=%t settings=%t", tc.action, tc.body, p, s)
		}
	}
}

func TestSavedProbeKeepsConcurrentPin(t *testing.T) {
	// Reproduce the read / replace in dropGonePicks without contacting a provider.
	read, release := make(chan struct{}), make(chan struct{})
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/provider/test":
			var probe struct {
				ID  string
				New bool
			}
			if err := json.NewDecoder(r.Body).Decode(&probe); err != nil {
				t.Error(err)
				return
			}
			if probe.New {
				return
			}
			var file struct {
				Providers []provider.Provider `json:"providers"`
				Groups    []provider.Group    `json:"groups"`
			}
			data, err := os.ReadFile(provider.Path())
			if err != nil || json.Unmarshal(data, &file) != nil || len(file.Providers) != 1 || file.Providers[0].ID != probe.ID {
				t.Error("bad synthetic provider")
				return
			}
			close(read)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			file.Providers[0].Models = []string{"kept"}
			next, err := json.Marshal(file)
			if err != nil {
				t.Error(err)
				return
			}
			if err := os.WriteFile(provider.Path(), next, 0600); err != nil {
				t.Error(err)
			}
		case "/api/groups/pin":
			if err := provider.PinGroup("demo", true); err != nil {
				t.Error(err)
			}
		case "/api/provider/teststop":
			close(release)
		}
	}))
	seed := `{"providers":[{"id":"saved","models":["gone","kept"]}],"groups":[{"id":"demo","name":"Demo"}]}`
	if err := os.WriteFile(provider.Path(), []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(path, body string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := b.serveHTTP(t.Context(), httpRequestParams{Method: "POST", Path: "/api/" + path, Body: json.RawMessage(body)})
			done <- err
		}()
		return done
	}
	wait := func(done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("handler blocked")
		}
	}
	test := call("provider/test", `"{\"id\":\"saved\",\"run\":\"probe\"}"`)
	select {
	case <-read:
	case <-time.After(2 * time.Second):
		t.Fatal("saved probe did not start")
	}
	pin := call("groups/pin", `{}`)
	wait(call("provider/test", `{"new":true,"copyOf":"saved"}`))
	wait(call("provider/list", `{}`))
	select {
	case <-pin:
		t.Fatal("pin overlapped a stale picks snapshot")
	case <-time.After(30 * time.Millisecond):
	}
	wait(call("provider/teststop", `{"run":"probe"}`))
	wait(test)
	wait(pin)
	var got struct {
		Providers []provider.Provider
		Groups    []provider.Group
	}
	data, err := os.ReadFile(provider.Path())
	if err != nil || json.Unmarshal(data, &got) != nil || len(got.Groups) != 1 || !got.Groups[0].Pinned || len(got.Providers) != 1 || len(got.Providers[0].Models) != 1 || got.Providers[0].Models[0] != "kept" {
		t.Fatal("lost the pin or updated model picks")
	}
}

func TestCanceledSavedProbeSkipsHandler(t *testing.T) {
	b := newTestBridge(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("canceled probe reached handler") }))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.serveHTTP(ctx, httpRequestParams{Method: "POST", Path: "/api/provider/test", Body: json.RawMessage(`{"id":"saved"}`)}); err == nil {
		t.Fatal("cancellation not returned")
	}
}
