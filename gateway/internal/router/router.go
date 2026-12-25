package router

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

var _ types.Router = (*Engine)(nil)

// Option configures a Router Engine.
type Option func(*Engine)

// WithAdapters attaches an AdapterRegistry so subscription upstreams without explicit
// Upstream.Protocols overrides query their adapter's supported protocol list.
func WithAdapters(adapters types.AdapterRegistry) Option {
	return func(e *Engine) {
		e.adapters = adapters
	}
}

// WithStickyCapacity sets the maximum number of sticky session/turn bindings cached in memory
// (defaults to 2048).
func WithStickyCapacity(capacity int) Option {
	return func(e *Engine) {
		if capacity > 0 {
			e.sticky = newStickyLRU(capacity)
		}
	}
}

// WithClock overrides the time source (useful for deterministic unit tests of rules and cooldowns).
func WithClock(nowFn func() time.Time) Option {
	return func(e *Engine) {
		if nowFn != nil {
			e.nowFn = nowFn
		}
	}
}

// Engine implements types.Router with full support for all 4 model resolution forms, rule-based
// pause/prefer traffic splitting, 5 routing strategies (order, weight SWRR, rotate, fast EWMA,
// smart quota+health), multi-account pool selection, zero-parse protocol preference, bounded LRU
// sticky sessions, nested route groups up to MaxGroupDepth, and passive cooldown tracking.
type Engine struct {
	store    types.ConfigStore
	adapters types.AdapterRegistry
	sticky   *stickyLRU

	mu              sync.Mutex
	nowFn           func() time.Time
	targetStats     map[string]*targetRuntimeStats // canonical "<upstreamId>/<model>" or member target -> stats
	accountStats    map[string]*targetRuntimeStats // "<upstreamId>#<accountId>" -> stats
	groupSWRR       map[string]*swrrPool           // groupID -> SWRR state
	accountSWRR     map[string]*swrrPool           // upstreamID -> SWRR state
	groupRotate     map[string]uint64              // groupID -> rotation counter
	groupLastTurn   map[string]string              // groupID -> last seen conversation/session key for rotate
	accountRotate   map[string]uint64              // upstreamID -> rotation counter
	groupProbe      map[string]*fastProbeState     // groupID -> fast strategy probe state
	accountProbe    map[string]*fastProbeState     // upstreamID -> fast strategy probe state
	ruleCache       *stickyLRU                     // groupID|turn -> held prefer rule decision (turn-scoped)
	targetBindings  map[string]string              // requestID|target -> sticky cache key to update on OutcomeOK
	bindingOrder    []string                       // FIFO ring to bound targetBindings size
	defaultCooldown int
}

// New constructs a Router Engine backed by store.
func New(store types.ConfigStore, opts ...Option) *Engine {
	e := &Engine{
		store:           store,
		sticky:          newStickyLRU(defaultMaxStickySessions),
		nowFn:           time.Now,
		targetStats:     make(map[string]*targetRuntimeStats),
		accountStats:    make(map[string]*targetRuntimeStats),
		groupSWRR:       make(map[string]*swrrPool),
		accountSWRR:     make(map[string]*swrrPool),
		groupRotate:     make(map[string]uint64),
		groupLastTurn:   make(map[string]string),
		accountRotate:   make(map[string]uint64),
		groupProbe:      make(map[string]*fastProbeState),
		accountProbe:    make(map[string]*fastProbeState),
		ruleCache:       newStickyLRU(defaultMaxStickySessions),
		targetBindings:  make(map[string]string),
		defaultCooldown: types.DefaultCooldownSec,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

func (e *Engine) now() time.Time {
	e.mu.Lock()
	fn := e.nowFn
	e.mu.Unlock()
	return fn()
}

type configView struct {
	cfg       *types.Config
	upstreams map[string]*types.Upstream
	groups    map[string]*types.RouteGroup
}

func newConfigView(cfg *types.Config) *configView {
	v := &configView{
		cfg:       cfg,
		upstreams: make(map[string]*types.Upstream, len(cfg.Upstreams)),
		groups:    make(map[string]*types.RouteGroup, len(cfg.Groups)),
	}
	for i := range cfg.Upstreams {
		u := &cfg.Upstreams[i]
		v.upstreams[u.ID] = u
	}
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		v.groups[g.ID] = g
	}
	return v
}

// Route resolves req.Model into an ordered list of Candidates, excluding any targets already listed
// in tried. Returns types.ErrNoRoute when no viable candidates remain.
func (e *Engine) Route(ctx context.Context, req *types.Request, tried []string) (*types.RouteDecision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.Model) == "" {
		return nil, fmt.Errorf("empty model in request: %w", types.ErrNoRoute)
	}

	now := e.now()
	nowMs := now.UnixMilli()
	snap := e.store.Snapshot()
	view := newConfigView(snap)
	features := req.Features()

	triedSet := make(map[string]bool, len(tried))
	for _, t := range tried {
		triedSet[t] = true
	}

	requested := strings.TrimSpace(req.Model)
	decision := &types.RouteDecision{
		Model:      requested,
		Candidates: []types.Candidate{},
		Rules:      []string{},
	}

	var candidates []types.Candidate
	var stickyCacheKey string

	switch {
	case strings.HasPrefix(requested, types.GroupTargetPrefix):
		groupID := requested[len(types.GroupTargetPrefix):]
		g, ok := view.groups[groupID]
		if !ok || !g.Enabled {
			decision.Resolved = requested
			decision.GroupID = groupID
			decision.Reason = "group not found or disabled"
			return decision, types.ErrNoRoute
		}
		decision.Resolved = types.GroupTargetPrefix + g.ID
		decision.GroupID = g.ID
		decision.Strategy = g.Strategy

		var rulesApplied []string
		var usedSticky bool
		candidates, rulesApplied, usedSticky, stickyCacheKey = e.expandGroup(
			view, g, req, features, now, nowMs, 1, map[string]bool{g.ID: true},
		)
		decision.Rules = rulesApplied
		decision.Sticky = usedSticky

	case strings.HasPrefix(requested, types.AutoTargetPrefix):
		modelName := requested[len(types.AutoTargetPrefix):]
		decision.Resolved = types.AutoTargetPrefix + modelName
		decision.Strategy = types.StrategyOrder
		candidates = e.resolveAutoCandidates(view, modelName, req.InProtocol, 1.0, "auto", nowMs)

	default:
		// Check if requested is "<upstreamId>/<model>" for an existing upstream first.
		if upID, subModel, hasSlash := strings.Cut(requested, "/"); hasSlash && view.upstreams[upID] != nil {
			u := view.upstreams[upID]
			if !u.Enabled {
				decision.Resolved = requested
				decision.Reason = "upstream disabled"
				return decision, types.ErrNoRoute
			}
			realModel, ok := resolveUpstreamModel(u, subModel)
			if !ok {
				decision.Resolved = requested
				decision.Reason = "model not found on upstream"
				return decision, types.ErrNoRoute
			}
			canonicalTarget := u.ID + "/" + realModel
			decision.Resolved = canonicalTarget
			if cand, ok := e.buildCandidate(u, realModel, canonicalTarget, req.InProtocol, 1.0, "direct", nowMs); ok {
				candidates = []types.Candidate{cand}
			}
		} else {
			// Bare "<model>" (or vendor-prefixed model name like "deepseek/deepseek-chat" where
			// "deepseek" is not an upstream ID): resolve automatically across enabled upstreams.
			autoCands := e.resolveAutoCandidates(view, requested, req.InProtocol, 1.0, "bare_auto", nowMs)
			if len(autoCands) == 1 {
				decision.Resolved = autoCands[0].Target
			} else {
				decision.Resolved = types.AutoTargetPrefix + requested
			}
			decision.Strategy = types.StrategyOrder
			candidates = autoCands
		}
	}

	// Deduplicate by Candidate.Target while filtering out tried targets.
	seenTargets := make(map[string]bool, len(candidates))
	filtered := make([]types.Candidate, 0, len(candidates))
	for _, c := range candidates {
		if triedSet[c.Target] || seenTargets[c.Target] {
			continue
		}
		seenTargets[c.Target] = true
		filtered = append(filtered, c)
	}

	if len(filtered) == 0 {
		if decision.Reason == "" {
			decision.Reason = "no available route candidates"
		}
		return decision, types.ErrNoRoute
	}

	if stickyCacheKey != "" && req.ID != "" {
		e.rememberPendingStickyBindings(req.ID, stickyCacheKey, filtered)
	}

	decision.Candidates = filtered
	return decision, nil
}

