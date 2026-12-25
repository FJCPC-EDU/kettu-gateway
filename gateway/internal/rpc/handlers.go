package rpc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/obs"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/proxy"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/upstream"
)

var (
	idPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	keyAlphabet     = "0123456789abcdefghijklmnopqrstuvwxyz"
	exportProtocols = []types.Protocol{
		types.ProtocolAnthropic,
		types.ProtocolChat,
		types.ProtocolResponses,
		types.ProtocolGemini,
	}
)

// --- §2 System & Status ---

func (s *Server) handleGatewayStatus(_ context.Context) (types.GatewayState, error) {
	if s.deps.Server == nil {
		return types.GatewayState{}, errors.New("server control not configured")
	}
	return s.deps.Server.Status(), nil
}

func (s *Server) handleGatewayUpdateServer(ctx context.Context, raw json.RawMessage) (types.GatewayState, error) {
	if s.deps.Server == nil {
		return types.GatewayState{}, errors.New("server control not configured")
	}
	var params types.UpdateServerParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return types.GatewayState{}, invalidParams("params", "invalid updateServer params: "+err.Error())
	}
	state, err := s.deps.Server.UpdateServer(ctx, params)
	if err != nil {
		if errors.Is(err, types.ErrConflict) {
			return types.GatewayState{}, &rpcCodedError{
				code:    types.CodeConflict,
				message: err.Error(),
				data:    map[string]any{"reason": "port_busy"},
			}
		}
		return types.GatewayState{}, err
	}
	return state, nil
}

// --- §3 Upstreams & Models ---

func (s *Server) handleUpstreamsList(_ context.Context) (types.UpstreamListResult, error) {
	if s.deps.Config == nil {
		return types.UpstreamListResult{}, errors.New("config store not configured")
	}
	snap := s.deps.Config.Snapshot()
	out := make([]types.Upstream, len(snap.Upstreams))
	for i, u := range snap.Upstreams {
		out[i] = u.Redacted()
	}
	return types.UpstreamListResult{Upstreams: out}, nil
}

func (s *Server) handleUpstreamsSave(ctx context.Context, raw json.RawMessage) (types.SaveUpstreamResult, error) {
	if s.deps.Config == nil {
		return types.SaveUpstreamResult{}, errors.New("config store not configured")
	}

	// Inspect raw JSON to distinguish omitted fields from empty strings ("") for credential merge.
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return types.SaveUpstreamResult{}, invalidParams("params", "invalid upstream payload: "+err.Error())
	}
	var incoming types.Upstream
	if err := json.Unmarshal(raw, &incoming); err != nil {
		return types.SaveUpstreamResult{}, invalidParams("params", "invalid upstream payload: "+err.Error())
	}

	if issues := validateUpstreamBasic(incoming); len(issues) > 0 {
		return types.SaveUpstreamResult{}, &types.ValidationError{Issues: issues}
	}

	// Parse raw accounts for per-field presence detection on tokenData.
	rawAccountsByID := parseRawAccountTokenMaps(rawMap["accounts"])
	_, apiKeyPresent := rawMap["apiKey"]

	var (
		saved   types.Upstream
		created bool
	)

	err := s.deps.Config.Update(ctx, func(c *types.Config) error {
		// Reject ID collision with an existing route group.
		for _, g := range c.Groups {
			if g.ID == incoming.ID {
				return &rpcCodedError{
					code:    types.CodeConflict,
					message: fmt.Sprintf("upstream id %q conflicts with an existing route group", incoming.ID),
					data:    map[string]any{"id": incoming.ID},
				}
			}
		}

		idx := -1
		for i := range c.Upstreams {
			if c.Upstreams[i].ID == incoming.ID {
				idx = i
				break
			}
		}

		merged := incoming.Clone()
		if idx >= 0 {
			existing := c.Upstreams[idx]
			mergeUpstreamCredentials(&merged, existing, apiKeyPresent, rawAccountsByID)
			c.Upstreams[idx] = merged
			created = false
		} else {
			// New upstream: strip "***" placeholders if someone sent them.
			if merged.APIKey == types.Redacted {
				merged.APIKey = ""
			}
			for i := range merged.Accounts {
				stripRedactedTokens(&merged.Accounts[i].TokenData)
			}
			c.Upstreams = append(c.Upstreams, merged)
			created = true
		}

		c.Normalize()
		for _, u := range c.Upstreams {
			if u.ID == incoming.ID {
				saved = u.Redacted()
				break
			}
		}
		return nil
	})
	if err != nil {
		return types.SaveUpstreamResult{}, err
	}

	s.emitGatewayState()
	return types.SaveUpstreamResult{
		Upstream: saved,
		Created:  created,
	}, nil
}

func (s *Server) handleUpstreamsDelete(ctx context.Context, raw json.RawMessage) (types.DeletedResult, error) {
	if s.deps.Config == nil {
		return types.DeletedResult{}, errors.New("config store not configured")
	}
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return types.DeletedResult{}, invalidParams("id", "upstream id is required")
	}

	err := s.deps.Config.Update(ctx, func(c *types.Config) error {
		idx := -1
		for i := range c.Upstreams {
			if c.Upstreams[i].ID == params.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("upstream %q: %w", params.ID, types.ErrNotFound)
		}

		var referencedBy []string
		for _, g := range c.Groups {
			if groupReferencesUpstream(g, params.ID) {
				referencedBy = append(referencedBy, g.ID)
			}
		}
		if len(referencedBy) > 0 {
			return &rpcCodedError{
				code:    types.CodeConflict,
				message: fmt.Sprintf("upstream %q is still referenced by route groups", params.ID),
				data:    map[string]any{"referencedBy": referencedBy},
			}
		}

		c.Upstreams = append(c.Upstreams[:idx], c.Upstreams[idx+1:]...)
		return nil
	})
	if err != nil {
		return types.DeletedResult{}, err
	}

	s.emitGatewayState()
	return types.DeletedResult{Deleted: true}, nil
}

