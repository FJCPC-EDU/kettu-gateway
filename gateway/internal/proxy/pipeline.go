package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

// PipelineDeps configures a Pipeline instance.
type PipelineDeps struct {
	Config      types.ConfigStore
	Router      types.Router
	Adapters    types.AdapterRegistry
	Logs        types.LogBuffer
	Stats       types.StatsRecorder
	Accounter   TokenAccounter
	Passthrough PassthroughHook
	Now         func() time.Time
	// FirstToken, when set, returns how long a streaming candidate may take to produce its first
	// content event before the pipeline treats it as failed and fails over to the next candidate
	// (Magpie Group.FirstToken / Provider.FirstToken). A zero result disables the timeout. The
	// gateway wires this to the resolved route's group/upstream firstTokenSec once the types carry
	// it; nil keeps the current behavior (wait for whatever the upstream does).
	FirstToken func(req *types.Request, decision *types.RouteDecision) time.Duration
}

// Pipeline implements types.Pipeline with automatic failover, cooldown reporting,
// streaming pre-first-event failover, optional same-protocol fast-path passthrough,
// observability logging/stats, and gateway key token accounting.
type Pipeline struct {
	cfg         types.ConfigStore
	router      types.Router
	adapters    types.AdapterRegistry
	logs        types.LogBuffer
	stats       types.StatsRecorder
	accounter   TokenAccounter
	passthrough PassthroughHook
	now         func() time.Time
	firstToken  func(req *types.Request, decision *types.RouteDecision) time.Duration
}

// NewPipeline constructs a Pipeline from deps.
func NewPipeline(deps PipelineDeps) *Pipeline {
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Pipeline{
		cfg:         deps.Config,
		router:      deps.Router,
		adapters:    deps.Adapters,
		logs:        deps.Logs,
		stats:       deps.Stats,
		accounter:   deps.Accounter,
		passthrough: deps.Passthrough,
		now:         nowFn,
		firstToken:  deps.FirstToken,
	}
}

// Complete executes a non-streaming model request with failover across candidates.
func (p *Pipeline) Complete(ctx context.Context, req *types.Request, key types.GatewayKey) (*types.Response, error) {
	start := p.now()
	decision, err := p.router.Route(ctx, req, nil)
	if err != nil {
		p.recordOutcome(ctx, req, key, nil, "", "", start, types.Usage{}, err, false)
		return nil, err
	}
	if len(decision.Candidates) == 0 {
		noRouteErr := types.ErrNoRoute
		p.recordOutcome(ctx, req, key, decision, "", "", start, types.Usage{}, noRouteErr, false)
		return nil, noRouteErr
	}

	snap := p.cfg.Snapshot()
	var (
		attempts     []types.Attempt
		lastErr      error
		lastUpstream string
		lastProto    types.Protocol
	)

	for _, cand := range decision.Candidates {
		call, err := buildUpstreamCall(snap, cand, req)
		if err != nil {
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Error:      obs.RedactText(err.Error(), obs.MaxExcerptLen),
				Outcome:    types.OutcomeSkipped,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			lastErr = err
			continue
		}

		adapter, err := p.adapters.For(call.Upstream)
		if err != nil {
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Error:      obs.RedactText(err.Error(), obs.MaxExcerptLen),
				Outcome:    types.OutcomeSkipped,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			lastErr = err
			continue
		}

		lastUpstream = cand.UpstreamID
		lastProto = cand.Protocol

		attStart := p.now()
		resp, callErr := adapter.Send(ctx, call)
		attLatency := p.now().Sub(attStart).Milliseconds()

		if callErr == nil {
			usage := resp.Usage.Normalized()
			resp.Usage = usage
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Status:     http.StatusOK,
				LatencyMs:  attLatency,
				Tokens:     usage,
				Outcome:    types.OutcomeOK,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			p.router.Report(att)

			decisionCopy := *decision
			decisionCopy.Attempts = attempts
			p.recordOutcome(ctx, req, key, &decisionCopy, cand.UpstreamID, cand.Protocol, start, usage, nil, len(attempts) > 1)
			return resp, nil
		}

		retryable, status, outcome := classifyError(callErr)
		att := types.Attempt{
			RequestID:  req.ID,
			Target:     cand.Target,
			UpstreamID: cand.UpstreamID,
			AccountID:  cand.AccountID,
			Protocol:   cand.Protocol,
			Status:     status,
			LatencyMs:  attLatency,
			Error:      obs.RedactText(callErr.Error(), obs.MaxExcerptLen),
			Outcome:    outcome,
			At:         p.now().UnixMilli(),
		}
		attempts = append(attempts, att)
		p.router.Report(att)
		lastErr = callErr

		if !retryable || ctx.Err() != nil {
			break
		}
	}

	if lastErr == nil {
		lastErr = types.ErrNoRoute
	}
	decisionCopy := *decision
	decisionCopy.Attempts = attempts
	p.recordOutcome(ctx, req, key, &decisionCopy, lastUpstream, lastProto, start, types.Usage{}, lastErr, len(attempts) > 1)
	return nil, lastErr
}

