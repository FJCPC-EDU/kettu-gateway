package router_test

import (
	"context"
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/router"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

func newTwoMemberEngine(t *testing.T, sticky types.StickyMode) (*router.Engine, int64) {
	t.Helper()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cfg := &types.Config{
		Upstreams: []types.Upstream{
			{ID: "ua", Name: "A", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://a.test/v1"}, APIKey: "ka", Models: []types.Model{{ID: "m"}}},
			{ID: "ub", Name: "B", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://b.test/v1"}, APIKey: "kb", Models: []types.Model{{ID: "m"}}},
		},
		Groups: []types.RouteGroup{{
			ID: "g", Name: "G", Enabled: true, Strategy: types.StrategyOrder, Sticky: sticky, CooldownSec: 60,
			Members: []types.Member{
				{Target: "ua/m", Weight: 1, Enabled: true},
				{Target: "ub/m", Weight: 1, Enabled: true},
			},
		}},
	}
	cfg.Normalize()
	// Use an in-memory store to bypass config validation for the not-yet-schema'd "strict" mode.
	eng := router.New(&fakeCyclicStore{cfg: cfg}, router.WithClock(func() time.Time { return now }))
	return eng, now.UnixMilli()
}

// bind makes ub/m the remembered responder for a request carrying meta.
func bind(t *testing.T, eng *router.Engine, reqID string, meta map[string]string, target string, at int64) {
	t.Helper()
	_, _ = eng.Route(context.Background(), &types.Request{ID: reqID, Model: "group/g", Metadata: meta}, nil)
	eng.Report(types.Attempt{RequestID: reqID, Target: target, UpstreamID: "ub", Outcome: types.OutcomeOK, At: at})
}

func TestAffinityModes(t *testing.T) {
	ctx := context.Background()

	// session: sticks across requests in the same session.
	eng, now := newTwoMemberEngine(t, types.StickySession)
	bind(t, eng, "r1", map[string]string{types.MetadataSession: "s1"}, "ub/m", now)
	d, _ := eng.Route(ctx, &types.Request{ID: "r2", Model: "group/g", Metadata: map[string]string{types.MetadataSession: "s1"}}, nil)
	if !d.Sticky || d.Candidates[0].Target != "ub/m" {
		t.Fatalf("session: expected sticky ub/m, got sticky=%v first=%s", d.Sticky, d.Candidates[0].Target)
	}

	// off: never sticks.
	engOff, nowOff := newTwoMemberEngine(t, types.StickyOff)
	bind(t, engOff, "r1", map[string]string{types.MetadataSession: "s1"}, "ub/m", nowOff)
	dOff, _ := engOff.Route(ctx, &types.Request{ID: "r2", Model: "group/g", Metadata: map[string]string{types.MetadataSession: "s1"}}, nil)
	if dOff.Sticky || dOff.Candidates[0].Target != "ua/m" {
		t.Fatalf("off: expected non-sticky ua/m first, got sticky=%v first=%s", dOff.Sticky, dOff.Candidates[0].Target)
	}

	// turn: sticks within the same turn only.
	engTurn, nowTurn := newTwoMemberEngine(t, types.StickyTurn)
	bind(t, engTurn, "r1", map[string]string{types.MetadataTurn: "t1"}, "ub/m", nowTurn)
	dT, _ := engTurn.Route(ctx, &types.Request{ID: "r2", Model: "group/g", Metadata: map[string]string{types.MetadataTurn: "t1"}}, nil)
	if !dT.Sticky || dT.Candidates[0].Target != "ub/m" {
		t.Fatalf("turn: expected sticky ub/m within turn, got sticky=%v first=%s", dT.Sticky, dT.Candidates[0].Target)
	}
	dT2, _ := engTurn.Route(ctx, &types.Request{ID: "r3", Model: "group/g", Metadata: map[string]string{types.MetadataTurn: "t2"}}, nil)
	if dT2.Sticky || dT2.Candidates[0].Target != "ua/m" {
		t.Fatalf("turn: new turn should not stick, got sticky=%v first=%s", dT2.Sticky, dT2.Candidates[0].Target)
	}
}

func TestAffinityStrictKeepsCoolingTarget(t *testing.T) {
	ctx := context.Background()
	eng, now := newTwoMemberEngine(t, types.StickySession)
	engStrict, nowStrict := newTwoMemberEngine(t, types.StickyMode("strict"))

	// session mode: once ub/m cools, it is NOT promoted.
	bind(t, eng, "r1", map[string]string{types.MetadataSession: "s1"}, "ub/m", now)
	eng.Report(types.Attempt{Target: "ub/m", UpstreamID: "ub", Status: 500, Outcome: types.OutcomeCooldown, At: now})
	d, _ := eng.Route(ctx, &types.Request{ID: "r2", Model: "group/g", Metadata: map[string]string{types.MetadataSession: "s1"}}, nil)
	if d.Sticky || d.Candidates[0].Target != "ua/m" {
		t.Fatalf("session: cooling ub/m must not stick, got sticky=%v first=%s", d.Sticky, d.Candidates[0].Target)
	}

	// strict mode: it keeps the last responder even while cooling.
	bind(t, engStrict, "r1", map[string]string{types.MetadataSession: "s1"}, "ub/m", nowStrict)
	engStrict.Report(types.Attempt{Target: "ub/m", UpstreamID: "ub", Status: 500, Outcome: types.OutcomeCooldown, At: nowStrict})
	ds, _ := engStrict.Route(ctx, &types.Request{ID: "r2", Model: "group/g", Metadata: map[string]string{types.MetadataSession: "s1"}}, nil)
	if !ds.Sticky || ds.Candidates[0].Target != "ub/m" {
		t.Fatalf("strict: expected cooling ub/m kept first, got sticky=%v first=%s", ds.Sticky, ds.Candidates[0].Target)
	}
}

type fakeCyclicStore struct{ cfg *types.Config }

func (f *fakeCyclicStore) Load(context.Context) error { return nil }
func (f *fakeCyclicStore) Snapshot() *types.Config    { return f.cfg }
func (f *fakeCyclicStore) Update(context.Context, func(*types.Config) error) error {
	return nil
}

func TestNestedGroupCycleIsSafe(t *testing.T) {
	cfg := &types.Config{
		Upstreams: []types.Upstream{
			{ID: "up", Name: "Up", Enabled: true, AuthType: types.AuthAPIKey, Protocols: types.Protocols{Chat: "https://up.test/v1"}, APIKey: "k", Models: []types.Model{{ID: "x"}, {ID: "y"}}},
		},
		Groups: []types.RouteGroup{
			{ID: "g1", Name: "G1", Enabled: true, Strategy: types.StrategyOrder, Sticky: types.StickyOff, CooldownSec: 60, Members: []types.Member{
				{Target: "group/g2", Weight: 1, Enabled: true},
				{Target: "up/y", Weight: 1, Enabled: true},
			}},
			{ID: "g2", Name: "G2", Enabled: true, Strategy: types.StrategyOrder, Sticky: types.StickyOff, CooldownSec: 60, Members: []types.Member{
				{Target: "group/g1", Weight: 1, Enabled: true}, // cycle back to g1
				{Target: "up/x", Weight: 1, Enabled: true},
			}},
		},
	}
	cfg.Normalize()
	eng := router.New(&fakeCyclicStore{cfg: cfg})

	done := make(chan struct{})
	var dec *types.RouteDecision
	var err error
	go func() {
		dec, err = eng.Route(context.Background(), &types.Request{ID: "c1", Model: "group/g1"}, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Route hung on a cyclic nested group (missing cycle guard)")
	}
	if err != nil {
		t.Fatalf("Route cyclic group: %v", err)
	}
	sawY := false
	for _, c := range dec.Candidates {
		if c.Target == "up/y" {
			sawY = true
		}
	}
	if !sawY || len(dec.Candidates) == 0 {
		t.Fatalf("expected non-cyclic member up/y in candidates, got %+v", dec.Candidates)
	}
}
