package kettubridge

import (
	"bytes"
	"context"
	"encoding/csv"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/usage"
)

func TestStreamRequestCSV(t *testing.T) {
	var buf bytes.Buffer
	if err := usage.WriteCSV(&buf, nil); err != nil {
		t.Fatal(err)
	}
	header := bytes.Clone(buf.Bytes())
	buf.Reset()
	fields := make([]string, len(usage.CSVHeader))
	fields[0] = "synthetic,\n\"quoted\""
	fields[len(fields)-1] = strings.Repeat("a", 8192) + "完"
	writer := csv.NewWriter(&buf)
	if err := writer.Write(fields); err != nil {
		t.Fatal(err)
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		t.Fatal(err)
	}
	row := buf.Bytes()
	rows := httpMaxResponseBytes/len(row) + 1
	wantSize := int64(len(header) + len(row)*rows)
	const route = "/api/usage/requests.csv"
	dir := t.TempDir()
	dst := filepath.Join(dir, "requests.csv")
	var mode string
	var cancel context.CancelFunc
	b := newTestBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != route || r.URL.Query().Get("period") != "all" {
			t.Error("wrong export request")
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		switch mode {
		case "status":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "type":
			w.Header().Set("Content-Type", "application/json")
		case "length":
			w.Header().Set("Content-Length", "1")
		}
		if _, err := w.Write(header); err != nil {
			return
		}
		switch mode {
		case "utf8":
			bad := bytes.Clone(row)
			bad[len(bad)-2] = 0xff
			w.Write(bad)
		case "columns":
			w.Write([]byte("only,two\n"))
		case "quote":
			w.Write([]byte("\"unfinished\n"))
		case "cancel":
			cancel()
			if _, err := w.Write(row); err == nil {
				t.Error("canceled writer accepted another row")
			}
		case "changed":
			if err := os.WriteFile(dst, []byte("newer file"), 0600); err != nil {
				t.Error(err)
			}
		case "complete", "truncated":
			for range rows - 1 {
				if _, err := w.Write(row); err != nil {
					return
				}
			}
			if mode == "truncated" {
				w.Write(row[:len(row)-1])
				return
			}
			w.Write(row)
		}
	}))
	b.dialogs = &fakeDialogs{savePath: dst}
	for _, mode = range []string{"status", "type", "length", "utf8", "columns", "quote", "cancel", "changed", "truncated", "complete"} {
		t.Run(mode, func(t *testing.T) {
			if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			var ctx context.Context
			ctx, cancel = context.WithCancel(t.Context())
			defer cancel()
			_, err := b.handleSaveExport(ctx, []byte(`{"route":"/api/usage/requests.csv","query":"period=all"}`))
			if mode == "complete" {
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(dst)
				if err != nil || info.Size() != wantSize || info.Size() <= httpMaxResponseBytes {
					t.Fatal("incomplete large CSV")
				}
			} else {
				if err == nil {
					t.Fatal("invalid or canceled CSV committed")
				}
				want := "original"
				if mode == "changed" {
					want = "newer file"
				}
				if data, err := os.ReadFile(dst); err != nil || string(data) != want {
					t.Fatal("destination changed")
				}
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || len(b.transfers.entries) != 0 {
				t.Fatal("temporary file or transfer leaked")
			}
		})
	}
}