type resolvedMember struct {
	rawTarget string
	weight    float64
	cands     []types.Candidate
	cooldown  bool
}

func (e *Engine) expandGroup(
	view *configView,
	g *types.RouteGroup,
	req *types.Request,
	features types.Features,
	now time.Time,
	nowMs int64,
	depth int,
	visited map[string]bool,
) (candidates []types.Candidate, matchedRules []string, stickyApplied bool, stickyKey string) {
	if depth > types.MaxGroupDepth || g == nil || !g.Enabled {
		return nil, nil, false, ""
	}

	// 1. Evaluate enabled rules against features. Prefer is decided once per user turn (Magpie
	// holds the decision within a turn, when a turn id is present) so a tool-result continuation
	// keeps the same member; pause is re-checked every request.
	pausedRaw := make(map[string]bool)
	pausedCanonical := make(map[string]bool)
	preferTarget := ""
	preferRuleID := ""

	turnRuleKey := ruleTurnKey(g, req)
	if turnRuleKey != "" {
		if held, ok := e.ruleCache.get(turnRuleKey); ok {
			preferRuleID, preferTarget = splitRuleHold(held)
		}
	}
	heldFromCache := preferTarget != ""

	for _, rule := range g.Rules {
		if !rule.Enabled {
			continue
		}
		if !matchRule(rule.Match, features, now) {
			continue
		}
		matchedRules = append(matchedRules, rule.ID)
		switch rule.Action {
		case types.RulePause:
			pausedRaw[rule.Target] = true
			for _, canon := range canonicalizeRuleTarget(view, rule.Target) {
				pausedCanonical[canon] = true
			}
		case types.RulePrefer:
			if !heldFromCache && preferTarget == "" {
				preferTarget = rule.Target
				preferRuleID = rule.ID
			}
		}
	}
	if turnRuleKey != "" && !heldFromCache && preferTarget != "" {
		e.ruleCache.put(turnRuleKey, joinRuleHold(preferRuleID, preferTarget))
	}

	isPausedCandidate := func(rawMemberTarget string, c types.Candidate) bool {
		return pausedRaw[rawMemberTarget] || pausedRaw[c.Target] || pausedCanonical[c.Target]
	}

	// 2. Collect enabled members (excluding paused raw targets right away).
	var activeMembers []resolvedMember
	for _, m := range g.Members {
		if !m.Enabled || pausedRaw[m.Target] {
			continue
		}
		w := m.Weight
		if w <= 0 {
			w = 1.0
		}
		subCands := e.expandTarget(view, m.Target, w, req, features, now, nowMs, depth, visited)
		kept := make([]types.Candidate, 0, len(subCands))
		for _, c := range subCands {
			if !isPausedCandidate(m.Target, c) {
				kept = append(kept, c)
			}
		}
		if len(kept) == 0 {
			continue
		}
		inCD := e.areAllCandidatesCoolingDown(m.Target, kept, nowMs)
		activeMembers = append(activeMembers, resolvedMember{
			rawTarget: m.Target,
			weight:    w,
			cands:     kept,
			cooldown:  inCD,
		})
	}

	// Determine sticky key if configured on this group.
	stickyKey = buildStickyCacheKey(g, req)
	if stickyKey != "" {
		if prevTarget, ok := e.sticky.get(stickyKey); ok {
			if pausedRaw[prevTarget] || pausedCanonical[prevTarget] {
				// Paused rule explicitly evicts even sticky target!
				e.sticky.remove(stickyKey)
			}
		}
	}

	// If a prefer rule matched a target not even in activeMembers (e.g. a rule pointing to another
	// valid target in the group or config) and that target is not paused, resolve it too so it can
	// lead.
	var extraPreferCands []types.Candidate
	if preferTarget != "" && !pausedRaw[preferTarget] {
		foundInMembers := false
		for _, am := range activeMembers {
			if am.rawTarget == preferTarget {
				foundInMembers = true
				break
			}
			for _, c := range am.cands {
				if c.Target == preferTarget {
					foundInMembers = true
					break
				}
			}
		}
		if !foundInMembers {
			sub := e.expandTarget(view, preferTarget, 1.0, req, features, now, nowMs, depth, visited)
			for _, c := range sub {
				if !isPausedCandidate(preferTarget, c) {
					c.Reason = "rule:" + preferRuleID
					extraPreferCands = append(extraPreferCands, c)
				}
			}
		}
	}

	if len(activeMembers) == 0 && len(extraPreferCands) == 0 {
		return nil, matchedRules, false, stickyKey
	}

	// 3. Apply the group's routing strategy across activeMembers.
	orderedMembers := e.applyGroupStrategy(view, g, req, activeMembers, nowMs)

	// Flatten orderedMembers into candidate slice while deduplicating targets.
	seen := make(map[string]bool)
	flattened := make([]types.Candidate, 0, len(orderedMembers)+len(extraPreferCands))
	for _, rm := range orderedMembers {
		for _, c := range rm.cands {
			if !seen[c.Target] {
				seen[c.Target] = true
				flattened = append(flattened, c)
			}
		}
	}

	// 4. Apply Sticky session/turn promotion (only if target is still present, not paused, and
	// healthy/not in cooldown — except in strict mode, which keeps the last responder regardless).
	if stickyKey != "" {
		if remembered, ok := e.sticky.get(stickyKey); ok {
			stickyIdx := -1
			for i, c := range flattened {
				if c.Target == remembered {
					stickyIdx = i
					break
				}
			}
			strict := stickyModeIsStrict(g)
			if stickyIdx >= 0 && (strict || !e.isTargetCoolingDown(flattened[stickyIdx], view, nowMs)) {
				promoted := flattened[stickyIdx]
				promoted.Reason = "sticky"
				rest := make([]types.Candidate, 0, len(flattened))
				rest = append(rest, promoted)
				for i, c := range flattened {
					if i != stickyIdx {
						rest = append(rest, c)
					}
				}
				flattened = rest
				stickyApplied = true
			}
		}
	}

	// 5. Apply first matched RulePrefer: its target(s) are promoted to the very front, while
	// keeping all remaining healthy members behind for failover.
	if preferTarget != "" && !pausedRaw[preferTarget] {
		preferCanonicals := make(map[string]bool)
		preferCanonicals[preferTarget] = true
		for _, canon := range canonicalizeRuleTarget(view, preferTarget) {
			preferCanonicals[canon] = true
		}

		var front []types.Candidate
		var back []types.Candidate
		frontSeen := make(map[string]bool)

		for _, c := range extraPreferCands {
			if !frontSeen[c.Target] {
				frontSeen[c.Target] = true
				front = append(front, c)
			}
		}
		for _, c := range flattened {
			if preferCanonicals[c.Target] {
				if !frontSeen[c.Target] {
					frontSeen[c.Target] = true
					c.Reason = "rule:" + preferRuleID
					front = append(front, c)
				}
			} else if !frontSeen[c.Target] {
				back = append(back, c)
			}
		}
		if len(front) > 0 {
			flattened = append(front, back...)
		}
	}

	return flattened, matchedRules, stickyApplied, stickyKey
}