func (s *Server) handleUpstreamsTest(ctx context.Context, raw json.RawMessage) (types.UpstreamTestResult, error) {
	if s.deps.Config == nil {
		return types.UpstreamTestResult{}, errors.New("config store not configured")
	}
	var params struct {
		ID        string `json:"id"`
		AccountID string `json:"accountId,omitempty"`
		Model     string `json:"model,omitempty"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return types.UpstreamTestResult{}, invalidParams("id", "upstream id is required")
	}

	snap := s.deps.Config.Snapshot()
	u, ok := findUpstream(snap, params.ID)
	if !ok {
		return types.UpstreamTestResult{}, fmt.Errorf("upstream %q: %w", params.ID, types.ErrNotFound)
	}

	acc, err := selectUpstreamAccount(u, params.AccountID)
	if err != nil {
		return types.UpstreamTestResult{
			OK:     false,
			Status: 0,
			Detail: obs.RedactText(err.Error(), obs.MaxExcerptLen),
		}, nil
	}

	modelID := params.Model
	if modelID == "" && len(u.Models) > 0 {
		modelID = u.Models[0].ID
	}
	if modelID == "" {
		return types.UpstreamTestResult{
			OK:        false,
			AccountID: accountID(acc),
			Status:    0,
			Detail:    "no model configured for upstream",
		}, nil
	}

	adapter, err := s.deps.Adapters.For(u)
	if err != nil {
		return types.UpstreamTestResult{
			OK:        false,
			AccountID: accountID(acc),
			Model:     modelID,
			Status:    0,
			Detail:    obs.RedactText(err.Error(), obs.MaxExcerptLen),
		}, nil
	}

	protos := adapter.Protocols(u)
	if len(protos) == 0 {
		return types.UpstreamTestResult{
			OK:        false,
			AccountID: accountID(acc),
			Model:     modelID,
			Status:    0,
			Detail:    "no protocol endpoint configured for upstream",
		}, nil
	}
	proto := protos[0].Protocol

	testReq := &types.Request{
		ID:         "test-" + u.ID,
		Model:      modelID,
		InProtocol: proto,
		MaxTokens:  16,
		Messages: []types.Message{
			{
				Role:  types.RoleUser,
				Parts: []types.Part{{Kind: types.PartText, Text: "ping"}},
			},
		},
	}

	start := time.Now()
	_, callErr := adapter.Send(ctx, types.UpstreamCall{
		Target:   types.Target{Kind: types.TargetUpstream, UpstreamID: u.ID, Model: modelID},
		Upstream: u,
		Account:  acc,
		Protocol: proto,
		Model:    modelID,
		Request:  testReq,
	})
	latencyMs := time.Since(start).Milliseconds()

	if callErr != nil {
		status := 0
		var ue *types.UpstreamError
		if errors.As(callErr, &ue) {
			status = ue.Status
		}
		return types.UpstreamTestResult{
			OK:        false,
			LatencyMs: latencyMs,
			Protocol:  proto,
			AccountID: accountID(acc),
			Model:     modelID,
			Status:    status,
			Detail:    obs.RedactText(callErr.Error(), obs.MaxExcerptLen),
		}, nil
	}

	return types.UpstreamTestResult{
		OK:        true,
		LatencyMs: latencyMs,
		Protocol:  proto,
		AccountID: accountID(acc),
		Model:     modelID,
		Status:    http.StatusOK,
		Detail:    "ok",
	}, nil
}

func (s *Server) handleUpstreamsFetchModels(ctx context.Context, raw json.RawMessage) (types.FetchModelsResult, error) {
	if s.deps.Config == nil {
		return types.FetchModelsResult{}, errors.New("config store not configured")
	}
	var params struct {
		ID        string `json:"id"`
		AccountID string `json:"accountId,omitempty"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return types.FetchModelsResult{}, invalidParams("id", "upstream id is required")
	}

	snap := s.deps.Config.Snapshot()
	u, ok := findUpstream(snap, params.ID)
	if !ok {
		return types.FetchModelsResult{}, fmt.Errorf("upstream %q: %w", params.ID, types.ErrNotFound)
	}

	acc, err := selectUpstreamAccount(u, params.AccountID)
	if err != nil {
		return types.FetchModelsResult{}, &types.UpstreamError{
			UpstreamID: u.ID,
			Status:     0,
			Body:       obs.RedactText(err.Error(), obs.MaxExcerptLen),
		}
	}

	adapter, err := s.deps.Adapters.For(u)
	if err != nil {
		return types.FetchModelsResult{}, err
	}

	models, err := adapter.FetchModels(ctx, u, acc)
	if err != nil {
		var ue *types.UpstreamError
		if errors.As(err, &ue) {
			return types.FetchModelsResult{}, ue
		}
		return types.FetchModelsResult{}, &types.UpstreamError{
			UpstreamID: u.ID,
			AccountID:  accountID(acc),
			Status:     0,
			Body:       obs.RedactText(err.Error(), obs.MaxExcerptLen),
			Err:        err,
		}
	}

	// Contract §3.5: alias is always omitted in fetchModels response.
	cleaned := make([]types.Model, len(models))
	for i, m := range models {
		m.Alias = ""
		cleaned[i] = m
	}

	source := types.ModelsFromUpstream
	if u.AuthType != types.AuthAPIKey {
		source = types.ModelsFromBuiltin
	}
	return types.FetchModelsResult{
		Models: cleaned,
		Source: source,
	}, nil
}

