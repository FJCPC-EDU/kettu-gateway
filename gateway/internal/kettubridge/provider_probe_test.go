package kettubridge

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestThreeSavedProbesOverlapAndLeaveGroupWritesFree(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan string, 3)
	release := make(chan struct{})
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/provider/test" {
			var probe struct{ Account string }
			if err := json.NewDecoder(r.Body).Decode(&probe); err != nil {
				t.Error(err)
				return
			}
			entered <- probe.Account
			// All three vendor requests must fit in one network interval.
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	call := func(path string, body json.RawMessage) <-chan error {
		done := make(chan error, 1)
		go func() {
			r, err := b.serveHTTP(ctx, httpRequestParams{Method: "POST", Path: path, Body: body})
			if err == nil && r.status != http.StatusNoContent {
				t.Errorf("%s: unexpected status %d", path, r.status)
			}
			done <- err
		}()
		return done
	}
	var probes []<-chan error
	for _, account := range []string{"alpha", "beta", "gamma"} {
		probes = append(probes, call("/api/provider/test", json.RawMessage(`{"id":"saved","test":["fake-model"],"account":"`+account+`"}`)))
	}
	seen := map[string]bool{}
	for range probes {
		select {
		case account := <-entered:
			seen[account] = true
		case <-ctx.Done():
			t.Fatal("three saved probes could not enter the simulated network wait together")
		}
	}
	if len(seen) != len(probes) {
		t.Fatal("expected three distinct account probes")
	}
	for _, path := range []string{"/api/groups/pin", "/api/provider/teststop"} {
		select {
		case err := <-call(path, json.RawMessage(`{}`)):
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatalf("%s queued behind provider network probes", path)
		}
	}
	close(release)
	for _, done := range probes {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("probe did not complete within the common deadline")
		}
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
