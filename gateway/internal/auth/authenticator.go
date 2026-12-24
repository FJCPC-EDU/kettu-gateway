package auth

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const rpmWindow = time.Minute

// Authenticator validates client gateway keys from HTTP headers, checks model whitelists, enforces
// in-memory sliding-window RPM limits and daily token quotas, and records daily token usage.
type Authenticator struct {
	store types.ConfigStore

	mu      sync.Mutex
	nowFn   func() time.Time
	windows map[string][]time.Time // keyID -> request timestamps within the last minute
}

// NewAuthenticator creates an Authenticator backed by store.
func NewAuthenticator(store types.ConfigStore) *Authenticator {
	return &Authenticator{
		store:   store,
		nowFn:   time.Now,
		windows: make(map[string][]time.Time),
	}
}

// SetClock overrides the time source (primarily for deterministic testing).
func (a *Authenticator) SetClock(nowFn func() time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if nowFn == nil {
		a.nowFn = time.Now
	} else {
		a.nowFn = nowFn
	}
}

func (a *Authenticator) now() time.Time {
	a.mu.Lock()
	fn := a.nowFn
	a.mu.Unlock()
	return fn()
}

// ExtractKey extracts a plaintext gateway key from supported HTTP headers:
//   - Authorization: Bearer <key>
//   - x-api-key: <key>
//   - x-goog-api-key: <key>
func ExtractKey(headers http.Header) string {
	if headers == nil {
		return ""
	}
	if authHeader := strings.TrimSpace(headers.Get("Authorization")); authHeader != "" {
		const bearer = "bearer "
		if len(authHeader) > len(bearer) && strings.EqualFold(authHeader[:len(bearer)], bearer) {
			if tok := strings.TrimSpace(authHeader[len(bearer):]); tok != "" {
				return tok
			}
		}
	}
	if apiKey := strings.TrimSpace(headers.Get("X-Api-Key")); apiKey != "" {
		return apiKey
	}
	if googKey := strings.TrimSpace(headers.Get("X-Goog-Api-Key")); googKey != "" {
		return googKey
	}
	return ""
}

// Authenticate extracts and verifies the gateway key from headers using constant-time SHA-256 hash
// comparison. Returns types.ErrUnauthorized if missing, unknown, or disabled.
func (a *Authenticator) Authenticate(headers http.Header) (types.GatewayKey, error) {
	plain := ExtractKey(headers)
	if plain == "" {
		return types.GatewayKey{}, types.ErrUnauthorized
	}
	return a.AuthenticatePlain(plain)
}

// AuthenticateRequest is a convenience wrapper around Authenticate(r.Header).
func (a *Authenticator) AuthenticateRequest(r *http.Request) (types.GatewayKey, error) {
	if r == nil {
		return types.GatewayKey{}, types.ErrUnauthorized
	}
	return a.Authenticate(r.Header)
}

// AuthenticatePlain verifies a raw plaintext gateway key against the current ConfigStore snapshot.
func (a *Authenticator) AuthenticatePlain(plain string) (types.GatewayKey, error) {
	if plain == "" {
		return types.GatewayKey{}, types.ErrUnauthorized
	}
	hashBytes := []byte(types.HashGatewayKey(plain))
	snap := a.store.Snapshot()

	var matched *types.GatewayKey
	for i := range snap.GatewayKeys {
		k := &snap.GatewayKeys[i]
		candidateBytes := []byte(k.KeyHash)
		if subtle.ConstantTimeCompare(candidateBytes, hashBytes) == 1 && matched == nil {
			copied := k.Clone()
			matched = &copied
		}
	}

	if matched == nil || !matched.Enabled {
		return types.GatewayKey{}, types.ErrUnauthorized
	}

	today := a.now().Local().Format("2006-01-02")
	if matched.UsageDay != today {
		matched.UsageDay = today
		matched.UsedTokensToday = 0
	}
	return *matched, nil
}

