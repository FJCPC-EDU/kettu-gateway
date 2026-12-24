package auth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/config"
	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

var (
	// ErrForbidden indicates the authenticated gateway key is not permitted to use the requested model (HTTP 403).
	ErrForbidden = errors.New("model not allowed for gateway key")
	// ErrRateLimited is the base error for RPM or daily token limit exhaustion (HTTP 429).
	ErrRateLimited = errors.New("rate or quota limit exceeded")
	// ErrRPMLimitExceeded indicates the key's per-minute request limit was exceeded (HTTP 429).
	ErrRPMLimitExceeded = fmt.Errorf("rpm limit exceeded: %w", ErrRateLimited)
	// ErrDailyTokenLimitExceeded indicates the key's daily token limit was exceeded (HTTP 429).
	ErrDailyTokenLimitExceeded = fmt.Errorf("daily token limit exceeded: %w", ErrRateLimited)
)

// CreateKeyParams holds the inputs for creating a new gateway key (rpc-protocol.md §5.5).
type CreateKeyParams struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name"`
	AllowedModels   []string `json:"allowedModels"`
	RPMLimit        *int     `json:"rpmLimit,omitempty"`
	DailyTokenLimit *int64   `json:"dailyTokenLimit,omitempty"`
}

// UpdateKeyParams holds the inputs for updating an existing gateway key (rpc-protocol.md §5.6).
// Passing JSON null for rpmLimit or dailyTokenLimit (or setting ClearRPMLimit / ClearDailyTokenLimit
// in Go) removes the corresponding limit.
type UpdateKeyParams struct {
	ID                   string    `json:"id"`
	Name                 *string   `json:"name,omitempty"`
	Enabled              *bool     `json:"enabled,omitempty"`
	AllowedModels        *[]string `json:"allowedModels,omitempty"`
	RPMLimit             *int      `json:"rpmLimit,omitempty"`
	ClearRPMLimit        bool      `json:"-"`
	DailyTokenLimit      *int64    `json:"dailyTokenLimit,omitempty"`
	ClearDailyTokenLimit bool      `json:"-"`
}

// UnmarshalJSON distinguishes omitted limit fields from explicit JSON null so rpc-protocol.md §5.6
// ("rpmLimit / dailyTokenLimit 传 null 表示取消限制") works seamlessly.
func (p *UpdateKeyParams) UnmarshalJSON(data []byte) error {
	type plain UpdateKeyParams
	var parsed plain
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = UpdateKeyParams(parsed)
	if v, present := raw["rpmLimit"]; present && strings.TrimSpace(string(v)) == "null" {
		p.ClearRPMLimit = true
		p.RPMLimit = nil
	}
	if v, present := raw["dailyTokenLimit"]; present && strings.TrimSpace(string(v)) == "null" {
		p.ClearDailyTokenLimit = true
		p.DailyTokenLimit = nil
	}
	return nil
}

// CreateKey generates a new plaintext "sk-kmr-<32 base36 chars>" key, stores only its SHA-256 hash,
// prefix, and plainHint in store, and returns the plaintext once in CreateKeyResult.
func CreateKey(ctx context.Context, store types.ConfigStore, params CreateKeyParams) (types.CreateKeyResult, error) {
	if params.ID == types.InternalKeyID {
		return types.CreateKeyResult{}, fmt.Errorf("id %q is reserved: %w", types.InternalKeyID, types.ErrConflict)
	}

	plain, err := config.GeneratePlainKey()
	if err != nil {
		return types.CreateKeyResult{}, err
	}
	hash := types.HashGatewayKey(plain)
	prefix, hint := types.SplitGatewayKey(plain)

	var created types.GatewayKey
	err = store.Update(ctx, func(cfg *types.Config) error {
		keyID := params.ID
		if keyID == "" {
			var genErr error
			keyID, genErr = generateUniqueKeyID(cfg.GatewayKeys)
			if genErr != nil {
				return genErr
			}
		} else {
			for _, existing := range cfg.GatewayKeys {
				if existing.ID == keyID {
					return fmt.Errorf("gateway key %q already exists: %w", keyID, types.ErrConflict)
				}
			}
		}

		entry := types.GatewayKey{
			ID:              keyID,
			Name:            params.Name,
			Prefix:          prefix,
			KeyHash:         hash,
			PlainHint:       hint,
			Enabled:         true,
			AllowedModels:   append([]string{}, params.AllowedModels...),
			UsedTokensToday: 0,
		}
		if params.RPMLimit != nil {
			v := *params.RPMLimit
			entry.RPMLimit = &v
		}
		if params.DailyTokenLimit != nil {
			v := *params.DailyTokenLimit
			entry.DailyTokenLimit = &v
		}

		cfg.GatewayKeys = append(cfg.GatewayKeys, entry)
		created = entry.Clone()
		return nil
	})
	if err != nil {
		return types.CreateKeyResult{}, err
	}

	return types.CreateKeyResult{
		Key:        plain,
		GatewayKey: created,
	}, nil
}