// Stream executes a streaming model request. It silently fails over to subsequent candidates
// if an upstream fails before emitting any event to the downstream caller. Once the first
// event is forwarded to events, no further failover is attempted.
// Stream always closes events before returning.
func (p *Pipeline) Stream(ctx context.Context, req *types.Request, key types.GatewayKey, events chan<- types.StreamEvent) error {
	defer close(events)

	start := p.now()
	decision, err := p.router.Route(ctx, req, nil)
	if err != nil {
		p.recordOutcome(ctx, req, key, nil, "", "", start, types.Usage{}, err, false)
		return err
	}
	if len(decision.Candidates) == 0 {
		noRouteErr := types.ErrNoRoute
		p.recordOutcome(ctx, req, key, decision, "", "", start, types.Usage{}, noRouteErr, false)
		return noRouteErr
	}

	snap := p.cfg.Snapshot()
	var (
		attempts     []types.Attempt
		lastErr      error
		lastUpstream string
		lastProto    types.Protocol
		finalUsage   types.Usage
	)

	sentAny := false
	ftTimeout := p.firstTokenTimeout(req, decision)

	for _, cand := range decision.Candidates {
		call, err := buildUpstreamCall(snap, cand, req)
		if err != nil {
			attempts = append(attempts, types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Error:      obs.RedactText(err.Error(), obs.MaxExcerptLen),
				Outcome:    types.OutcomeSkipped,
				At:         p.now().UnixMilli(),
			})
			lastErr = err
			continue
		}

		adapter, err := p.adapters.For(call.Upstream)
		if err != nil {
			attempts = append(attempts, types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Error:      obs.RedactText(err.Error(), obs.MaxExcerptLen),
				Outcome:    types.OutcomeSkipped,
				At:         p.now().UnixMilli(),
			})
			lastErr = err
			continue
		}

		lastUpstream = cand.UpstreamID
		lastProto = cand.Protocol

		attStart := p.now()
		candCtx, cancel := context.WithCancel(ctx)
		candEvents := make(chan types.StreamEvent, 32)
		errCh := make(chan error, 1)
		go func() {
			errCh <- adapter.Stream(candCtx, call, candEvents)
		}()

		var buf []types.StreamEvent
		contentSeen := false
		var candUsage types.Usage
		var timer *time.Timer
		var timeoutC <-chan time.Time
		if ftTimeout > 0 {
			timer = time.NewTimer(ftTimeout)
			timeoutC = timer.C
		}

		sendEvent := func(ev types.StreamEvent) error {
			select {
			case events <- ev:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		timedOut := false
		clientGone := false
		var fwdErr error

	loop:
		for {
			select {
			case ev, ok := <-candEvents:
				if !ok {
					break loop
				}
				if ev.Usage != nil {
					candUsage = mergeUsage(candUsage, *ev.Usage)
				}
				if !contentSeen {
					buf = append(buf, ev)
					if !isContentEvent(ev) {
						continue
					}
					// First content arrived: stop the first-token timer and flush buffered events.
					contentSeen = true
					if timer != nil {
						timer.Stop()
						timer, timeoutC = nil, nil
					}
					for _, be := range buf {
						if err := sendEvent(be); err != nil {
							fwdErr, clientGone = err, true
							break loop
						}
					}
					buf = nil
					sentAny = true
				} else if err := sendEvent(ev); err != nil {
					fwdErr, clientGone = err, true
					break loop
				}
			case <-timeoutC:
				timedOut = true
				break loop
			}
		}
		if timer != nil {
			timer.Stop()
		}
		if timedOut || clientGone {
			// Stop the adapter and drain its events so its goroutine can exit.
			cancel()
			go func() {
				for range candEvents {
				}
			}()
		}
		callErr := <-errCh
		cancel()
		attLatency := p.now().Sub(attStart).Milliseconds()
		candUsage = candUsage.Normalized()

		if clientGone {
			if callErr == nil {
				callErr = fwdErr
			}
			if callErr == nil {
				callErr = context.Canceled
			}
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				LatencyMs:  attLatency,
				Tokens:     candUsage,
				Error:      obs.RedactText(callErr.Error(), obs.MaxExcerptLen),
				Outcome:    types.OutcomeFailover,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			decisionCopy := *decision
			decisionCopy.Attempts = attempts
			p.recordOutcome(ctx, req, key, &decisionCopy, cand.UpstreamID, cand.Protocol, start, candUsage, callErr, len(attempts) > 1)
			return callErr
		}

		if timedOut && !contentSeen {
			// First-token timeout before any content was written: fail over to the next candidate.
			lastErr = fmt.Errorf("first token timeout after %s", ftTimeout)
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				LatencyMs:  attLatency,
				Tokens:     candUsage,
				Error:      "first token timeout",
				Outcome:    types.OutcomeFailover,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			p.router.Report(att)
			finalUsage = candUsage
			if ctx.Err() != nil {
				break
			}
			continue
		}

		if callErr == nil {
			if !contentSeen && len(buf) > 0 {
				for _, be := range buf {
					if err := sendEvent(be); err != nil {
						callErr = err
						break
					}
				}
				sentAny = true
			}
		}

		if callErr == nil {
			finalUsage = candUsage
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Status:     http.StatusOK,
				LatencyMs:  attLatency,
				Tokens:     finalUsage,
				Outcome:    types.OutcomeOK,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			p.router.Report(att)

			decisionCopy := *decision
			decisionCopy.Attempts = attempts
			p.recordOutcome(ctx, req, key, &decisionCopy, cand.UpstreamID, cand.Protocol, start, finalUsage, nil, len(attempts) > 1)
			return nil
		}

		retryable, status, outcome := classifyError(callErr)
		att := types.Attempt{
			RequestID:  req.ID,
			Target:     cand.Target,
			UpstreamID: cand.UpstreamID,
			AccountID:  cand.AccountID,
			Protocol:   cand.Protocol,
			Status:     status,
			LatencyMs:  attLatency,
			Tokens:     candUsage,
			Error:      obs.RedactText(callErr.Error(), obs.MaxExcerptLen),
			Outcome:    outcome,
			At:         p.now().UnixMilli(),
		}
		attempts = append(attempts, att)
		p.router.Report(att)
		lastErr = callErr
		finalUsage = candUsage

		// Once any content has been written to the client, never fail over.
		if sentAny || !retryable || ctx.Err() != nil {
			break
		}
	}

	if lastErr == nil {
		lastErr = types.ErrNoRoute
	}
	decisionCopy := *decision
	decisionCopy.Attempts = attempts
	p.recordOutcome(ctx, req, key, &decisionCopy, lastUpstream, lastProto, start, finalUsage, lastErr, len(attempts) > 1)
	return lastErr
}

