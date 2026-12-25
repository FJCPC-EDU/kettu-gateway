package router

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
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

// targetRuntimeStats tracks passive health, cooldown, graded failure backoff, speed, and EWMA
// latency for a target or account.
type targetRuntimeStats struct {
	cooldownUntil int64
	lastLatencyMs int64
	ewmaLatencyMs float64
	// ttftMs and tps are decayed averages of streamed first-token time (ms) and output pace
	// (tokens/second), feeding the `fast` strategy (Magpie Seat.TTFT/TPS).
	ttftMs       float64
	tps          float64
	sampleCount  int64
	lastError    string
	healthy      bool
	everRecorded bool
	// Graded rest bookkeeping (Magpie Rest.Failures / Rest.Why).
	failCount  int64
	lastFailAt int64
	restReason string
}

const ewmaAlpha = 0.3

func (s *targetRuntimeStats) recordSuccess(latencyMs int64, ttftMs float64, outputTokens int) {
	if latencyMs < 0 {
		latencyMs = 0
	}
	s.everRecorded = true
	s.healthy = true
	s.cooldownUntil = 0
	s.lastError = ""
	s.restReason = ""
	s.failCount = 0
	s.lastLatencyMs = latencyMs
	if ttftMs <= 0 {
		ttftMs = float64(latencyMs)
	}
	if s.sampleCount == 0 {
		s.ewmaLatencyMs = float64(latencyMs)
		s.ttftMs = ttftMs
	} else {
		s.ewmaLatencyMs = ewmaAlpha*float64(latencyMs) + (1.0-ewmaAlpha)*s.ewmaLatencyMs
		s.ttftMs = ewmaAlpha*ttftMs + (1.0-ewmaAlpha)*s.ttftMs
	}
	if latencyMs > 0 && outputTokens > 0 {
		tps := float64(outputTokens) / (float64(latencyMs) / 1000.0)
		if s.tps <= 0 {
			s.tps = tps
		} else {
			s.tps = ewmaAlpha*tps + (1.0-ewmaAlpha)*s.tps
		}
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

// --- Smart (Magpie routes.Smart) ------------------------------------------------------------

const (
	smartSpentShare = 98.0 // Magpie provider.SpentShare: all but used up
	smartLowShare   = 90.0 // Magpie LowShare: low
	hourMs          = int64(time.Hour / time.Millisecond)
)

// windowInfo is one active quota window with its derived duration.
type windowInfo struct {
	durMs   int64
	resetMs int64
	used    float64
}

// windowDurationMs parses a quota window name such as "5h", "7d", "30m", "2w" into a duration,
// used only to order windows biggest-first (Magpie Soon). Unknown names sort last.
func windowDurationMs(name string) int64 {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return 0
	}
	// Named windows without a leading number.
	switch {
	case strings.Contains(s, "week"):
		return int64(7 * 24 * time.Hour / time.Millisecond)
	case strings.Contains(s, "month"):
		return int64(30 * 24 * time.Hour / time.Millisecond)
	case strings.Contains(s, "day"):
		return int64(24 * time.Hour / time.Millisecond)
	case strings.Contains(s, "hour"):
		return int64(time.Hour / time.Millisecond)
	}
	num := 0
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		num = num*10 + int(s[i]-'0')
		i++
	}
	if num <= 0 || i >= len(s) {
		return 0
	}
	switch s[i] {
	case 'm':
		return int64(time.Minute/time.Millisecond) * int64(num)
	case 'h':
		return int64(time.Hour/time.Millisecond) * int64(num)
	case 'd':
		return int64(24*time.Hour/time.Millisecond) * int64(num)
	case 'w':
		return int64(7*24*time.Hour/time.Millisecond) * int64(num)
	}
	return 0
}

// quotaWindows returns the active (not yet reset) windows of q at nowMs, ordered
// biggest-duration first (Magpie Soon order); ties keep the window's listed order.
func quotaWindows(q *types.QuotaInfo, nowMs int64) []windowInfo {
	if q == nil || len(q.Windows) == 0 {
		return nil
	}
	out := make([]windowInfo, 0, len(q.Windows))
	for _, w := range q.Windows {
		if w.ResetsAt > 0 && w.ResetsAt <= nowMs {
			continue // already refreshed
		}
		used := float64(w.UsedPercent)
		if used < 0 {
			used = 0
		}
		out = append(out, windowInfo{durMs: windowDurationMs(w.Name), resetMs: w.ResetsAt, used: used})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].durMs > out[j].durMs })
	return out
}

