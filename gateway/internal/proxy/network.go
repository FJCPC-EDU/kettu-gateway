package proxy

import (
	"net"
	"sort"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// LANAddresses enumerates all valid, non-loopback, non-link-local IPv4 and IPv6 addresses
// on active network interfaces. IPv4 addresses are listed before IPv6, sorted lexically.
func LANAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []string{}
	}
	var v4, v6 []string
	seen := make(map[string]struct{})

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			s := ip.String()
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			if ip.To4() != nil {
				v4 = append(v4, s)
			} else {
				v6 = append(v6, s)
			}
		}
	}

	sort.Strings(v4)
	sort.Strings(v6)
	out := make([]string, 0, len(v4)+len(v6))
	out = append(out, v4...)
	out = append(out, v6...)
	return out
}

// ExposedModels builds the deduplicated list of externally visible model IDs from cfg:
// enabled group/<id>, auto/<model>, and <upstreamId>/<model> (using alias when set).
// At most types.MaxExportModels entries are returned.
func ExposedModels(cfg *types.Config) []types.ProviderModel {
	if cfg == nil {
		return []types.ProviderModel{}
	}
	seen := make(map[string]struct{})
	out := make([]types.ProviderModel, 0)
	add := func(m types.ProviderModel) {
		if len(out) >= types.MaxExportModels {
			return
		}
		if _, dup := seen[m.ID]; dup {
			return
		}
		seen[m.ID] = struct{}{}
		out = append(out, m)
	}

	// 1. Enabled route groups: group/<id>
	for _, g := range cfg.Groups {
		if !g.Enabled {
			continue
		}
		add(types.ProviderModel{
			ID:   types.GroupTargetPrefix + g.ID,
			Name: g.Name,
		})
	}

	// 2. Auto-aggregated models from enabled upstreams: auto/<modelName>
	autoSeen := make(map[string]types.ProviderModel)
	autoOrder := make([]string, 0)
	for _, u := range cfg.Upstreams {
		if !u.Enabled {
			continue
		}
		for _, m := range u.Models {
			key := m.ID
			if m.Alias != "" {
				key = m.Alias
			}
			if _, ok := autoSeen[key]; !ok {
				name := m.Name
				if name == "" {
					name = key
				}
				autoSeen[key] = types.ProviderModel{
					ID:              types.AutoTargetPrefix + key,
					Name:            name,
					ContextWindow:   m.ContextWindow,
					MaxOutputTokens: m.MaxOutputTokens,
					Reasoning:       m.Reasoning,
				}
				autoOrder = append(autoOrder, key)
			}
		}
	}
	for _, key := range autoOrder {
		add(autoSeen[key])
	}

	// 3. Direct upstream models: <upstreamId>/<model>
	for _, u := range cfg.Upstreams {
		if !u.Enabled {
			continue
		}
		for _, m := range u.Models {
			modelKey := m.ID
			if m.Alias != "" {
				modelKey = m.Alias
			}
			name := m.Name
			if name == "" {
				name = modelKey
			}
			add(types.ProviderModel{
				ID:              u.ID + "/" + modelKey,
				Name:            name,
				ContextWindow:   m.ContextWindow,
				MaxOutputTokens: m.MaxOutputTokens,
				Reasoning:       m.Reasoning,
			})
		}
	}

	return out
}

// ExposedModelIDs returns only the IDs from ExposedModels(cfg).
func ExposedModelIDs(cfg *types.Config) []string {
	models := ExposedModels(cfg)
	ids := make([]string, len(models))
	for i, m := range models {
		ids[i] = m.ID
	}
	return ids
}

// ModelAllowed reports whether modelID is permitted by key.AllowedModels.
func ModelAllowed(key types.GatewayKey, modelID string) bool {
	if key.ID == types.InternalKeyID {
		return true
	}
	for _, allowed := range key.AllowedModels {
		if allowed == "*" || allowed == modelID {
			return true
		}
	}
	return false
}