// handleUpstreamsPresets returns the built-in Magpie preset inventory (docs/parity/upstreams.md §2).
func (s *Server) handleUpstreamsPresets(_ context.Context) ([]upstream.Preset, error) {
	return upstream.Presets(), nil
}

func (s *Server) handleUpstreamsFetchIcon(ctx context.Context, raw json.RawMessage) (types.FetchIconResult, error) {
	var params types.FetchIconParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return types.FetchIconResult{}, invalidParams("url", "invalid fetchIcon params: "+err.Error())
	}
	if _, err := upstream.ValidateIconURL(params.URL); err != nil {
		return types.FetchIconResult{}, invalidParams("url", err.Error())
	}
	return upstream.FetchIcon(ctx, s.deps.HTTPClient, params.URL), nil
}

// --- §4 OAuth ---

func (s *Server) handleOAuthStart(ctx context.Context, raw json.RawMessage) (*types.OAuthStartResult, error) {
	if s.deps.OAuth == nil {
		return nil, errors.New("oauth manager not configured")
	}
	var params types.OAuthStartParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, invalidParams("params", "invalid oauth.start params: "+err.Error())
	}
	if params.UpstreamID == "" {
		return nil, invalidParams("upstreamId", "upstreamId is required")
	}
	return s.deps.OAuth.Start(ctx, params)
}

func (s *Server) handleOAuthPoll(ctx context.Context, raw json.RawMessage) (*types.OAuthPollResult, error) {
	if s.deps.OAuth == nil {
		return nil, errors.New("oauth manager not configured")
	}
	var params struct {
		FlowID string `json:"flowId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.FlowID == "" {
		return nil, invalidParams("flowId", "flowId is required")
	}
	res, err := s.deps.OAuth.Poll(ctx, params.FlowID)
	if err != nil {
		return nil, err
	}
	if res != nil && res.Account != nil {
		redactedAcc := res.Account.Clone()
		redactedAcc.TokenData = redactedAcc.TokenData.Redacted()
		res.Account = &redactedAcc
	}
	return res, nil
}

func (s *Server) handleOAuthStatus(ctx context.Context, raw json.RawMessage) (types.OAuthStatusResult, error) {
	if s.deps.OAuth == nil {
		return types.OAuthStatusResult{}, errors.New("oauth manager not configured")
	}
	var params struct {
		FlowID string `json:"flowId,omitempty"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return types.OAuthStatusResult{}, invalidParams("params", "invalid oauth.status params")
		}
	}
	flows, err := s.deps.OAuth.Status(ctx, params.FlowID)
	if err != nil {
		return types.OAuthStatusResult{}, err
	}
	if flows == nil {
		flows = []types.OAuthFlowSummary{}
	}
	return types.OAuthStatusResult{Flows: flows}, nil
}

