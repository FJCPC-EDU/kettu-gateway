package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/auth"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/config"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

func TestKeyLifecycleAndInternalProtection(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := config.NewStore(dir)
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	rpm := 5
	daily := int64(1000)
	res, err := auth.CreateKey(ctx, store, auth.CreateKeyParams{
		Name:            "Dev CLI",
		AllowedModels:   []string{"group/main", "openai/gpt-5.2"},
		RPMLimit:        &rpm,
		DailyTokenLimit: &daily,
	})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	if !strings.HasPrefix(res.Key, types.GatewayKeyPrefix) {
		t.Fatalf("unexpected key prefix: %q", res.Key)
	}
	if res.GatewayKey.KeyHash != types.HashGatewayKey(res.Key) {
		t.Fatalf("hash mismatch")
	}

	// Ensure plaintext key is NEVER persisted in config.json!
	rawConfig, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(rawConfig), res.Key) {
		t.Fatalf("SECURITY FAILURE: plaintext key leaked into config.json!")
	}

	// Test UpdateKey including clearing limits via JSON null
	var updateParams auth.UpdateKeyParams
	updateJSON := `{"id":"` + res.GatewayKey.ID + `","name":"Dev CLI v2","rpmLimit":null}`
	if err := json.Unmarshal([]byte(updateJSON), &updateParams); err != nil {
		t.Fatalf("unmarshal UpdateKeyParams: %v", err)
	}
	updated, err := auth.UpdateKey(ctx, store, updateParams)
	if err != nil {
		t.Fatalf("UpdateKey: %v", err)
	}
	if updated.Name != "Dev CLI v2" || updated.RPMLimit != nil || updated.DailyTokenLimit == nil || *updated.DailyTokenLimit != 1000 {
		t.Fatalf("unexpected updated key: %+v", updated)
	}

	// Internal key protection: cannot create with id="internal", update, or revoke
	if _, err := auth.CreateKey(ctx, store, auth.CreateKeyParams{
		ID:            types.InternalKeyID,
		Name:          "Fake Internal",
		AllowedModels: []string{"*"},
	}); !errors.Is(err, types.ErrConflict) {
		t.Fatalf("expected ErrConflict creating internal key, got %v", err)
	}
	disable := false
	if _, err := auth.UpdateKey(ctx, store, auth.UpdateKeyParams{
		ID:      types.InternalKeyID,
		Enabled: &disable,
	}); !errors.Is(err, types.ErrConflict) {
		t.Fatalf("expected ErrConflict updating internal key, got %v", err)
	}
	if err := auth.RevokeKey(ctx, store, types.InternalKeyID); !errors.Is(err, types.ErrConflict) {
		t.Fatalf("expected ErrConflict revoking internal key, got %v", err)
	}

	// Revoke user key
	if err := auth.RevokeKey(ctx, store, res.GatewayKey.ID); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	if err := auth.RevokeKey(ctx, store, res.GatewayKey.ID); !errors.Is(err, types.ErrNotFound) {
		t.Fatalf("expected ErrNotFound revoking deleted key, got %v", err)
	}
}

