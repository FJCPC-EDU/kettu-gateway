package kettubridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLegacyConfig(t *testing.T, b *Bridge, cfg any) {
	t.Helper()
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.DataDir(), "config.json"), append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readProvidersJSON(t *testing.T, b *Bridge) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(b.MagpieDir(), "providers.json"))
	if err != nil {
		t.Fatalf("read providers.json: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("parse providers.json: %v", err)
	}
	return out
}

func readSettingsPort(t *testing.T, b *Bridge) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(b.MagpieDir(), "settings.json"))
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var s struct {
		Port int `json:"port"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("parse settings.json: %v", err)
	}
	return s.Port
}

func TestMigrationEndToEnd(t *testing.T) {
	b := newTestBridge(t, nil)
	// Start from a previous port so the migration's write changes it.
	if err := os.WriteFile(filepath.Join(b.MagpieDir(), "settings.json"), []byte(`{"port":19426}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{
		"version": 1,
		"server":  map[string]any{"port": 19425, "lanEnabled": false, "corsOrigins": []any{}},
		"upstreams": []any{
			map[string]any{
				"id": "mock_up", "name": "Mock Upstream", "enabled": true, "authType": "api_key",
				"protocols": map[string]any{
					"chat":      "http://127.0.0.1:19998/v1",
					"responses": "http://127.0.0.1:19998/v1",
					"anthropic": "http://127.0.0.1:19998/v1",
					"gemini":    "http://127.0.0.1:19998/v1beta",
				},
				"apiKey":        "mock-api-key-value",
				"extraHeaders":  map[string]any{"X-Custom": "legacy"},
				"userAgent":     "Custom-UA/1",
				"passUserAgent": false,
				"models": []any{
					map[string]any{"id": "real-model", "alias": "alias-model", "name": "Real Model", "contextWindow": 128000},
				},
				"accounts": []any{},
			},
			map[string]any{
				"id": "acct_up", "name": "Account Upstream", "enabled": true, "authType": "api_key",
				"protocols": map[string]any{"chat": "http://127.0.0.1:19997/v1"},
				"models":    []any{map[string]any{"id": "acct-model", "contextWindow": 64000}},
				"accounts": []any{
					map[string]any{"id": "a1", "label": "Account One", "enabled": true, "weight": 1, "tokenData": map[string]any{"accessToken": "acct-key-one"}},
					map[string]any{"id": "a2", "label": "Account Two", "enabled": false, "weight": 1, "tokenData": map[string]any{"accessToken": "acct-key-two"}},
				},
			},
			map[string]any{
				"id": "oauth_one", "name": "OAuth One", "enabled": true, "authType": "oauth_openai_codex",
				"protocols": map[string]any{}, "models": []any{}, "accounts": []any{},
			},
			map[string]any{
				"id": "off_up", "name": "Off Upstream", "enabled": false, "authType": "api_key",
				"protocols": map[string]any{"chat": "http://127.0.0.1:19996/v1"}, "apiKey": "off-key",
			},
		},
		"groups": []any{
			map[string]any{
				"id": "main", "name": "Main Group", "enabled": true, "strategy": "order", "sticky": "auto",
				"note": "one line", "pick": "mock_up/alias-model", "members": []any{
					map[string]any{"target": "mock_up/alias-model", "weight": 2, "enabled": true},
					map[string]any{"target": "acct_up/acct-model", "weight": 1, "enabled": false},
					map[string]any{"target": "oauth_one/x", "weight": 1, "enabled": true},
				},
				"rules": []any{},
			},
			map[string]any{
				"id": "disabled_group", "name": "Disabled Group", "enabled": false, "strategy": "order",
				"members": []any{map[string]any{"target": "mock_up/real-model", "weight": 1, "enabled": true}},
				"rules":   []any{},
			},
		},
		"gatewayKeys": []any{
			map[string]any{"id": "k1", "keyHash": "hash-1"},
			map[string]any{"id": "k2", "keyHash": "hash-2"},
		},
	}
	writeLegacyConfig(t, b, legacy)

	raw, rpcErr := rpcCall(t, b, "bridge.migration", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("migration RPC error: %+v", rpcErr)
	}
	var wrap struct {
		Report MigrationReport `json:"report"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		t.Fatalf("unmarshal migration result: %v (%s)", err, raw)
	}
	r := wrap.Report
	if !r.OK || !r.Migrated || !r.Source.ConfigFound || r.Source.ConfigVersion != 1 {
		t.Fatalf("report flags wrong: %+v", r)
	}
	if r.Port.Previous != 19426 || r.Port.Target != 19425 || r.Port.Effective != 19425 || !r.Port.Written {
		t.Fatalf("report port wrong: %+v", r.Port)
	}
	if r.Port.HotReload {
		t.Fatalf("hotReload must be false without a running gateway")
	}
	wantCounts := MigrationCounts{
		UpstreamsTotal: 4, UpstreamsMigrated: 3, UpstreamsSkipped: 1,
		GroupsTotal: 2, GroupsMigrated: 1, GroupsSkipped: 1, KeysSkipped: 2,
	}
	if r.Counts != wantCounts {
		t.Fatalf("counts = %+v, want %+v", r.Counts, wantCounts)
	}
	if len(r.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", r.Errors)
	}
	items := map[string]MigrationItem{}
	for _, it := range r.Items {
		items[it.Kind+":"+it.ID] = it
	}
	if it := items["upstream:mock_up"]; it.Status != "migrated" || it.NewID != "mock-up" {
		t.Fatalf("mock_up item = %+v", it)
	}
	if it := items["upstream:oauth_one"]; it.Status != "skipped" || it.Reason == "" {
		t.Fatalf("oauth item = %+v", it)
	}
	if it := items["upstream:off_up"]; it.Status != "migrated" || it.NewID != "off-up" {
		t.Fatalf("off_up item = %+v", it)
	}
	if it := items["group:main"]; it.Status != "migrated" || it.NewID != "main" {
		t.Fatalf("group main item = %+v", it)
	}
	if it := items["group:disabled_group"]; it.Status != "skipped" {
		t.Fatalf("disabled group item = %+v", it)
	}
	var warnedKey, warnedAlias bool
	for _, w := range r.Warnings {
		if strings.Contains(w, "gateway key") {
			warnedKey = true
		}
		if strings.Contains(w, "alias") {
			warnedAlias = true
		}
	}
	if !warnedKey || !warnedAlias {
		t.Fatalf("warnings missing key/alias notices: %v", r.Warnings)
	}

	if got := readSettingsPort(t, b); got != 19425 {
		t.Fatalf("settings port = %d, want 19425", got)
	}
	// Migration report persisted beside the data.
	if _, err := os.Stat(filepath.Join(b.DataDir(), migrationReport)); err != nil {
		t.Fatalf("migration report not persisted: %v", err)
	}

	pj := readProvidersJSON(t, b)
	providers := pj["providers"].([]any)
	if len(providers) != 3 {
		t.Fatalf("providers saved = %d, want 3", len(providers))
	}
	byID := map[string]map[string]any{}
	for _, p := range providers {
		pm := p.(map[string]any)
		byID[pm["id"].(string)] = pm
	}
	mock := byID["mock-up"]
	if mock == nil || mock["key"] != "mock-api-key-value" || mock["chat"] != "http://127.0.0.1:19998/v1" ||
		mock["anthropic"] != "http://127.0.0.1:19998" || mock["gemini"] != "http://127.0.0.1:19998/v1beta" {
		t.Fatalf("mock-up provider wrong: %v", mock)
	}
	if mock["listOff"] != true || mock["magpieUserAgent"] != true || mock["off"] != nil {
		t.Fatalf("mock-up flags wrong: %v", mock)
	}
	if hdr, _ := mock["headers"].(map[string]any); hdr["X-Custom"] != "legacy" || hdr["User-Agent"] != "Custom-UA/1" {
		t.Fatalf("mock-up headers = %v", mock["headers"])
	}
	if ctx, _ := mock["contexts"].(map[string]any); ctx["real-model"].(float64) != 128000 {
		t.Fatalf("mock-up contexts = %v", mock["contexts"])
	}
	if models, _ := mock["models"].([]any); len(models) != 1 || models[0] != "real-model" {
		t.Fatalf("mock-up models = %v", mock["models"])
	}
	acct := byID["acct-up"]
	if acct == nil || acct["key"] != "acct-key-one" || acct["keyName"] != "Account One" {
		t.Fatalf("acct-up provider wrong: %v", acct)
	}
	keys, _ := acct["keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("acct-up keys = %v", keys)
	}
	k2 := keys[0].(map[string]any)
	if k2["key"] != "acct-key-two" || k2["off"] != true {
		t.Fatalf("acct-up second key = %v", k2)
	}
	if off := byID["off-up"]; off == nil || off["off"] != true {
		t.Fatalf("off-up provider = %v", off)
	}
	groups := pj["groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("groups saved = %d, want 1", len(groups))
	}
	g := groups[0].(map[string]any)
	if g["id"] != "main" || g["name"] != "Main Group" || g["routing"] != "order" || g["note"] != "one line" {
		t.Fatalf("group main = %v", g)
	}
	members := g["members"].([]any)
	if len(members) != 2 || members[0] != "mock-up/real-model" || members[1] != "acct-up/acct-model" {
		t.Fatalf("group main members = %v", members)
	}
	offList, _ := g["off"].([]any)
	if len(offList) != 1 || offList[0] != "acct-up/acct-model" {
		t.Fatalf("group main off = %v", offList)
	}
	weights, _ := g["weights"].(map[string]any)
	if weights["mock-up/real-model"].(float64) != 2 {
		t.Fatalf("group main weights = %v", weights)
	}
	if g["pick"] != "mock-up/real-model" {
		t.Fatalf("group main pick = %v", g["pick"])
	}

	// Idempotent: a second run keeps the same providers/groups and reports ok.
	raw2, rpcErr2 := rpcCall(t, b, "bridge.migration", map[string]any{})
	if rpcErr2 != nil {
		t.Fatalf("second migration error: %+v", rpcErr2)
	}
	var wrap2 struct {
		Report MigrationReport `json:"report"`
	}
	_ = json.Unmarshal(raw2, &wrap2)
	if !wrap2.Report.OK || len(wrap2.Report.Errors) != 0 {
		t.Fatalf("second migration report = %+v", wrap2.Report)
	}
	if got := len(readProvidersJSON(t, b)["providers"].([]any)); got != 3 {
		t.Fatalf("second migration duplicated providers: %d", got)
	}
}

func TestMigrationNoLegacyConfig(t *testing.T) {
	b := newTestBridge(t, nil)
	// Remove the seeded settings file: no port chosen yet.
	_ = os.Remove(filepath.Join(b.MagpieDir(), "settings.json"))
	raw, rpcErr := rpcCall(t, b, "bridge.migration", nil)
	if rpcErr != nil {
		t.Fatalf("migration error: %+v", rpcErr)
	}
	var wrap struct {
		Report MigrationReport `json:"report"`
	}
	_ = json.Unmarshal(raw, &wrap)
	r := wrap.Report
	if !r.OK || r.Migrated || r.Source.ConfigFound {
		t.Fatalf("report for missing config = %+v", r)
	}
	if r.Port.Target != DefaultPort || r.Port.Effective != DefaultPort || !r.Port.Written {
		t.Fatalf("default port not written: %+v", r.Port)
	}
	if got := readSettingsPort(t, b); got != DefaultPort {
		t.Fatalf("settings port = %d, want %d", got, DefaultPort)
	}
}

func TestMigrationDefaultsAndInvalidPort(t *testing.T) {
	b := newTestBridge(t, nil)
	legacy := map[string]any{
		"version": 1,
		"server":  map[string]any{"port": 80, "lanEnabled": true},
		"upstreams": []any{
			// enabled/passUserAgent omitted -> defaults (enabled true, pass UA default false)
			map[string]any{
				"id": "default_up", "name": "Default Up", "authType": "api_key",
				"protocols": map[string]any{"chat": "http://127.0.0.1:19995/v1"}, "apiKey": "default-key",
			},
		},
		"groups": []any{
			map[string]any{
				"id": "default_group", "name": "Default Group", "strategy": "rotate",
				"members": []any{map[string]any{"target": "default_up/m1"}},
			},
		},
	}
	writeLegacyConfig(t, b, legacy)
	raw, rpcErr := rpcCall(t, b, "bridge.migration", map[string]any{})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var wrap struct {
		Report MigrationReport `json:"report"`
	}
	_ = json.Unmarshal(raw, &wrap)
	r := wrap.Report
	if !r.OK || r.Port.Target != DefaultPort {
		t.Fatalf("report = %+v", r)
	}
	var lanWarn bool
	for _, w := range r.Warnings {
		if strings.Contains(w, "lanEnabled") {
			lanWarn = true
		}
	}
	if !lanWarn {
		t.Fatalf("expected LAN warning, got %v", r.Warnings)
	}
	pj := readProvidersJSON(t, b)
	p := pj["providers"].([]any)[0].(map[string]any)
	if p["id"] != "default-up" || p["off"] != nil {
		t.Fatalf("default provider = %v", p)
	}
	g := pj["groups"].([]any)[0].(map[string]any)
	if g["id"] != "default-group" || g["routing"] != "rotate" {
		t.Fatalf("default group = %v", g)
	}
}
