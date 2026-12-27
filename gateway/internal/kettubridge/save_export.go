package kettubridge

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/usage"
)

// Serialize only the final recheck and rename, never the download or dialog.
var exportCommitMu sync.Mutex

type exportTarget struct {
	path     string
	selected os.FileInfo
}

// Called before releasing the picker to the next Save As request.
func (t *exportTarget) selectPath(p string) error {
	path, err := safeSavePath(p, "")
	if err != nil {
		return invalidParams("path", err.Error())
	}
	t.path = path
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return invalidParams("path", "expected a regular file")
	}
	// Stat the handle: on Windows a path stat may look up the file ID lazily.
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	t.selected, err = f.Stat()
	return err
}

func (t exportTarget) commit(ctx context.Context, tmp string) error {
	exportCommitMu.Lock()
	defer exportCommitMu.Unlock()
	if t.selected != nil {
		now, err := os.Lstat(t.path)
		if err != nil || !now.Mode().IsRegular() || !os.SameFile(t.selected, now) || now.Size() != t.selected.Size() || !now.ModTime().Equal(t.selected.ModTime()) {
			return rpcError(CodeConflict, "Destination changed; choose it again", nil)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.selected == nil {
		if err := publishNew(tmp, t.path); err != nil {
			if os.IsExist(err) {
				return rpcError(CodeConflict, "Destination changed; choose it again", nil)
			}
			return err
		}
		return nil
	}
	return os.Rename(tmp, t.path)
}

// Only the native dialog chooses the destination; the page selects one of two routes.
func (b *Bridge) handleSaveExport(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Route string          `json:"route"`
		Query json.RawMessage `json:"query"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	archive := p.Route == "/api/archive/file"
	if !archive && p.Route != "/api/usage/requests.csv" {
		return nil, invalidParams("route", "unsupported export")
	}
	return b.saveAs(ctx, raw, func(f *os.File) (int64, error) {
		sink := exportSink{ctx, f}
		rec, err := b.serveHTTPTo(ctx, httpRequestParams{Method: http.MethodGet, Path: p.Route, Query: p.Query}, sink)
		if err != nil {
			return 0, err
		}
		invalid := rpcError(CodeInternal, "Invalid or incomplete gateway export", nil)
		if rec.statusCode() != http.StatusOK {
			return 0, invalid
		}
		mime := normalizeContentType(rec.header.Get("Content-Type"))
		size, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			return 0, err
		}
		if n := rec.header.Get("Content-Length"); n != "" && n != strconv.FormatInt(size, 10) {
			return 0, invalid
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		if archive {
			if mime != "application/json" || !validArchive(ctx, f) {
				return 0, invalid
			}
		} else if mime != "text/csv" || !validCSV(ctx, f, size) {
			return 0, invalid
		}
		return size, nil
	})
}

func (b *Bridge) handleSaveWords(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Text string `json:"text"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.Text == "" || len(p.Text) > saveFileMaxBytes {
		return nil, invalidParams("text", "invalid word list size")
	}
	return b.saveAs(ctx, raw, func(f *os.File) (int64, error) {
		n, err := f.WriteString(p.Text)
		return int64(n), err
	})
}

// The picker and commit must be one native call: page replies may wait for visibility.
func (b *Bridge) saveAs(ctx context.Context, raw json.RawMessage, write func(*os.File) (int64, error)) (any, error) {
	var target exportTarget
	pick, err := b.handleSaveDialog(ctx, raw, &target)
	if err != nil || pick["canceled"] == true {
		return pick, err
	}
	return target.save(ctx, write)
}

func (target exportTarget) save(ctx context.Context, write func(*os.File) (int64, error)) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(target.path), ".export-*.tmp")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	size, err := write(f)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := target.commit(ctx, f.Name()); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "path": target.path, "bytes": size, "overwritten": target.selected != nil}, nil
}

type exportSink struct {
	ctx  context.Context
	file *os.File
}

func (s exportSink) Write(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.file.Write(p)
}

func validCSV(ctx context.Context, f *os.File, size int64) bool {
	// WriteCSV always terminates each row. csv.Reader alone also accepts a
	// truncated final field if the column count still happens to match.
	var last [1]byte
	if size == 0 {
		return false
	}
	if _, err := f.ReadAt(last[:], size-1); err != nil || last[0] != '\n' {
		return false
	}
	// Bound a single malformed (e.g. unterminated quoted) row, not the history.
	input := &io.LimitedReader{R: bufio.NewReaderSize(f, 64<<10), N: httpMaxResponseBytes}
	r := csv.NewReader(input)
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil || !slices.Equal(header, usage.CSVHeader) {
		return false
	}
	for ctx.Err() == nil {
		input.N = httpMaxResponseBytes
		row, err := r.Read()
		if err != nil {
			return err == io.EOF && r.InputOffset() == size
		}
		if input.N == 0 {
			return false
		}
		for _, field := range row {
			if !utf8.ValidString(field) {
				return false
			}
		}
	}
	return false
}
