package config_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/config"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

func TestStoreBootstrapAndInternalKey(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store := config.NewStore(dir)
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	plainKey, err := store.InternalKey(ctx)
	if err != nil {
		t.Fatalf("InternalKey: %v", err)
	}
	if !strings.HasPrefix(plainKey, types.GatewayKeyPrefix) || len(plainKey) != len(types.GatewayKeyPrefix)+32 {
		t.Fatalf("unexpected internal key format: %q (len=%d)", plainKey, len(plainKey))
	}

	// Verify files exist on disk
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatalf("config.json missing: %v", err)
	}
	keyFileBytes, err := os.ReadFile(filepath.Join(dir, "internal.key"))
	if err != nil {
		t.Fatalf("internal.key missing: %v", err)
	}
	if strings.TrimSpace(string(keyFileBytes)) != plainKey {
		t.Fatalf("internal.key content mismatch")
	}

	// Verify snapshot contains internal key entry matching hash/prefix/hint
	snap := store.Snapshot()
	if snap.Server.Port != types.DefaultPort {
		t.Fatalf("expected default port %d, got %d", types.DefaultPort, snap.Server.Port)
	}
	if len(snap.GatewayKeys) != 1 {
		t.Fatalf("expected 1 gateway key, got %d", len(snap.GatewayKeys))
	}
	ik := snap.GatewayKeys[0]
	prefix, hint := types.SplitGatewayKey(plainKey)
	if ik.ID != types.InternalKeyID || !ik.Enabled || ik.KeyHash != types.HashGatewayKey(plainKey) || ik.Prefix != prefix || ik.PlainHint != hint {
		t.Fatalf("unexpected internal GatewayKey entry: %+v", ik)
	}
	if len(ik.AllowedModels) != 1 || ik.AllowedModels[0] != "*" {
		t.Fatalf(`expected allowedModels=["*"], got %v`, ik.AllowedModels)
	}

	// Reload into a fresh Store instance: must preserve the exact same internal key
	store2 := config.NewStore(dir)
	if err := store2.Load(ctx); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	plainKey2, err := store2.InternalKey(ctx)
	if err != nil || plainKey2 != plainKey {
		t.Fatalf("expected stable internal key %q across loads, got %q (err=%v)", plainKey, plainKey2, err)
	}
}

