package kettubridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProviderProbeDoesNotHoldProviderTransaction(t *testing.T) {
	for _, tc := range []struct {
		action, body string
	}{
		{"test", `{"id":"saved"}`},
		{"test", `{"id":"saved","typed":true,"test":["model"]}`},
		{"test", `{"draft":"saved","new":true,"copyOf":"saved"}`},
		{"test", `{"new":true}`},
		{"teststop", `{"run":"stop"}`},
		{"list", `{"id":"saved"}`},
		{"detect", `{"new":true}`},
		{"detect", `{"new":true,"copyOf":"saved"}`},
		{"detect", `{"id":"saved","decide":"mock"}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/provider/"+tc.action, nil)
		if p, s := writeStores(req, []byte(tc.body)); p || s {
			t.Errorf("%s %s held a store transaction: providers=%t settings=%t", tc.action, tc.body, p, s)
		}
	}
}

func TestProviderProbeAllowsConcurrentGroupWrite(t *testing.T) {
	entered, release, pinned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/provider/test" {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		if r.URL.Path == "/api/groups/pin" {
			close(pinned)
		}
	}))
	probeDone := make(chan error, 1)
	go func() {
		_, err := b.serveHTTP(t.Context(), httpRequestParams{Method: "POST", Path: "/api/provider/test", Body: json.RawMessage(`{"id":"saved"}`)})
		probeDone <- err
	}()
	<-entered
	pinDone := make(chan error, 1)
	go func() {
		_, err := b.serveHTTP(t.Context(), httpRequestParams{Method: "POST", Path: "/api/groups/pin", Body: json.RawMessage(`{}`)})
		pinDone <- err
	}()
	select {
	case err := <-pinDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("group write queued behind provider network probe")
	}
	select {
	case <-pinned:
	default:
		t.Fatal("group write did not reach handler while probe was blocked")
	}
	close(release)
	if err := <-probeDone; err != nil {
		t.Fatal(err)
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
