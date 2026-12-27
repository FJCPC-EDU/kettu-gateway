package kettubridge

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
)

const (
	// MaxExportModels matches the old gateway's types.MaxExportModels and the
	// Kettu host's providers.register limit (500).
	MaxExportModels = 500
	// ProviderName is the provider name registered in Kettu.
	ProviderName = "Kettu Gateway"
	// LoopbackKeySetting is the plugin secret setting holding loopbackKey.
	LoopbackKeySetting = "loopbackKey"
	// GatewayKeyPrefix matches the old gateway's sk-kgw- keys.
	GatewayKeyPrefix = "sk-kgw-"
)

var exportProtocols = []string{"anthropic", "chat", "responses", "gemini"}

// ProviderModel is a model as Kettu's provider registration takes it.
type ProviderModel struct {
	ID              string `json:"id"`
	Name            string `json:"name,omitempty"`
	ContextWindow   int    `json:"contextWindow,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	Reasoning       bool   `json:"reasoning,omitempty"`
}

// ProviderRegistration is what Kettu's providers.register takes.
type ProviderRegistration struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Protocol   string          `json:"protocol"`
	BaseURL    string          `json:"baseUrl"`
	Models     []ProviderModel `json:"models"`
	KeySetting string          `json:"keySetting"`
	Auth       string          `json:"auth"`
}

// ExportInfo is the outcome of bridge.exportInfo, the same shape as the old
// kettu.exportInfo.
type ExportInfo struct {
	Provider    ProviderRegistration `json:"provider"`
	LoopbackKey string               `json:"loopbackKey"`
	ImportLinks map[string]string    `json:"importLinks"`
	LANUrls     []string             `json:"lanUrls"`
}

type exposedEntry struct {
	ID              string
	Name            string
	ContextWindow   int
	MaxOutputTokens int
	Reasoning       bool
}

// exposedEntries builds the deduplicated, ordered list of models the gateway
// exposes, in Kettu's export order:
//
//  1. routing groups (group/<id>, including listed-as ids)
//  2. auto-aggregated model groups (auto/<model>)
//  3. provider/model entries
//
// Each bucket keeps provider.Catalog()'s order, the first occurrence of an id
// wins, and the result is capped at 500.
func exposedEntries() []exposedEntry {
	catalog := provider.Catalog()
	var groups, autos, direct []exposedEntry
	for _, e := range catalog {
		item := exposedEntry{
			ID:              e.ID,
			Name:            strings.TrimSpace(e.Name),
			ContextWindow:   e.Context,
			MaxOutputTokens: e.Output,
			Reasoning:       e.Reasoning,
		}
		switch {
		case strings.HasPrefix(e.ID, provider.GroupPrefix):
			groups = append(groups, item)
		case e.Group != "" || strings.HasPrefix(e.ID, provider.AutoPrefix):
			autos = append(autos, item)
		default:
			direct = append(direct, item)
		}
	}
	seen := make(map[string]struct{}, len(catalog))
	out := make([]exposedEntry, 0, min(len(catalog), MaxExportModels))
	for _, bucket := range [][]exposedEntry{groups, autos, direct} {
		for _, e := range bucket {
			if len(out) >= MaxExportModels {
				return out
			}
			if e.ID == "" {
				continue
			}
			if _, dup := seen[e.ID]; dup {
				continue
			}
			seen[e.ID] = struct{}{}
			out = append(out, e)
		}
	}
	return out
}

func exposedModelIDs() []string {
	entries := exposedEntries()
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	return ids
}

func exposedModels() []ProviderModel {
	entries := exposedEntries()
	out := make([]ProviderModel, 0, len(entries))
	for _, e := range entries {
		out = append(out, ProviderModel{
			ID:              e.ID,
			Name:            e.Name,
			ContextWindow:   e.ContextWindow,
			MaxOutputTokens: e.MaxOutputTokens,
			Reasoning:       e.Reasoning,
		})
	}
	return out
}

func (b *Bridge) handleExportInfo(raw json.RawMessage) (ExportInfo, error) {
	var params struct {
		Protocol string `json:"protocol"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return ExportInfo{}, err
	}
	proto := strings.ToLower(strings.TrimSpace(params.Protocol))
	if proto == "" {
		proto = "anthropic"
	}
	if !validProtocol(proto) {
		return ExportInfo{}, invalidParams("protocol", "protocol must be anthropic, chat, responses, or gemini")
	}
	running, port, lan, host := b.endpoint()
	if b.listenerAddr != nil && !running {
		return ExportInfo{}, rpcError(CodeConflict, "Gateway is not listening", map[string]bool{"listenerDown": true})
	}
	key, err := b.loopbackKey()
	if err != nil {
		return ExportInfo{}, rpcError(CodeInternal, "load loopback key: "+err.Error(), nil)
	}
	baseURL := endpointURL(host, port)
	models := exposedModels()
	modelIDs := make([]string, len(models))
	for i, m := range models {
		modelIDs[i] = m.ID
	}
	importLinks := make(map[string]string, len(exportProtocols))
	for _, p := range exportProtocols {
		importLinks[p] = buildImportLink(ProviderName, p, baseURL, modelIDs, key)
	}
	lanURLs := []string{}
	if lan {
		port := strconv.Itoa(port)
		for _, h := range gateway.LANHosts() {
			lanURLs = append(lanURLs, "http://"+net.JoinHostPort(h, port))
		}
	}
	return ExportInfo{
		Provider: ProviderRegistration{
			ID:         "kettu-gateway-" + proto,
			Name:       ProviderName,
			Protocol:   proto,
			BaseURL:    baseURL,
			Models:     models,
			KeySetting: LoopbackKeySetting,
			Auth:       "bearer",
		},
		LoopbackKey: key,
		ImportLinks: importLinks,
		LANUrls:     lanURLs,
	}, nil
}