// smartMetrics are the fields Smart ranks a seat by (Magpie routes.Seat subset available in Kettu).
type smartMetrics struct {
	tier      int
	used      float64
	soon      []int64 // reset ms of active windows, biggest window first
	unreached int     // number of leading Soon windows to skip (kept for parity; 0 in Kettu)
	lapse     int64   // earliest reset of a window with room (0 = unknown)
	credits   bool    // goes on past its allowance on credits (not modeled: false)
	first     bool    // user set to spend its credits first (not modeled: false)
	lead      bool    // provider UseFirst (needs types field; false for now)
	learn     bool    // unknown but measurable
}

func tierOf(share float64) int {
	switch {
	case share >= smartSpentShare:
		return 2
	case share >= smartLowShare:
		return 1
	}
	return 0
}

// quotaMetrics derives Smart metrics from an account's quota. q == nil (or no windows) means the
// seat is unknown but measurable, so it learns first once.
func quotaMetrics(q *types.QuotaInfo, nowMs int64) smartMetrics {
	wins := quotaWindows(q, nowMs)
	if len(wins) == 0 {
		return smartMetrics{learn: true}
	}
	maxUsed := 0.0
	for _, w := range wins {
		if w.used > maxUsed {
			maxUsed = w.used
		}
	}
	m := smartMetrics{used: maxUsed, tier: tierOf(maxUsed)}
	// WeekLow: only the long window(s) are low while the short one still has room -> treat as fine
	// (Magpie seatTier).
	var longMax, shortMax float64
	haveLong, haveShort := false, false
	for _, w := range wins {
		if w.durMs >= 24*int64(time.Hour/time.Millisecond) {
			haveLong = true
			if w.used > longMax {
				longMax = w.used
			}
		} else {
			haveShort = true
			if w.used > shortMax {
				shortMax = w.used
			}
		}
	}
	if m.tier == 1 && haveLong && haveShort && longMax >= smartLowShare && shortMax < smartLowShare {
		m.tier = 0
	}
	m.soon = make([]int64, len(wins))
	for i, w := range wins {
		if w.resetMs > 0 {
			m.soon[i] = w.resetMs
		}
	}
	var lapse int64
	for _, w := range wins {
		if w.used < 100 && w.resetMs > 0 && (lapse == 0 || w.resetMs < lapse) {
			lapse = w.resetMs
		}
	}
	m.lapse = lapse
	return m
}

func truncHour(ms int64) int64 {
	if ms <= 0 {
		return 0
	}
	return (ms / hourMs) * hourMs
}

// smartFineLess orders two fine-tier seats (Magpie's sort.SliceStable body for the fine group).
func smartFineLess(a, b smartMetrics) bool {
	if a.learn != b.learn {
		return a.learn
	}
	ai, bi := a.unreached, b.unreached
	for k := 0; ; k++ {
		var x, y int64
		aiK, biK := ai+k, bi+k
		if aiK < len(a.soon) {
			x = truncHour(a.soon[aiK])
		}
		if biK < len(b.soon) {
			y = truncHour(b.soon[biK])
		}
		if x == y {
			if aiK >= len(a.soon) && biK >= len(b.soon) {
				break
			}
			continue
		}
		if x == 0 || y == 0 {
			return y == 0 // known before unknown
		}
		return x < y
	}
	xa, xb := truncHour(a.lapse), truncHour(b.lapse)
	if xa == xb {
		return false // byLeft: no prepaid wallet data -> keep order
	}
	if xa == 0 || xb == 0 {
		return xb == 0
	}
	return xa < xb
}

func smartSpentRank(m smartMetrics) int {
	switch {
	case m.first || (m.used < 100 && m.credits):
		return 0
	case m.used < 100:
		return 1
	case m.credits:
		return 2
	}
	return 3
}

func smartSpentBefore(a, b smartMetrics) bool {
	if ra, rb := smartSpentRank(a), smartSpentRank(b); ra != rb {
		return ra < rb
	}
	return a.used < b.used
}