func (e *Engine) expandTarget(
	view *configView,
	targetStr string,
	weight float64,
	req *types.Request,
	features types.Features,
	now time.Time,
	nowMs int64,
	depth int,
	visited map[string]bool,
) []types.Candidate {
	parsed, err := types.ParseTarget(targetStr)
	if err != nil {
		return nil
	}
	switch parsed.Kind {
	case types.TargetGroup:
		if depth+1 > types.MaxGroupDepth || visited[parsed.GroupID] {
			return nil
		}
		subGroup, ok := view.groups[parsed.GroupID]
		if !ok || !subGroup.Enabled {
			return nil
		}
		nextVisited := make(map[string]bool, len(visited)+1)
		for k, v := range visited {
			nextVisited[k] = v
		}
		nextVisited[parsed.GroupID] = true
		cands, _, _, _ := e.expandGroup(view, subGroup, req, features, now, nowMs, depth+1, nextVisited)
		return cands

	case types.TargetAuto:
		return e.resolveAutoCandidates(view, parsed.Model, req.InProtocol, weight, "auto", nowMs)

	case types.TargetUpstream:
		u, ok := view.upstreams[parsed.UpstreamID]
		if !ok || !u.Enabled {
			return nil
		}
		realModel, ok := resolveUpstreamModel(u, parsed.Model)
		if !ok {
			return nil
		}
		canonical := u.ID + "/" + realModel
		cand, ok := e.buildCandidate(u, realModel, canonical, req.InProtocol, weight, string(types.TargetUpstream), nowMs)
		if !ok {
			return nil
		}
		return []types.Candidate{cand}
	}
	return nil
}