func (s *Server) handleOAuthCancel(ctx context.Context, raw json.RawMessage) (types.CancelledResult, error) {
	if s.deps.OAuth == nil {
		return types.CancelledResult{}, errors.New("oauth manager not configured")
	}
	var params struct {
		FlowID string `json:"flowId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.FlowID == "" {
		return types.CancelledResult{}, invalidParams("flowId", "flowId is required")
	}
	if err := s.deps.OAuth.Cancel(ctx, params.FlowID); err != nil {
		return types.CancelledResult{}, err
	}
	return types.CancelledResult{Cancelled: true}, nil
}

func (s *Server) handleOAuthDiscoverLocal(ctx context.Context) (types.DiscoverLocalResult, error) {
	if s.deps.OAuth == nil {
		return types.DiscoverLocalResult{}, errors.New("oauth manager not configured")
	}
	found, err := s.deps.OAuth.DiscoverLocal(ctx)
	if err != nil {
		return types.DiscoverLocalResult{}, err
	}
	if found == nil {
		found = []types.LocalCredential{}
	}
	return types.DiscoverLocalResult{Found: found}, nil
}

// --- §5 Route Groups & Gateway Keys ---

func (s *Server) handleGroupsList(_ context.Context) (types.GroupListResult, error) {
	if s.deps.Config == nil {
		return types.GroupListResult{}, errors.New("config store not configured")
	}
	snap := s.deps.Config.Snapshot()
	groups := make([]types.RouteGroup, len(snap.Groups))
	states := make(map[string]types.GroupState, len(snap.Groups))
	for i, g := range snap.Groups {
		groups[i] = g.Clone()
		ms := map[string]types.MemberState{}
		if s.deps.Router != nil {
			if got := s.deps.Router.MemberStates(g.ID); got != nil {
				ms = got
			}
		}
		states[g.ID] = types.GroupState{MemberStates: ms}
	}
	return types.GroupListResult{
		Groups: groups,
		States: states,
	}, nil
}

func (s *Server) handleGroupsSave(ctx context.Context, raw json.RawMessage) (types.SaveGroupResult, error) {
	if s.deps.Config == nil {
		return types.SaveGroupResult{}, errors.New("config store not configured")
	}
	var incoming types.RouteGroup
	if err := json.Unmarshal(raw, &incoming); err != nil {
		return types.SaveGroupResult{}, invalidParams("params", "invalid group payload: "+err.Error())
	}

	// Apply contract defaults when omitted or zero.
	if incoming.Strategy == "" {
		incoming.Strategy = types.StrategyOrder
	}
	if incoming.Sticky == "" {
		incoming.Sticky = types.StickyOff
	}
	if incoming.CooldownSec == 0 {
		incoming.CooldownSec = types.DefaultCooldownSec
	}
	if incoming.Members == nil {
		incoming.Members = []types.Member{}
	}
	if incoming.Rules == nil {
		incoming.Rules = []types.RouteRule{}
	}

	var (
		saved   types.RouteGroup
		created bool
	)

	err := s.deps.Config.Update(ctx, func(c *types.Config) error {
		// Check ID collision with existing upstreams.
		for _, u := range c.Upstreams {
			if u.ID == incoming.ID {
				return &rpcCodedError{
					code:    types.CodeConflict,
					message: fmt.Sprintf("group id %q conflicts with an existing upstream", incoming.ID),
					data:    map[string]any{"id": incoming.ID},
				}
			}
		}

		idx := -1
		for i := range c.Groups {
			if c.Groups[i].ID == incoming.ID {
				idx = i
				break
			}
		}
		if idx >= 0 {
			c.Groups[idx] = incoming.Clone()
			created = false
		} else {
			c.Groups = append(c.Groups, incoming.Clone())
			created = true
		}

		// Validate the candidate config's group references, cycles, and depth.
		if verr := validateGroupInConfig(c, incoming); verr != nil {
			return verr
		}

		c.Normalize()
		for _, g := range c.Groups {
			if g.ID == incoming.ID {
				saved = g.Clone()
				break
			}
		}
		return nil
	})
	if err != nil {
		return types.SaveGroupResult{}, err
	}

	s.emitGatewayState()
	return types.SaveGroupResult{
		Group:   saved,
		Created: created,
	}, nil
}

func (s *Server) handleGroupsDelete(ctx context.Context, raw json.RawMessage) (types.DeletedResult, error) {
	if s.deps.Config == nil {
		return types.DeletedResult{}, errors.New("config store not configured")
	}
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return types.DeletedResult{}, invalidParams("id", "group id is required")
	}

	err := s.deps.Config.Update(ctx, func(c *types.Config) error {
		idx := -1
		for i := range c.Groups {
			if c.Groups[i].ID == params.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("group %q: %w", params.ID, types.ErrNotFound)
		}

		refTarget := types.GroupTargetPrefix + params.ID
		var referencedBy []string
		for _, g := range c.Groups {
			if g.ID == params.ID {
				continue
			}
			if groupReferencesTarget(g, refTarget) {
				referencedBy = append(referencedBy, g.ID)
			}
		}
		if len(referencedBy) > 0 {
			return &rpcCodedError{
				code:    types.CodeConflict,
				message: fmt.Sprintf("group %q is still referenced by other route groups", params.ID),
				data:    map[string]any{"referencedBy": referencedBy},
			}
		}

		c.Groups = append(c.Groups[:idx], c.Groups[idx+1:]...)
		return nil
	})
	if err != nil {
		return types.DeletedResult{}, err
	}

	s.emitGatewayState()
	return types.DeletedResult{Deleted: true}, nil
}

func (s *Server) handleKeysList(_ context.Context) (types.KeyListResult, error) {
	if s.deps.Config == nil {
		return types.KeyListResult{}, errors.New("config store not configured")
	}
	snap := s.deps.Config.Snapshot()
	keys := make([]types.GatewayKey, len(snap.GatewayKeys))
	for i, k := range snap.GatewayKeys {
		keys[i] = k.Clone()
	}
	return types.KeyListResult{Keys: keys}, nil
}

func (s *Server) handleKeysCreate(ctx context.Context, raw json.RawMessage) (types.CreateKeyResult, error) {
	if s.deps.Config == nil {
		return types.CreateKeyResult{}, errors.New("config store not configured")
	}
	var params struct {
		Name            string   `json:"name"`
		AllowedModels   []string `json:"allowedModels"`
		RPMLimit        *int     `json:"rpmLimit,omitempty"`
		DailyTokenLimit *int64   `json:"dailyTokenLimit,omitempty"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return types.CreateKeyResult{}, invalidParams("params", "invalid keys.create params: "+err.Error())
	}

	var issues []types.Issue
	if strings.TrimSpace(params.Name) == "" || len(params.Name) > 128 {
		issues = append(issues, types.Issue{Path: "name", Message: "name must be 1..128 characters"})
	}
	if len(params.AllowedModels) == 0 {
		issues = append(issues, types.Issue{Path: "allowedModels", Message: "at least one allowed model or '*' is required"})
	}
	if params.RPMLimit != nil && *params.RPMLimit < 1 {
		issues = append(issues, types.Issue{Path: "rpmLimit", Message: "rpmLimit must be >= 1"})
	}
	if params.DailyTokenLimit != nil && *params.DailyTokenLimit < 1 {
		issues = append(issues, types.Issue{Path: "dailyTokenLimit", Message: "dailyTokenLimit must be >= 1"})
	}
	if len(issues) > 0 {
		return types.CreateKeyResult{}, &types.ValidationError{Issues: issues}
	}

	plain, err := generateGatewayKey()
	if err != nil {
		return types.CreateKeyResult{}, err
	}
	keyID, err := generateKeyID()
	if err != nil {
		return types.CreateKeyResult{}, err
	}

	prefix, hint := types.SplitGatewayKey(plain)
	gk := types.GatewayKey{
		ID:              keyID,
		Name:            params.Name,
		Prefix:          prefix,
		KeyHash:         types.HashGatewayKey(plain),
		PlainHint:       hint,
		Enabled:         true,
		AllowedModels:   append([]string{}, params.AllowedModels...),
		RPMLimit:        params.RPMLimit,
		DailyTokenLimit: params.DailyTokenLimit,
		UsedTokensToday: 0,
	}

	var stored types.GatewayKey
	err = s.deps.Config.Update(ctx, func(c *types.Config) error {
		c.GatewayKeys = append(c.GatewayKeys, gk.Clone())
		c.Normalize()
		for _, k := range c.GatewayKeys {
			if k.ID == gk.ID {
				stored = k.Clone()
				break
			}
		}
		return nil
	})
	if err != nil {
		return types.CreateKeyResult{}, err
	}

	s.emitGatewayState()
	return types.CreateKeyResult{
		Key:        plain,
		GatewayKey: stored,
	}, nil
}

