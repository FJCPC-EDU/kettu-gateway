package kettubridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationWriteBarrier(t *testing.T) {
	for _, stage := range []string{"before", "final", "partial"} {
		t.Run(stage, func(t *testing.T) {
			b := newTestBridge(t, nil)
			oldPort := readSettingsPort(t, b)
			writeLegacyConfig(t, b, json.RawMessage(`{"version":1,"server":{"port":19191},"upstreams":[{"id":"demo","name":"Demo","authType":"api_key","protocols":{"chat":"http://127.0.0.1:19192/v1"},"apiKey":"fixture"}]}`))
			providers := filepath.Join(b.MagpieDir(), "providers.json")
			if stage == "partial" {
				// Fail the provider save but allow the port update to succeed.
				if err := os.Mkdir(providers, 0700); err != nil {
					t.Fatal(err)
				}
			}
			failure := errors.New("simulated report write error")
			var started bool
			_, err := b.migrate(t.Context(), false, func(path string, r MigrationReport) error {
				if r.InProgress {
					started = true
					if readSettingsPort(t, b) != oldPort {
						t.Fatal("settings changed before marker")
					}
					if stage == "before" {
						return failure
					}
				} else {
					var marker MigrationReport
					data, err := os.ReadFile(path)
					if err != nil || json.Unmarshal(data, &marker) != nil || !marker.InProgress {
						t.Fatal("missing persisted barrier")
					}
					if stage == "final" {
						return failure
					}
					if stage == "partial" && (r.OK || len(r.Errors) == 0) {
						t.Fatal("expected a partial import")
					}
				}
				return saveMigrationReport(path, r)
			})
			if !started || (stage != "partial" && !errors.Is(err, failure)) || (stage == "partial" && err != nil) {
				t.Fatalf("unexpected write sequence: %v", err)
			}
			if stage == "before" {
				if _, err := os.Stat(providers); !os.IsNotExist(err) || readSettingsPort(t, b) != oldPort {
					t.Fatal("live data changed without a marker")
				}
				return
			}
			if readSettingsPort(t, b) != 19191 {
				t.Fatal("expected port import before final report")
			}
			if stage == "partial" {
				if err := os.Remove(providers); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(b.MagpieDir(), "settings.json"), []byte(`{"port":19193}`), 0600); err != nil {
				t.Fatal(err)
			}
			_, rpcErr := rpcCall(t, b, "bridge.migration", nil)
			if rpcErr == nil || rpcErr.Code != CodeConflict || readSettingsPort(t, b) != 19193 {
				t.Fatal("ordinary reopen replayed an interrupted import")
			}
			if flags, ok := rpcErr.Data.(map[string]bool); !ok || !flags["migrationReport"] || len(flags) != 1 {
				t.Fatal("expected a report-specific conflict marker without report contents")
			}
			if _, rpcErr := rpcCall(t, b, "bridge.migration", map[string]bool{"force": true}); rpcErr != nil || readSettingsPort(t, b) != 19191 {
				t.Fatal("explicit retry failed")
			}
		})
	}
}
