package config_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kettu-plugins/kettu-gateway/gateway/internal/config"
	"github.com/kettu-plugins/kettu-gateway/gateway/internal/types"
)

func baseConfig(u types.Upstream) *types.Config {
	return &types.Config{
		Version:     types.ConfigVersion,
		Server:      types.ServerConfig{Port: 18425},
		Upstreams:   []types.Upstream{u},
		Groups:      []types.RouteGroup{},
		GatewayKeys: []types.GatewayKey{},
	}
}

func validUpstream() types.Upstream {
	return types.Upstream{
		ID:              "u",
		Name:            "U",
		Enabled:         true,
		AuthType:        types.AuthAPIKey,
		Protocols:       types.Protocols{Chat: "https://api.example.com/v1"},
		APIKey:          "sk-x",
		AccountStrategy: types.StrategySmart,
	}
}

func TestValidateParityFieldsValid(t *testing.T) {
	u := validUpstream()
	u.UserAgent = "my-agent/1.0"
	u.PassUserAgent = true
	u.PassHeaders = []string{"X-Tenant-Id"}
	u.ReplyHeaders = []string{"X-Trace-Id"}
	u.AuthHeader = "bearer"
	u.FirstTokenSec = 30
	u.MaxConcurrency = 8
	u.MaxRPM = 60
	u.Category = "vendor"
	u.Note = "a note"
	u.KeyHint = "paste a key"
	u.Website = "https://example.com"
	u.KeysURL = "https://example.com/keys"
	u.HeaderHints = []string{"anthropic-workspace-id"}
	u.RetryPolicy = &types.RetryPolicy{MaxRetries: 2, RetryCodes: []int{429, 500}, PassCodes: []int{400}}
	u.ExtraBody = map[string]json.RawMessage{"foo": json.RawMessage(`"bar"`)}

	cfg := baseConfig(u)
	cfg.Normalize()
	if err := config.Validate(cfg); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
}

func TestValidateParityFieldsInvalid(t *testing.T) {
	u := validUpstream()
	u.UserAgent = strings.Repeat("a", 600)
	u.AuthHeader = "nope"
	u.FirstTokenSec = -1
	u.MaxRPM = -5
	u.MaxConcurrency = -2
	u.Category = "bogus"
	u.Website = "ftp://example.com"
	u.PassHeaders = []string{"Authorization", "Bad Header"}
	u.RetryPolicy = &types.RetryPolicy{MaxRetries: -1, RetryCodes: []int{99}, PassCodes: []int{700}}
	u.ExtraBody = map[string]json.RawMessage{"broken": json.RawMessage(`{nope`)}

	cfg := baseConfig(u)
	cfg.Normalize()

	err := config.Validate(cfg)
	var ve *types.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected *types.ValidationError, got %T %v", err, err)
	}
	paths := map[string]bool{}
	for _, issue := range ve.Issues {
		paths[issue.Path] = true
	}
	for _, want := range []string{
		"upstreams[0].userAgent",
		"upstreams[0].authHeader",
		"upstreams[0].firstTokenSec",
		"upstreams[0].maxRPM",
		"upstreams[0].maxConcurrency",
		"upstreams[0].category",
		"upstreams[0].website",
		"upstreams[0].passHeaders[0]",
		"upstreams[0].retryPolicy.maxRetries",
		"upstreams[0].retryPolicy.retryCodes[0]",
	} {
		if !paths[want] {
			t.Errorf("missing validation issue for %s; got %v", want, paths)
		}
	}
}