// TryPassthrough attempts a same-protocol fast-path passthrough directly to w.
// It returns handled=true when the passthrough path executed (whether it succeeded or failed
// after writing headers or exhausting candidates). It returns handled=false when the first
// eligible candidate cannot use passthrough (so the HTTP handler should fall back to Complete/Stream).
func (p *Pipeline) TryPassthrough(ctx context.Context, w http.ResponseWriter, req *types.Request, key types.GatewayKey) (handled bool, err error) {
	if p.passthrough == nil || req == nil || len(req.Raw) == 0 {
		return false, nil
	}

	start := p.now()
	decision, routeErr := p.router.Route(ctx, req, nil)
	if routeErr != nil || len(decision.Candidates) == 0 {
		return false, nil
	}

	snap := p.cfg.Snapshot()
	// Only use fast-path passthrough when every candidate in the route decision supports it,
	// so failing over to a cross-protocol or OAuth candidate falls back cleanly to Complete/Stream.
	for _, cand := range decision.Candidates {
		call, callErr := buildUpstreamCall(snap, cand, req)
		if callErr != nil || !p.passthrough.CanPassthrough(req, call) {
			return false, nil
		}
	}

	var (
		attempts     []types.Attempt
		lastErr      error
		lastUpstream string
		lastProto    types.Protocol
		finalUsage   types.Usage
	)

	for i, cand := range decision.Candidates {
		call, err := buildUpstreamCall(snap, cand, req)
		if err != nil {
			attempts = append(attempts, types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Error:      obs.RedactText(err.Error(), obs.MaxExcerptLen),
				Outcome:    types.OutcomeSkipped,
				At:         p.now().UnixMilli(),
			})
			lastErr = err
			continue
		}

		if !p.passthrough.CanPassthrough(req, call) {
			// If a failover candidate requires protocol conversion, bail out before writing
			// anything to w so the caller can run the full conversion pipeline if desired.
			if i == 0 {
				return false, nil
			}
			continue
		}

		lastUpstream = cand.UpstreamID
		lastProto = cand.Protocol

		attStart := p.now()
		res, ptErr := p.passthrough.Passthrough(ctx, w, call, req.Raw)
		attLatency := p.now().Sub(attStart).Milliseconds()
		usage := res.Usage.Normalized()

		if ptErr == nil {
			finalUsage = usage
			att := types.Attempt{
				RequestID:  req.ID,
				Target:     cand.Target,
				UpstreamID: cand.UpstreamID,
				AccountID:  cand.AccountID,
				Protocol:   cand.Protocol,
				Status:     res.Status,
				LatencyMs:  attLatency,
				Tokens:     finalUsage,
				Outcome:    types.OutcomeOK,
				At:         p.now().UnixMilli(),
			}
			attempts = append(attempts, att)
			p.router.Report(att)

			decisionCopy := *decision
			decisionCopy.Attempts = attempts
			p.recordOutcome(ctx, req, key, &decisionCopy, cand.UpstreamID, cand.Protocol, start, finalUsage, nil, len(attempts) > 1)
			return true, nil
		}

		retryable, status, outcome := classifyError(ptErr)
		att := types.Attempt{
			RequestID:  req.ID,
			Target:     cand.Target,
			UpstreamID: cand.UpstreamID,
			AccountID:  cand.AccountID,
			Protocol:   cand.Protocol,
			Status:     status,
			LatencyMs:  attLatency,
			Tokens:     usage,
			Error:      obs.RedactText(ptErr.Error(), obs.MaxExcerptLen),
			Outcome:    outcome,
			At:         p.now().UnixMilli(),
		}
		attempts = append(attempts, att)
		p.router.Report(att)
		lastErr = ptErr
		finalUsage = usage

		if res.HeaderWritten {
			decisionCopy := *decision
			decisionCopy.Attempts = attempts
			p.recordOutcome(ctx, req, key, &decisionCopy, cand.UpstreamID, cand.Protocol, start, finalUsage, ptErr, len(attempts) > 1)
			return true, ptErr
		}
		if !retryable || ctx.Err() != nil {
			break
		}
	}

	if lastErr == nil {
		lastErr = types.ErrNoRoute
	}
	decisionCopy := *decision
	decisionCopy.Attempts = attempts
	p.recordOutcome(ctx, req, key, &decisionCopy, lastUpstream, lastProto, start, finalUsage, lastErr, len(attempts) > 1)
	return true, lastErr
}