func buildImportLink(name, proto, baseURL string, modelIDs []string, key string) string {
	endpoints := map[string]string{proto: baseURL}
	payload := map[string]any{
		"name":      name,
		"auth":      "bearer",
		"baseUrl":   baseURL,
		"endpoints": endpoints,
		"models":    modelIDs,
		"key":       key,
	}
	rawJSON, _ := json.Marshal(payload)
	encoded := base64.RawURLEncoding.EncodeToString(rawJSON)
	q := url.Values{}
	q.Set("name", name)
	q.Set("auth", "bearer")
	q.Set(proto, baseURL)
	if len(modelIDs) > 0 {
		q.Set("models", strings.Join(modelIDs, ","))
	}
	q.Set("data", encoded)
	return "kettu://provider/import?" + q.Encode()
}

// loopbackKey reads the legacy internal.key if present, else generates and
// persists one in the same sk-kgw-<32 base36> shape. Magpie accepts loopback
// callers without a gateway key; Kettu still requires a non-empty key to
// register a provider, so this key is only a placeholder secret.
func (b *Bridge) loopbackKey() (string, error) {
	b.keyMu.Lock()
	defer b.keyMu.Unlock()
	p := filepath.Join(b.dataDir, "internal.key")
	if raw, err := os.ReadFile(p); err == nil {
		if k := strings.TrimSpace(string(raw)); k != "" {
			return k, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	k, err := generateLoopbackKey()
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(k+"\n"), 0o600); err != nil {
		return "", err
	}
	return k, nil
}

const keyAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

func generateLoopbackKey() (string, error) {
	const bodyLen = 32
	const maxUnbiased = 252 // 36*7; avoids modulo bias for random bytes < 252
	out := make([]byte, len(GatewayKeyPrefix)+bodyLen)
	copy(out, GatewayKeyPrefix)
	pos := len(GatewayKeyPrefix)
	var buf [64]byte
	for pos < len(out) {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("crypto/rand: %w", err)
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
