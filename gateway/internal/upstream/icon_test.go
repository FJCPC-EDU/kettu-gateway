package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

var (
	sampleICO = []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10, 0x00, 0x00, 0x01, 0x00, 0x20, 0x00, 0x00, 0x00}
	samplePNG = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	sampleJPG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	sampleWBP = []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	sampleSVG = []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`)
)

func TestFetchIcon_DirectFaviconICO(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.Header().Set("Content-Type", "image/x-icon")
			_, _ = w.Write(sampleICO)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	res := FetchIcon(context.Background(), srv.Client(), srv.URL+"/v1/chat/completions")
	if !res.OK {
		t.Fatalf("expected OK=true, got detail=%q", res.Detail)
	}
	wantPrefix := "data:image/x-icon;base64,"
	if !strings.HasPrefix(res.IconDataURL, wantPrefix) {
		t.Fatalf("expected prefix %q, got %q", wantPrefix, res.IconDataURL)
	}
	gotBytes, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(res.IconDataURL, wantPrefix))
	if err != nil || !bytes.Equal(gotBytes, sampleICO) {
		t.Fatalf("decoded icon bytes mismatch: err=%v len=%d", err, len(gotBytes))
	}
	if res.SourceURL != srv.URL+"/favicon.ico" {
		t.Fatalf("expected SourceURL=%q, got %q", srv.URL+"/favicon.ico", res.SourceURL)
	}
}

func TestFetchIcon_HTMLDiscoveryAndPriority(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <link rel="stylesheet" href="/app.css">
  <link rel="icon" href="/icons/small.png">
  <link rel="shortcut icon" href="/icons/shortcut.ico">
  <link rel="apple-touch-icon" href="assets/brand-apple.png">
</head>
<body>hello</body>
</html>`))
		case "/assets/brand-apple.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(samplePNG)
		case "/icons/small.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(samplePNG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res := FetchIcon(context.Background(), srv.Client(), srv.URL+"/v1")
	if !res.OK {
		t.Fatalf("expected OK=true, got detail=%q", res.Detail)
	}
	if !strings.HasPrefix(res.IconDataURL, "data:image/png;base64,") {
		t.Fatalf("unexpected data URL: %q", res.IconDataURL)
	}
	if res.SourceURL != srv.URL+"/assets/brand-apple.png" {
		t.Fatalf("expected apple-touch-icon to win priority, got SourceURL=%q", res.SourceURL)
	}
}

func TestFetchIcon_RejectsFakeHTML404Page(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Server returns 200 OK with an HTML 404 SPA fallback for every path.
		w.Header().Set("Content-Type", "image/x-icon")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>404 Not Found</title></head><body>Not Found</body></html>`))
	}))
	defer srv.Close()

	res := FetchIcon(context.Background(), srv.Client(), srv.URL)
	if res.OK {
		t.Fatalf("expected OK=false for HTML disguised as icon, got %+v", res)
	}
	if res.IconDataURL != "" {
		t.Fatalf("expected empty IconDataURL on failure, got %q", res.IconDataURL)
	}
	if res.Detail == "" {
		t.Fatalf("expected non-empty Detail on failure")
	}
}

func TestFetchIcon_RejectsOversizedIconAndFallsBack(t *testing.T) {
	oversized := make([]byte, types.MaxIconBytes+128)
	copy(oversized, samplePNG)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/favicon.ico":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(oversized)
		case "/favicon.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(oversized)
		case "/favicon.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write(sampleSVG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Should skip oversized /favicon.ico and /favicon.png, then succeed on /favicon.svg.
	res := FetchIcon(context.Background(), srv.Client(), srv.URL)
	if !res.OK {
		t.Fatalf("expected fallback to /favicon.svg to succeed, got detail=%q", res.Detail)
	}
	if !strings.HasPrefix(res.IconDataURL, "data:image/svg+xml;base64,") {
		t.Fatalf("expected svg data URL, got %q", res.IconDataURL)
	}
	if res.SourceURL != srv.URL+"/favicon.svg" {
		t.Fatalf("expected SourceURL=%q, got %q", srv.URL+"/favicon.svg", res.SourceURL)
	}

	// If all candidates are oversized, FetchIcon must fail cleanly.
	srvOnlyBig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(oversized)
			return
		}
		http.NotFound(w, r)
	}))
	defer srvOnlyBig.Close()

	resBig := FetchIcon(context.Background(), srvOnlyBig.Client(), srvOnlyBig.URL)
	if resBig.OK {
		t.Fatalf("expected OK=false when icon exceeds 32 KB limit, got %+v", resBig)
	}
}

func TestFetchIcon_RedirectLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var step int
		if _, err := fmt.Sscanf(r.URL.Path, "/r/%d", &step); err == nil {
			if step < 5 {
				http.Redirect(w, r, fmt.Sprintf("/r/%d", step+1), http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(samplePNG)
			return
		}
		if r.URL.Path == "/favicon.ico" {
			http.Redirect(w, r, "/r/1", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	res := FetchIcon(context.Background(), srv.Client(), srv.URL)
	if res.OK {
		t.Fatalf("expected redirect chain > 3 to be rejected, got %+v", res)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchIcon_SubdomainFallbackToRootDomain(t *testing.T) {
	var requested []string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			requested = append(requested, r.URL.String())
			rec := httptest.NewRecorder()
			if r.URL.Host == "deepseek.com" && r.URL.Path == "/favicon.ico" {
				rec.Header().Set("Content-Type", "image/x-icon")
				_, _ = rec.Write(sampleICO)
			} else {
				rec.WriteHeader(http.StatusNotFound)
			}
			resp := rec.Result()
			resp.Request = r
			return resp, nil
		}),
	}

	res := FetchIcon(context.Background(), client, "https://api.deepseek.com/v1")
	if !res.OK {
		t.Fatalf("expected subdomain fallback to succeed, got detail=%q (tried=%v)", res.Detail, requested)
	}
	if res.SourceURL != "https://deepseek.com/favicon.ico" {
		t.Fatalf("expected root domain favicon, got %q", res.SourceURL)
	}
}

func TestDeriveRootOrigin(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://api.deepseek.com/v1", "https://deepseek.com"},
		{"https://ark.cn-beijing.volces.com/api/v3", "https://volces.com"},
		{"https://api.example.co.uk/v1", "https://example.co.uk"},
		{"https://api.foo.com.cn/v1", "https://foo.com.cn"},
		{"https://openai.com/v1", ""},
		{"http://127.0.0.1:8080/v1", ""},
		{"http://localhost:11434/v1", ""},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.in)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", tc.in, err)
		}
		got := deriveRootOrigin(u)
		if got != tc.want {
			t.Errorf("deriveRootOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDetectIconMIME(t *testing.T) {
	cases := []struct {
		name string
		ct   string
		data []byte
		want string
		ok   bool
	}{
		{"png", "application/octet-stream", samplePNG, "image/png", true},
		{"ico", "application/octet-stream", sampleICO, "image/x-icon", true},
		{"jpeg", "image/jpeg", sampleJPG, "image/jpeg", true},
		{"webp", "image/webp", sampleWBP, "image/webp", true},
		{"svg", "image/svg+xml", sampleSVG, "image/svg+xml", true},
		{"html", "image/png", []byte("<html><body>404</body></html>"), "", false},
		{"plain text", "text/plain", []byte("not found"), "", false},
	}
	for _, tc := range cases {
		got, ok := detectIconMIME(tc.ct, tc.data)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