// applyGroupStrategy orders members according to g.Strategy, always placing members that are NOT
// in cooldown ahead of members currently in cooldown (while keeping cooling-down members at the
// tail as last-resort fallbacks if needed, or ordered cleanly behind healthy ones).
func (e *Engine) applyGroupStrategy(
	view *configView,
	g *types.RouteGroup,
	req *types.Request,
	members []resolvedMember,
	nowMs int64,
) []resolvedMember {
	if len(members) <= 1 {
		return members
	}

	var healthy []resolvedMember
	var cooling []resolvedMember
	for _, m := range members {
		if m.cooldown {
			cooling = append(cooling, m)
		} else {
			healthy = append(healthy, m)
		}
	}

	orderedHealthy := e.orderSubsetByStrategy(view, g, req, healthy, nowMs, true)
	orderedCooling := e.orderSubsetByStrategy(view, g, req, cooling, nowMs, false)
	return append(orderedHealthy, orderedCooling...)
}

func (e *Engine) orderSubsetByStrategy(
	view *configView,
	g *types.RouteGroup,
	req *types.Request,
	subset []resolvedMember,
	nowMs int64,
	advanceState bool,
) []resolvedMember {
	n := len(subset)
	if n <= 1 {
		return subset
	}

	strategy := g.Strategy
	if strategy == "" {
		strategy = types.StrategyOrder
	}

	switch strategy {
	case types.StrategyOrder:
		out := make([]resolvedMember, n)
		copy(out, subset)
		for i := range out {
			setCandidateReason(out[i].cands, "order")
		}
		return out

	case types.StrategyWeight:
		e.mu.Lock()
		if !advanceState {
			// For cooling tail, sort deterministically by weight desc without mutating SWRR pool.
			e.mu.Unlock()
			out := make([]resolvedMember, n)
			copy(out, subset)
			sort.SliceStable(out, func(i, j int) bool {
				return out[i].weight > out[j].weight
			})
			return out
		}
		pool := e.groupSWRR[g.ID]
		if pool == nil {
			pool = &swrrPool{}
			e.groupSWRR[g.ID] = pool
		}
		items := make([]weightedItem, n)
		for i, m := range subset {
			items[i] = weightedItem{key: m.rawTarget, weight: m.weight}
		}
		order := pool.nextOrder(items)
		e.mu.Unlock()

		out := make([]resolvedMember, 0, n)
		for _, idx := range order {
			rm := subset[idx]
			setCandidateReason(rm.cands, "weight")
			out = append(out, rm)
		}
		return out

	case types.StrategyRotate:
		e.mu.Lock()
		var offset uint64
		if advanceState {
			convKey := conversationKeyForRotate(req)
			prevConv := e.groupLastTurn[g.ID]
			cur := e.groupRotate[g.ID]
			if prevConv == "" {
				// First conversation seen for this group: start at 0, advance if no convKey or remember convKey.
				offset = cur
				if convKey == "" {
					e.groupRotate[g.ID] = cur + 1
				} else {
					e.groupLastTurn[g.ID] = convKey
				}
			} else if convKey == "" || convKey != prevConv {
				// New conversation (or stateless request without session header): rotate to next member!
				cur++
				e.groupRotate[g.ID] = cur
				if convKey != "" {
					e.groupLastTurn[g.ID] = convKey
				}
				offset = cur
			} else {
				// Same conversation session: keep current offset unless sticky is off and no session id.
				offset = cur
			}
		} else {
			offset = e.groupRotate[g.ID]
		}
		e.mu.Unlock()

		start := int(offset % uint64(n))
		out := make([]resolvedMember, n)
		for i := 0; i < n; i++ {
			rm := subset[(start+i)%n]
			setCandidateReason(rm.cands, "rotate")
			out[i] = rm
		}
		return out

	case types.StrategyFast:
		e.mu.Lock()
		seats := make([]fastSeat, n)
		for i, m := range subset {
			seats[i] = e.memberFastSeatLocked(view, m, nowMs)
		}
		var st *fastProbeState
		if advanceState {
			st = e.groupProbe[g.ID]
			if st == nil {
				st = &fastProbeState{}
				e.groupProbe[g.ID] = st
			}
		} else {
			st = e.groupProbe[g.ID]
		}
		indices := fastOrder(seats, st)
		e.mu.Unlock()

		out := make([]resolvedMember, n)
		for i, idx := range indices {
			rm := subset[idx]
			setCandidateReason(rm.cands, "fast")
			out[i] = rm
		}
		return out

	case types.StrategySmart:
		metrics := make([]smartMetrics, n)
		for i, m := range subset {
			metrics[i] = e.memberSmartMetricsLocked(view, m, nowMs)
		}
		order := smartOrder(metrics)
		out := make([]resolvedMember, n)
		for i, idx := range order {
			rm := subset[idx]
			setCandidateReason(rm.cands, "smart")
			out[i] = rm
		}
		return out

	default:
		return subset
	}
}

// memberSmartMetricsLocked derives Smart metrics from a member's primary candidate account. A
// member whose upstream has no account pool (an api_key upstream) keeps the zero metrics (fine,
// no quota windows), which sorts it after members with known, soon-renewing quota.
func (e *Engine) memberSmartMetricsLocked(view *configView, m resolvedMember, nowMs int64) smartMetrics {
	if len(m.cands) == 0 {
		return smartMetrics{tier: 2, used: 100}
	}
	primary := m.cands[0]
	if u := view.upstreams[primary.UpstreamID]; u != nil && primary.AccountID != "" {
		for i := range u.Accounts {
			if u.Accounts[i].ID == primary.AccountID {
				return quotaMetrics(u.Accounts[i].QuotaInfo, nowMs)
			}
		}
	}
	return smartMetrics{}
}