func TestAuthenticatorHeadersWhitelistRPMLimitAndDailyRollover(t *testing.T) {
	ctx := context.Background()
	store := config.NewStore(t.TempDir())
	if err := store.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.Local)
	var clockMu sync.Mutex
	authn := auth.NewAuthenticator(store)
	authn.SetClock(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	rpm := 3
	daily := int64(500)
	created, err := auth.CreateKey(ctx, store, auth.CreateKeyParams{
		Name:            "Limited Key",
		AllowedModels:   []string{"group/main", "auto/gpt-5.2"},
		RPMLimit:        &rpm,
		DailyTokenLimit: &daily,
	})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}

	// 1. Header extraction across all 3 protocol header styles
	hBearer := http.Header{}
	hBearer.Set("Authorization", "Bearer "+created.Key)
	if k, err := authn.Authenticate(hBearer); err != nil || k.ID != created.GatewayKey.ID {
		t.Fatalf("Bearer auth failed: %v", err)
	}

	hAnthropic := http.Header{}
	hAnthropic.Set("x-api-key", created.Key)
	if k, err := authn.Authenticate(hAnthropic); err != nil || k.ID != created.GatewayKey.ID {
		t.Fatalf("x-api-key auth failed: %v", err)
	}

	hGemini := http.Header{}
	hGemini.Set("x-goog-api-key", created.Key)
	if k, err := authn.Authenticate(hGemini); err != nil || k.ID != created.GatewayKey.ID {
		t.Fatalf("x-goog-api-key auth failed: %v", err)
	}

	// Bad key -> ErrUnauthorized
	hBad := http.Header{}
	hBad.Set("Authorization", "Bearer sk-kmr-00000000000000000000000000000000")
	if _, err := authn.Authenticate(hBad); !errors.Is(err, types.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for bad key, got %v", err)
	}

	// 2. Model whitelist check
	if !auth.AllowsModel(created.GatewayKey, "group/main") {
		t.Fatal("expected group/main allowed")
	}
	if !auth.AllowsModel(created.GatewayKey, "gpt-5.2") {
		t.Fatal("expected bare gpt-5.2 allowed via auto/gpt-5.2")
	}
	if auth.AllowsModel(created.GatewayKey, "openai/claude") {
		t.Fatal("expected openai/claude forbidden")
	}
	if _, err := authn.Authorize(hBearer, "openai/claude"); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}

	// 3. Sliding-window RPM limit (3 requests/min)
	for i := 0; i < 3; i++ {
		if _, err := authn.Authorize(hBearer, "group/main"); err != nil {
			t.Fatalf("Authorize #%d within RPM limit failed: %v", i+1, err)
		}
		advanceClock(10 * time.Second)
	}
	// 4th request at t=+30s must hit RPM limit
	if _, err := authn.Authorize(hBearer, "group/main"); !errors.Is(err, auth.ErrRPMLimitExceeded) {
		t.Fatalf("expected ErrRPMLimitExceeded on 4th request, got %v", err)
	}
	// Advance past 60s from 1st request (t=+61s) -> 1 slot opens up
	advanceClock(31 * time.Second)
	if _, err := authn.Authorize(hBearer, "group/main"); err != nil {
		t.Fatalf("expected RPM window to slide and allow request at +61s, got %v", err)
	}

	// 4. Daily token limit & cross-calendar-day rollover
	if err := authn.RecordTokens(ctx, created.GatewayKey.ID, 300); err != nil {
		t.Fatalf("RecordTokens 300: %v", err)
	}
	if err := authn.RecordTokens(ctx, created.GatewayKey.ID, 250); err != nil {
		t.Fatalf("RecordTokens 250: %v", err)
	}
	// Advance 2 minutes so RPM window is empty, but still same day (550 >= 500 daily limit)
	advanceClock(2 * time.Minute)
	if _, err := authn.Authorize(hBearer, "group/main"); !errors.Is(err, auth.ErrDailyTokenLimitExceeded) {
		t.Fatalf("expected ErrDailyTokenLimitExceeded, got %v", err)
	}

	// Internal key is always exempt from RPM and daily limits
	internalPlain, _ := store.InternalKey(ctx)
	hInternal := http.Header{}
	hInternal.Set("Authorization", "Bearer "+internalPlain)
	for i := 0; i < 20; i++ {
		if _, err := authn.Authorize(hInternal, "any/model"); err != nil {
			t.Fatalf("internal key should never be limited: %v", err)
		}
	}

	// Roll over to next local calendar day (2026-12-25)
	advanceClock(24 * time.Hour)
	kAfterRollover, err := authn.Authorize(hBearer, "group/main")
	if err != nil {
		t.Fatalf("expected daily token quota to reset on new day, got %v", err)
	}
	if kAfterRollover.UsedTokensToday != 0 {
		t.Fatalf("expected UsedTokensToday=0 on new day, got %d", kAfterRollover.UsedTokensToday)
	}
	if err := authn.RecordTokens(ctx, created.GatewayKey.ID, 120); err != nil {
		t.Fatalf("RecordTokens on new day: %v", err)
	}
	snapKeys := store.Snapshot().GatewayKeys
	for _, sk := range snapKeys {
		if sk.ID == created.GatewayKey.ID {
			if sk.UsageDay != "2026-12-25" || sk.UsedTokensToday != 120 {
				t.Fatalf("unexpected stored usage after rollover: day=%q used=%d", sk.UsageDay, sk.UsedTokensToday)
			}
		}
	}

	// Disabling key blocks authentication immediately
	disabled := false
	if _, err := auth.UpdateKey(ctx, store, auth.UpdateKeyParams{
		ID:      created.GatewayKey.ID,
		Enabled: &disabled,
	}); err != nil {
		t.Fatalf("UpdateKey disable: %v", err)
	}
	if _, err := authn.Authenticate(hBearer); !errors.Is(err, types.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for disabled key, got %v", err)
	}
}
