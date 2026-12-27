package kettubridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// MaxUIStateBytes is the size cap for bridge.uiState (256 KiB).
	MaxUIStateBytes = 256 * 1024
	uiStateFileName = "ui-state.json"
)

type uiStateDoc struct {
	State     json.RawMessage `json:"state"`
	UpdatedAt int64           `json:"updatedAt"`
}

type uiStateSetParams struct {
	State json.RawMessage `json:"state"`
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

func (b *Bridge) uiStatePath() string { return filepath.Join(b.dataDir, uiStateFileName) }

func (b *Bridge) loadUIStateLocked() (uiStateDoc, error) {
	raw, err := os.ReadFile(b.uiStatePath())
	if errors.Is(err, os.ErrNotExist) {
		return uiStateDoc{State: json.RawMessage("{}")}, nil
	}
	if err != nil {
		return uiStateDoc{}, err
	}
	var doc uiStateDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return uiStateDoc{}, err
	}
	if len(bytes.TrimSpace(doc.State)) == 0 {
		doc.State = json.RawMessage("{}")
	}
	return doc, nil
}

func (b *Bridge) saveUIStateLocked(doc uiStateDoc) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return writeFileAtomic(b.uiStatePath(), append(raw, '\n'), 0o600)
}

func (b *Bridge) handleUIStateGet(raw json.RawMessage) (any, error) {
	var params struct {
		Key string `json:"key"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	b.uiMu.Lock()
	defer b.uiMu.Unlock()
	doc, err := b.loadUIStateLocked()
	if err != nil {
		return nil, rpcError(CodeInternal, "read ui state: "+err.Error(), nil)
	}
	if key := params.Key; key != "" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(doc.State, &obj); err != nil || obj == nil {
			return map[string]any{"key": key, "value": nil, "updatedAt": doc.UpdatedAt}, nil
		}
		val := obj[key]
		if len(val) == 0 {
			return map[string]any{"key": key, "value": nil, "updatedAt": doc.UpdatedAt}, nil
		}
		return map[string]any{"key": key, "value": val, "updatedAt": doc.UpdatedAt}, nil
	}
	return map[string]any{
		"state":     doc.State,
		"updatedAt": doc.UpdatedAt,
		"bytes":     len(doc.State),
	}, nil
}

func (b *Bridge) handleUIStateSet(raw json.RawMessage) (any, error) {
	var params uiStateSetParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, invalidParams("params", "invalid bridge.uiState.set params: "+err.Error())
	}
	b.uiMu.Lock()
	defer b.uiMu.Unlock()
	var next json.RawMessage
	if key := params.Key; key != "" {
		doc, err := b.loadUIStateLocked()
		if err != nil {
			return nil, rpcError(CodeInternal, "read ui state: "+err.Error(), nil)
		}
		obj := map[string]json.RawMessage{}
		if len(bytes.TrimSpace(doc.State)) > 0 {
			if json.Unmarshal(doc.State, &obj) != nil || obj == nil {
				return nil, invalidParams("state", "key updates require an object")
			}
		}
		val := params.Value
		if len(bytes.TrimSpace(val)) == 0 {
			val = json.RawMessage("null")
		}
		obj[key] = val
		merged, err := json.Marshal(obj)
		if err != nil {
			return nil, rpcError(CodeInternal, "encode ui state: "+err.Error(), nil)
		}
		next = merged
	} else {
		if len(bytes.TrimSpace(params.State)) == 0 {
			return nil, invalidParams("state", "state (or key/value) is required")
		}
		next = bytes.TrimSpace(params.State)
	}
	if len(next) > MaxUIStateBytes {
		return nil, invalidParams("state", fmt.Sprintf("ui state is %d bytes, over the %d byte limit", len(next), MaxUIStateBytes))
	}
	now := time.Now().UnixMilli()
	if err := b.saveUIStateLocked(uiStateDoc{State: next, UpdatedAt: now}); err != nil {
		return nil, rpcError(CodeInternal, "save ui state: "+err.Error(), nil)
	}
	return map[string]any{"ok": true, "bytes": len(next), "updatedAt": now}, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	return writeFileAtomicContext(context.Background(), path, data, mode)
}

func writeFileAtomicContext(ctx context.Context, path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp)
		if werr != nil {
			return werr
		}
		return cerr
	}
	_ = os.Chmod(tmp, mode)
	if err := ctx.Err(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