// UpdateKey updates mutable metadata and limits on a gateway key. Modifying the built-in "internal"
// key is forbidden and returns types.ErrConflict.
func UpdateKey(ctx context.Context, store types.ConfigStore, params UpdateKeyParams) (types.GatewayKey, error) {
	if params.ID == "" {
		return types.GatewayKey{}, &types.ValidationError{
			Issues: []types.Issue{{Path: "id", Message: "must not be empty"}},
		}
	}
	if params.ID == types.InternalKeyID {
		return types.GatewayKey{}, fmt.Errorf("internal key cannot be modified: %w", types.ErrConflict)
	}

	var updated types.GatewayKey
	err := store.Update(ctx, func(cfg *types.Config) error {
		idx := -1
		for i := range cfg.GatewayKeys {
			if cfg.GatewayKeys[i].ID == params.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("gateway key %q: %w", params.ID, types.ErrNotFound)
		}

		k := &cfg.GatewayKeys[idx]
		if params.Name != nil {
			k.Name = *params.Name
		}
		if params.Enabled != nil {
			k.Enabled = *params.Enabled
		}
		if params.AllowedModels != nil {
			k.AllowedModels = append([]string{}, (*params.AllowedModels)...)
		}
		if params.ClearRPMLimit {
			k.RPMLimit = nil
		} else if params.RPMLimit != nil {
			v := *params.RPMLimit
			k.RPMLimit = &v
		}
		if params.ClearDailyTokenLimit {
			k.DailyTokenLimit = nil
		} else if params.DailyTokenLimit != nil {
			v := *params.DailyTokenLimit
			k.DailyTokenLimit = &v
		}

		updated = k.Clone()
		return nil
	})
	if err != nil {
		return types.GatewayKey{}, err
	}
	return updated, nil
}

// RevokeKey removes a gateway key from configuration. Revoking the built-in "internal" key returns
// types.ErrConflict; revoking an unknown key returns types.ErrNotFound.
func RevokeKey(ctx context.Context, store types.ConfigStore, id string) error {
	if id == types.InternalKeyID {
		return fmt.Errorf("internal key cannot be revoked: %w", types.ErrConflict)
	}
	return store.Update(ctx, func(cfg *types.Config) error {
		idx := -1
		for i := range cfg.GatewayKeys {
			if cfg.GatewayKeys[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("gateway key %q: %w", id, types.ErrNotFound)
		}
		cfg.GatewayKeys = append(cfg.GatewayKeys[:idx], cfg.GatewayKeys[idx+1:]...)
		return nil
	})
}

func generateUniqueKeyID(existing []types.GatewayKey) (string, error) {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	used := make(map[string]bool, len(existing)+1)
	used[types.InternalKeyID] = true
	for _, k := range existing {
		used[k.ID] = true
	}

	var buf [8]byte
	for attempt := 0; attempt < 32; attempt++ {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("crypto/rand failed: %w", err)
		}
		var b strings.Builder
		b.WriteString("key-")
		for _, v := range buf {
			b.WriteByte(alphabet[int(v)%len(alphabet)])
		}
		candidate := b.String()
		if !used[candidate] {
			return candidate, nil
		}
	}
	return "", errors.New("failed to generate unique gateway key id")
}