// memberFastSeatLocked derives Fast metrics from a member's stats and primary account quota.
func (e *Engine) memberFastSeatLocked(view *configView, m resolvedMember, nowMs int64) fastSeat {
	fs := fastSeat{resting: m.cooldown}
	if st := e.bestMemberStatsLocked(m); st != nil {
		fs.ttft = st.ttftMs
		fs.tps = st.tps
	}
	met := e.memberSmartMetricsLocked(view, m, nowMs)
	fs.spent = met.tier == 2
	return fs
}

func (e *Engine) bestMemberStatsLocked(m resolvedMember) *targetRuntimeStats {
	if st := e.targetStats[m.rawTarget]; st != nil && st.sampleCount > 0 {
		return st
	}
	for _, c := range m.cands {
		if st := e.targetStats[c.Target]; st != nil && st.sampleCount > 0 {
			return st
		}
	}
	return nil
}

func (e *Engine) lookupTargetStatsLocked(rawTarget, canonicalTarget string) *targetRuntimeStats {
	if st := e.targetStats[canonicalTarget]; st != nil {
		return st
	}
	return e.targetStats[rawTarget]
}

// resolveAutoCandidates gathers candidates from all enabled upstreams offering modelName (matching
// Model.ID or Model.Alias, ignoring vendor prefixes like "deepseek/deepseek-chat" vs "deepseek-chat").
func (e *Engine) resolveAutoCandidates(
	view *configView,
	modelName string,
	inProto types.Protocol,
	weight float64,
	reason string,
	nowMs int64,
) []types.Candidate {
	var healthy []types.Candidate
	var cooling []types.Candidate

	for i := range view.cfg.Upstreams {
		u := &view.cfg.Upstreams[i]
		if !u.Enabled {
			continue
		}
		realModel, ok := matchUpstreamAutoModel(u, modelName)
		if !ok {
			continue
		}
		canonical := u.ID + "/" + realModel
		cand, ok := e.buildCandidate(u, realModel, canonical, inProto, weight, reason, nowMs)
		if !ok {
			continue
		}
		if e.isTargetCoolingDown(cand, view, nowMs) {
			cooling = append(cooling, cand)
		} else {
			healthy = append(healthy, cand)
		}
	}
	return append(healthy, cooling...)
}

// buildCandidate selects the best account from u.Accounts (if any) and the preferred protocol for
// calling u with realModel.
func (e *Engine) buildCandidate(
	u *types.Upstream,
	realModel string,
	canonicalTarget string,
	inProto types.Protocol,
	weight float64,
	reason string,
	nowMs int64,
) (types.Candidate, bool) {
	proto, ok := e.selectProtocol(u, inProto)
	if !ok {
		return types.Candidate{}, false
	}

	var chosenAccountID string
	if len(u.Accounts) > 0 {
		accID, hasAcc := e.selectAccount(u, nowMs)
		if !hasAcc {
			return types.Candidate{}, false
		}
		chosenAccountID = accID
	} else if u.AuthType == types.AuthAPIKey && u.APIKey == "" {
		return types.Candidate{}, false
	}

	if weight <= 0 {
		weight = 1.0
	}
	return types.Candidate{
		Target:     canonicalTarget,
		UpstreamID: u.ID,
		Model:      realModel,
		AccountID:  chosenAccountID,
		Protocol:   proto,
		Weight:     weight,
		Reason:     reason,
	}, true
}

// selectProtocol prefers req.InProtocol when the upstream supports it (enabling zero-parse
// pass-through), and otherwise falls back to the upstream's most preferred supported protocol.
func (e *Engine) selectProtocol(u *types.Upstream, inProto types.Protocol) (types.Protocol, bool) {
	supported := e.upstreamProtocols(u)
	if len(supported) == 0 {
		return "", false
	}
	if inProto != "" {
		for _, p := range supported {
			if p == inProto {
				return p, true
			}
		}
	}
	return supported[0], true
}

func (e *Engine) upstreamProtocols(u *types.Upstream) []types.Protocol {
	var list []types.Protocol
	seen := make(map[types.Protocol]bool, 4)
	add := func(p types.Protocol) {
		if p != "" && !seen[p] {
			seen[p] = true
			list = append(list, p)
		}
	}

	// Explicit Upstream.Protocols configured on the upstream
	if u.Protocols.Anthropic != "" {
		add(types.ProtocolAnthropic)
	}
	if u.Protocols.Responses != "" {
		add(types.ProtocolResponses)
	}
	if u.Protocols.Chat != "" {
		add(types.ProtocolChat)
	}
	if u.Protocols.Gemini != "" {
		add(types.ProtocolGemini)
	}

	// Consult AdapterRegistry if registered (preserves adapter preference order and builtin endpoints)
	if len(e.adapters) > 0 {
		if adapter, err := e.adapters.For(*u); err == nil && adapter != nil {
			adapterProtos := adapter.Protocols(*u)
			if len(adapterProtos) > 0 {
				list = list[:0]
				seen = make(map[types.Protocol]bool, len(adapterProtos))
				for _, ep := range adapterProtos {
					add(ep.Protocol)
				}
				return list
			}
		}
	}

	if len(list) > 0 {
		return list
	}

	// Builtin fallback defaults for subscription auth types when no AdapterRegistry was injected
	switch u.AuthType {
	case types.AuthOAuthCopilot:
		return []types.Protocol{types.ProtocolChat, types.ProtocolResponses, types.ProtocolAnthropic}
	case types.AuthOAuthOpenAICodex:
		return []types.Protocol{types.ProtocolResponses, types.ProtocolChat}
	case types.AuthOAuthGemini:
		return []types.Protocol{types.ProtocolGemini}
	case types.AuthCLIClaude:
		return []types.Protocol{types.ProtocolAnthropic}
	default:
		return nil
	}
}

