package router_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/config"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/router"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

func setupRouterStore(t *testing.T, upstreams []types.Upstream, groups []types.RouteGroup) *config.Store {
	t.Helper()
	ctx := context.Background()
	store := config.NewStore(t.TempDir())
	if err := store.Load(ctx); err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	for _, u := range upstreams {
		if _, err := store.SaveUpstream(ctx, u); err != nil {
			t.Fatalf("SaveUpstream(%s): %v", u.ID, err)
		}
	}
	for _, g := range groups {
		if _, err := store.SaveGroup(ctx, g); err != nil {
			t.Fatalf("SaveGroup(%s): %v", g.ID, err)
		}
	}
	return store
}

func TestFourModelResolutionFormsAndProtocolPreference(t *testing.T) {
	ctx := context.Background()
	upstreams := []types.Upstream{
		{
			ID:        "openrouter",
			Name:      "OpenRouter",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://openrouter.ai/api/v1", Anthropic: "https://openrouter.ai/api"},
			APIKey:    "sk-or",
			Models: []types.Model{
				{ID: "deepseek/deepseek-chat", Alias: "ds"},
				{ID: "anthropic/claude-sonnet-4"},
			},
		},
		{
			ID:        "deepseek-official",
			Name:      "DeepSeek Official",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://api.deepseek.com/v1"},
			APIKey:    "sk-ds",
			Models: []types.Model{
				{ID: "deepseek-chat"},
			},
		},
	}
	groups := []types.RouteGroup{
		{
			ID:       "coding",
			Name:     "Coding",
			Enabled:  true,
			Strategy: types.StrategyOrder,
			Members: []types.Member{
				{Target: "openrouter/ds", Weight: 1, Enabled: true},
				{Target: "deepseek-official/deepseek-chat", Weight: 1, Enabled: true},
			},
		},
	}
	store := setupRouterStore(t, upstreams, groups)
	eng := router.New(store)

	// 1. group/<id> + protocol match (InProtocol = anthropic -> openrouter speaks anthropic for zero-parse!)
	decGroup, err := eng.Route(ctx, &types.Request{
		ID:         "r1",
		Model:      "group/coding",
		InProtocol: types.ProtocolAnthropic,
	}, nil)
	if err != nil {
		t.Fatalf("Route group/coding: %v", err)
	}
	if len(decGroup.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %+v", decGroup.Candidates)
	}
	if decGroup.Candidates[0].Target != "openrouter/deepseek/deepseek-chat" || decGroup.Candidates[0].Protocol != types.ProtocolAnthropic {
		t.Fatalf("expected alias resolved + anthropic pass-through protocol, got %+v", decGroup.Candidates[0])
	}
	// Second upstream only speaks chat -> falls back to chat
	if decGroup.Candidates[1].Protocol != types.ProtocolChat {
		t.Fatalf("expected chat fallback protocol on deepseek-official, got %+v", decGroup.Candidates[1])
	}

	// 2. auto/<model> ignoring vendor prefix ("deepseek-chat" matches both "deepseek/deepseek-chat" and "deepseek-chat")
	decAuto, err := eng.Route(ctx, &types.Request{
		ID:         "r2",
		Model:      "auto/deepseek-chat",
		InProtocol: types.ProtocolChat,
	}, nil)
	if err != nil || len(decAuto.Candidates) != 2 {
		t.Fatalf("expected 2 auto candidates across vendor prefix difference, got %+v (err=%v)", decAuto, err)
	}

	// 3. <upstreamId>/<model> with alias resolution ("openrouter/ds" -> Model: "deepseek/deepseek-chat")
	decDirect, err := eng.Route(ctx, &types.Request{
		ID:         "r3",
		Model:      "openrouter/ds",
		InProtocol: types.ProtocolChat,
	}, nil)
	if err != nil || len(decDirect.Candidates) != 1 || decDirect.Candidates[0].Model != "deepseek/deepseek-chat" {
		t.Fatalf("unexpected direct alias resolution: %+v (err=%v)", decDirect, err)
	}

	// 4. Bare <model> ("deepseek-chat") -> resolves as auto
	decBare, err := eng.Route(ctx, &types.Request{
		ID:         "r4",
		Model:      "deepseek-chat",
		InProtocol: types.ProtocolChat,
	}, nil)
	if err != nil || len(decBare.Candidates) != 2 {
		t.Fatalf("expected bare model to aggregate both upstreams, got %+v (err=%v)", decBare, err)
	}

	// Failover exclusion via `tried`
	decFailover, err := eng.Route(ctx, &types.Request{
		ID:         "r4",
		Model:      "deepseek-chat",
		InProtocol: types.ProtocolChat,
	}, []string{decBare.Candidates[0].Target})
	if err != nil || len(decFailover.Candidates) != 1 || decFailover.Candidates[0].Target != decBare.Candidates[1].Target {
		t.Fatalf("expected tried target filtered out, got %+v (err=%v)", decFailover, err)
	}
	if _, err := eng.Route(ctx, &types.Request{ID: "r4", Model: "deepseek-chat"}, []string{
		decBare.Candidates[0].Target,
		decBare.Candidates[1].Target,
	}); !errors.Is(err, types.ErrNoRoute) {
		t.Fatalf("expected ErrNoRoute when all candidates tried, got %v", err)
	}
}