// smartOrder returns indices into metrics in Magpie Smart order: fine, low, spent, then lead-first.
func smartOrder(metrics []smartMetrics) []int {
	n := len(metrics)
	var fine, low, spent []int
	for i := 0; i < n; i++ {
		switch metrics[i].tier {
		case 2:
			spent = append(spent, i)
		case 1:
			low = append(low, i)
		default:
			fine = append(fine, i)
		}
	}
	sort.SliceStable(fine, func(x, y int) bool { return smartFineLess(metrics[fine[x]], metrics[fine[y]]) })
	sort.SliceStable(low, func(x, y int) bool { return metrics[low[x]].used < metrics[low[y]].used })
	sort.SliceStable(spent, func(x, y int) bool { return smartSpentBefore(metrics[spent[x]], metrics[spent[y]]) })
	order := make([]int, 0, n)
	order = append(order, fine...)
	order = append(order, low...)
	order = append(order, spent...)
	return leadFirstIndices(metrics, order)
}

// leadFirstIndices moves seats whose provider is set to be used first (Lead) and that are not all
// but used up to the front, each side in its own order (Magpie leadFirst).
func leadFirstIndices(metrics []smartMetrics, order []int) []int {
	lead := make([]int, 0, len(order))
	rest := make([]int, 0, len(order))
	for _, i := range order {
		if metrics[i].lead && metrics[i].tier < 2 {
			lead = append(lead, i)
		} else {
			rest = append(rest, i)
		}
	}
	if len(lead) == 0 {
		return order
	}
	return append(lead, rest...)
}

// --- Fast (Magpie routes.Fastest) -----------------------------------------------------------

const (
	fastRefTokens  = 200.0
	fastProbeEvery = 5
	fastAlike      = 1.1
)

// fastProbeState is a pool's probe bookkeeping (Magpie routes.probe).
type fastProbeState struct {
	n     int
	turns int
}

// fastSeat is one candidate as Fastest weighs it.
type fastSeat struct {
	ttft       float64 // decayed first-token time, ms (0 = unmeasured)
	tps        float64 // decayed output pace, tokens/second
	resting    bool
	spent      bool
	unmeasured bool
	untimed    bool
}

// fastEstimate is the ms to a reply of fastRefTokens at ttft and tps; tps 0 counts as mid, and with
// mid 0 too the first token alone counts.
func fastEstimate(ttft, tps, mid float64) float64 {
	if tps <= 0 {
		tps = mid
	}
	if tps <= 0 {
		return ttft
	}
	return ttft + fastRefTokens*1000/tps
}

func removeInt(l []int, x int) []int {
	out := make([]int, 0, len(l))
	for _, i := range l {
		if i != x {
			out = append(out, i)
		}
	}
	return out
}

// fastProbeTurns are the seats a probe's turn goes round (Magpie probeTurns).
func fastProbeTurns(seats []fastSeat, fast, unmeasured []int) []int {
	pool := make([]int, 0, len(unmeasured))
	for _, i := range unmeasured {
		if !seats[i].untimed {
			pool = append(pool, i)
		}
	}
	if len(fast) > 0 {
		return pool
	}
	if len(pool) > 1 {
		return pool[1:]
	}
	return nil
}

// fastOrder returns indices in Magpie Fastest order: awake (fast by band, then unmeasured, with a
// probe promoted every ProbeEvery requests), then resting, then spent.
func fastOrder(seats []fastSeat, st *fastProbeState) []int {
	n := len(seats)
	var fast, unmeasured, resting, spent []int
	for i, s := range seats {
		switch {
		case s.resting:
			resting = append(resting, i)
		case s.spent:
			spent = append(spent, i)
		case s.ttft > 0:
			fast = append(fast, i)
		default:
			unmeasured = append(unmeasured, i)
		}
	}
	var paces []float64
	for _, i := range fast {
		if seats[i].tps > 0 {
			paces = append(paces, seats[i].tps)
		}
	}
	mid := 0.0
	if len(paces) > 0 {
		sort.Float64s(paces)
		mid = paces[len(paces)/2]
	}
	est := make(map[int]float64, len(fast))
	for _, i := range fast {
		est[i] = fastEstimate(seats[i].ttft, seats[i].tps, mid)
	}
	sort.SliceStable(fast, func(a, b int) bool { return est[fast[a]] < est[fast[b]] })
	band := make(map[int]int, len(fast))
	top := 0.0
	for k, i := range fast {
		if k == 0 {
			top = est[i]
		} else {
			band[i] = band[fast[k-1]]
			if est[i] > fastAlike*top {
				band[i]++
				top = est[i]
			}
		}
	}
	sort.SliceStable(fast, func(a, b int) bool {
		if band[fast[a]] != band[fast[b]] {
			return band[fast[a]] < band[fast[b]]
		}
		return fast[a] < fast[b]
	})
	awake := make([]int, 0, n)
	awake = append(awake, fast...)
	awake = append(awake, unmeasured...)
	if turns := fastProbeTurns(seats, fast, unmeasured); len(turns) > 0 && st != nil {
		st.n++
		if st.n >= fastProbeEvery {
			k := turns[st.turns%len(turns)]
			st.n, st.turns = 0, st.turns+1
			awake = append([]int{k}, removeInt(awake, k)...)
		}
	}
	out := make([]int, 0, n)
	out = append(out, awake...)
	out = append(out, resting...)
	out = append(out, spent...)
	return out
}