// selectAccount picks one account from u.Accounts according to u.AccountStrategy (smart, order,
// rotate, weight), skipping disabled accounts and preferring non-cooling, non-exhausted accounts.
func (e *Engine) selectAccount(u *types.Upstream, nowMs int64) (string, bool) {
	var ready []*types.Account
	var coolingFallback []*types.Account

	e.mu.Lock()
	defer e.mu.Unlock()

	for i := range u.Accounts {
		acc := &u.Accounts[i]
		if !acc.Enabled {
			continue
		}
		ast := e.accountStats[accountKey(u.ID, acc.ID)]
		inCD := acc.CooldownUntil > nowMs || ast.inCooldown(nowMs)
		if inCD {
			coolingFallback = append(coolingFallback, acc)
		} else {
			ready = append(ready, acc)
		}
	}

	pool := ready
	advance := true
	if len(pool) == 0 {
		if len(coolingFallback) == 0 {
			return "", false
		}
		pool = coolingFallback
		advance = false
	}
	if len(pool) == 1 {
		return pool[0].ID, true
	}

	strategy := u.AccountStrategy
	if strategy == "" {
		strategy = types.StrategySmart
	}

	switch strategy {
	case types.StrategyOrder:
		return pool[0].ID, true

	case types.StrategyRotate:
		cur := e.accountRotate[u.ID]
		if advance {
			e.accountRotate[u.ID] = cur + 1
		}
		return pool[int(cur%uint64(len(pool)))].ID, true

	case types.StrategyWeight:
		if !advance {
			return pool[0].ID, true
		}
		swrr := e.accountSWRR[u.ID]
		if swrr == nil {
			swrr = &swrrPool{}
			e.accountSWRR[u.ID] = swrr
		}
		items := make([]weightedItem, len(pool))
		for i, acc := range pool {
			w := acc.Weight
			if w <= 0 {
				w = 1.0
			}
			items[i] = weightedItem{key: acc.ID, weight: w}
		}
		order := swrr.nextOrder(items)
		return pool[order[0]].ID, true

	case types.StrategyFast:
		seats := make([]fastSeat, len(pool))
		for i, acc := range pool {
			if ast := e.accountStats[accountKey(u.ID, acc.ID)]; ast != nil {
				seats[i].ttft = ast.ttftMs
				seats[i].tps = ast.tps
			}
			seats[i].spent = quotaMetrics(acc.QuotaInfo, nowMs).tier == 2
		}
		var st *fastProbeState
		if advance {
			st = e.accountProbe[u.ID]
			if st == nil {
				st = &fastProbeState{}
				e.accountProbe[u.ID] = st
			}
		} else {
			st = e.accountProbe[u.ID]
		}
		order := fastOrder(seats, st)
		return pool[order[0]].ID, true

	case types.StrategySmart:
		metrics := make([]smartMetrics, len(pool))
		for i, acc := range pool {
			metrics[i] = quotaMetrics(acc.QuotaInfo, nowMs)
		}
		order := smartOrder(metrics)
		return pool[order[0]].ID, true

	default:
		return pool[0].ID, true
	}
}

// Report records the outcome of an upstream attempt, updating EWMA latency, health, passive
// cooldowns, and sticky session bindings.
func (e *Engine) Report(attempt types.Attempt) {
	if attempt.Target == "" {
		return
	}
	nowMs := attempt.At
	if nowMs <= 0 {
		nowMs = e.now().UnixMilli()
	}

	snap := e.store.Snapshot()
	cooldownSec := e.cooldownSecForTarget(snap, attempt.Target)

	e.mu.Lock()
	st := e.getOrCreateTargetStatsLocked(attempt.Target)
	var ast *targetRuntimeStats
	if attempt.UpstreamID != "" && attempt.AccountID != "" {
		ast = e.getOrCreateAccountStatsLocked(attempt.UpstreamID, attempt.AccountID)
	}

	var stickyKeyToSave string
	var stickyKeyToDrop string
	if attempt.RequestID != "" {
		bKey := bindingMapKey(attempt.RequestID, attempt.Target)
		if sk, ok := e.targetBindings[bKey]; ok {
			if attempt.Outcome == types.OutcomeOK {
				stickyKeyToSave = sk
			} else if attempt.Outcome == types.OutcomeCooldown || attempt.Outcome == types.OutcomeFailover {
				stickyKeyToDrop = sk
			}
		}
	}

	switch attempt.Outcome {
	case types.OutcomeOK:
		st.recordSuccess(attempt.LatencyMs, 0, attempt.Tokens.Output)
		if ast != nil {
			ast.recordSuccess(attempt.LatencyMs, 0, attempt.Tokens.Output)
		}
	case types.OutcomeCooldown, types.OutcomeFailover:
		errMsg := attempt.Error
		if errMsg == "" && attempt.Status > 0 {
			errMsg = fmt.Sprintf("HTTP %d", attempt.Status)
		}
		// A cooldown is always a rest; a failover only rests on statuses that are about the
		// upstream (no response / timeout / rate limit / server error), as before.
		shouldRest := attempt.Outcome == types.OutcomeCooldown
		if attempt.Outcome == types.OutcomeFailover {
			shouldRest = attempt.Status == 0 || attempt.Status == 408 || attempt.Status == 429 || attempt.Status >= 500
		}
		var cdUntil int64
		if shouldRest {
			durMs, reason, newCount := restDuration(attempt, cooldownSec, st.failCount, st.lastFailAt, nowMs)
			cdUntil = nowMs + durMs
			st.restReason, st.failCount, st.lastFailAt = reason, newCount, nowMs
			if ast != nil {
				_, _, acctCount := restDuration(attempt, cooldownSec, ast.failCount, ast.lastFailAt, nowMs)
				ast.restReason, ast.failCount, ast.lastFailAt = reason, acctCount, nowMs
			}
		}
		st.recordFailure(attempt.LatencyMs, errMsg, cdUntil)
		if ast != nil {
			ast.recordFailure(attempt.LatencyMs, errMsg, cdUntil)
		}
	case types.OutcomeSkipped:
		// Do not alter persistent health or cooldown on skipped attempts.
	}
	e.mu.Unlock()

	if stickyKeyToSave != "" {
		e.sticky.put(stickyKeyToSave, attempt.Target)
	} else if stickyKeyToDrop != "" {
		if cur, ok := e.sticky.get(stickyKeyToDrop); ok && cur == attempt.Target {
			e.sticky.remove(stickyKeyToDrop)
		}
	}
}

