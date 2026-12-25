package router

import (
	"testing"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

func baseNow() int64 { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC).UnixMilli() }

func TestQuotaMetricsTiersAndSoon(t *testing.T) {
	now := baseNow()
	// fine, resets in 30m
	fine := quotaMetrics(&types.QuotaInfo{Windows: []types.QuotaWindow{{Name: "5h", UsedPercent: 20, ResetsAt: now + 30*60*1000}}}, now)
	if fine.tier != 0 || fine.used != 20 {
		t.Fatalf("fine tier=%d used=%v", fine.tier, fine.used)
	}
	// low (>=90 <98)
	low := quotaMetrics(&types.QuotaInfo{Windows: []types.QuotaWindow{{Name: "5h", UsedPercent: 92, ResetsAt: now + 60*60*1000}}}, now)
	if low.tier != 1 {
		t.Fatalf("expected low tier 1, got %d", low.tier)
	}
	// spent (>=98)
	spent := quotaMetrics(&types.QuotaInfo{Windows: []types.QuotaWindow{{Name: "5h", UsedPercent: 99, ResetsAt: now + 60*60*1000}}}, now)
	if spent.tier != 2 {
		t.Fatalf("expected spent tier 2, got %d", spent.tier)
	}
	// unknown -> learn
	unk := quotaMetrics(nil, now)
	if !unk.learn || unk.tier != 0 {
		t.Fatalf("expected learn unknown, got %+v", unk)
	}
	// WeekLow: 7d at 95, 5h at 10 -> tier 0
	wl := quotaMetrics(&types.QuotaInfo{Windows: []types.QuotaWindow{
		{Name: "5h", UsedPercent: 10, ResetsAt: now + 3600_000},
		{Name: "7d", UsedPercent: 95, ResetsAt: now + 86400_000},
	}}, now)
	if wl.tier != 0 {
		t.Fatalf("expected WeekLow to be fine tier 0, got %d", wl.tier)
	}
}

func TestSmartOrderSnapshot(t *testing.T) {
	now := baseNow()
	metrics := []smartMetrics{
		{used: 20, tier: 0, soon: []int64{now + 30*60*1000}}, // 0 fine, resets 30m
		{used: 100, tier: 2}, // 1 spent
		{used: 10, tier: 0, soon: []int64{now + 2*3600*1000}}, // 2 fine, resets 2h
		{used: 95, tier: 1}, // 3 low
	}
	got := smartOrder(metrics)
	want := []int{0, 2, 3, 1}
	if !equalInts(got, want) {
		t.Fatalf("smart order = %v, want %v", got, want)
	}

	// learn sorts before known within the fine group
	learnMetrics := []smartMetrics{
		{used: 5, tier: 0, soon: []int64{now + 3600*1000}},
		{learn: true, tier: 0},
	}
	got2 := smartOrder(learnMetrics)
	if got2[0] != 1 {
		t.Fatalf("learn metric should sort first, got %v", got2)
	}
}

func TestSWRRRUniform(t *testing.T) {
	p := &swrrPool{}
	items := []weightedItem{{key: "a", weight: 3}, {key: "b", weight: 1}}
	var picks []string
	for i := 0; i < 8; i++ {
		order := p.nextOrder(items)
		picks = append(picks, items[order[0]].key)
	}
	a, b := 0, 0
	for _, k := range picks {
		if k == "a" {
			a++
		} else {
			b++
		}
	}
	if a != 6 || b != 2 {
		t.Fatalf("3:1 over 8 picks expected 6/2, got a=%d b=%d (%v)", a, b, picks)
	}
	// 4-call interleave should not batch: a,a,b,a
	if picks[0] != "a" || picks[1] != "a" || picks[2] != "b" || picks[3] != "a" {
		t.Fatalf("expected a,a,b,a interleave, got %v", picks[:4])
	}
}

func TestFastBandsAndProbe(t *testing.T) {
	seats := []fastSeat{
		{ttft: 100, tps: 50},  // est 4100
		{ttft: 100, tps: 100}, // est 2100
		{},                    // unmeasured
		{spent: true},         // spent
		{resting: true},       // resting
	}
	st := &fastProbeState{}
	order := fastOrder(seats, st)
	want := []int{1, 0, 2, 4, 3}
	if !equalInts(order, want) {
		t.Fatalf("fast order = %v, want %v", order, want)
	}
	// Probe: the 5th fresh call (with an unmeasured member) gives it the front.
	st2 := &fastProbeState{}
	for i := 0; i < 4; i++ {
		o := fastOrder(seats, st2)
		if o[0] != 1 {
			t.Fatalf("before probe expected measured 1 first, got %v", o)
		}
	}
	last := fastOrder(seats, st2) // 5th
	if last[0] != 2 {
		t.Fatalf("expected probe to promote unmeasured 2 on 5th call, got %v", last)
	}
}

func TestFastBandKeepsListedOrder(t *testing.T) {
	// est values within 10% count as the same band and keep listed order.
	seats := []fastSeat{{ttft: 1000}, {ttft: 1050}}
	order := fastOrder(seats, &fastProbeState{})
	if !equalInts(order, []int{0, 1}) {
		t.Fatalf("like-band seats keep listed order, got %v", order)
	}
}

func TestRestDurationGraded(t *testing.T) {
	now := baseNow()
	// 429 first failure: 1m
	d, why, n := restDuration(types.Attempt{Status: 429}, 60, 0, 0, now)
	if d != 60_000 || why != "rate" || n != 1 {
		t.Fatalf("429 first = %d %q n=%d", d, why, n)
	}
	// 429 second within window: 2m
	d, _, n = restDuration(types.Attempt{Status: 429}, 60, 1, now-1000, now)
	if d != 120_000 || n != 2 {
		t.Fatalf("429 second = %d n=%d", d, n)
	}
	// 500 first: fallback base 60s
	d, why, n = restDuration(types.Attempt{Status: 500}, 60, 0, 0, now)
	if d != 60_000 || why != "backoff" || n != 1 {
		t.Fatalf("500 first = %d %q n=%d", d, why, n)
	}
	// 500 deep backoff caps at 10m
	d, _, _ = restDuration(types.Attempt{Status: 500}, 60, 8, now-1000, now)
	if d != 10*60_000 {
		t.Fatalf("500 backoff cap = %d, want 600000", d)
	}
	// overloaded 529 first: 30s
	d, why, _ = restDuration(types.Attempt{Status: 529}, 60, 0, 0, now)
	if d != 30_000 || why != "overloaded" {
		t.Fatalf("529 = %d %q", d, why)
	}
	// restricted 401: 2h
	d, why, _ = restDuration(types.Attempt{Status: 401}, 60, 0, 0, now)
	if d != 2*3600_000 || why != "restricted" {
		t.Fatalf("401 = %d %q", d, why)
	}
	// forgotten failure resets the ladder
	d, _, n = restDuration(types.Attempt{Status: 429}, 60, 5, now-int64(60*time.Minute/time.Millisecond), now)
	if d != 60_000 || n != 1 {
		t.Fatalf("429 after forget = %d n=%d", d, n)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
