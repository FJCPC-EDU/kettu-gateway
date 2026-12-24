package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const (
	configFileName      = "config.json"
	internalKeyFileName = "internal.key"
	internalKeyName     = "Kettu loopback"
)

var (
	_ types.ConfigStore      = (*Store)(nil)
	_ types.InternalKeyStore = (*Store)(nil)
	_ types.CredentialWriter = (*Store)(nil)
)

// Store manages <dataDir>/config.json and <dataDir>/internal.key with atomic writes, full schema
// validation, and immutable snapshot isolation for concurrent readers and writers.
type Store struct {
	dataDir string

	mu          sync.RWMutex
	cfg         *types.Config
	internalKey string
}

// NewStore constructs a configuration and internal-key store rooted at dataDir.
func NewStore(dataDir string) *Store {
	return &Store{dataDir: dataDir}
}

// DataDir returns the store's root directory.
func (s *Store) DataDir() string {
	return s.dataDir
}

// Load reads config.json and internal.key from dataDir, creating defaults if absent, reconciling
// the built-in "internal" GatewayKey entry, validating the result, and persisting any bootstrap
// changes atomically.
func (s *Store) Load(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(s.dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir %s: %w", s.dataDir, err)
	}

	plainKey, err := s.loadOrCreateInternalKeyLocked()
	if err != nil {
		return err
	}

	cfgPath := filepath.Join(s.dataDir, configFileName)
	var cfg types.Config
	needSave := false

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read %s: %w", cfgPath, err)
		}
		cfg = types.Config{
			Version: types.ConfigVersion,
			Server: types.ServerConfig{
				Port:        types.DefaultPort,
				LANEnabled:  false,
				CORSOrigins: []string{},
			},
		}
		needSave = true
	} else {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("parse %s: %w", cfgPath, err)
		}
	}

	cfg.Normalize()
	if ensureInternalGatewayKey(&cfg, plainKey) {
		needSave = true
	}
	cfg.Normalize()

	if err := Validate(&cfg); err != nil {
		return err
	}

	if needSave {
		encoded, err := marshalConfigJSON(&cfg)
		if err != nil {
			return fmt.Errorf("marshal %s: %w", cfgPath, err)
		}
		if err := atomicWriteFile(cfgPath, encoded, 0o600); err != nil {
			return err
		}
	}

	s.internalKey = plainKey
	s.cfg = cfg.Clone()
	return nil
}

// Snapshot returns an isolated deep copy of the current configuration.
// Safe to call concurrently; mutating the returned *types.Config does not affect the Store.
func (s *Store) Snapshot() *types.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cfg == nil {
		cfg := &types.Config{}
		cfg.Normalize()
		return cfg
	}
	return s.cfg.Clone()
}

// Update edits a cloned copy of the current configuration via change, reconciles the built-in
// internal key, validates the new configuration, atomically writes it to disk, and swaps the
// active snapshot. On any error from change, validation, or disk I/O, nothing in memory changes.
func (s *Store) Update(ctx context.Context, change func(*types.Config) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if change == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cfg == nil {
		return errors.New("config store not loaded")
	}

	draft := s.cfg.Clone()
	if err := change(draft); err != nil {
		return err
	}

	draft.Normalize()

	// Verify the caller did not delete or corrupt the built-in internal key if one was established.
	if s.internalKey != "" {
		if err := checkInternalKeyIntegrity(draft, s.internalKey); err != nil {
			return err
		}
	}

	if err := Validate(draft); err != nil {
		return err
	}

	encoded, err := marshalConfigJSON(draft)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	cfgPath := filepath.Join(s.dataDir, configFileName)
	if err := atomicWriteFile(cfgPath, encoded, 0o600); err != nil {
		return err
	}

	s.cfg = draft.Clone()
	return nil
}