func TestValidationRulesCycleAndMaxDepth(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := config.NewStore(dir)
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	// 1. Port out of range & reserved upstream IDs
	err := store.Update(ctx, func(cfg *types.Config) error {
		cfg.Server.Port = 80
		cfg.Upstreams = append(cfg.Upstreams, types.Upstream{
			ID:       "group",
			Name:     "Bad ID",
			Enabled:  true,
			AuthType: types.AuthAPIKey,
		})
		return nil
	})
	var verr *types.ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("expected *ValidationError, got %T (%v)", err, err)
	}
	assertHasIssuePath(t, verr, "server.port")
	assertHasIssuePath(t, verr, "upstreams[0].id")
	assertHasIssuePath(t, verr, "upstreams[0].protocols")

	// Add valid upstream for group tests
	_, err = store.SaveUpstream(ctx, types.Upstream{
		ID:        "openai",
		Name:      "OpenAI",
		Enabled:   true,
		AuthType:  types.AuthAPIKey,
		Protocols: types.Protocols{Chat: "https://api.openai.com/v1"},
		APIKey:    "sk-real-secret-key",
		Models: []types.Model{
			{ID: "gpt-5.2", Alias: "gpt"},
		},
	})
	if err != nil {
		t.Fatalf("SaveUpstream: %v", err)
	}

	// 2. Invalid rule TimeRange, TZ, and SystemRegex
	_, err = store.SaveGroup(ctx, types.RouteGroup{
		ID:      "bad-rules",
		Name:    "Bad Rules",
		Enabled: true,
		Members: []types.Member{{Target: "openai/gpt", Weight: 1, Enabled: true}},
		Rules: []types.RouteRule{
			{
				ID:      "r1",
				Enabled: true,
				Action:  types.RulePrefer,
				Target:  "openai/gpt",
				Match: types.RuleMatch{
					TimeRange:   &types.TimeRange{Start: "25:00", End: "99:99", TZ: "Not/AZone"},
					SystemRegex: "[unclosed-regex",
				},
			},
		},
	})
	if !errors.As(err, &verr) {
		t.Fatalf("expected *ValidationError on invalid rule, got %v", err)
	}
	assertHasIssuePath(t, verr, "groups[0].rules[0].match.timeRange.start")
	assertHasIssuePath(t, verr, "groups[0].rules[0].match.timeRange.end")
	assertHasIssuePath(t, verr, "groups[0].rules[0].match.timeRange.tz")
	assertHasIssuePath(t, verr, "groups[0].rules[0].match.systemRegex")

	// 3. Cycle detection: g1 -> g2 -> g1
	if _, err := store.SaveGroup(ctx, types.RouteGroup{
		ID:      "g2",
		Name:    "G2",
		Enabled: true,
		Members: []types.Member{{Target: "openai/gpt-5.2", Weight: 1, Enabled: true}},
	}); err != nil {
		t.Fatalf("SaveGroup g2: %v", err)
	}
	if _, err := store.SaveGroup(ctx, types.RouteGroup{
		ID:      "g1",
		Name:    "G1",
		Enabled: true,
		Members: []types.Member{{Target: "group/g2", Weight: 1, Enabled: true}},
	}); err != nil {
		t.Fatalf("SaveGroup g1: %v", err)
	}
	_, err = store.SaveGroup(ctx, types.RouteGroup{
		ID:      "g2",
		Name:    "G2",
		Enabled: true,
		Members: []types.Member{{Target: "group/g1", Weight: 1, Enabled: true}},
	})
	var graphErr *config.GroupGraphError
	if !errors.As(err, &graphErr) || graphErr.Reason != "cycle" {
		t.Fatalf("expected GroupGraphError with Reason=cycle, got %T (%v)", err, err)
	}

	// 4. MaxGroupDepth = 8 check: chain d8 -> d7 -> ... -> d1 -> openai/gpt-5.2 (depth 8 OK), d9 -> d8 (depth 9 rejected)
	if _, err := store.SaveGroup(ctx, types.RouteGroup{
		ID:      "d1",
		Name:    "D1",
		Enabled: true,
		Members: []types.Member{{Target: "openai/gpt-5.2", Weight: 1, Enabled: true}},
	}); err != nil {
		t.Fatalf("SaveGroup d1: %v", err)
	}
	for lv := 2; lv <= types.MaxGroupDepth; lv++ {
		id := fmt.Sprintf("d%d", lv)
		prev := fmt.Sprintf("group/d%d", lv-1)
		if _, err := store.SaveGroup(ctx, types.RouteGroup{
			ID:      id,
			Name:    id,
			Enabled: true,
			Members: []types.Member{{Target: prev, Weight: 1, Enabled: true}},
		}); err != nil {
			t.Fatalf("SaveGroup %s (depth %d should pass): %v", id, lv, err)
		}
	}
	_, err = store.SaveGroup(ctx, types.RouteGroup{
		ID:      "d9",
		Name:    "D9",
		Enabled: true,
		Members: []types.Member{{Target: "group/d8", Weight: 1, Enabled: true}},
	})
	if !errors.As(err, &graphErr) || graphErr.Reason != "too_deep" {
		t.Fatalf("expected GroupGraphError with Reason=too_deep at depth 9, got %T (%v)", err, err)
	}
}

