package types_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

func TestSchemaExampleRoundTrip(t *testing.T) {
	schemaBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "contracts", "config-schema.json"))
	if err != nil {
		t.Fatalf("read config-schema.json: %v", err)
	}
	var doc struct {
		Examples []json.RawMessage `json:"examples"`
	}
	if err := json.Unmarshal(schemaBytes, &doc); err != nil {
		t.Fatalf("parse config-schema.json: %v", err)
	}
	if len(doc.Examples) == 0 {
		t.Fatal("config-schema.json has no examples")
	}

	var cfg types.Config
	if err := json.Unmarshal(doc.Examples[0], &cfg); err != nil {
		t.Fatalf("unmarshal example into Config: %v", err)
	}
	cfg.Normalize()
	clone := cfg.Clone()
	if clone == nil || clone.Version != types.ConfigVersion || len(clone.Upstreams) != 2 || len(clone.Groups) != 2 || len(clone.GatewayKeys) != 1 {
		t.Fatalf("unexpected cloned config: %+v", clone)
	}
}

func TestTokenDataExtraAndRedaction(t *testing.T) {
	raw := `{"accessToken":"secret-at","refreshToken":"secret-rt","accountId":"acct_1","copilotExpiresAt":1766668800000,"source":"browser_pkce","customField":{"nested":true}}`
	var td types.TokenData
	if err := json.Unmarshal([]byte(raw), &td); err != nil {
		t.Fatalf("unmarshal TokenData: %v", err)
	}
	if td.Extra["customField"] == nil {
		t.Fatal("expected customField in Extra")
	}

	out, err := json.Marshal(td)
	if err != nil {
		t.Fatalf("marshal TokenData: %v", err)
	}
	var round map[string]any
	if err := json.Unmarshal(out, &round); err != nil {
		t.Fatalf("unmarshal round-trip: %v", err)
	}
	if round["customField"] == nil {
		t.Fatal("customField lost on marshal")
	}

	red := td.Redacted()
	if red.AccessToken != types.Redacted || red.RefreshToken != types.Redacted || red.IDToken != "" {
		t.Fatalf("unexpected redacted tokens: %+v", red)
	}
	if red.AccountID != "acct_1" || red.CopilotExpiresAt != 1766668800000 || red.Extra != nil {
		t.Fatalf("unexpected redacted metadata: %+v", red)
	}
}

func TestParseTargetAndGatewayKeyHelpers(t *testing.T) {
	cases := []struct {
		in   string
		kind types.TargetKind
	}{
		{"group/main", types.TargetGroup},
		{"auto/gpt-5.2", types.TargetAuto},
		{"openai/gpt-5.2", types.TargetUpstream},
		{"openrouter/anthropic/claude-sonnet-4", types.TargetUpstream},
	}
	for _, tc := range cases {
		got, err := types.ParseTarget(tc.in)
		if err != nil {
			t.Fatalf("ParseTarget(%q) unexpected error: %v", tc.in, err)
		}
		if got.Kind != tc.kind || got.String() != tc.in {
			t.Fatalf("ParseTarget(%q) = %+v (%q)", tc.in, got, got.String())
		}
	}
	for _, bad := range []string{"", "group/", "auto/", "nocolon", "/model", "up/"} {
		if _, err := types.ParseTarget(bad); err == nil {
			t.Fatalf("ParseTarget(%q) expected error", bad)
		}
	}

	plain := types.GatewayKeyPrefix + "a1b2c3" + "0000000000000000000000" + "9f2a"
	prefix, hint := types.SplitGatewayKey(plain)
	if prefix != "sk-kmr-a1b2c3" || hint != "9f2a" {
		t.Fatalf("SplitGatewayKey = (%q, %q)", prefix, hint)
	}
	if len(types.HashGatewayKey(plain)) != 64 {
		t.Fatalf("unexpected hash length")
	}
}