func (s *Server) handleKeysUpdate(ctx context.Context, raw json.RawMessage) (types.KeyResult, error) {
	if s.deps.Config == nil {
		return types.KeyResult{}, errors.New("config store not configured")
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return types.KeyResult{}, invalidParams("params", "invalid keys.update params")
	}

	// Contract §5.6: forbid modifying keyHash, prefix, plainHint, usedTokensToday.
	for _, forbidden := range []string{"keyHash", "prefix", "plainHint", "usedTokensToday"} {
		if _, exists := rawMap[forbidden]; exists {
			return types.KeyResult{}, invalidParams(forbidden, forbidden+" cannot be modified")
		}
	}

	var params struct {
		ID            string    `json:"id"`
		Name          *string   `json:"name,omitempty"`
		Enabled       *bool     `json:"enabled,omitempty"`
		AllowedModels *[]string `json:"allowedModels,omitempty"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return types.KeyResult{}, invalidParams("id", "key id is required")
	}

	var (
		setRPM     bool
		rpmVal     *int
		setDaily   bool
		dailyVal   *int64
		parseIssue []types.Issue
	)

	if rawRPM, ok := rawMap["rpmLimit"]; ok {
		setRPM = true
		if string(rawRPM) != "null" {
			var v int
			if err := json.Unmarshal(rawRPM, &v); err != nil || v < 1 {
				parseIssue = append(parseIssue, types.Issue{Path: "rpmLimit", Message: "rpmLimit must be null or >= 1"})
			} else {
				rpmVal = &v
			}
		}
	}
	if rawDaily, ok := rawMap["dailyTokenLimit"]; ok {
		setDaily = true
		if string(rawDaily) != "null" {
			var v int64
			if err := json.Unmarshal(rawDaily, &v); err != nil || v < 1 {
				parseIssue = append(parseIssue, types.Issue{Path: "dailyTokenLimit", Message: "dailyTokenLimit must be null or >= 1"})
			} else {
				dailyVal = &v
			}
		}
	}
	if params.Name != nil && (strings.TrimSpace(*params.Name) == "" || len(*params.Name) > 128) {
		parseIssue = append(parseIssue, types.Issue{Path: "name", Message: "name must be 1..128 characters"})
	}
	if params.AllowedModels != nil && len(*params.AllowedModels) == 0 {
		parseIssue = append(parseIssue, types.Issue{Path: "allowedModels", Message: "allowedModels must not be empty"})
	}
	if len(parseIssue) > 0 {
		return types.KeyResult{}, &types.ValidationError{Issues: parseIssue}
	}

	var updated types.GatewayKey
	err := s.deps.Config.Update(ctx, func(c *types.Config) error {
		for i := range c.GatewayKeys {
			if c.GatewayKeys[i].ID != params.ID {
				continue
			}
			k := &c.GatewayKeys[i]
			if params.Name != nil {
				k.Name = *params.Name
			}
			if params.Enabled != nil {
				k.Enabled = *params.Enabled
			}
			if params.AllowedModels != nil {
				k.AllowedModels = append([]string{}, (*params.AllowedModels)...)
			}
			if setRPM {
				k.RPMLimit = rpmVal
			}
			if setDaily {
				k.DailyTokenLimit = dailyVal
			}
			updated = k.Clone()
			return nil
		}
		return fmt.Errorf("key %q: %w", params.ID, types.ErrNotFound)
	})
	if err != nil {
		return types.KeyResult{}, err
	}

	s.emitGatewayState()
	return types.KeyResult{Key: updated}, nil
}

func (s *Server) handleKeysRevoke(ctx context.Context, raw json.RawMessage) (types.RevokedResult, error) {
	if s.deps.Config == nil {
		return types.RevokedResult{}, errors.New("config store not configured")
	}
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return types.RevokedResult{}, invalidParams("id", "key id is required")
	}
	if params.ID == types.InternalKeyID {
		return types.RevokedResult{}, &rpcCodedError{
			code:    types.CodeConflict,
			message: "internal loopback key cannot be revoked",
			data:    map[string]any{"id": types.InternalKeyID},
		}
	}

	err := s.deps.Config.Update(ctx, func(c *types.Config) error {
		for i := range c.GatewayKeys {
			if c.GatewayKeys[i].ID == params.ID {
				c.GatewayKeys = append(c.GatewayKeys[:i], c.GatewayKeys[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("key %q: %w", params.ID, types.ErrNotFound)
	})
	if err != nil {
		return types.RevokedResult{}, err
	}

	s.emitGatewayState()
	return types.RevokedResult{Revoked: true}, nil
}

// --- §6 Real-time Logs & Stats ---

func (s *Server) handleLogsRecent(_ context.Context, raw json.RawMessage) (types.LogsResult, error) {
	if s.deps.Logs == nil {
		return types.LogsResult{Entries: []types.LogEntry{}}, nil
	}
	var params struct {
		Limit int `json:"limit,omitempty"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return types.LogsResult{}, invalidParams("params", "invalid logs.recent params")
		}
	}
	limit := params.Limit
	if limit == 0 {
		limit = types.MaxLogLimit
	}
	if limit < 1 || limit > types.MaxLogLimit {
		return types.LogsResult{}, invalidParams("limit", fmt.Sprintf("limit must be 1..%d", types.MaxLogLimit))
	}
	entries := s.deps.Logs.Recent(limit)
	if entries == nil {
		entries = []types.LogEntry{}
	}
	return types.LogsResult{Entries: entries}, nil
}

