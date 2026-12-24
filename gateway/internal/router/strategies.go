package router

import (
	"math"
	"sort"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// swrrPool holds Nginx-style Smooth Weighted Round-Robin current weights for one pool (a route
// group or an upstream's account pool). Must be accessed under Router.mu.
type swrrPool struct {
	current map[string]float64
}

// nextOrder returns keys ordered by Nginx Smooth Weighted Round-Robin:
// the primary pick advances the persistent SWRR state so repeated calls produce an interleaved
// sequence (e.g. weights 3:1 -> A, A, B, A instead of A, A, A, B), and the remaining failover
// items are ordered by simulated subsequent SWRR picks without mutating persistent state.
func (p *swrrPool) nextOrder(items []weightedItem) []int {
	n := len(items)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return []int{0}
	}
	if p.current == nil {
		p.current = make(map[string]float64, n)
	}

	// Prune stale keys not present in items
	active := make(map[string]bool, n)
	totalWeight := 0.0
	effWeights := make([]float64, n)
	for i, it := range items {
		active[it.key] = true
		w := it.weight
		if w <= 0 || math.IsNaN(w) || math.IsInf(w, 0) {
			w = 1.0
		}
		effWeights[i] = w
		totalWeight += w
	}
	for k := range p.current {
		if !active[k] {
			delete(p.current, k)
		}
	}

	// Step 1: persistent SWRR pick for the primary choice
	bestIdx := 0
	bestCur := -math.MaxFloat64
	for i, it := range items {
		cw := p.current[it.key] + effWeights[i]
		p.current[it.key] = cw
		if cw > bestCur {
			bestCur = cw
			bestIdx = i
		}
	}
	p.current[items[bestIdx].key] -= totalWeight

	order := make([]int, 0, n)
	order = append(order, bestIdx)

	// Step 2: order remaining items for failover using cloned SWRR simulation
	sim := make(map[string]float64, n)
	for k, v := range p.current {
		sim[k] = v
	}
	used := make([]bool, n)
	used[bestIdx] = true

	for step := 1; step < n; step++ {
		remTotal := 0.0
		for i := range items {
			if !used[i] {
				remTotal += effWeights[i]
			}
		}
		pick := -1
		pickCur := -math.MaxFloat64
		for i, it := range items {
			if used[i] {
				continue
			}
			cw := sim[it.key] + effWeights[i]
			sim[it.key] = cw
			if pick == -1 || cw > pickCur {
				pick = i
				pickCur = cw
			}
		}
		if pick < 0 {
			break
		}
		sim[items[pick].key] -= remTotal
		used[pick] = true
		order = append(order, pick)
	}
	return order
}

type weightedItem struct {
	key    string
	weight float64
}

// targetRuntimeStats tracks passive health, cooldown, and EWMA latency for a target or account.
type targetRuntimeStats struct {
	cooldownUntil int64
	lastLatencyMs int64
	ewmaLatencyMs float64
	sampleCount   int64
	lastError     string
	healthy       bool
	everRecorded  bool
}

const ewmaAlpha = 0.3

func (s *targetRuntimeStats) recordSuccess(latencyMs int64) {
	if latencyMs < 0 {
		latencyMs = 0
	}
	s.everRecorded = true
	s.healthy = true
	s.cooldownUntil = 0
	s.lastError = ""
	s.lastLatencyMs = latencyMs
	if s.sampleCount == 0 {
		s.ewmaLatencyMs = float64(latencyMs)
	} else {
		s.ewmaLatencyMs = ewmaAlpha*float64(latencyMs) + (1.0-ewmaAlpha)*s.ewmaLatencyMs
	}
	s.sampleCount++
}

func (s *targetRuntimeStats) recordFailure(latencyMs int64, errMsg string, cooldownUntil int64) {
	s.everRecorded = true
	s.healthy = false
	if latencyMs > 0 {
		s.lastLatencyMs = latencyMs
	}
	s.lastError = errMsg
	if cooldownUntil > s.cooldownUntil {
		s.cooldownUntil = cooldownUntil
	}
}

func (s *targetRuntimeStats) inCooldown(nowMs int64) bool {
	return s != nil && s.cooldownUntil > nowMs
}

// quotaScore evaluates an account's quota health at nowMs.
// Returns:
//   - exhausted: true if any active (non-reset) quota window is at >= 100% usedPercent.
//   - remainingRatio: minimum remaining fraction [0.0, 1.0] across active windows (1.0 if unknown).
//   - earliestResetMs: earliest positive future ResetsAt among active windows (math.MaxInt64 if none).
func evaluateQuota(q *types.QuotaInfo, nowMs int64) (exhausted bool, remainingRatio float64, earliestResetMs int64) {
	remainingRatio = 1.0
	earliestResetMs = math.MaxInt64
	if q == nil || len(q.Windows) == 0 {
		return false, 1.0, math.MaxInt64
	}
	for _, w := range q.Windows {
		// If the window reset time has already passed, treat the window as refreshed.
		if w.ResetsAt > 0 && w.ResetsAt <= nowMs {
			continue
		}
		used := w.UsedPercent
		if used < 0 {
			used = 0
		}
		if used >= 100 {
			exhausted = true
			remainingRatio = 0
		} else {
			rem := float64(100-used) / 100.0
			if rem < remainingRatio {
				remainingRatio = rem
			}
		}
		if w.ResetsAt > nowMs && w.ResetsAt < earliestResetMs {
			earliestResetMs = w.ResetsAt
		}
	}
	return exhausted, remainingRatio, earliestResetMs
}

// sortFastIndices orders items by EWMA latency ascending, periodically promoting unmeasured items
// to the front (exploration rate: whenever there are unmeasured items, on exploration ticks — e.g.
// every 4th call or before all items have at least 1 measurement — unmeasured items lead).
func sortFastIndices(n int, stats []*targetRuntimeStats, callCounter uint64) []int {
	idx := make([]int, n)
	for i := 0; i < n; i++ {
		idx[i] = i
	}
	// Explore unmeasured candidates first until measured, or 25% of subsequent calls if a new
	// unmeasured member is added later.
	allMeasured := true
	anyMeasured := false
	for _, st := range stats {
		if st != nil && st.sampleCount > 0 {
			anyMeasured = true
		} else {
			allMeasured = false
		}
	}
	exploreFirst := !allMeasured && (!anyMeasured || callCounter%4 == 0)

	sort.SliceStable(idx, func(a, b int) bool {
		ia, ib := idx[a], idx[b]
		sa, sb := stats[ia], stats[ib]
		ma := sa != nil && sa.sampleCount > 0
		mb := sb != nil && sb.sampleCount > 0
		if ma != mb {
			if exploreFirst {
				return !ma // unmeasured first
			}
			return ma // measured first on exploitation ticks
		}
		if !ma && !mb {
			return ia < ib
		}
		return sa.ewmaLatencyMs < sb.ewmaLatencyMs
	})
	return idx
}