func TestAllFiveRoutingStrategies(t *testing.T) {
	ctx := context.Background()
	baseTime := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	nowMs := baseTime.UnixMilli()

	upstreams := []types.Upstream{
		{
			ID:        "up-a",
			Name:      "Up A",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://a.example.com/v1"},
			APIKey:    "sk-a",
			Models:    []types.Model{{ID: "m1"}},
		},
		{
			ID:        "up-b",
			Name:      "Up B",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://b.example.com/v1"},
			APIKey:    "sk-b",
			Models:    []types.Model{{ID: "m1"}},
		},
		{
			ID:       "sub-pool",
			Name:     "Subscription Pool",
			Enabled:  true,
			AuthType: types.AuthOAuthOpenAICodex,
			Models:   []types.Model{{ID: "codex-1"}},
			Accounts: []types.Account{
				{
					ID:        "exhausted-acc",
					Label:     "Exhausted",
					Enabled:   true,
					Weight:    1,
					TokenData: types.TokenData{AccessToken: "t1"},
					QuotaInfo: &types.QuotaInfo{
						Windows: []types.QuotaWindow{{Name: "5h", UsedPercent: 100, ResetsAt: nowMs + 3600_000}},
					},
				},
				{
					ID:        "fresh-soon-acc",
					Label:     "Fresh Resets Soon",
					Enabled:   true,
					Weight:    1,
					TokenData: types.TokenData{AccessToken: "t2"},
					QuotaInfo: &types.QuotaInfo{
						Windows: []types.QuotaWindow{{Name: "5h", UsedPercent: 20, ResetsAt: nowMs + 1800_000}},
					},
				},
				{
					ID:        "mid-later-acc",
					Label:     "More Used Resets Later",
					Enabled:   true,
					Weight:    1,
					TokenData: types.TokenData{AccessToken: "t3"},
					QuotaInfo: &types.QuotaInfo{
						Windows: []types.QuotaWindow{{Name: "7d", UsedPercent: 60, ResetsAt: nowMs + 86400_000}},
					},
				},
			},
			AccountStrategy: types.StrategySmart,
		},
	}

	groups := []types.RouteGroup{
		{
			ID:          "g-order",
			Name:        "Order",
			Enabled:     true,
			Strategy:    types.StrategyOrder,
			CooldownSec: 60,
			Members: []types.Member{
				{Target: "up-a/m1", Weight: 1, Enabled: true},
				{Target: "up-b/m1", Weight: 1, Enabled: true},
			},
		},
		{
			ID:       "g-weight",
			Name:     "Weight 3:1",
			Enabled:  true,
			Strategy: types.StrategyWeight,
			Members: []types.Member{
				{Target: "up-a/m1", Weight: 3, Enabled: true},
				{Target: "up-b/m1", Weight: 1, Enabled: true},
			},
		},
		{
			ID:       "g-rotate",
			Name:     "Rotate",
			Enabled:  true,
			Strategy: types.StrategyRotate,
			Members: []types.Member{
				{Target: "up-a/m1", Weight: 1, Enabled: true},
				{Target: "up-b/m1", Weight: 1, Enabled: true},
			},
		},
		{
			ID:       "g-fast",
			Name:     "Fast EWMA",
			Enabled:  true,
			Strategy: types.StrategyFast,
			Members: []types.Member{
				{Target: "up-a/m1", Weight: 1, Enabled: true},
				{Target: "up-b/m1", Weight: 1, Enabled: true},
			},
		},
		{
			ID:       "g-smart",
			Name:     "Smart",
			Enabled:  true,
			Strategy: types.StrategySmart,
			Members: []types.Member{
				{Target: "up-a/m1", Weight: 1, Enabled: true},
				{Target: "sub-pool/codex-1", Weight: 2, Enabled: true},
			},
		},
	}

	store := setupRouterStore(t, upstreams, groups)
	curTime := baseTime
	eng := router.New(store, router.WithClock(func() time.Time { return curTime }))

	// 1. WEIGHT (Nginx SWRR 3:1): over 4 requests, A must appear 3 times and B 1 time, and NOT batched as A,A,A,B!
	var seq []string
	for i := 0; i < 4; i++ {
		d, err := eng.Route(ctx, &types.Request{ID: fmt.Sprintf("w-%d", i), Model: "group/g-weight"}, nil)
		if err != nil {
			t.Fatalf("Route g-weight: %v", err)
		}
		seq = append(seq, d.Candidates[0].UpstreamID)
	}
	joined := strings.Join(seq, ",")
	if joined != "up-a,up-a,up-b,up-a" {
		t.Fatalf("expected Nginx SWRR 3:1 interleaved sequence 'up-a,up-a,up-b,up-a', got %q", joined)
	}

	// 2. ROTATE: alternates on new conversations
	dRot1, _ := eng.Route(ctx, &types.Request{
		ID:       "rot-1",
		Model:    "group/g-rotate",
		Metadata: map[string]string{types.MetadataSession: "conv-1"},
	}, nil)
	dRot2, _ := eng.Route(ctx, &types.Request{
		ID:       "rot-2",
		Model:    "group/g-rotate",
		Metadata: map[string]string{types.MetadataSession: "conv-2"},
	}, nil)
	if dRot1.Candidates[0].Target == dRot2.Candidates[0].Target {
		t.Fatalf("expected rotate strategy to switch targets on new conversation, got %s twice", dRot1.Candidates[0].Target)
	}

	// 3. FAST: measured-but-faster wins; an unmeasured member is probed once every 5 requests
	// (Magpie fastest.go ProbeEvery=5).
	eng.Report(types.Attempt{Target: "up-a/m1", UpstreamID: "up-a", LatencyMs: 900, Outcome: types.OutcomeOK, At: nowMs})
	// With up-a measured and up-b unmeasured, the measured one leads on non-probe requests.
	for i := 0; i < 4; i++ {
		d, _ := eng.Route(ctx, &types.Request{ID: fmt.Sprintf("f-pre-%d", i), Model: "group/g-fast"}, nil)
		if d.Candidates[0].Target != "up-a/m1" {
			t.Fatalf("non-probe request %d expected measured up-a/m1 first, got %s", i, d.Candidates[0].Target)
		}
	}
	// The 5th request is a probe: it gives the unmeasured up-b/m1 the front.
	dProbe, _ := eng.Route(ctx, &types.Request{ID: "f-probe", Model: "group/g-fast"}, nil)
	if dProbe.Candidates[0].Target != "up-b/m1" {
		t.Fatalf("expected probe to promote unmeasured up-b/m1 on the 5th request, got %s", dProbe.Candidates[0].Target)
	}
	// Now measure up-b/m1 much faster: it wins on speed.
	eng.Report(types.Attempt{Target: "up-b/m1", UpstreamID: "up-b", LatencyMs: 120, Outcome: types.OutcomeOK, At: nowMs})
	dFastWinner, _ := eng.Route(ctx, &types.Request{ID: "f-1", Model: "group/g-fast"}, nil)
	if dFastWinner.Candidates[0].Target != "up-b/m1" {
		t.Fatalf("expected fast strategy to pick 120ms up-b/m1 over 900ms up-a/m1, got %s", dFastWinner.Candidates[0].Target)
	}

	// 4. ORDER + Passive Cooldown & MemberStates
	eng.Report(types.Attempt{
		Target:     "up-a/m1",
		UpstreamID: "up-a",
		Status:     429,
		LatencyMs:  50,
		Error:      "rate limit",
		Outcome:    types.OutcomeCooldown,
		At:         nowMs,
	})
	dOrderCD, _ := eng.Route(ctx, &types.Request{ID: "ord-1", Model: "group/g-order"}, nil)
	if dOrderCD.Candidates[0].Target != "up-b/m1" {
		t.Fatalf("expected cooling up-a/m1 to be demoted behind up-b/m1, got %+v", dOrderCD.Candidates)
	}
	mStates := eng.MemberStates("g-order")
	if st, ok := mStates["up-a/m1"]; !ok || st.Healthy || st.CooldownUntil <= nowMs || st.LastError != "rate limit" {
		t.Fatalf("unexpected MemberStates for cooling member: %+v", mStates)
	}

	// 5. SMART + Account Pool Smart Selection: exhausted-acc (100% used) skipped; fresh-soon-acc (80% remaining, resets in 30m) beats mid-later-acc
	dSmart, err := eng.Route(ctx, &types.Request{ID: "sm-1", Model: "group/g-smart"}, nil)
	if err != nil {
		t.Fatalf("Route g-smart: %v", err)
	}
	if dSmart.Candidates[0].Target != "sub-pool/codex-1" || dSmart.Candidates[0].AccountID != "fresh-soon-acc" {
		t.Fatalf("expected smart strategy to pick sub-pool/codex-1 with fresh-soon-acc, got %+v", dSmart.Candidates[0])
	}

	// Advance clock past cooldown (61s) -> up-a/m1 recovers in g-order
	curTime = curTime.Add(61 * time.Second)
	dOrderRecovered, _ := eng.Route(ctx, &types.Request{ID: "ord-2", Model: "group/g-order"}, nil)
	if dOrderRecovered.Candidates[0].Target != "up-a/m1" {
		t.Fatalf("expected up-a/m1 to recover after cooldown elapsed, got %s", dOrderRecovered.Candidates[0].Target)
	}
}