func (s *Server) handleStatsSummary(_ context.Context, raw json.RawMessage) (types.StatsSummary, error) {
	var params struct {
		Window string `json:"window,omitempty"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return types.StatsSummary{}, invalidParams("params", "invalid stats.summary params")
		}
	}
	window := params.Window
	if window == "" {
		window = types.StatsWindowDay
	}
	switch window {
	case types.StatsWindowHour, types.StatsWindowDay, types.StatsWindowAll:
	default:
		return types.StatsSummary{}, invalidParams("window", "window must be hour, day, or all")
	}
	if s.deps.Stats == nil {
		return types.StatsSummary{
			Window:     window,
			ByModel:    []types.ModelStat{},
			ByUpstream: []types.UpstreamStat{},
			ByKey:      []types.KeyStat{},
		}, nil
	}
	return s.deps.Stats.Summary(window), nil
}

// --- §7 Kettu Export Info ---

func (s *Server) handleKettuExportInfo(ctx context.Context, raw json.RawMessage) (types.ExportInfo, error) {
	if s.deps.InternalKey == nil {
		return types.ExportInfo{}, errors.New("internal key store not configured")
	}
	if s.deps.Server == nil {
		return types.ExportInfo{}, errors.New("server control not configured")
	}

	var params struct {
		Protocol types.Protocol `json:"protocol,omitempty"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return types.ExportInfo{}, invalidParams("params", "invalid kettu.exportInfo params")
		}
	}
	proto := params.Protocol
	if proto == "" {
		proto = types.ProtocolAnthropic
	}
	switch proto {
	case types.ProtocolAnthropic, types.ProtocolChat, types.ProtocolResponses, types.ProtocolGemini:
	default:
		return types.ExportInfo{}, invalidParams("protocol", "protocol must be anthropic, chat, responses, or gemini")
	}

	loopbackKey, err := s.deps.InternalKey.InternalKey(ctx)
	if err != nil {
		return types.ExportInfo{}, err
	}

	state := s.deps.Server.Status()
	var models []types.ProviderModel
	if s.deps.Config != nil {
		models = proxy.ExposedModels(s.deps.Config.Snapshot())
	} else {
		models = []types.ProviderModel{}
	}

	modelIDs := make([]string, len(models))
	for i, m := range models {
		modelIDs[i] = m.ID
	}

	importLinks := make(map[types.Protocol]string, len(exportProtocols))
	for _, p := range exportProtocols {
		importLinks[p] = buildImportLink(types.ProviderName, p, state.BaseURL, modelIDs, loopbackKey)
	}

	lanURLs := []string{}
	if state.LANEnabled {
		for _, ip := range state.LANAddresses {
			if strings.Contains(ip, ":") {
				lanURLs = append(lanURLs, fmt.Sprintf("http://[%s]:%d", ip, state.Port))
			} else {
				lanURLs = append(lanURLs, fmt.Sprintf("http://%s:%d", ip, state.Port))
			}
		}
	}

	return types.ExportInfo{
		Provider: types.ProviderRegistration{
			ID:         types.ProviderID(proto),
			Name:       types.ProviderName,
			Protocol:   proto,
			BaseURL:    state.BaseURL,
			Models:     models,
			KeySetting: types.LoopbackKeySetting,
			Auth:       "bearer",
		},
		LoopbackKey: loopbackKey,
		ImportLinks: importLinks,
		LANUrls:     lanURLs,
	}, nil
}

// --- Helpers ---

func (s *Server) emitGatewayState() {
	if s.deps.Server == nil {
		return
	}
	state := s.deps.Server.Status()
	models := []string{}
	if s.deps.Config != nil {
		models = proxy.ExposedModelIDs(s.deps.Config.Snapshot())
	}
	s.Emit(types.EventGatewayState, types.StateEvent{
		GatewayState: state,
		ModelCount:   len(models),
		Models:       models,
	})
}

func buildImportLink(name string, proto types.Protocol, baseURL string, modelIDs []string, key string) string {
	auth := "bearer"
	endpoints := map[string]string{
		string(proto): baseURL,
	}
	payload := map[string]any{
		"name":      name,
		"auth":      auth,
		"baseUrl":   baseURL,
		"endpoints": endpoints,
		"models":    modelIDs,
		"key":       key,
	}
	rawJSON, _ := json.Marshal(payload)
	encoded := base64.RawURLEncoding.EncodeToString(rawJSON)

	q := url.Values{}
	q.Set("name", name)
	q.Set("auth", auth)
	q.Set(string(proto), baseURL)
	if len(modelIDs) > 0 {
		q.Set("models", strings.Join(modelIDs, ","))
	}
	q.Set("data", encoded)

	return "kettu://provider/import?" + q.Encode()
}

func invalidParams(field, msg string) error {
	return &types.ValidationError{
		Issues: []types.Issue{{Path: field, Message: msg}},
	}
}

