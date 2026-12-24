package config

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

const keyAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

// GeneratePlainKey creates a new high-entropy gateway key with prefix "sk-kmr-" followed by 32
// lowercase alphanumeric characters ([0-9a-z]), matching config-schema.json and rpc-protocol.md §5.5.
func GeneratePlainKey() (string, error) {
	const bodyLen = 32
	// 36 divides 252 evenly (36 * 7 = 252), avoiding modulo bias on random bytes < 252.
	const maxUnbiased = 252

	out := make([]byte, len(types.GatewayKeyPrefix)+bodyLen)
	copy(out, types.GatewayKeyPrefix)

	var buf [64]byte
	pos := len(types.GatewayKeyPrefix)
	for pos < len(out) {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("crypto/rand failed: %w", err)
		}
		for _, b := range buf {
			if b >= maxUnbiased {
				continue
			}
			out[pos] = keyAlphabet[int(b)%len(keyAlphabet)]
			pos++
			if pos == len(out) {
				break
			}
		}
	}
	return string(out), nil
}

func validPlainGatewayKey(plain string) bool {
	if !strings.HasPrefix(plain, types.GatewayKeyPrefix) {
		return false
	}
	rest := plain[len(types.GatewayKeyPrefix):]
	if len(rest) < 16 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// atomicWriteFile writes data to a sibling temporary file, fsyncs it, closes it, and renames it
// over path. On Windows os.Rename replaces existing regular files in modern Go; a fallback remove
// is included if the target blocks replacement.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpName, perm)
	}

	if err := os.Rename(tmpName, path); err != nil {
		if runtime.GOOS == "windows" {
			_ = os.Remove(path)
			if err2 := os.Rename(tmpName, path); err2 == nil {
				cleanup = false
				return nil
			}
		}
		return fmt.Errorf("rename %s -> %s: %w", tmpName, path, err)
	}
	cleanup = false
	return nil
}

func marshalConfigJSON(cfg *types.Config) ([]byte, error) {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, byte(10)), nil
}