// MemberStates returns the recorded runtime states of groupID's members keyed by Member.Target.
// Members with no recorded runtime state are omitted, as specified in rpc-protocol.md §5.1.
func (e *Engine) MemberStates(groupID string) map[string]types.MemberState {
	out := make(map[string]types.MemberState)
	snap := e.store.Snapshot()
	view := newConfigView(snap)
	g, ok := view.groups[groupID]
	if !ok {
		return out
	}

	nowMs := e.now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()

	for _, m := range g.Members {
		st := e.resolveRecordedMemberStateLocked(view, m.Target)
		if st == nil || !st.everRecorded {
			continue
		}
		cdUntil := st.cooldownUntil
		healthy := st.healthy
		if cdUntil > 0 && cdUntil <= nowMs {
			// Cooldown expired
			cdUntil = 0
		} else if cdUntil > nowMs {
			healthy = false
		}
		out[m.Target] = types.MemberState{
			CooldownUntil: cdUntil,
			LastLatencyMs: st.lastLatencyMs,
			LastError:     st.lastError,
			Healthy:       healthy,
		}
	}
	return out
}

func (e *Engine) resolveRecordedMemberStateLocked(view *configView, memberTarget string) *targetRuntimeStats {
	if st := e.targetStats[memberTarget]; st != nil && st.everRecorded {
		return st
	}
	for _, canon := range canonicalizeRuleTarget(view, memberTarget) {
		if st := e.targetStats[canon]; st != nil && st.everRecorded {
			return st
		}
	}
	return nil
}

func (e *Engine) getOrCreateTargetStatsLocked(target string) *targetRuntimeStats {
	st := e.targetStats[target]
	if st == nil {
		st = &targetRuntimeStats{healthy: true}
		e.targetStats[target] = st
	}
	return st
}

func (e *Engine) getOrCreateAccountStatsLocked(upstreamID, accountID string) *targetRuntimeStats {
	key := accountKey(upstreamID, accountID)
	st := e.accountStats[key]
	if st == nil {
		st = &targetRuntimeStats{healthy: true}
		e.accountStats[key] = st
	}
	return st
}

func (e *Engine) cooldownSecForTarget(cfg *types.Config, target string) int {
	view := newConfigView(cfg)
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		for _, m := range g.Members {
			if m.Target == target {
				if g.CooldownSec > 0 {
					return g.CooldownSec
				}
				return e.defaultCooldown
			}
			for _, canon := range canonicalizeRuleTarget(view, m.Target) {
				if canon == target {
					if g.CooldownSec > 0 {
						return g.CooldownSec
					}
					return e.defaultCooldown
				}
			}
		}
	}
	return e.defaultCooldown
}

