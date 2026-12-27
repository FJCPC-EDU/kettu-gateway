package kettubridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gui"
)

// The Import from other apps dialog asks the bridge for these six static
// icons by name; the gateway must serve them at /icons/<name> and the
// bridge must carry binary PNGs losslessly.
func TestGatewayServesImportAppIcons(t *testing.T) {
	h := gui.Handler(Windows{}, nil)
	icons := []struct {
		name string
		ct   string
	}{
		{"app-alma.png", "image/png"},
		{"antigravity-color.svg", "image/svg+xml"},
		{"app-cc-switch.png", "image/png"},
		{"claudecode-color.svg", "image/svg+xml"},
		{"codex-color.svg", "image/svg+xml"},
		{"opencode.svg", "image/svg+xml"},
	}
	served := map[string][]byte{}
	for _, ic := range icons {
		req := httptest.NewRequest(http.MethodGet, "/icons/"+ic.name, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /icons/%s = %d, want 200", ic.name, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, ic.ct) {
			t.Fatalf("GET /icons/%s content-type = %q, want %q", ic.name, ct, ic.ct)
		}
		body := rec.Body.Bytes()
		if len(body) == 0 {
			t.Fatalf("GET /icons/%s returned an empty body", ic.name)
		}
		if ic.ct == "image/png" && !bytes.HasPrefix(body, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
			t.Fatalf("GET /icons/%s is not a PNG", ic.name)
		}
		if ic.ct == "image/svg+xml" && !bytes.Contains(body, []byte("<svg")) {
			t.Fatalf("GET /icons/%s is not an SVG", ic.name)
		}
		served[ic.name] = body
	}

	// The Tier 2 bridge asks http.request for /icons/<name>: PNG icons must
	// come back base64-encoded and SVG icons as text, both lossless.
	b := newTestBridge(t, h)
	res, rpcErr := rpcCall(t, b, "http.request", map[string]any{"path": "/icons/app-alma.png"})
	if rpcErr != nil {
		t.Fatalf("http.request /icons/app-alma.png error: %+v", rpcErr)
	}
	var pngResp httpInlineResponse
	if err := json.Unmarshal(res, &pngResp); err != nil {
		t.Fatalf("unmarshal png response: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(pngResp.BodyBase64)
	if err != nil || !bytes.Equal(decoded, served["app-alma.png"]) {
		t.Fatalf("http.request /icons/app-alma.png bodyBase64 did not round-trip (err %v)", err)
	}
	res, rpcErr = rpcCall(t, b, "http.request", map[string]any{"path": "/icons/claudecode-color.svg"})
	if rpcErr != nil {
		t.Fatalf("http.request /icons/claudecode-color.svg error: %+v", rpcErr)
	}
	var svgResp httpInlineResponse
	if err := json.Unmarshal(res, &svgResp); err != nil {
		t.Fatalf("unmarshal svg response: %v", err)
	}
	if svgResp.Body != string(served["claudecode-color.svg"]) || svgResp.BodyBase64 != "" {
		t.Fatalf("http.request /icons/claudecode-color.svg did not return SVG text")
	}
}

func TestHTTPRequestBinaryBodyUsesBase64(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe, 0x80}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/icons/app-alma.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "/icons/codex-color.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write(svg)
		default:
			http.NotFound(w, r)
		}
	})
	b := newTestBridge(t, h)

	res, rpcErr := rpcCall(t, b, "http.request", map[string]any{"path": "/icons/app-alma.png"})
	if rpcErr != nil {
		t.Fatalf("binary http.request error: %+v", rpcErr)
	}
	var bin httpInlineResponse
	if err := json.Unmarshal(res, &bin); err != nil {
		t.Fatalf("unmarshal binary response: %v", err)
	}
	if bin.Body != "" || bin.BodyBase64 == "" {
		t.Fatalf("binary response body=%q bodyBase64=%q, want base64 only", bin.Body, bin.BodyBase64)
	}
	got, err := base64.StdEncoding.DecodeString(bin.BodyBase64)
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("decoded binary body = %x (err %v), want %x", got, err, png)
	}

	res, rpcErr = rpcCall(t, b, "http.request", map[string]any{"path": "/icons/codex-color.svg"})
	if rpcErr != nil {
		t.Fatalf("svg http.request error: %+v", rpcErr)
	}
	var text httpInlineResponse
	if err := json.Unmarshal(res, &text); err != nil {
		t.Fatalf("unmarshal svg response: %v", err)
	}
	if text.Body != string(svg) || text.BodyBase64 != "" {
		t.Fatalf("svg response body=%q bodyBase64=%q, want plain text", text.Body, text.BodyBase64)
	}
}
