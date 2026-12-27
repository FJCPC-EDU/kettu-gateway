package kettubridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gui"
)

// newTestBridge creates a Bridge rooted in t.TempDir with Magpie's xdg
// directories redirected there. Tests in this package that touch Magpie
// files must not run in parallel.
func newTestBridge(t *testing.T, handler http.Handler) *Bridge {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("MAGPIE_ADDR", "")
	magpieDir := filepath.Join(dir, "magpie")
	if err := os.MkdirAll(magpieDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(magpieDir, "settings.json"), []byte(`{"port":18425}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := New(Options{DataDir: dir, Handler: handler, Version: "test-version"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rpcCall(t *testing.T, b *Bridge, method string, params any) (json.RawMessage, *RPCError) {
	t.Helper()
	var rawParams json.RawMessage
	if params != nil {
		p, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		rawParams = p
	} else {
		rawParams = json.RawMessage("{}")
	}
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "t-1", "method": method, "params": rawParams})
	resp := b.handleLine(context.Background(), line)
	if resp == nil {
		t.Fatalf("no response for %s", method)
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return resp.Result, nil
}

func TestInlineHTTPForwarding(t *testing.T) {
	type seen struct {
		Method      string `json:"method"`
		Path        string `json:"path"`
		RequestURI  string `json:"requestURI"`
		RawQuery    string `json:"rawQuery"`
		Body        string `json:"body"`
		ContentType string `json:"contentType"`
		Origin      string `json:"origin"`
		Referer     string `json:"referer"`
		SecSite     string `json:"secSite"`
		SecMode     string `json:"secMode"`
		SecDest     string `json:"secDest"`
		Custom      string `json:"custom"`
		Host        string `json:"host"`
		RemoteAddr  string `json:"remoteAddr"`
	}
	var got seen
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// Mirror the noFramedAPI guard (internal/gui/pluginpage.go).
		if r.Header.Get("Origin") == "null" || r.Header.Get("Sec-Fetch-Dest") == "frame" ||
			(r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.Header.Get("Sec-Fetch-Dest") != "document") {
			http.Error(w, "magpie's API answers magpie's own window only", http.StatusForbidden)
			return
		}
		got = seen{
			Method: r.Method, Path: r.URL.Path, RequestURI: r.RequestURI, RawQuery: r.URL.RawQuery, Body: string(body),
			ContentType: r.Header.Get("Content-Type"), Origin: r.Header.Get("Origin"), Referer: r.Header.Get("Referer"),
			SecSite: r.Header.Get("Sec-Fetch-Site"), SecMode: r.Header.Get("Sec-Fetch-Mode"), SecDest: r.Header.Get("Sec-Fetch-Dest"),
			Custom: r.Header.Get("X-Magpie-Had"), Host: r.Host, RemoteAddr: r.RemoteAddr,
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Magpie-Same", "tag-1")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	b := newTestBridge(t, h)

	res, rpcErr := rpcCall(t, b, "http.request", map[string]any{
		"method":  "post",
		"path":    "/api/providers?x=1",
		"query":   map[string]any{"y": []string{"a", "b"}, "n": 2, "flag": true},
		"body":    map[string]any{"hello": "world"},
		"headers": map[string]string{"X-Magpie-Had": "tag-0", "Connection": "close"},
	})
	if rpcErr != nil {
		t.Fatalf("http.request error: %+v", rpcErr)
	}
	if got.Method != "POST" || got.Path != "/api/providers" {
		t.Fatalf("method/path not forwarded: %+v", got)
	}
	if got.RawQuery != "flag=true&n=2&x=1&y=a&y=b" && got.RawQuery != "x=1&flag=true&n=2&y=a&y=b" {
		t.Fatalf("query not merged: %q", got.RawQuery)
	}
	if got.RequestURI != "/api/providers?"+got.RawQuery {
		t.Fatalf("request URI = %q, want path+query", got.RequestURI)
	}
	if got.Body != `{"hello":"world"}` {
		t.Fatalf("body not marshalled: %q", got.Body)
	}
	if got.ContentType != "application/json" {
		t.Fatalf("content type = %q", got.ContentType)
	}
	if got.Origin != "http://127.0.0.1:18425" || got.Referer != "http://127.0.0.1:18425/" {
		t.Fatalf("origin/referer headers = %q / %q", got.Origin, got.Referer)
	}
	if got.SecSite != "same-origin" || got.SecMode != "cors" || got.SecDest != "empty" {
		t.Fatalf("fetch metadata = %q %q %q", got.SecSite, got.SecMode, got.SecDest)
	}
	if got.Custom != "tag-0" {
		t.Fatalf("custom header lost: %q", got.Custom)
	}
	if got.Host != "127.0.0.1:18425" || !strings.HasPrefix(got.RemoteAddr, "127.0.0.1:") {
		t.Fatalf("host/remote addr = %q %q", got.Host, got.RemoteAddr)
	}

	var out httpInlineResponse
	if err := json.Unmarshal(res, &out); err != nil {
		t.Fatalf("unmarshal inline response: %v (%s)", err, res)
	}
	if out.Status != http.StatusCreated || out.StatusText != "Created" {
		t.Fatalf("status = %d %q", out.Status, out.StatusText)
	}
	if out.Headers["content-type"] != "application/json" || out.Headers["x-magpie-same"] != "tag-1" {
		t.Fatalf("headers = %+v", out.Headers)
	}
	if out.Body != `{"ok":true}` {
		t.Fatalf("body = %q", out.Body)
	}

	// A string body is forwarded verbatim (the UI sends JSON.stringify(...)).
	_, rpcErr = rpcCall(t, b, "http.request", map[string]any{"method": "POST", "path": "/api/raw", "body": `{"raw":1}`})
	if rpcErr != nil {
		t.Fatalf("raw body request: %+v", rpcErr)
	}
	if got.Body != `{"raw":1}` || got.Path != "/api/raw" {
		t.Fatalf("raw string body not verbatim: %q", got.Body)
	}

	// A relative path gets a leading slash.
	_, rpcErr = rpcCall(t, b, "http.request", map[string]any{"path": "api/relative"})
	if rpcErr != nil {
		t.Fatalf("relative path: %+v", rpcErr)
	}
	if got.Path != "/api/relative" || got.Method != "GET" {
		t.Fatalf("relative path forwarding = %q %q", got.Path, got.Method)
	}
}

func TestHTTPRequestErrorsAndPanic(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/panic" {
			panic("boom")
		}
		http.Error(w, "nope", http.StatusNotFound)
	})
	b := newTestBridge(t, h)

	if _, err := rpcCall(t, b, "http.request", map[string]any{"path": ""}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("missing path error = %+v", err)
	}
	if _, err := rpcCall(t, b, "http.request", map[string]any{"path": "/api/x", "method": "BAD METHOD"}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("bad method error = %+v", err)
	}
	if _, err := rpcCall(t, b, "http.request", map[string]any{"path": "http://evil.example/api"}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("absolute url error = %+v", err)
	}
	// A target http.ReadRequest rejects must be an RPC error, never a panic
	// that takes down the control plane.
	if _, err := rpcCall(t, b, "http.request", map[string]any{"path": "/api/bad path"}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("invalid target error = %+v", err)
	}
	res, err := rpcCall(t, b, "http.request", map[string]any{"path": "/api/missing"})
	if err != nil {
		t.Fatalf("404 should be a normal response: %+v", err)
	}
	var out httpInlineResponse
	if e := json.Unmarshal(res, &out); e != nil {
		t.Fatal(e)
	}
	if out.Status != 404 || out.Body != "nope\n" {
		t.Fatalf("404 response = %+v", out)
	}
	if _, err := rpcCall(t, b, "http.request", map[string]any{"path": "/api/panic"}); err == nil || err.Code != CodeInternal {
		t.Fatalf("panic should map to internal error, got %+v", err)
	}
}

func TestChunkedHTTPResponse(t *testing.T) {
	// ~900 KiB of JSON-safe body: serialized inline answer exceeds 700 KiB.
	payload := bytes.Repeat([]byte("0123456789abcdef"), 56*1024) // 896 KiB
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	})
	b := newTestBridge(t, h)

	res, rpcErr := rpcCall(t, b, "http.request", map[string]any{"path": "/api/big"})
	if rpcErr != nil {
		t.Fatalf("big request error: %+v", rpcErr)
	}
	var chunked httpChunkedResponse
	if err := json.Unmarshal(res, &chunked); err != nil {
		t.Fatalf("unmarshal chunked response: %v (%s)", err, res)
	}
	if !chunked.Chunked || chunked.Transfer == "" {
		t.Fatalf("expected chunked response, got %+v", chunked)
	}
	if chunked.Bytes != len(payload) {
		t.Fatalf("bytes = %d want %d", chunked.Bytes, len(payload))
	}
	wantChunks := (len(payload) + httpChunkRaw - 1) / httpChunkRaw
	if chunked.Chunks != wantChunks {
		t.Fatalf("chunks = %d want %d", chunked.Chunks, wantChunks)
	}
	var rebuilt []byte
	for seq := 0; seq < chunked.Chunks; seq++ {
		cres, cerr := rpcCall(t, b, "http.chunk", map[string]any{"transfer": chunked.Transfer, "seq": seq})
		if cerr != nil {
			t.Fatalf("http.chunk %d error: %+v", seq, cerr)
		}
		var chunk httpChunkResult
		if err := json.Unmarshal(cres, &chunk); err != nil {
			t.Fatal(err)
		}
		if len(chunk.Data) > 512*1024 {
			t.Fatalf("chunk %d base64 is %d bytes, over 512 KiB", seq, len(chunk.Data))
		}
		if chunk.Last != (seq == chunked.Chunks-1) {
			t.Fatalf("chunk %d last = %v", seq, chunk.Last)
		}
		raw, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil {
			t.Fatalf("chunk %d base64: %v", seq, err)
		}
		rebuilt = append(rebuilt, raw...)
	}
	if !bytes.Equal(rebuilt, payload) {
		t.Fatalf("reassembled body differs: got %d bytes want %d", len(rebuilt), len(payload))
	}

	// Error mapping for chunks.
	if _, err := rpcCall(t, b, "http.chunk", map[string]any{"transfer": "missing", "seq": 0}); err == nil || err.Code != CodeNotFound {
		t.Fatalf("unknown transfer error = %+v", err)
	}
	if _, err := rpcCall(t, b, "http.chunk", map[string]any{"transfer": chunked.Transfer, "seq": chunked.Chunks}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("seq out of range error = %+v", err)
	}
	if _, err := rpcCall(t, b, "http.chunk", map[string]any{"transfer": chunked.Transfer, "seq": -1}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("negative seq error = %+v", err)
	}

	// A body that fits stays inline.
	small := bytes.Repeat([]byte("a"), 500*1024)
	h2 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(small) })
	b2 := newTestBridge(t, h2)
	res2, err := rpcCall(t, b2, "http.request", map[string]any{"path": "/api/small"})
	if err != nil {
		t.Fatal(err)
	}
	var inline httpInlineResponse
	if err := json.Unmarshal(res2, &inline); err != nil {
		t.Fatalf("small response should be inline, got %s", res2[:min(len(res2), 120)])
	}
	if len(inline.Body) != len(small) {
		t.Fatalf("inline body len = %d", len(inline.Body))
	}
}

func TestChunkBoundarySize(t *testing.T) {
	// Exactly 768 KiB raw -> base64 of each 384 KiB chunk is exactly 512 KiB.
	body := bytes.Repeat([]byte("z"), 2*httpChunkRaw)
	b := newTestBridge(t, nil)
	id := b.transfers.put(body)
	res, err := rpcCall(t, b, "http.chunk", map[string]any{"transfer": id, "seq": 0})
	if err != nil {
		t.Fatal(err)
	}
	var chunk httpChunkResult
	_ = json.Unmarshal(res, &chunk)
	if len(chunk.Data) != 512*1024 {
		t.Fatalf("chunk base64 len = %d, want %d", len(chunk.Data), 512*1024)
	}
	if chunk.Last {
		t.Fatalf("first of two chunks marked last")
	}
	// Transfer store evicts oldest beyond transferMax.
	for i := 0; i < transferMax+2; i++ {
		b.transfers.put([]byte{byte(i)})
	}
	if _, ok := b.transfers.get(id); ok {
		t.Fatalf("oldest transfer should have been evicted")
	}
}

func TestEventEmitterCoalescesAndRateLimits(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	times := []time.Time{}
	e := newEventEmitter()
	e.setSend(func(name string, data any) error {
		mu.Lock()
		sent = append(sent, fmt.Sprintf("%s:%v", name, data))
		times = append(times, time.Now())
		mu.Unlock()
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.run(ctx)

	// Coalescing: the latest data of an event wins.
	e.publish("usage", 1)
	e.publish("usage", 2)
	e.publish("usage", 3)
	e.publish("state", "s1")
	time.Sleep(250 * time.Millisecond)
	mu.Lock()
	first := append([]string(nil), sent...)
	mu.Unlock()
	if len(first) < 2 || first[0] != "event.state:s1" || first[1] != "event.usage:3" {
		t.Fatalf("priority/coalescing wrong: %v", first)
	}

	// Rate: 50 rapid publishes over ~600ms never yield more than 10 per second.
	mu.Lock()
	sent = sent[:0]
	times = times[:0]
	mu.Unlock()
	for i := 0; i < 50; i++ {
		e.publish("usage", i)
		time.Sleep(12 * time.Millisecond)
	}
	time.Sleep(120 * time.Millisecond)
	mu.Lock()
	n := len(sent)
	sentTimes := append([]time.Time(nil), times...)
	mu.Unlock()
	if n == 0 {
		t.Fatalf("no events emitted")
	}
	// Allow one extra slot of scheduling slack.
	maxAllowed := int(time.Since(sentTimes[0])/time.Second)*10 + 12
	if n > maxAllowed {
		t.Fatalf("emitted %d events too quickly: %v", n, sentTimes)
	}
}

type frameSink chan string

func (s frameSink) Write(p []byte) (int, error) {
	s <- string(p)
	return len(p), nil
}

func TestServePickerCancellation(t *testing.T) {
	d := &fakeDialogs{block: make(chan struct{}), blockCalls: make(chan struct{}, 1)}
	b := newNativeTestBridge(t, d)
	in, send := io.Pipe()
	out := make(frameSink, 32)
	done := make(chan error, 1)
	go func() { done <- b.Serve(t.Context(), in, out) }()
	defer func() {
		close(d.block)
		send.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	next := func(id string) json.RawMessage {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case line := <-out:
				var msg rpcResponse
				if json.Unmarshal([]byte(line), &msg) != nil || msg.Error != nil {
					t.Fatal("invalid JSON-RPC response")
				}
				if msg.ID == nil { // event
					continue
				}
				if string(msg.ID) != id {
					t.Fatalf("expected response %s, got %s", id, msg.ID)
				}
				return msg.Result
			case <-deadline:
				t.Fatalf("no response for %s", id)
			}
		}
	}
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":1,"method":"http.request","params":{"method":"POST","path":"/api/plugins/choose"}}`)
	select {
	case <-d.blockCalls:
	case <-time.After(3 * time.Second):
		t.Fatal("mock picker never opened")
	}
	fmt.Fprintln(send, `{"jsonrpc":"2.0","id":2,"method":"bridge.capabilities"}`)
	next("2") // the slow picker must not block the next message
	fmt.Fprintln(send, `{"jsonrpc":"2.0","method":"cancel","params":{"id":1}}`)
	var res httpInlineResponse
	if json.Unmarshal(next("1"), &res) != nil || res.Status != 200 || res.Body != `{"dir":""}` {
		t.Fatal("cancelled picker did not return HTTP 200 with an empty directory")
	}
}

func TestWireListingsAndOversizedRead(t *testing.T) {
	var body []byte
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	var out bytes.Buffer
	b.setOut(&out)
	call := func(method string, params any) rpcResponse {
		t.Helper()
		request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "wire", "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := b.writeJSON(b.handleLine(t.Context(), request)); err != nil {
			t.Fatal(err)
		}
		line := out.Bytes()
		if len(line) < 2 || line[len(line)-1] != '\n' || bytes.ContainsAny(line[:len(line)-1], "\r\n") || len(line)-1 > 1_000_000 {
			t.Fatalf("%s: expected one bounded JSON line, got %d bytes", method, len(line))
		}
		var resp rpcResponse
		if json.Unmarshal(line, &resp) != nil || string(resp.ID) != `"wire"` || resp.JSONRPC != "2.0" {
			t.Fatalf("%s: invalid response envelope", method)
		}
		return resp
	}
	for _, n := range []int{1, 42000} {
		body = []byte("{\r\n\"listings\":[" + strings.Repeat(`{"name":"目录\n\"test\""},`, n) + "{}]\n}\n")
		resp := call("http.request", map[string]string{"path": "/api/plugins/market"})
		var meta httpChunkedResponse
		if json.Unmarshal(resp.Result, &meta) != nil || meta.Chunked != (n > 1) {
			t.Fatal("unexpected chunk decision")
		}
		var got []byte
		if !meta.Chunked {
			var inline httpInlineResponse
			if err := json.Unmarshal(resp.Result, &inline); err != nil {
				t.Fatal(err)
			}
			got = []byte(inline.Body)
		} else {
			for i := 0; i < meta.Chunks; i++ {
				part := call("http.chunk", httpChunkParams{Transfer: meta.Transfer, Seq: i})
				var chunk httpChunkResult
				if json.Unmarshal(part.Result, &chunk) != nil || chunk.Seq != i || chunk.Last != (i == meta.Chunks-1) {
					t.Fatalf("invalid chunk %d", i)
				}
				data, err := base64.StdEncoding.DecodeString(chunk.Data)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, data...)
			}
		}
		if !bytes.Equal(body, got) || !json.Valid(got) {
			t.Fatal("listing bytes changed in transit")
		}
	}
	// Below the file limit and the wire limit before JSON escaping.
	file := filepath.Join(t.TempDir(), "large.txt")
	if err := os.WriteFile(file, []byte("private-marker"+strings.Repeat("\n\"", 270000)), 0600); err != nil {
		t.Fatal(err)
	}
	resp := call("bridge.readFile", map[string]string{"path": file})
	if resp.Error == nil || resp.Error.Code != CodeInternal || !strings.Contains(resp.Error.Message, "1 MB") || out.Len() > 512 || bytes.Contains(out.Bytes(), []byte("private-marker")) {
		t.Fatal("oversized file result must return a small error without content")
	}
}