func (e *Engine) areAllCandidatesCoolingDown(rawTarget string, cands []types.Candidate, nowMs int64) bool {
	if len(cands) == 0 {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if st := e.targetStats[rawTarget]; st.inCooldown(nowMs) {
		return true
	}
	for _, c := range cands {
		st := e.targetStats[c.Target]
		ast := e.accountStats[accountKey(c.UpstreamID, c.AccountID)]
		if !st.inCooldown(nowMs) && !ast.inCooldown(nowMs) {
			return false
		}
	}
	return true
}

func (e *Engine) isTargetCoolingDown(c types.Candidate, view *configView, nowMs int64) bool {
	e.mu.Lock()
	inCD := e.targetStats[c.Target].inCooldown(nowMs)
	if !inCD && c.AccountID != "" {
		inCD = e.accountStats[accountKey(c.UpstreamID, c.AccountID)].inCooldown(nowMs)
	}
	e.mu.Unlock()
	if inCD {
		return true
	}
	if c.AccountID != "" {
		if u := view.upstreams[c.UpstreamID]; u != nil {
			for i := range u.Accounts {
				if u.Accounts[i].ID == c.AccountID && u.Accounts[i].CooldownUntil > nowMs {
					return true
				}
			}
		}
	}
	return false
}

func (e *Engine) rememberPendingStickyBindings(reqID, stickyKey string, cands []types.Candidate) {
	const maxPendingBindings = 4096
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range cands {
		k := bindingMapKey(reqID, c.Target)
		if _, exists := e.targetBindings[k]; !exists {
			e.bindingOrder = append(e.bindingOrder, k)
		}
		e.targetBindings[k] = stickyKey
	}
	if len(e.bindingOrder) > maxPendingBindings {
		excess := len(e.bindingOrder) - maxPendingBindings
		for i := 0; i < excess; i++ {
			delete(e.targetBindings, e.bindingOrder[i])
		}
		e.bindingOrder = append([]string{}, e.bindingOrder[excess:]...)
	}
}

func bindingMapKey(reqID, target string) string {
	return reqID + "|" + target
}

func accountKey(upstreamID, accountID string) string {
	return upstreamID + "#" + accountID
}

// Sticky modes beyond the shared types constants (Magpie Group.Affinity adds auto and strict).
const (
	stickyAutoMode   types.StickyMode = "auto"
	stickyStrictMode types.StickyMode = "strict"
)

func stickyModeIsStrict(g *types.RouteGroup) bool {
	return g != nil && g.Sticky == stickyStrictMode
}

func buildStickyCacheKey(g *types.RouteGroup, req *types.Request) string {
	if g == nil || req == nil || len(req.Metadata) == 0 {
		return ""
	}
	sid := strings.TrimSpace(req.Metadata[types.MetadataSession])
	tid := strings.TrimSpace(req.Metadata[types.MetadataTurn])
	switch g.Sticky {
	case types.StickySession:
		if sid != "" {
			return "group:" + g.ID + ":session:" + sid
		}
	case types.StickyTurn:
		if tid != "" {
			return "group:" + g.ID + ":turn:" + tid
		}
	case stickyAutoMode:
		// Within a turn keep the member; across turns keep the session (cache-driven sticky needs
		// cache tokens, which the router does not observe here, so auto behaves as session+turn).
		if tid != "" {
			return "group:" + g.ID + ":turn:" + tid
		}
		if sid != "" {
			return "group:" + g.ID + ":session:" + sid
		}
	case stickyStrictMode:
		if sid != "" {
			return "group:" + g.ID + ":session:" + sid
		}
		if tid != "" {
			return "group:" + g.ID + ":turn:" + tid
		}
	}
	return ""
}

// ruleTurnKey is the cache key that holds a group's prefer-rule decision for one user turn, or ""
// when the request carries no turn id.
func ruleTurnKey(g *types.RouteGroup, req *types.Request) string {
	if g == nil || req == nil || len(req.Metadata) == 0 {
		return ""
	}
	tid := strings.TrimSpace(req.Metadata[types.MetadataTurn])
	if tid == "" {
		return ""
	}
	return "rule:" + g.ID + ":turn:" + tid
}

const ruleHoldSep = "\x00"

func joinRuleHold(ruleID, target string) string { return ruleID + ruleHoldSep + target }

func splitRuleHold(v string) (ruleID, target string) {
	if i := strings.Index(v, ruleHoldSep); i >= 0 {
		return v[:i], v[i+1:]
	}
	return "", v
}

func conversationKeyForRotate(req *types.Request) string {
	if req == nil || len(req.Metadata) == 0 {
		return ""
	}
	if sid := strings.TrimSpace(req.Metadata[types.MetadataSession]); sid != "" {
		return "s:" + sid
	}
	if tid := strings.TrimSpace(req.Metadata[types.MetadataTurn]); tid != "" {
		return "t:" + tid
	}
	return ""
}

// resolveUpstreamModel maps modelOrAlias on u to the upstream's real Model.ID.
func resolveUpstreamModel(u *types.Upstream, modelOrAlias string) (string, bool) {
	for _, m := range u.Models {
		if m.ID == modelOrAlias || (m.Alias != "" && m.Alias == modelOrAlias) {
			return m.ID, true
		}
	}
	return "", false
}

// matchUpstreamAutoModel matches modelName against an upstream's models for auto/<model> and bare
// <model>: exact ID/Alias match first, then case-insensitive vendor-prefix-insensitive base match
// (e.g. "deepseek/deepseek-chat" vs "deepseek-chat").
func matchUpstreamAutoModel(u *types.Upstream, requested string) (string, bool) {
	for _, m := range u.Models {
		if m.ID == requested || (m.Alias != "" && m.Alias == requested) {
			return m.ID, true
		}
	}
	reqLower := strings.ToLower(strings.TrimSpace(requested))
	reqBase := normalizeModelBase(reqLower)
	for _, m := range u.Models {
		if strings.ToLower(m.ID) == reqLower || normalizeModelBase(m.ID) == reqBase {
			return m.ID, true
		}
		if m.Alias != "" && (strings.ToLower(m.Alias) == reqLower || normalizeModelBase(m.Alias) == reqBase) {
			return m.ID, true
		}
	}
	return "", false
}

// canonicalizeRuleTarget resolves a rule's target (such as "openai/gpt" where "gpt" is an alias for
// "gpt-5.2", or "group/sub", or "auto/model") into canonical "<upstreamId>/<realModel>" strings.
func canonicalizeRuleTarget(view *configView, targetStr string) []string {
	t, err := types.ParseTarget(targetStr)
	if err != nil {
		return nil
	}
	switch t.Kind {
	case types.TargetUpstream:
		u, ok := view.upstreams[t.UpstreamID]
		if !ok {
			return nil
		}
		if realModel, ok := resolveUpstreamModel(u, t.Model); ok {
			return []string{u.ID + "/" + realModel}
		}
	case types.TargetAuto:
		var out []string
		for i := range view.cfg.Upstreams {
			u := &view.cfg.Upstreams[i]
			if realModel, ok := matchUpstreamAutoModel(u, t.Model); ok {
				out = append(out, u.ID+"/"+realModel)
			}
		}
		return out
	case types.TargetGroup:
		var out []string
		visited := map[string]bool{t.GroupID: true}
		var collect func(gid string, depth int)
		collect = func(gid string, depth int) {
			if depth > types.MaxGroupDepth {
				return
			}
			g, ok := view.groups[gid]
			if !ok {
				return
			}
			for _, m := range g.Members {
				pt, err := types.ParseTarget(m.Target)
				if err != nil {
					continue
				}
				if pt.Kind == types.TargetGroup {
					if !visited[pt.GroupID] {
						visited[pt.GroupID] = true
						collect(pt.GroupID, depth+1)
					}
				} else {
					out = append(out, canonicalizeRuleTarget(view, m.Target)...)
				}
			}
		}
		collect(t.GroupID, 1)
		return out
	}
	return nil
}

func setCandidateReason(cands []types.Candidate, reason string) {
	for i := range cands {
		if cands[i].Reason == "" || cands[i].Reason == "upstream" || cands[i].Reason == "auto" {
			cands[i].Reason = reason
		}
	}
}