// AllowsModel reports whether key is allowed to access requestedModel.
// An AllowedModels list containing "*" allows everything; otherwise requestedModel (or its bare
// "auto/<model>" canonical target) must match an entry in AllowedModels.
func AllowsModel(key types.GatewayKey, requestedModel string) bool {
	if key.ID == types.InternalKeyID {
		return true
	}
	req := strings.TrimSpace(requestedModel)
	if req == "" {
		return false
	}
	var bareAuto string
	if !strings.Contains(req, "/") {
		bareAuto = types.AutoTargetPrefix + req
	}
	for _, allowed := range key.AllowedModels {
		if allowed == "*" || allowed == req || (bareAuto != "" && allowed == bareAuto) {
			return true
		}
	}
	return false
}

// AllowsModel delegates to the package-level AllowsModel helper.
func (a *Authenticator) AllowsModel(key types.GatewayKey, requestedModel string) bool {
	return AllowsModel(key, requestedModel)
}

// CheckLimits enforces the daily token limit and consumes one slot in the 60-second sliding-window
// RPM limiter for key. The built-in "internal" key is always exempt from limits.
func (a *Authenticator) CheckLimits(key types.GatewayKey) error {
	if key.ID == types.InternalKeyID {
		return nil
	}

	a.mu.Lock()
	now := a.nowFn()
	a.mu.Unlock()

	today := now.Local().Format("2006-01-02")

	// Refresh usage figures from the latest store snapshot if available.
	snap := a.store.Snapshot()
	for i := range snap.GatewayKeys {
		if snap.GatewayKeys[i].ID == key.ID {
			key = snap.GatewayKeys[i]
			break
		}
	}

	if key.DailyTokenLimit != nil && *key.DailyTokenLimit > 0 {
		used := key.UsedTokensToday
		if key.UsageDay != today {
			used = 0
		}
		if used >= *key.DailyTokenLimit {
			return ErrDailyTokenLimitExceeded
		}
	}

	if key.RPMLimit != nil && *key.RPMLimit > 0 {
		limit := *key.RPMLimit
		a.mu.Lock()
		cutoff := now.Add(-rpmWindow)
		history := a.windows[key.ID]
		keep := history[:0]
		for _, ts := range history {
			if ts.After(cutoff) {
				keep = append(keep, ts)
			}
		}
		if len(keep) >= limit {
			a.windows[key.ID] = keep
			a.mu.Unlock()
			return ErrRPMLimitExceeded
		}
		a.windows[key.ID] = append(keep, now)
		a.mu.Unlock()
	}

	return nil
}

// Authorize performs header authentication, model whitelist verification, and rate/quota checks in
// one step. Errors map cleanly to 401 (types.ErrUnauthorized), 403 (ErrForbidden), and 429
// (ErrRateLimited / ErrRPMLimitExceeded / ErrDailyTokenLimitExceeded).
func (a *Authenticator) Authorize(headers http.Header, requestedModel string) (types.GatewayKey, error) {
	key, err := a.Authenticate(headers)
	if err != nil {
		return types.GatewayKey{}, err
	}
	if !AllowsModel(key, requestedModel) {
		return types.GatewayKey{}, ErrForbidden
	}
	if err := a.CheckLimits(key); err != nil {
		return types.GatewayKey{}, err
	}
	return key, nil
}

// RecordTokens adds tokens to keyID's daily counter, automatically resetting UsedTokensToday to 0
// when the local calendar date (YYYY-MM-DD) rolls over, and updates LastUsedAt.
func (a *Authenticator) RecordTokens(ctx context.Context, keyID string, tokens int64) error {
	if tokens < 0 {
		tokens = 0
	}
	now := a.now().Local()
	today := now.Format("2006-01-02")
	nowMs := now.UnixMilli()

	return a.store.Update(ctx, func(cfg *types.Config) error {
		idx := -1
		for i := range cfg.GatewayKeys {
			if cfg.GatewayKeys[i].ID == keyID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("gateway key %q: %w", keyID, types.ErrNotFound)
		}

		k := &cfg.GatewayKeys[idx]
		if k.UsageDay != today {
			k.UsageDay = today
			k.UsedTokensToday = 0
		}
		k.UsedTokensToday += tokens
		k.LastUsedAt = nowMs
		return nil
	})
}