func TestRulesEngineStickySessionsNestedGroupsAndConcurrency(t *testing.T) {
	ctx := context.Background()
	// Thursday 2026-12-24 23:30 UTC (weekday = 4; in Asia/Shanghai = Friday 2026-12-25 07:30, weekday = 5)
	fixedUTC := time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC)

	boolTrue := true
	upstreams := []types.Upstream{
		{
			ID:        "fast-small",
			Name:      "Fast Small",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://small.example.com/v1"},
			APIKey:    "sk-1",
			Models:    []types.Model{{ID: "haiku"}},
		},
		{
			ID:        "vision-pro",
			Name:      "Vision & Long Context",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://vision.example.com/v1"},
			APIKey:    "sk-2",
			Models:    []types.Model{{ID: "sonnet"}},
		},
		{
			ID:        "backup-tier",
			Name:      "Backup Tier",
			Enabled:   true,
			AuthType:  types.AuthAPIKey,
			Protocols: types.Protocols{Chat: "https://backup.example.com/v1"},
			APIKey:    "sk-3",
			Models:    []types.Model{{ID: "opus"}},
		},
	}

	groups := []types.RouteGroup{
		{
			ID:       "tier2",
			Name:     "Tier 2 Nested",
			Enabled:  true,
			Strategy: types.StrategyOrder,
			Members: []types.Member{
				{Target: "fast-small/haiku", Weight: 1, Enabled: true}, // duplicate with parent to test dedup
				{Target: "backup-tier/opus", Weight: 1, Enabled: true},
			},
		},
		{
			ID:       "main",
			Name:     "Main Group",
			Enabled:  true,
			Strategy: types.StrategyOrder,
			Sticky:   types.StickySession,
			Members: []types.Member{
				{Target: "fast-small/haiku", Weight: 1, Enabled: true},
				{Target: "vision-pro/sonnet", Weight: 1, Enabled: true},
				{Target: "group/tier2", Weight: 1, Enabled: true},
			},
			Rules: []types.RouteRule{
				{
					ID:      "pause-small-on-images",
					Enabled: true,
					Action:  types.RulePause,
					Target:  "fast-small/haiku",
					Match: types.RuleMatch{
						HasImages: &boolTrue,
					},
				},
				{
					ID:      "prefer-opus-night-reasoning",
					Enabled: true,
					Action:  types.RulePrefer,
					Target:  "backup-tier/opus",
					Match: types.RuleMatch{
						MinTokens:    10,
						Reasoning:    &boolTrue,
						TimeRange:    &types.TimeRange{Start: "22:00", End: "06:00", TZ: "UTC"}, // spans midnight! 23:30 UTC matches
						DaysOfWeek:   []int{4},                                                 // Thursday in UTC
						ModelPattern: "group/*",
						SystemRegex:  `(?i)architect`,
					},
				},
			},
		},
	}

	store := setupRouterStore(t, upstreams, groups)
	// Use small sticky capacity (4) to verify LRU eviction bounds memory
	eng := router.New(store, router.WithClock(func() time.Time { return fixedUTC }), router.WithStickyCapacity(4))

	// 1. Nested group expansion + deduplication: fast-small/haiku, vision-pro/sonnet, backup-tier/opus (3 unique targets)
	dPlain, err := eng.Route(ctx, &types.Request{
		ID:       "req-plain",
		Model:    "group/main",
		Messages: []types.Message{{Role: types.RoleUser, Parts: []types.Part{{Kind: types.PartText, Text: "hi"}}}},
		Metadata: map[string]string{types.MetadataSession: "sess-1"},
	}, nil)
	if err != nil {
		t.Fatalf("Route plain: %v", err)
	}
	if len(dPlain.Candidates) != 3 {
		t.Fatalf("expected 3 deduplicated candidates from nested group, got %+v", dPlain.Candidates)
	}

	// Simulate first candidate failed and second ("vision-pro/sonnet") succeeded -> binds sess-1 to vision-pro/sonnet
	eng.Report(types.Attempt{
		RequestID:  "req-plain",
		Target:     "vision-pro/sonnet",
		UpstreamID: "vision-pro",
		LatencyMs:  100,
		Outcome:    types.OutcomeOK,
		At:         fixedUTC.UnixMilli(),
	})

	// Next request in sess-1 must stick to vision-pro/sonnet!
	dSticky, err := eng.Route(ctx, &types.Request{
		ID:       "req-sticky",
		Model:    "group/main",
		Messages: []types.Message{{Role: types.RoleUser, Parts: []types.Part{{Kind: types.PartText, Text: "follow up"}}}},
		Metadata: map[string]string{types.MetadataSession: "sess-1"},
	}, nil)
	if err != nil || !dSticky.Sticky || dSticky.Candidates[0].Target != "vision-pro/sonnet" {
		t.Fatalf("expected Sticky=true with vision-pro/sonnet first, got %+v (err=%v)", dSticky, err)
	}

	// 2. RulePause evicts target even if sticky! First bind sess-img to fast-small/haiku
	_, _ = eng.Route(ctx, &types.Request{
		ID:       "req-bind-haiku",
		Model:    "group/main",
		Messages: []types.Message{{Role: types.RoleUser, Parts: []types.Part{{Kind: types.PartText, Text: "hi"}}}},
		Metadata: map[string]string{types.MetadataSession: "sess-img"},
	}, nil)
	eng.Report(types.Attempt{
		RequestID:  "req-bind-haiku",
		Target:     "fast-small/haiku",
		UpstreamID: "fast-small",
		Outcome:    types.OutcomeOK,
		At:         fixedUTC.UnixMilli(),
	})
	// Now send an image in sess-img -> pause-small-on-images must completely exclude fast-small/haiku!
	dPaused, err := eng.Route(ctx, &types.Request{
		ID:    "req-with-image",
		Model: "group/main",
		Messages: []types.Message{{
			Role:  types.RoleUser,
			Parts: []types.Part{{Kind: types.PartImage, Image: &types.Image{MediaType: "image/png", Data: "AAAA"}}},
		}},
		Metadata: map[string]string{types.MetadataSession: "sess-img"},
	}, nil)
	if err != nil {
		t.Fatalf("Route with image: %v", err)
	}
	for _, c := range dPaused.Candidates {
		if c.Target == "fast-small/haiku" {
			t.Fatalf("RulePause failed to remove fast-small/haiku (even from nested tier2 & sticky): %+v", dPaused.Candidates)
		}
	}

	// 3. RulePrefer matching all 7 conditions (MinTokens, Reasoning, midnight-spanning TimeRange, DaysOfWeek, ModelPattern, SystemRegex)
	dPrefer, err := eng.Route(ctx, &types.Request{
		ID:        "req-prefer",
		Model:     "group/main",
		Reasoning: &types.Reasoning{Effort: "high"},
		System:    []types.Message{{Role: types.RoleSystem, Parts: []types.Part{{Kind: types.PartText, Text: "You are a principal software ARCHITECT."}}}},
		Messages:  []types.Message{{Role: types.RoleUser, Parts: []types.Part{{Kind: types.PartText, Text: strings.Repeat("token ", 30)}}}},
	}, nil)
	if err != nil {
		t.Fatalf("Route prefer: %v", err)
	}
	if dPrefer.Candidates[0].Target != "backup-tier/opus" || len(dPrefer.Candidates) != 3 {
		t.Fatalf("expected backup-tier/opus promoted to front with 2 failover candidates behind, got %+v", dPrefer.Candidates)
	}

	// 4. Sticky LRU capacity eviction check (capacity=4): push 6 distinct sessions, sess-1 should be evicted
	for i := 0; i < 6; i++ {
		sid := fmt.Sprintf("evict-sess-%d", i)
		rID := fmt.Sprintf("evict-req-%d", i)
		_, _ = eng.Route(ctx, &types.Request{
			ID:       rID,
			Model:    "group/main",
			Metadata: map[string]string{types.MetadataSession: sid},
		}, nil)
		eng.Report(types.Attempt{
			RequestID:  rID,
			Target:     "backup-tier/opus",
			UpstreamID: "backup-tier",
			Outcome:    types.OutcomeOK,
			At:         fixedUTC.UnixMilli(),
		})
	}
	dEvicted, _ := eng.Route(ctx, &types.Request{
		ID:       "req-after-evict",
		Model:    "group/main",
		Metadata: map[string]string{types.MetadataSession: "sess-1"},
	}, nil)
	if dEvicted.Sticky {
		t.Fatalf("expected sess-1 sticky binding to be evicted by LRU capacity=4")
	}

	// 5. Multi-goroutine concurrent Route + Report + MemberStates stress test
	var wg sync.WaitGroup
	for g := 0; g < 24; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 40; iter++ {
				reqID := fmt.Sprintf("conc-%d-%d", gid, iter)
				dec, err := eng.Route(ctx, &types.Request{
					ID:       reqID,
					Model:    "group/main",
					Metadata: map[string]string{types.MetadataSession: fmt.Sprintf("s-%d", gid%8)},
					Messages: []types.Message{{Role: types.RoleUser, Parts: []types.Part{{Kind: types.PartText, Text: "ping"}}}},
				}, nil)
				if err != nil || len(dec.Candidates) == 0 {
					t.Errorf("concurrent Route failed: %v", err)
					return
				}
				outcome := types.OutcomeOK
				if iter%7 == 0 {
					outcome = types.OutcomeFailover
				}
				eng.Report(types.Attempt{
					RequestID:  reqID,
					Target:     dec.Candidates[0].Target,
					UpstreamID: dec.Candidates[0].UpstreamID,
					Status:     200,
					LatencyMs:  int64(50 + (iter * 7)),
					Outcome:    outcome,
					At:         fixedUTC.UnixMilli(),
				})
				_ = eng.MemberStates("main")
			}
		}()
	}
	wg.Wait()
}