func validateUpstreamBasic(u types.Upstream) []types.Issue {
	var issues []types.Issue
	if !idPattern.MatchString(u.ID) {
		issues = append(issues, types.Issue{Path: "id", Message: "id must match ^[a-z0-9][a-z0-9_-]{0,47}$"})
	}
	if u.ID == "group" || u.ID == "auto" {
		issues = append(issues, types.Issue{Path: "id", Message: "id cannot be reserved word 'group' or 'auto'"})
	}
	if strings.TrimSpace(u.Name) == "" || len(u.Name) > 128 {
		issues = append(issues, types.Issue{Path: "name", Message: "name must be 1..128 characters"})
	}
	switch u.AuthType {
	case types.AuthAPIKey, types.AuthOAuthCopilot, types.AuthOAuthOpenAICodex, types.AuthOAuthGemini, types.AuthCLIClaude:
	default:
		issues = append(issues, types.Issue{Path: "authType", Message: "unsupported authType"})
	}
	if u.AuthType == types.AuthAPIKey && u.Protocols.IsZero() {
		issues = append(issues, types.Issue{Path: "protocols", Message: "api_key upstream requires at least one protocol endpoint"})
	}
	return issues
}

type rawAccountPresence struct {
	hasTokenData    bool
	tokenDataFields map[string]bool
}

func parseRawAccountTokenMaps(rawAccounts json.RawMessage) map[string]rawAccountPresence {
	res := make(map[string]rawAccountPresence)
	if len(rawAccounts) == 0 {
		return res
	}
	var list []map[string]json.RawMessage
	if err := json.Unmarshal(rawAccounts, &list); err != nil {
		return res
	}
	for _, item := range list {
		var id string
		if err := json.Unmarshal(item["id"], &id); err != nil || id == "" {
			continue
		}
		p := rawAccountPresence{tokenDataFields: make(map[string]bool)}
		if rawTD, ok := item["tokenData"]; ok && string(rawTD) != "null" {
			p.hasTokenData = true
			var tdMap map[string]json.RawMessage
			if err := json.Unmarshal(rawTD, &tdMap); err == nil {
				for k := range tdMap {
					p.tokenDataFields[k] = true
				}
			}
		}
		res[id] = p
	}
	return res
}

// mergeUpstreamCredentials implements contract §3.2 credential merge rules so redacted "***"
// placeholders and omitted secret fields never overwrite real stored credentials.
func mergeUpstreamCredentials(merged *types.Upstream, existing types.Upstream, apiKeyPresent bool, rawAccounts map[string]rawAccountPresence) {
	if !apiKeyPresent || merged.APIKey == types.Redacted {
		merged.APIKey = existing.APIKey
	}
	// If apiKeyPresent && merged.APIKey == "" -> explicitly cleared.

	existingAccs := make(map[string]types.Account, len(existing.Accounts))
	for _, a := range existing.Accounts {
		existingAccs[a.ID] = a
	}

	for i := range merged.Accounts {
		acc := &merged.Accounts[i]
		prev, existed := existingAccs[acc.ID]
		if !existed {
			stripRedactedTokens(&acc.TokenData)
			continue
		}
		presence := rawAccounts[acc.ID]
		if !presence.hasTokenData {
			// Entire tokenData omitted for an existing account: preserve whole tokenData.
			acc.TokenData = prev.TokenData.Clone()
			continue
		}

		// Merge secret fields: "***" or omitted -> keep prev; "" -> clear; new value -> replace.
		acc.TokenData.AccessToken = mergeSecretField(acc.TokenData.AccessToken, prev.TokenData.AccessToken, presence.tokenDataFields["accessToken"])
		acc.TokenData.RefreshToken = mergeSecretField(acc.TokenData.RefreshToken, prev.TokenData.RefreshToken, presence.tokenDataFields["refreshToken"])
		acc.TokenData.IDToken = mergeSecretField(acc.TokenData.IDToken, prev.TokenData.IDToken, presence.tokenDataFields["idToken"])
		acc.TokenData.CopilotToken = mergeSecretField(acc.TokenData.CopilotToken, prev.TokenData.CopilotToken, presence.tokenDataFields["copilotToken"])

		// Preserve unnamed Extra fields from existing account unless overwritten.
		if len(prev.TokenData.Extra) > 0 {
			if acc.TokenData.Extra == nil {
				acc.TokenData.Extra = make(map[string]json.RawMessage, len(prev.TokenData.Extra))
			}
			for k, v := range prev.TokenData.Extra {
				if _, already := acc.TokenData.Extra[k]; !already {
					acc.TokenData.Extra[k] = v
				}
			}
		}
	}
}

func mergeSecretField(incoming, existing string, present bool) string {
	if !present || incoming == types.Redacted {
		return existing
	}
	return incoming
}

func stripRedactedTokens(td *types.TokenData) {
	if td.AccessToken == types.Redacted {
		td.AccessToken = ""
	}
	if td.RefreshToken == types.Redacted {
		td.RefreshToken = ""
	}
	if td.IDToken == types.Redacted {
		td.IDToken = ""
	}
	if td.CopilotToken == types.Redacted {
		td.CopilotToken = ""
	}
}

