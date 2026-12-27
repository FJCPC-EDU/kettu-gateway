package kettubridge

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/usage"
)

// Only the native dialog chooses the destination; the page selects one of two routes.
// Keep the exact bytes on this side, even for an archive larger than a frame.
func (b *Bridge) handleSaveExport(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Route string          `json:"route"`
		Query json.RawMessage `json:"query"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.Route != "/api/archive/file" && p.Route != "/api/usage/requests.csv" {
		return nil, invalidParams("route", "unsupported export")
	}
	pick, err := b.handleSaveDialog(ctx, raw)
	if err != nil || pick["canceled"] == true {
		return pick, err
	}
	path, err := safeSavePath(pick["path"].(string), "")
	if err != nil {
		return nil, invalidParams("path", err.Error())
	}
	rec, err := b.serveHTTP(ctx, httpRequestParams{Method: http.MethodGet, Path: p.Route, Query: p.Query})
	if err != nil {
		return nil, err
	}
	data := rec.body.Bytes()
	size := rec.header.Get("Content-Length")
	if rec.statusCode() != http.StatusOK || (size != "" && size != strconv.Itoa(len(data))) || !validExport(p.Route, normalizeContentType(rec.header.Get("Content-Type")), data) {
		return nil, rpcError(CodeInternal, "Invalid or incomplete gateway export", nil)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || !fi.IsDir() {
		return nil, rpcError(CodeNotFound, "Destination folder unavailable", nil)
	}
	// The native dialog already confirmed replacement of an existing file.
	if err := writeFileAtomicContext(ctx, path, data, 0o600); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "path": path, "bytes": len(data)}, nil
}

func validExport(route, mime string, data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	if route == "/api/archive/file" {
		var archive struct {
			ID                string `json:"id"`
			Request, Response *struct{}
		}
		return mime == "application/json" && json.Unmarshal(data, &archive) == nil && archive.ID != "" && archive.Request != nil && archive.Response != nil
	}
	if mime != "text/csv" {
		return false
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil || !slices.Equal(header, usage.CSVHeader) {
		return false
	}
	for {
		if _, err := r.Read(); err != nil {
			return err == io.EOF
		}
	}
}
