package kettubridge

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeMagpieFile(t *testing.T, b *Bridge, name string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.MagpieDir(), name), append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestExportInfoOrderingAndShape(t *testing.T) {
	b := newTestBridge(t, nil)
	providersFile := map[string]any{
		"providers": []any{
			map[string]any{
				"id": "alpha", "name": "Alpha", "key": "alpha-test-key", "chat": "http://127.0.0.1:19998/v1",
				"listOff": true, "models": []string{"shared", "only-a"},
				"contexts": map[string]any{"shared": 200000},
			},
			map[string]any{
				"id": "beta", "name": "Beta", "key": "beta-test-key", "chat": "http://127.0.0.1:19997/v1",
				"listOff": true, "models": []string{"shared", "only-b"},
			},
		},
		"groups": []any{
			map[string]any{
				"id": "team", "name": "Team Group", "members": []string{"alpha/shared", "beta/shared"}, "routing": "order",
			},
		},
	}
	writeMagpieFile(t, b, "providers.json", providersFile)

	res, rpcErr := rpcCall(t, b, "bridge.exportInfo", map[string]any{"protocol": "chat"})
	if rpcErr != nil {
		t.Fatalf("exportInfo error: %+v", rpcErr)
	}
	var info ExportInfo
	if err := json.Unmarshal(res, &info); err != nil {
		t.Fatalf("unmarshal exportInfo: %v", err)
	}
	if info.Provider.ID != "kettu-gateway-chat" || info.Provider.Name != ProviderName ||
		info.Provider.Protocol != "chat" || info.Provider.KeySetting != "loopbackKey" || info.Provider.Auth != "bearer" {
		t.Fatalf("provider scaffold wrong: %+v", info.Provider)
	}
	if info.Provider.BaseURL != "http://127.0.0.1:18425" {
		t.Fatalf("baseUrl = %q, want root without /v1", info.Provider.BaseURL)
	}
	ids := make([]string, len(info.Provider.Models))
	for i, m := range info.Provider.Models {
		ids[i] = m.ID
	}
	wantOrder := []string{"group/team", "auto/shared", "alpha/shared", "alpha/only-a", "beta/shared", "beta/only-b"}
	if strings.Join(ids, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("model order = %v, want %v", ids, wantOrder)
	}
	for _, m := range info.Provider.Models {
		if m.ID == "alpha/shared" && m.ContextWindow != 200000 {
			t.Fatalf("alpha/shared contextWindow = %d, want 200000", m.ContextWindow)
		}
		if m.ID == "group/team" && m.Name != "Team Group" {
			t.Fatalf("group/team name = %q", m.Name)
		}
	}
	// loopback key shape + persisted.
	if !strings.HasPrefix(info.LoopbackKey, GatewayKeyPrefix) || len(info.LoopbackKey) != len(GatewayKeyPrefix)+32 {
		t.Fatalf("loopback key shape wrong: len=%d prefix=%q", len(info.LoopbackKey), info.LoopbackKey[:min(len(info.LoopbackKey), 6)])
	}
	keyFile, err := os.ReadFile(filepath.Join(b.DataDir(), "internal.key"))
	if err != nil || strings.TrimSpace(string(keyFile)) != info.LoopbackKey {
		t.Fatalf("internal.key not persisted: %v", err)
	}
	// Second call reuses the same key.
	res2, _ := rpcCall(t, b, "bridge.exportInfo", map[string]any{"protocol": "chat"})
	var info2 ExportInfo
	_ = json.Unmarshal(res2, &info2)
	if info2.LoopbackKey != info.LoopbackKey {
		t.Fatalf("loopback key changed between calls")
	}

	// Import links: four protocols, each carrying only its own endpoint.
	if len(info.ImportLinks) != 4 {
		t.Fatalf("importLinks = %d, want 4", len(info.ImportLinks))
	}
	for _, proto := range exportProtocols {
		link, ok := info.ImportLinks[proto]
		if !ok {
			t.Fatalf("missing import link for %s", proto)
		}
		if !strings.HasPrefix(link, "kettu://provider/import?") {
			t.Fatalf("%s link prefix wrong: %s", proto, link)
		}
		u, err := url.Parse(link)
		if err != nil {
			t.Fatalf("parse %s link: %v", proto, err)
		}
		q := u.Query()
		if q.Get("name") != ProviderName || q.Get("auth") != "bearer" || q.Get(proto) != info.Provider.BaseURL {
			t.Fatalf("%s link query wrong: %v", proto, q)
		}
		if strings.Contains(u.RawQuery, "key=") {
			t.Fatalf("%s link leaks key into query string", proto)
		}
		if q.Get("data") == "" {
			t.Fatalf("%s link has no data param", proto)
		}
		decodedRaw, err := base64.RawURLEncoding.DecodeString(q.Get("data"))
		if err != nil {
			t.Fatalf("%s link data base64url: %v", proto, err)
		}
		var payload struct {
			Name      string            `json:"name"`
			Auth      string            `json:"auth"`
			BaseURL   string            `json:"baseUrl"`
			Endpoints map[string]string `json:"endpoints"`
			Models    []string          `json:"models"`
			Key       string            `json:"key"`
		}
		if err := json.Unmarshal(decodedRaw, &payload); err != nil {
			t.Fatalf("%s link data JSON: %v", proto, err)
		}
		if payload.Name != ProviderName || payload.Auth != "bearer" || payload.BaseURL != info.Provider.BaseURL ||
			payload.Key != info.LoopbackKey {
			t.Fatalf("%s link payload wrong: %+v", proto, payload)
		}
		if len(payload.Endpoints) != 1 || payload.Endpoints[proto] != info.Provider.BaseURL {
			t.Fatalf("%s link endpoints = %v", proto, payload.Endpoints)
		}
		if strings.Join(payload.Models, ",") != strings.Join(wantOrder, ",") {
			t.Fatalf("%s link models = %v", proto, payload.Models)
		}
		if q.Get("models") != strings.Join(wantOrder, ",") {
			t.Fatalf("%s link models query = %q", proto, q.Get("models"))
		}
	}
	if info.LANUrls == nil || len(info.LANUrls) != 0 {
		t.Fatalf("lanUrls should be an empty array, got %#v", info.LANUrls)
	}

	// Default protocol is anthropic; invalid protocol is refused.
	res3, rpcErr3 := rpcCall(t, b, "bridge.exportInfo", nil)
	if rpcErr3 != nil {
		t.Fatalf("default protocol error: %+v", rpcErr3)
	}
	var info3 ExportInfo
	_ = json.Unmarshal(res3, &info3)
	if info3.Provider.Protocol != "anthropic" || info3.Provider.ID != "kettu-gateway-anthropic" {
		t.Fatalf("default protocol = %+v", info3.Provider)
	}
	if _, rpcErr := rpcCall(t, b, "bridge.exportInfo", map[string]any{"protocol": "grpc"}); rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("invalid protocol error = %+v", rpcErr)
	}
	// kettu.exportInfo alias keeps the old method name working.
	if _, rpcErr := rpcCall(t, b, "kettu.exportInfo", map[string]any{"protocol": "gemini"}); rpcErr != nil {
		t.Fatalf("kettu.exportInfo alias error: %+v", rpcErr)
	}
}