// --- Graded rest (Magpie Rest durations) ----------------------------------------------------

const (
	restFallbackMs     = int64(time.Minute / time.Millisecond) // failOther base (fallbackCooldown=60s)
	restRateBaseMs     = int64(time.Minute / time.Millisecond) // rateRest default 1m
	restRateCapMs      = int64(30 * time.Minute / time.Millisecond)
	restOtherCapMs     = int64(10 * time.Minute / time.Millisecond)
	restOverloadBaseMs = int64(30 * time.Second / time.Millisecond)
	restOverloadCapMs  = int64(10 * time.Minute / time.Millisecond)
	restForgetMs       = int64(30 * time.Minute / time.Millisecond)
	restVerifyMs       = int64(30 * time.Minute / time.Millisecond)
	restRestrictedMs   = int64(2 * time.Hour / time.Millisecond)
)

// classifyFailure maps an attempt to a Magpie failure kind from its HTTP status.
func classifyFailureStatus(status int) string {
	switch {
	case status == 429:
		return "rate"
	case status == 529 || status == 503:
		return "overloaded"
	case status == 401 || status == 403:
		return "restricted"
	case status == 0 || status >= 500:
		return "other"
	case status >= 400:
		return "verify"
	}
	return "other"
}

func shiftCap(n int64) uint {
	if n < 0 {
		n = 0
	}
	if n > 12 {
		n = 12
	}
	return uint(n)
}

// restDuration returns how long to rest a seat after attempt a. baseSec is the group's fallback
// cooldown seconds (Magpie fallbackCooldown / Group.CooldownSec). It also returns the failure kind
// and the updated consecutive-failure count (Magpie Rest.Failures, reset after restForgetMs).
func restDuration(a types.Attempt, baseSec int, prevCount, prevAt, nowMs int64) (durMs int64, reason string, newCount int64) {
	kind := classifyFailureStatus(a.Status)
	n := int64(1)
	if prevAt > 0 && nowMs-prevAt <= restForgetMs && prevCount > 0 {
		n = prevCount + 1
	}
	baseMs := int64(baseSec) * 1000
	if baseMs <= 0 {
		baseMs = restFallbackMs
	}
	// A first-token timeout (Magpie failSlow) does not rest the first time; from the second it
	// backs off up to 10m.
	if strings.Contains(a.Error, "first token timeout") {
		if n < 2 {
			return 0, "slow", n
		}
		d := restRateBaseMs << shiftCap(n-2)
		if d > restOtherCapMs || d <= 0 {
			d = restOtherCapMs
		}
		return d, "slow", n
	}
	switch kind {
	case "rate":
		d := restRateBaseMs << shiftCap(n-1)
		if d > restRateCapMs || d <= 0 {
			d = restRateCapMs
		}
		return d, "rate", n
	case "overloaded":
		d := restOverloadBaseMs << shiftCap(n-1)
		if d > restOverloadCapMs || d <= 0 {
			d = restOverloadCapMs
		}
		return d, "overloaded", n
	case "restricted":
		return restRestrictedMs, "restricted", n
	case "verify":
		return restVerifyMs, "verify", n
	default: // "other"
		d := baseMs << shiftCap(n-1)
		if d > restOtherCapMs || d <= 0 {
			d = restOtherCapMs
		}
		return d, "backoff", n
	}
}