func (p *Pipeline) recordOutcome(
	ctx context.Context,
	req *types.Request,
	key types.GatewayKey,
	decision *types.RouteDecision,
	upstreamID string,
	outProto types.Protocol,
	start time.Time,
	usage types.Usage,
	err error,
	hadFailover bool,
) {
	nowTime := p.now()
	nowMs := nowTime.UnixMilli()
	latencyMs := nowTime.Sub(start).Milliseconds()
	usage = usage.Normalized()

	if p.stats != nil {
		p.stats.Record(types.StatSample{
			At:         nowMs,
			Model:      req.Model,
			UpstreamID: upstreamID,
			KeyID:      key.ID,
			LatencyMs:  latencyMs,
			Failed:     err != nil,
			Usage:      usage,
		})
	}

	if p.logs != nil {
		kind := types.LogRoute
		if hadFailover {
			kind = types.LogFailover
		}
		level := types.LogInfo
		msg := ""
		if err != nil {
			level = types.LogError
			msg = obs.RedactText(err.Error(), obs.MaxExcerptLen)
		} else if hadFailover {
			level = types.LogWarn
		}
		var tokensPtr *types.Usage
		if usage.Total > 0 || usage.Input > 0 || usage.Output > 0 {
			u := usage
			tokensPtr = &u
		}
		p.logs.Append(types.LogEntry{
			TS:          nowMs,
			Level:       level,
			Kind:        kind,
			RequestID:   req.ID,
			Model:       req.Model,
			InProtocol:  req.InProtocol,
			OutProtocol: outProto,
			Decision:    decision,
			LatencyMs:   latencyMs,
			Tokens:      tokensPtr,
			Message:     msg,
		})
	}

	if key.ID != "" && (usage.Total > 0 || err == nil) {
		p.accountTokens(ctx, key.ID, int64(usage.Total), nowTime)
	}
}