func TestExportInfoReusesLegacyInternalKey(t *testing.T) {
	b := newTestBridge(t, nil)
	const legacyKey = "legacy-internal-key-for-test"
	if err := os.WriteFile(filepath.Join(b.DataDir(), "internal.key"), []byte(legacyKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, rpcErr := rpcCall(t, b, "bridge.exportInfo", map[string]any{"protocol": "responses"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var info ExportInfo
	_ = json.Unmarshal(res, &info)
	if info.LoopbackKey != legacyKey {
		t.Fatalf("loopback key not reused: %q", info.LoopbackKey)
	}
}

func TestExportInfoTruncates500(t *testing.T) {
	b := newTestBridge(t, nil)
	models := make([]string, 0, 600)
	for i := 0; i < 600; i++ {
		models = append(models, fmt.Sprintf("model-%03d", i))
	}
	writeMagpieFile(t, b, "providers.json", map[string]any{
		"providers": []any{map[string]any{
			"id": "big", "name": "Big", "key": "big-test-key", "chat": "http://127.0.0.1:19996/v1",
			"listOff": true, "models": models,
		}},
	})
	res, rpcErr := rpcCall(t, b, "bridge.exportInfo", map[string]any{"protocol": "chat"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var info ExportInfo
	_ = json.Unmarshal(res, &info)
	if len(info.Provider.Models) != MaxExportModels {
		t.Fatalf("models = %d, want %d", len(info.Provider.Models), MaxExportModels)
	}
	seen := map[string]bool{}
	for _, m := range info.Provider.Models {
		if seen[m.ID] {
			t.Fatalf("duplicate model %q", m.ID)
		}
		seen[m.ID] = true
	}
}

func TestGatewayStatusSnapshot(t *testing.T) {
	b := newTestBridge(t, nil)
	res, rpcErr := rpcCall(t, b, "gateway.status", nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var st GatewayState
	if err := json.Unmarshal(res, &st); err != nil {
		t.Fatal(err)
	}
	if st.Port != 18425 || st.BaseURL != "http://127.0.0.1:18425" || st.Version != "test-version" {
		t.Fatalf("status = %+v", st)
	}
	if st.LANUrls == nil || st.LANAddresses == nil || st.Models == nil {
		t.Fatalf("status arrays must be non-nil: %+v", st)
	}
	if st.ListenHost != "127.0.0.1" || st.ModelCount != len(st.Models) {
		t.Fatalf("status host/count = %q %d", st.ListenHost, st.ModelCount)
	}
}