func TestSaveUpstreamRedactedCredentialMergeAndDeleteConflicts(t *testing.T) {
	ctx := context.Background()
	store := config.NewStore(t.TempDir())
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Create upstream with APIKey and an account carrying TokenData + custom Extra fields
	var td types.TokenData
	rawTD := `{"accessToken":"at-secret-1","refreshToken":"rt-secret-1","idToken":"id-secret-1","copilotToken":"cp-secret-1","accountId":"acct-1","source":"browser_pkce","customVendorKey":"keep-me","nestedObj":{"a":1}}`
	if err := json.Unmarshal([]byte(rawTD), &td); err != nil {
		t.Fatalf("unmarshal td: %v", err)
	}

	saveRes, err := store.SaveUpstream(ctx, types.Upstream{
		ID:        "codex",
		Name:      "Codex Sub",
		Enabled:   true,
		AuthType:  types.AuthAPIKey,
		Protocols: types.Protocols{Responses: "https://api.openai.com/v1"},
		APIKey:    "sk-master-secret",
		Models:    []types.Model{{ID: "gpt-5.2-codex"}},
		Accounts: []types.Account{
			{
				ID:        "plus",
				Label:     "plus@example.com",
				Enabled:   true,
				Weight:    2,
				TokenData: td,
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveUpstream create: %v", err)
	}
	if !saveRes.Created || saveRes.Upstream.APIKey != types.Redacted || saveRes.Upstream.Accounts[0].TokenData.AccessToken != types.Redacted {
		t.Fatalf("expected redacted result on create: %+v", saveRes)
	}

	// Save back the redacted upstream (simulating UI editing label/name and sending back "***" secrets)
	edited := saveRes.Upstream.Clone()
	edited.Name = "Codex Updated"
	edited.Accounts[0].Label = "updated@example.com"
	// Even if idToken/copilotToken were omitted ("") in partial UI payload, old values and Extra must survive!
	edited.Accounts[0].TokenData.IDToken = ""
	saveRes2, err := store.SaveUpstream(ctx, edited)
	if err != nil {
		t.Fatalf("SaveUpstream update with redacted values: %v", err)
	}
	if saveRes2.Created {
		t.Fatal("expected Created=false on update")
	}

	snap := store.Snapshot()
	stored := snap.Upstreams[0]
	if stored.Name != "Codex Updated" || stored.APIKey != "sk-master-secret" {
		t.Fatalf("APIKey or Name corrupted after redacted save: %+v", stored)
	}
	storedTD := stored.Accounts[0].TokenData
	if storedTD.AccessToken != "at-secret-1" || storedTD.RefreshToken != "rt-secret-1" || storedTD.IDToken != "id-secret-1" || storedTD.CopilotToken != "cp-secret-1" {
		t.Fatalf("TokenData secrets lost after redacted merge: %+v", storedTD)
	}
	if string(storedTD.Extra["customVendorKey"]) != `"keep-me"` || storedTD.Extra["nestedObj"] == nil {
		t.Fatalf("TokenData.Extra lost after redacted merge: %+v", storedTD.Extra)
	}

	// Test clearing APIKey with "" (accounts is non-empty so api_key upstream stays valid)
	editedClearKey := edited.Clone()
	editedClearKey.APIKey = ""
	if _, err := store.SaveUpstream(ctx, editedClearKey); err != nil {
		t.Fatalf("SaveUpstream clear apiKey: %v", err)
	}
	if store.Snapshot().Upstreams[0].APIKey != "" {
		t.Fatalf("expected apiKey to be cleared when empty string passed")
	}

	// Test WriteCredential
	updatedAcc, err := store.WriteCredential(ctx, "codex", "plus", types.TokenData{
		AccessToken:  "at-renewed-2",
		RefreshToken: "rt-renewed-2",
		AccountID:    "acct-1",
	}, 1899999999000)
	if err != nil {
		t.Fatalf("WriteCredential: %v", err)
	}
	if updatedAcc.TokenData.AccessToken != "at-renewed-2" || updatedAcc.ExpiresAt != 1899999999000 {
		t.Fatalf("WriteCredential did not update account: %+v", updatedAcc)
	}
	if string(updatedAcc.TokenData.Extra["customVendorKey"]) != `"keep-me"` {
		t.Fatalf("WriteCredential dropped Extra fields: %+v", updatedAcc.TokenData.Extra)
	}

	// Test DeleteUpstream & DeleteGroup conflict checks
	if _, err := store.SaveGroup(ctx, types.RouteGroup{
		ID:      "child",
		Name:    "Child",
		Enabled: true,
		Members: []types.Member{{Target: "codex/gpt-5.2-codex", Weight: 1, Enabled: true}},
	}); err != nil {
		t.Fatalf("SaveGroup child: %v", err)
	}
	if _, err := store.SaveGroup(ctx, types.RouteGroup{
		ID:      "parent",
		Name:    "Parent",
		Enabled: true,
		Members: []types.Member{{Target: "group/child", Weight: 1, Enabled: true}},
	}); err != nil {
		t.Fatalf("SaveGroup parent: %v", err)
	}

	if err := store.DeleteUpstream(ctx, "codex"); !errors.Is(err, types.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting referenced upstream, got %v", err)
	}
	if err := store.DeleteGroup(ctx, "child"); !errors.Is(err, types.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting referenced child group, got %v", err)
	}
	if err := store.DeleteUpstream(ctx, "nonexistent"); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting unknown upstream, got %v", err)
	}

	// Delete in valid dependency order: parent -> child -> codex
	if err := store.DeleteGroup(ctx, "parent"); err != nil {
		t.Fatalf("DeleteGroup parent: %v", err)
	}
	if err := store.DeleteGroup(ctx, "child"); err != nil {
		t.Fatalf("DeleteGroup child: %v", err)
	}
	if err := store.DeleteUpstream(ctx, "codex"); err != nil {
		t.Fatalf("DeleteUpstream codex: %v", err)
	}
}

func TestStoreSnapshotIsolationAndConcurrency(t *testing.T) {
	ctx := context.Background()
	store := config.NewStore(t.TempDir())
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Mutating a Snapshot must not mutate Store's internal config
	snap1 := store.Snapshot()
	snap1.Server.Port = 55555
	snap1.GatewayKeys[0].Name = "MUTATED"
	if store.Snapshot().Server.Port == 55555 || store.Snapshot().GatewayKeys[0].Name == "MUTATED" {
		t.Fatal("Snapshot leaked internal pointer state")
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		id := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			upID := fmt.Sprintf("up-%d", id)
			_, err := store.SaveUpstream(ctx, types.Upstream{
				ID:        upID,
				Name:      upID,
				Enabled:   true,
				AuthType:  types.AuthAPIKey,
				Protocols: types.Protocols{Chat: "https://example.com/v1"},
				APIKey:    "sk-test",
				Models:    []types.Model{{ID: "m1"}},
			})
			if err != nil {
				t.Errorf("concurrent SaveUpstream %s: %v", upID, err)
			}
			for r := 0; r < 10; r++ {
				s := store.Snapshot()
				if len(s.GatewayKeys) == 0 {
					t.Errorf("snapshot lost internal key")
				}
			}
		}()
	}
	wg.Wait()

	if len(store.Snapshot().Upstreams) != 16 {
		t.Fatalf("expected 16 upstreams after concurrent writes, got %d", len(store.Snapshot().Upstreams))
	}
}

func TestUpstreamPresetIDAndIconDataURLValidationAndPersistence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := config.NewStore(dir)
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	validIcon := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	res, err := store.SaveUpstream(ctx, types.Upstream{
		ID:          "deepseek",
		Name:        "DeepSeek",
		Enabled:     true,
		AuthType:    types.AuthAPIKey,
		PresetID:    "deepseek",
		IconDataURL: validIcon,
		Protocols:   types.Protocols{Chat: "https://api.deepseek.com/v1"},
		APIKey:      "sk-test-secret",
	})
	if err != nil {
		t.Fatalf("SaveUpstream valid presetId/iconDataUrl: %v", err)
	}
	if res.Upstream.PresetID != "deepseek" || res.Upstream.IconDataURL != validIcon {
		t.Fatalf("expected presetId & iconDataUrl preserved, got presetId=%q iconLen=%d", res.Upstream.PresetID, len(res.Upstream.IconDataURL))
	}

	// Reload from disk to verify persistence.
	store2 := config.NewStore(dir)
	if err := store2.Load(ctx); err != nil {
		t.Fatalf("reload Load: %v", err)
	}
	snap := store2.Snapshot()
	if len(snap.Upstreams) != 1 || snap.Upstreams[0].PresetID != "deepseek" || snap.Upstreams[0].IconDataURL != validIcon {
		t.Fatalf("reloaded upstream lost presetId or iconDataUrl: %+v", snap.Upstreams)
	}

	// Invalid presetId (uppercase / invalid char / too long)
	badPresets := []string{"OpenAI", "bad space", "-leading", strings.Repeat("a", 65)}
	for _, p := range badPresets {
		_, err := store.SaveUpstream(ctx, types.Upstream{
			ID:        "bad-preset",
			Name:      "Bad Preset",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			PresetID:  p,
			Protocols: types.Protocols{Chat: "https://api.example.com/v1"},
			APIKey:    "sk-test",
		})
		var verr *types.ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("presetId=%q: expected ValidationError, got %v", p, err)
		}
		assertHasIssuePath(t, verr, "upstreams[1].presetId")
	}

	// Invalid iconDataUrl (not data:image/, missing ;base64,, HTML mime, > 48 KB)
	badIcons := []string{
		"https://example.com/favicon.ico",
		"data:text/html;base64,PGh0bWw+",
		"data:image/png,notbase64",
		"data:image/png;base64," + strings.Repeat("A", 48*1024),
	}
	for _, icon := range badIcons {
		_, err := store.SaveUpstream(ctx, types.Upstream{
			ID:          "bad-icon",
			Name:        "Bad Icon",
			Enabled:     true,
			AuthType:    types.AuthAPIKey,
			IconDataURL: icon,
			Protocols:   types.Protocols{Chat: "https://api.example.com/v1"},
			APIKey:      "sk-test",
		})
		var verr *types.ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("icon len=%d: expected ValidationError, got %v", len(icon), err)
		}
		assertHasIssuePath(t, verr, "upstreams[1].iconDataUrl")
	}
}

func assertHasIssuePath(t *testing.T, verr *types.ValidationError, wantPath string) {
	t.Helper()
	for _, iss := range verr.Issues {
		if iss.Path == wantPath {
			return
		}
	}
	t.Fatalf("expected issue path %q in %+v", wantPath, verr.Issues)
}
