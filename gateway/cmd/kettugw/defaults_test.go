package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/magpie/gateway/internal/kettubridge"
	"github.com/yetone/magpie/internal/masking"
	"github.com/yetone/magpie/internal/settings"
)

func useTempConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("MAGPIE_ADDR", "")
	return filepath.Join(dir, "magpie")
}

func writeSettings(t *testing.T, dir, raw string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestApplyKettuDefaultsLocalModelOff(t *testing.T) {
	cases := []struct {
		name     string
		raw      string // "" means no settings file
		addrEnv  string
		wantOn   bool
		wantOff  bool
		wantPort int
	}{
		// Old configs that never had the redact model fields: off now.
		{name: "legacy config without field", raw: `{"port":18425}`, wantOn: false, wantOff: true, wantPort: 18425},
		// A fresh data directory: off too, and the default port is seeded.
		{name: "fresh install", raw: "", wantOn: false, wantOff: true, wantPort: kettubridge.DefaultPort},
		// Explicitly enabling the local model stays on.
		{name: "explicit on preserved", raw: `{"port":18425,"redactModel":true}`, wantOn: true, wantOff: false, wantPort: 18425},
		// Explicitly turning it off stays off.
		{name: "explicit off preserved", raw: `{"port":18425,"redactModelOff":true}`, wantOn: false, wantOff: true, wantPort: 18425},
		// The old implicit default-on marker (auto) follows the new off default.
		{name: "legacy auto default off", raw: `{"port":18425,"redactModelAuto":true,"redactModelName":"astrlink-guard"}`, wantOn: false, wantOff: true, wantPort: 18425},
		// An explicit port is kept.
		{name: "explicit port preserved", raw: `{"port":18999}`, wantOn: false, wantOff: true, wantPort: 18999},
		// With MAGPIE_ADDR the port is not seeded; the model default still applies.
		{name: "MAGPIE_ADDR keeps port", raw: `{}`, addrEnv: "127.0.0.1:18998", wantOn: false, wantOff: true, wantPort: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := useTempConfig(t)
			if tc.addrEnv != "" {
				t.Setenv("MAGPIE_ADDR", tc.addrEnv)
			}
			if tc.raw != "" {
				writeSettings(t, dir, tc.raw)
			}
			applyKettuDefaults()

			s := settings.Load()
			if s.RedactModel != tc.wantOn || s.RedactModelOff != tc.wantOff {
				t.Fatalf("settings redact model = (%v, off=%v), want (%v, off=%v)", s.RedactModel, s.RedactModelOff, tc.wantOn, tc.wantOff)
			}
			if got := masking.ModelWanted(s); got != tc.wantOn {
				t.Fatalf("masking.ModelWanted = %v, want %v", got, tc.wantOn)
			}
			if s.Port != tc.wantPort {
				t.Fatalf("port = %d, want %d", s.Port, tc.wantPort)
			}
			// The decision is persisted, so a second start does not flip it.
			raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
			if err != nil {
				t.Fatalf("read persisted settings: %v", err)
			}
			var saved settings.Settings
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatalf("parse persisted settings: %v", err)
			}
			if saved.RedactModel != tc.wantOn || (tc.wantOff && !saved.RedactModelOff) {
				t.Fatalf("persisted redact model = (%v, off=%v), want (%v, off=%v)", saved.RedactModel, saved.RedactModelOff, tc.wantOn, tc.wantOff)
			}
			// Running defaults again keeps the same state.
			applyKettuDefaults()
			again := settings.Load()
			if again.RedactModel != tc.wantOn || again.RedactModelOff != tc.wantOff {
				t.Fatalf("second apply changed state: (%v, off=%v)", again.RedactModel, again.RedactModelOff)
			}
		})
	}
}