func groupReferencesUpstream(g types.RouteGroup, upstreamID string) bool {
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

func groupReferencesTarget(g types.RouteGroup, target string) bool {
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

func validateGroupInConfig(c *types.Config, g types.RouteGroup) error {
	var issues []types.Issue
	if !idPattern.MatchString(g.ID) {
		issues = append(issues, types.Issue{Path: "id", Message: "id must match ^[a-z0-9][a-z0-9_-]{0,47}$"})
	}
	if strings.TrimSpace(g.Name) == "" || len(g.Name) > 128 {
		issues = append(issues, types.Issue{Path: "name", Message: "name must be 1..128 characters"})
	}
	if g.CooldownSec < 1 {
		issues = append(issues, types.Issue{Path: "cooldownSec", Message: "cooldownSec must be >= 1"})
	}

	upstreamMap := make(map[string]types.Upstream, len(c.Upstreams))
	autoModels := make(map[string]bool)
	for _, u := range c.Upstreams {
		upstreamMap[u.ID] = u
		for _, m := range u.Models {
			autoModels[m.ID] = true
			if m.Alias != "" {
				autoModels[m.Alias] = true
			}
		}
	}
	groupMap := make(map[string]types.RouteGroup, len(c.Groups))
	for _, grp := range c.Groups {
		groupMap[grp.ID] = grp
	}

	checkTarget := func(path, targetStr string) {
		t, err := types.ParseTarget(targetStr)
		if err != nil {
			issues = append(issues, types.Issue{Path: path, Message: "invalid target format"})
			return
		}
		switch t.Kind {
		case types.TargetUpstream:
			u, ok := upstreamMap[t.UpstreamID]
			if !ok {
				issues = append(issues, types.Issue{Path: path, Message: fmt.Sprintf("upstream %q does not exist", t.UpstreamID)})
				return
			}
			foundModel := false
			for _, m := range u.Models {
				if m.ID == t.Model || (m.Alias != "" && m.Alias == t.Model) {
					foundModel = true
					break
				}
			}
			if !foundModel {
				issues = append(issues, types.Issue{Path: path, Message: fmt.Sprintf("model %q not found on upstream %q", t.Model, t.UpstreamID)})
			}
		case types.TargetGroup:
			if _, ok := groupMap[t.GroupID]; !ok {
				issues = append(issues, types.Issue{Path: path, Message: fmt.Sprintf("group %q does not exist", t.GroupID)})
			}
		case types.TargetAuto:
			if !autoModels[t.Model] {
				issues = append(issues, types.Issue{Path: path, Message: fmt.Sprintf("no upstream provides model %q", t.Model)})
			}
		}
	}

	for i, m := range g.Members {
		checkTarget(fmt.Sprintf("members[%d].target", i), m.Target)
	}
	for i, r := range g.Rules {
		checkTarget(fmt.Sprintf("rules[%d].target", i), r.Target)
	}
	if len(issues) > 0 {
		return &types.ValidationError{Issues: issues}
	}

	// Cycle & depth check (max depth = types.MaxGroupDepth = 8).
	if reason, path := checkGroupGraph(g.ID, groupMap); reason != "" {
		return &rpcCodedError{
			code:    types.CodeInvalidParams,
			message: fmt.Sprintf("nested group validation failed: %s", reason),
			data: map[string]any{
				"reason": reason,
				"issues": []types.Issue{{Path: path, Message: reason}},
			},
		}
	}
	return nil
}

func checkGroupGraph(startID string, groups map[string]types.RouteGroup) (reason, path string) {
	visiting := make(map[string]bool)
	var dfs func(id string, depth int) (string, string)
	dfs = func(id string, depth int) (string, string) {
		if depth > types.MaxGroupDepth {
			return "too_deep", "members"
		}
		if visiting[id] {
			return "cycle", "members"
		}
		grp, ok := groups[id]
		if !ok {
			return "", ""
		}
		visiting[id] = true
		defer delete(visiting, id)

		for i, m := range grp.Members {
			if strings.HasPrefix(m.Target, types.GroupTargetPrefix) {
				subID := strings.TrimPrefix(m.Target, types.GroupTargetPrefix)
				if r, _ := dfs(subID, depth+1); r != "" {
					return r, fmt.Sprintf("members[%d].target", i)
				}
			}
		}
		for i, rule := range grp.Rules {
			if strings.HasPrefix(rule.Target, types.GroupTargetPrefix) {
				subID := strings.TrimPrefix(rule.Target, types.GroupTargetPrefix)
				if r, _ := dfs(subID, depth+1); r != "" {
					return r, fmt.Sprintf("rules[%d].target", i)
				}
			}
		}
		return "", ""
	}
	return dfs(startID, 1)
}

func findUpstream(cfg *types.Config, id string) (types.Upstream, bool) {
	for _, u := range cfg.Upstreams {
		if u.ID == id {
			return u.Clone(), true
		}
	}
	return types.Upstream{}, false
}

func selectUpstreamAccount(u types.Upstream, accountID string) (*types.Account, error) {
	if accountID != "" {
		for i := range u.Accounts {
			if u.Accounts[i].ID == accountID {
				a := u.Accounts[i].Clone()
				return &a, nil
			}
		}
		return nil, fmt.Errorf("account %q not found on upstream %q", accountID, u.ID)
	}
	if len(u.Accounts) == 0 {
		return nil, nil
	}
	nowMs := time.Now().UnixMilli()
	for i := range u.Accounts {
		a := u.Accounts[i]
		if a.Enabled && (a.CooldownUntil == 0 || a.CooldownUntil <= nowMs) {
			cp := a.Clone()
			return &cp, nil
		}
	}
	// Fallback to first enabled account even if in cooldown.
	for i := range u.Accounts {
		if u.Accounts[i].Enabled {
			cp := u.Accounts[i].Clone()
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("no enabled account available on upstream %q", u.ID)
}

func accountID(a *types.Account) string {
	if a == nil {
		return ""
	}
	return a.ID
}

func generateGatewayKey() (string, error) {
	suffix, err := randomAlnum(32)
	if err != nil {
		return "", err
	}
	return types.GatewayKeyPrefix + suffix, nil
}

func generateKeyID() (string, error) {
	suffix, err := randomAlnum(10)
	if err != nil {
		return "", err
	}
	return "key-" + suffix, nil
}

func randomAlnum(n int) (string, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(keyAlphabet)))
	for i := 0; i < n; i++ {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = keyAlphabet[v.Int64()]
	}
	return string(out), nil
}