func (p *Pipeline) accountTokens(ctx context.Context, keyID string, totalTokens int64, now time.Time) {
	if p.accounter != nil {
		_ = p.accounter(ctx, keyID, totalTokens, now.UnixMilli())
		return
	}
	if p.cfg == nil {
		return
	}
	today := now.Format("2006-01-02")
	nowMs := now.UnixMilli()
	// Use a detached short context so client cancellation does not drop accounting.
	updateCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.cfg.Update(updateCtx, func(c *types.Config) error {
		for i := range c.GatewayKeys {
			k := &c.GatewayKeys[i]
			if k.ID != keyID {
				continue
			}
			if k.UsageDay != today {
				k.UsageDay = today
				k.UsedTokensToday = 0
			}
			k.UsedTokensToday += totalTokens
			k.LastUsedAt = nowMs
			return nil
		}
		return nil
	})
}

func buildUpstreamCall(snap *types.Config, cand types.Candidate, req *types.Request) (types.UpstreamCall, error) {
	if snap == nil {
		return types.UpstreamCall{}, fmt.Errorf("config snapshot is nil")
	}
	var found *types.Upstream
	for i := range snap.Upstreams {
		if snap.Upstreams[i].ID == cand.UpstreamID {
			u := snap.Upstreams[i].Clone()
			found = &u
			break
		}
	}
	if found == nil {
		return types.UpstreamCall{}, fmt.Errorf("upstream %q: %w", cand.UpstreamID, types.ErrNotFound)
	}

	var acc *types.Account
	if cand.AccountID != "" {
		for i := range found.Accounts {
			if found.Accounts[i].ID == cand.AccountID {
				a := found.Accounts[i].Clone()
				acc = &a
				break
			}
		}
		if acc == nil {
			return types.UpstreamCall{}, fmt.Errorf("account %q on upstream %q: %w", cand.AccountID, cand.UpstreamID, types.ErrNotFound)
		}
	}

	target, err := types.ParseTarget(cand.Target)
	if err != nil {
		target = types.Target{
			Kind:       types.TargetUpstream,
			UpstreamID: cand.UpstreamID,
			Model:      cand.Model,
		}
	}

	return types.UpstreamCall{
		Target:        target,
		Upstream:      *found,
		Account:       acc,
		Protocol:      cand.Protocol,
		Model:         cand.Model,
		Request:       req,
		ClientHeaders: req.ClientHeaders,
	}, nil
}

// isContentEvent says whether a streaming event carries real answer content (text, thinking, a
// tool call, or the stop marker). Stream start markers and usage deltas alone are not content, so a
// candidate that has only emitted those can still be failed over before the first content.
func isContentEvent(ev types.StreamEvent) bool {
	switch ev.Kind {
	case types.StreamText, types.StreamThinking, types.StreamToolUse, types.StreamStop:
		return true
	}
	return false
}

// firstTokenTimeout returns how long a streaming candidate may wait for its first content event
// before failing over (0 disables the timeout).
func (p *Pipeline) firstTokenTimeout(req *types.Request, decision *types.RouteDecision) time.Duration {
	if p.firstToken == nil {
		return 0
	}
	return p.firstToken(req, decision)
}

func classifyError(err error) (retryable bool, status int, outcome types.AttemptOutcome) {
	var ue *types.UpstreamError
	if errors.As(err, &ue) {
		if ue.Retryable() {
			if ue.Status == http.StatusTooManyRequests || ue.Status >= 500 || ue.Status == 0 {
				return true, ue.Status, types.OutcomeCooldown
			}
			return true, ue.Status, types.OutcomeFailover
		}
		return false, ue.Status, types.OutcomeFailover
	}
	// Transport / network error without HTTP status: treat as retryable cooldown.
	if errors.Is(err, context.Canceled) {
		return false, 0, types.OutcomeFailover
	}
	return true, 0, types.OutcomeCooldown
}

func mergeUsage(a, b types.Usage) types.Usage {
	if b.Input > 0 {
		a.Input = b.Input
	}
	if b.Output > 0 {
		a.Output = b.Output
	}
	if b.CacheRead > 0 {
		a.CacheRead = b.CacheRead
	}
	if b.CacheWrite > 0 {
		a.CacheWrite = b.CacheWrite
	}
	if b.Total > 0 {
		a.Total = b.Total
	}
	return a
}