func TestNotificationFrame(t *testing.T) {
	b, err := New(Options{DataDir: t.TempDir(), Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	b.setOut(&out)
	if err := b.emitNotification("event.state", map[string]any{"running": true}); err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSuffix(out.String(), "\n")
	if strings.Contains(line, "\r") {
		t.Fatalf("frame contains CR")
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("frame is not JSON: %v", err)
	}
	if msg["jsonrpc"] != "2.0" || msg["method"] != "event.state" {
		t.Fatalf("bad notification frame: %v", msg)
	}
	if params, ok := msg["params"].(map[string]any); !ok || params["running"] != true {
		t.Fatalf("bad notification params: %v", msg["params"])
	}
	if _, hasID := msg["id"]; hasID {
		t.Fatalf("notification must not carry an id")
	}
}

func TestServeFrameErrorsAndDispatch(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	b := newTestBridge(t, h)
	var out bytes.Buffer
	in := strings.NewReader(strings.Join([]string{
		`not json`,
		`{"jsonrpc":"1.0","id":1,"method":"x"}`,
		`{"jsonrpc":"2.0","id":"a","method":"nope.method"}`,
		`{"jsonrpc":"2.0","id":"b","method":"http.request","params":{"path":"/api/x"}}`,
		`{"jsonrpc":"2.0","method":"http.request","params":{"path":"/api/notification"}}`,
	}, "\n") + "\n")
	if err := b.Serve(context.Background(), in, &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	responses := map[string]map[string]any{}
	var eventState bool
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("non-JSON output line %q: %v", line, err)
		}
		if msg["method"] == "event.state" {
			eventState = true
			continue
		}
		id, _ := json.Marshal(msg["id"])
		responses[string(id)] = msg
	}
	if len(responses) != 4 {
		t.Fatalf("got %d responses, want 4: %s", len(responses), out.String())
	}
	if e, _ := responses["null"]["error"].(map[string]any); e == nil || e["code"].(float64) != CodeParseError {
		t.Fatalf("parse error response = %v", responses["null"])
	}
	if e, _ := responses["1"]["error"].(map[string]any); e == nil || e["code"].(float64) != CodeInvalidRequest {
		t.Fatalf("invalid request response = %v", responses["1"])
	}
	if e, _ := responses[`"a"`]["error"].(map[string]any); e == nil || e["code"].(float64) != CodeMethodNotFound {
		t.Fatalf("method not found response = %v", responses[`"a"`])
	}
	if responses[`"b"`]["result"] == nil {
		t.Fatalf("http.request response missing result: %v", responses[`"b"`])
	}
	if !eventState {
		t.Fatalf("expected initial event.state notification in output: %s", out.String())
	}

	// Oversized line yields a parse error and keeps the stream usable.
	big := strings.Repeat("x", maxFrameBytes+10)
	var out2 bytes.Buffer
	in2 := strings.NewReader(big + "\n" + `{"jsonrpc":"2.0","id":"ok","method":"http.request","params":{"path":"/api/x"}}` + "\n")
	if err := b.Serve(context.Background(), in2, &out2); err != nil {
		t.Fatalf("Serve oversized: %v", err)
	}
	foundParse, foundOK := false, false
	for _, line := range strings.Split(strings.TrimSpace(out2.String()), "\n") {
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if e, ok := msg["error"].(map[string]any); ok && e["code"].(float64) == CodeParseError {
			foundParse = true
		}
		if msg["id"] == "ok" && msg["result"] != nil {
			foundOK = true
		}
	}
	if !foundParse || !foundOK {
		t.Fatalf("oversized line handling: parse=%v ok=%v out=%s", foundParse, foundOK, out2.String())
	}
}

func TestUIStateRoundTripAndLimits(t *testing.T) {
	b := newTestBridge(t, nil)

	res, err := rpcCall(t, b, "bridge.uiState.get", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		State     json.RawMessage `json:"state"`
		UpdatedAt int64           `json:"updatedAt"`
	}
	if e := json.Unmarshal(res, &got); e != nil {
		t.Fatal(e)
	}
	if string(got.State) != "{}" || got.UpdatedAt != 0 {
		t.Fatalf("default ui state = %s updatedAt=%d", got.State, got.UpdatedAt)
	}

	_, err = rpcCall(t, b, "bridge.uiState.set", map[string]any{"state": map[string]any{"page": "routing", "n": 3}})
	if err != nil {
		t.Fatal(err)
	}
	res, _ = rpcCall(t, b, "bridge.uiState.get", nil)
	_ = json.Unmarshal(res, &got)
	var state map[string]any
	_ = json.Unmarshal(got.State, &state)
	if state["page"] != "routing" || state["n"].(float64) != 3 || got.UpdatedAt == 0 {
		t.Fatalf("ui state after set = %s updatedAt=%d", got.State, got.UpdatedAt)
	}
	// Persisted on disk and survives a new Bridge for the same data dir.
	if _, statErr := os.Stat(filepath.Join(b.DataDir(), uiStateFileName)); statErr != nil {
		t.Fatalf("ui state file missing: %v", statErr)
	}

	// Key convenience: set one key, read it back, verify whole state keeps it.
	_, err = rpcCall(t, b, "bridge.uiState.set", map[string]any{"key": "theme", "value": "dark"})
	if err != nil {
		t.Fatal(err)
	}
	res, _ = rpcCall(t, b, "bridge.uiState.get", map[string]any{"key": "theme"})
	var kv struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	_ = json.Unmarshal(res, &kv)
	if kv.Key != "theme" || kv.Value != "dark" {
		t.Fatalf("keyed ui state = %+v (%s)", kv, res)
	}

	// Over 256 KiB is refused.
	huge := strings.Repeat("x", MaxUIStateBytes)
	if _, err := rpcCall(t, b, "bridge.uiState.set", map[string]any{"state": huge}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("oversized ui state error = %+v", err)
	}
	if _, err := rpcCall(t, b, "bridge.uiState.set", map[string]any{}); err == nil || err.Code != CodeInvalidParams {
		t.Fatalf("empty ui state set error = %+v", err)
	}
}

func TestIconFetchAndCache(t *testing.T) {
	var hits atomic.Int32
	png := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, bytes.Repeat([]byte{1}, 64)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			hits.Add(1)
			w.Header().Set("Content-Type", "image/x-icon")
			_, _ = w.Write(png)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	disc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><link rel="icon" href="/icon.png"></head></html>`))
		case "/icon.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	defer disc.Close()
	notImage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("<html>not an image</html>"))
	}))
	defer notImage.Close()
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		_, _ = w.Write(append([]byte{0x00, 0x00, 0x01, 0x00}, bytes.Repeat([]byte{2}, iconMaxBytes+1)...))
	}))
	defer big.Close()

	b := newTestBridge(t, nil)
	res, err := rpcCall(t, b, "bridge.icon", map[string]any{"url": srv.URL})
	if err != nil {
		t.Fatalf("bridge.icon error: %+v", err)
	}
	var out iconResult
	if err := json.Unmarshal(res, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || !strings.HasPrefix(out.DataURL, "data:image/png;base64,") {
		t.Fatalf("icon result = %+v", out)
	}
	if hits.Load() != 1 {
		t.Fatalf("favicon hits = %d, want 1", hits.Load())
	}
	// Second call comes from the LRU cache.
	if _, err := rpcCall(t, b, "bridge.icon", map[string]any{"url": srv.URL}); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("cached icon refetched: hits=%d", hits.Load())
	}
	// HTML discovery when no direct favicon path answers.
	res, _ = rpcCall(t, b, "bridge.icon", map[string]any{"url": disc.URL})
	_ = json.Unmarshal(res, &out)
	if !out.OK || !strings.HasPrefix(out.DataURL, "data:image/png;base64,") {
		t.Fatalf("html-discovered icon = %+v", out)
	}
	// Oversized and non-image responses are refused.
	res, _ = rpcCall(t, b, "bridge.icon", map[string]any{"url": big.URL})
	_ = json.Unmarshal(res, &out)
	if out.OK {
		t.Fatalf("oversized icon accepted")
	}
	res, _ = rpcCall(t, b, "bridge.icon", map[string]any{"url": notImage.URL})
	_ = json.Unmarshal(res, &out)
	if out.OK {
		t.Fatalf("html page accepted as icon")
	}
	// data: URLs pass through.
	data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	res, _ = rpcCall(t, b, "bridge.icon", map[string]any{"url": data})
	_ = json.Unmarshal(res, &out)
	if !out.OK || out.DataURL != data {
		t.Fatalf("data url passthrough = %+v", out)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.icon", map[string]any{"url": "ftp://example.com/x"}); rpcErr != nil {
		t.Fatalf("unsupported scheme should return ok:false, not RPC error: %+v", rpcErr)
	}
}

func TestIconCacheLRU(t *testing.T) {
	c := newIconCache(2)
	c.put("a", "data:a")
	c.put("b", "data:b")
	_, _ = c.get("a") // touch a, b becomes least recently used
	c.put("c", "data:c")
	if _, ok := c.get("b"); ok {
		t.Fatalf("b should have been evicted")
	}
	if v, ok := c.get("a"); !ok || v != "data:a" {
		t.Fatalf("a should remain, got %q %v", v, ok)
	}
	if v, ok := c.get("c"); !ok || v != "data:c" {
		t.Fatalf("c should remain, got %q %v", v, ok)
	}
	// Over the data URL cap is not cached.
	c.put("big", strings.Repeat("x", MaxIconDataURLBytes+1))
	if c.len() != 2 {
		t.Fatalf("oversized data url cached, len=%d", c.len())
	}
}

func TestWindowsImpl(t *testing.T) {
	var w Windows
	var _ = w
	w.HidePanel()
	w.ShowMain("providers")
	w.FitPanel(100, gui.Glide{})
	if w.TintPanel([4]uint8{}, 10) || w.TintTitleBar([4]uint8{}, true) {
		t.Fatalf("tint should be false in headless mode")
	}
	w.SetTextSize(110)
	was := FolderPicker
	t.Cleanup(func() { FolderPicker = was })
	FolderPicker = &fakeDialogs{folder: "C:/picked/folder"}
	if dir, err := w.ChooseFolder("pick"); err != nil || dir != "C:/picked/folder" {
		t.Fatalf("ChooseFolder = %q %v", dir, err)
	}
	// The bridge's own picker goes through the injectable Dialogs interface.
	b := newNativeTestBridge(t, &fakeDialogs{folder: "C:/from/fake"})
	res, rpcErr := rpcCall(t, b, "bridge.chooseFolder", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("bridge.chooseFolder: %+v", rpcErr)
	}
	var out struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(res, &out)
	if out.Path != "C:/from/fake" {
		t.Fatalf("bridge picker path = %q", out.Path)
	}
}