// InternalKey returns the plaintext of the built-in "internal" gateway key, creating it on disk
// and reconciling config.json if it has not been initialized yet.
func (s *Store) InternalKey(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	s.mu.RLock()
	if s.internalKey != "" {
		key := s.internalKey
		s.mu.RUnlock()
		return key, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.internalKey != "" {
		return s.internalKey, nil
	}

	key, err := s.loadOrCreateInternalKeyLocked()
	if err != nil {
		return "", err
	}
	s.internalKey = key

	if s.cfg != nil {
		draft := s.cfg.Clone()
		if ensureInternalGatewayKey(draft, key) {
			draft.Normalize()
			if encoded, err := marshalConfigJSON(draft); err == nil {
				_ = atomicWriteFile(filepath.Join(s.dataDir, configFileName), encoded, 0o600)
			}
			s.cfg = draft
		}
	}
	return s.internalKey, nil
}

// SaveUpstream creates or replaces an upstream by ID, merging redacted credentials according to
// rpc-protocol.md §3.2. Returns the redacted stored upstream and whether it was newly created.
func (s *Store) SaveUpstream(ctx context.Context, upstream types.Upstream) (types.SaveUpstreamResult, error) {
	var res types.SaveUpstreamResult
	err := s.Update(ctx, func(cfg *types.Config) error {
		// Check ID conflict against existing route groups (rpc-protocol.md §3.2: -32001 on conflict).
		for _, g := range cfg.Groups {
			if g.ID == upstream.ID {
				return &ConflictError{
					Message: fmt.Sprintf("upstream id %q conflicts with existing group", upstream.ID),
				}
			}
		}

		merged := upstream.Clone()
		idx := -1
		for i := range cfg.Upstreams {
			if cfg.Upstreams[i].ID == merged.ID {
				idx = i
				break
			}
		}

		if idx >= 0 {
			old := cfg.Upstreams[idx]
			merged = mergeUpstreamCredentials(old, merged)
			cfg.Upstreams[idx] = merged
			res.Created = false
		} else {
			merged = stripRedactedPlaceholdersOnNew(merged)
			cfg.Upstreams = append(cfg.Upstreams, merged)
			res.Created = true
		}
		return nil
	})
	if err != nil {
		return types.SaveUpstreamResult{}, err
	}

	snap := s.Snapshot()
	for _, u := range snap.Upstreams {
		if u.ID == upstream.ID {
			res.Upstream = u.Redacted()
			break
		}
	}
	return res, nil
}

// DeleteUpstream deletes an upstream by ID. Returns types.ErrNotFound if it does not exist, or
// *ConflictError (wrapping types.ErrConflict) with ReferencedBy if any route group member or rule
// still references it.
func (s *Store) DeleteUpstream(ctx context.Context, id string) error {
	return s.Update(ctx, func(cfg *types.Config) error {
		idx := -1
		for i := range cfg.Upstreams {
			if cfg.Upstreams[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("upstream %q: %w", id, types.ErrNotFound)
		}

		var refs []string
		for _, g := range cfg.Groups {
			if groupReferencesUpstream(&g, id) {
				refs = append(refs, g.ID)
			}
		}
		if len(refs) > 0 {
			return &ConflictError{
				Message:      fmt.Sprintf("upstream %q is still referenced by groups: %s", id, strings.Join(refs, ", ")),
				ReferencedBy: refs,
			}
		}

		cfg.Upstreams = append(cfg.Upstreams[:idx], cfg.Upstreams[idx+1:]...)
		return nil
	})
}

// SaveGroup creates or replaces a route group by ID, applying defaults and validating all target
// references, cycle freedom, and nesting depth <= MaxGroupDepth.
func (s *Store) SaveGroup(ctx context.Context, group types.RouteGroup) (types.SaveGroupResult, error) {
	var res types.SaveGroupResult
	err := s.Update(ctx, func(cfg *types.Config) error {
		for _, u := range cfg.Upstreams {
			if u.ID == group.ID {
				return &ConflictError{
					Message: fmt.Sprintf("group id %q conflicts with existing upstream", group.ID),
				}
			}
		}

		cloned := group.Clone()
		idx := -1
		for i := range cfg.Groups {
			if cfg.Groups[i].ID == cloned.ID {
				idx = i
				break
			}
		}
		if idx >= 0 {
			cfg.Groups[idx] = cloned
			res.Created = false
		} else {
			cfg.Groups = append(cfg.Groups, cloned)
			res.Created = true
		}
		return nil
	})
	if err != nil {
		return types.SaveGroupResult{}, err
	}

	snap := s.Snapshot()
	for _, g := range snap.Groups {
		if g.ID == group.ID {
			res.Group = g
			break
		}
	}
	return res, nil
}

// DeleteGroup deletes a route group by ID. Returns types.ErrNotFound if it does not exist, or
// *ConflictError (wrapping types.ErrConflict) with ReferencedBy if another group still references it.
func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	return s.Update(ctx, func(cfg *types.Config) error {
		idx := -1
		for i := range cfg.Groups {
			if cfg.Groups[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("group %q: %w", id, types.ErrNotFound)
		}

		targetRef := types.GroupTargetPrefix + id
		var refs []string
		for _, g := range cfg.Groups {
			if g.ID == id {
				continue
			}
			if groupReferencesTarget(&g, targetRef) {
				refs = append(refs, g.ID)
			}
		}
		if len(refs) > 0 {
			return &ConflictError{
				Message:      fmt.Sprintf("group %q is still referenced by groups: %s", id, strings.Join(refs, ", ")),
				ReferencedBy: refs,
			}
		}

		cfg.Groups = append(cfg.Groups[:idx], cfg.Groups[idx+1:]...)
		return nil
	})
}

// WriteCredential updates an account's TokenData and ExpiresAt atomically and returns the updated
// Account. Implements types.CredentialWriter.
func (s *Store) WriteCredential(ctx context.Context, upstreamID, accountID string, token types.TokenData, expiresAt int64) (types.Account, error) {
	var updated types.Account
	err := s.Update(ctx, func(cfg *types.Config) error {
		uIdx := -1
		for i := range cfg.Upstreams {
			if cfg.Upstreams[i].ID == upstreamID {
				uIdx = i
				break
			}
		}
		if uIdx < 0 {
			return fmt.Errorf("upstream %q: %w", upstreamID, types.ErrNotFound)
		}

		u := &cfg.Upstreams[uIdx]
		aIdx := -1
		for j := range u.Accounts {
			if u.Accounts[j].ID == accountID {
				aIdx = j
				break
			}
		}
		if aIdx < 0 {
			return fmt.Errorf("account %q in upstream %q: %w", accountID, upstreamID, types.ErrNotFound)
		}

		acc := &u.Accounts[aIdx]
		newToken := token.Clone()
		// Preserve Extra fields from previous TokenData if the caller didn't populate them.
		if len(acc.TokenData.Extra) > 0 {
			if newToken.Extra == nil {
				newToken.Extra = make(map[string]json.RawMessage, len(acc.TokenData.Extra))
			}
			for k, v := range acc.TokenData.Extra {
				if _, exists := newToken.Extra[k]; !exists {
					newToken.Extra[k] = append(json.RawMessage(nil), v...)
				}
			}
		}
		acc.TokenData = newToken
		acc.ExpiresAt = expiresAt
		updated = acc.Clone()
		return nil
	})
	if err != nil {
		return types.Account{}, err
	}
	return updated, nil
}

func (s *Store) loadOrCreateInternalKeyLocked() (string, error) {
	keyPath := filepath.Join(s.dataDir, internalKeyFileName)
	raw, err := os.ReadFile(keyPath)
	if err == nil {
		candidate := strings.TrimSpace(string(raw))
		if validPlainGatewayKey(candidate) {
			return candidate, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", keyPath, err)
	}

	plain, err := GeneratePlainKey()
	if err != nil {
		return "", err
	}
	if err := atomicWriteFile(keyPath, append([]byte(plain), byte(10)), 0o600); err != nil {
		return "", err
	}
	return plain, nil
}

// ensureInternalGatewayKey ensures cfg.GatewayKeys contains the built-in internal key matching
// plainKey. Returns true if cfg was modified.
func ensureInternalGatewayKey(cfg *types.Config, plainKey string) bool {
	hash := types.HashGatewayKey(plainKey)
	prefix, hint := types.SplitGatewayKey(plainKey)
	changed := false

	for i := range cfg.GatewayKeys {
		k := &cfg.GatewayKeys[i]
		if k.ID != types.InternalKeyID {
			continue
		}
		if k.Name == "" {
			k.Name = internalKeyName
			changed = true
		}
		if !k.Enabled {
			k.Enabled = true
			changed = true
		}
		if k.KeyHash != hash || k.Prefix != prefix || k.PlainHint != hint {
			k.KeyHash = hash
			k.Prefix = prefix
			k.PlainHint = hint
			changed = true
		}
		if !containsWildcard(k.AllowedModels) {
			k.AllowedModels = []string{"*"}
			changed = true
		}
		if k.RPMLimit != nil {
			k.RPMLimit = nil
			changed = true
		}
		if k.DailyTokenLimit != nil {
			k.DailyTokenLimit = nil
			changed = true
		}
		return changed
	}

	entry := types.GatewayKey{
		ID:              types.InternalKeyID,
		Name:            internalKeyName,
		Prefix:          prefix,
		KeyHash:         hash,
		PlainHint:       hint,
		Enabled:         true,
		AllowedModels:   []string{"*"},
		UsedTokensToday: 0,
	}
	cfg.GatewayKeys = append([]types.GatewayKey{entry}, cfg.GatewayKeys...)
	return true
}

func checkInternalKeyIntegrity(cfg *types.Config, plainKey string) error {
	hash := types.HashGatewayKey(plainKey)
	prefix, hint := types.SplitGatewayKey(plainKey)
	for i := range cfg.GatewayKeys {
		k := &cfg.GatewayKeys[i]
		if k.ID != types.InternalKeyID {
			continue
		}
		if !k.Enabled {
			return &ConflictError{Message: "internal gateway key cannot be disabled"}
		}
		if k.KeyHash != hash || k.Prefix != prefix || k.PlainHint != hint {
			return &ConflictError{Message: "internal gateway key secret fields cannot be modified"}
		}
		if !containsWildcard(k.AllowedModels) {
			return &ConflictError{Message: `internal gateway key must allow "*"`}
		}
		if k.RPMLimit != nil || k.DailyTokenLimit != nil {
			return &ConflictError{Message: "internal gateway key cannot have rate or token limits"}
		}
		return nil
	}
	return &ConflictError{Message: "internal gateway key cannot be removed"}
}

func containsWildcard(models []string) bool {
	for _, m := range models {
		if m == "*" {
			return true
		}
	}
	return false
}

// mergeUpstreamCredentials implements rpc-protocol.md §3.2:
//   - apiKey == "***" keeps old.APIKey; apiKey == "" clears it.
//   - For matching account IDs:
//     - If incoming TokenData is completely zero, keep old.TokenData in full.
//     - For accessToken / refreshToken / idToken / copilotToken: if "***" (or empty while the rest
//       of TokenData came from a redacted round-trip where missing fields deserialize as ""),
//       follow §3.2 & user spec: "***" keeps old, empty keeps old when omitted/redacted unless
//       explicitly cleared; specifically we distinguish via MergeAccountTokenData rules below.
//     - Always preserve old.TokenData.Extra keys not overwritten by incoming Extra.
func mergeUpstreamCredentials(old, incoming types.Upstream) types.Upstream {
	out := incoming.Clone()
	if out.APIKey == types.Redacted {
		out.APIKey = old.APIKey
	}

	oldAccounts := make(map[string]types.Account, len(old.Accounts))
	for _, acc := range old.Accounts {
		oldAccounts[acc.ID] = acc
	}

	for i := range out.Accounts {
		acc := &out.Accounts[i]
		prev, exists := oldAccounts[acc.ID]
		if !exists {
			acc.TokenData = stripRedactedTokens(acc.TokenData)
			continue
		}
		acc.TokenData = mergeTokenData(prev.TokenData, acc.TokenData)
	}
	return out
}

func isTokenDataZero(td types.TokenData) bool {
	return td.AccessToken == "" &&
		td.RefreshToken == "" &&
		td.IDToken == "" &&
		td.TokenType == "" &&
		td.Scope == "" &&
		td.AccountID == "" &&
		td.ProjectID == "" &&
		td.CopilotToken == "" &&
		td.CopilotExpiresAt == 0 &&
		td.Source == "" &&
		len(td.Extra) == 0
}

// mergeTokenData merges prev and next TokenData for an existing account.
// Note that in Go struct types.TokenData, an omitted JSON property and `""` both unmarshal to `""`.
// Per task specification:
// "当账号 tokenData 中的 accessToken / refreshToken / idToken / copilotToken == "***" 或为空且旧值存在时按 §3.2 合并，并保留旧 TokenData.Extra"
func mergeTokenData(prev, next types.TokenData) types.TokenData {
	if isTokenDataZero(next) {
		return prev.Clone()
	}

	out := next.Clone()
	out.AccessToken = mergeSecretField(prev.AccessToken, out.AccessToken)
	out.RefreshToken = mergeSecretField(prev.RefreshToken, out.RefreshToken)
	out.IDToken = mergeSecretField(prev.IDToken, out.IDToken)
	out.CopilotToken = mergeSecretField(prev.CopilotToken, out.CopilotToken)

	if len(prev.Extra) > 0 {
		if out.Extra == nil {
			out.Extra = make(map[string]json.RawMessage, len(prev.Extra))
		}
		for k, v := range prev.Extra {
			if _, ok := out.Extra[k]; !ok {
				out.Extra[k] = append(json.RawMessage(nil), v...)
			}
		}
	}
	return out
}

func mergeSecretField(oldVal, newVal string) string {
	if newVal == types.Redacted || newVal == "" {
		return oldVal
	}
	return newVal
}

func stripRedactedPlaceholdersOnNew(u types.Upstream) types.Upstream {
	out := u.Clone()
	if out.APIKey == types.Redacted {
		out.APIKey = ""
	}
	for i := range out.Accounts {
		out.Accounts[i].TokenData = stripRedactedTokens(out.Accounts[i].TokenData)
	}
	return out
}

func stripRedactedTokens(td types.TokenData) types.TokenData {
	out := td.Clone()
	if out.AccessToken == types.Redacted {
		out.AccessToken = ""
	}
	if out.RefreshToken == types.Redacted {
		out.RefreshToken = ""
	}
	if out.IDToken == types.Redacted {
		out.IDToken = ""
	}
	if out.CopilotToken == types.Redacted {
		out.CopilotToken = ""
	}
	return out
}

func groupReferencesUpstream(g *types.RouteGroup, upstreamID string) bool {
	prefix := upstreamID + "/"
	for _, m := range g.Members {
		if strings.HasPrefix(m.Target, prefix) {
			return true
		}
	}
	for _, r := range g.Rules {
		if strings.HasPrefix(r.Target, prefix) {
			return true
		}
	}
	return false
}

func groupReferencesTarget(g *types.RouteGroup, target string) bool {
	for _, m := range g.Members {
		if m.Target == target {
			return true
		}
	}
	for _, r := range g.Rules {
		if r.Target == target {
			return true
		}
	}
	return false
}
