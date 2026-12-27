package kettubridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

const (
	legacyConfigFile = "config.json"
	migrationReport  = "migration-report.json"
	// DefaultPort is Kettu Gateway's default loopback port (unchanged from the
	// old gateway and the Kettu provider baseUrl).
	DefaultPort = 18425
)

// MigrationReport is the report returned by bridge.migration and written to
// <data>/migration-report.json.
type MigrationReport struct {
	Version    int             `json:"version"`
	StartedAt  string          `json:"startedAt"`
	FinishedAt string          `json:"finishedAt"`
	OK         bool            `json:"ok"`
	InProgress bool            `json:"inProgress,omitempty"`
	Migrated   bool            `json:"migrated"`
	Source     MigrationSource `json:"source"`
	Target     MigrationTarget `json:"target"`
	Port       MigrationPort   `json:"port"`
	Counts     MigrationCounts `json:"counts"`
	Items      []MigrationItem `json:"items"`
	Warnings   []string        `json:"warnings"`
	Errors     []string        `json:"errors"`
}

type MigrationSource struct {
	Dir           string `json:"dir"`
	ConfigPath    string `json:"configPath"`
	ConfigFound   bool   `json:"configFound"`
	ConfigVersion int    `json:"configVersion,omitempty"`
}

type MigrationTarget struct {
	Dir           string `json:"dir"`
	SettingsPath  string `json:"settingsPath"`
	ProvidersPath string `json:"providersPath"`
}

type MigrationPort struct {
	Previous  int  `json:"previous"`
	Target    int  `json:"target"`
	Effective int  `json:"effective"`
	Written   bool `json:"written"`
	HotReload bool `json:"hotReload"`
}

type MigrationCounts struct {
	UpstreamsTotal    int `json:"upstreamsTotal"`
	UpstreamsMigrated int `json:"upstreamsMigrated"`
	UpstreamsSkipped  int `json:"upstreamsSkipped"`
	GroupsTotal       int `json:"groupsTotal"`
	GroupsMigrated    int `json:"groupsMigrated"`
	GroupsSkipped     int `json:"groupsSkipped"`
	KeysSkipped       int `json:"keysSkipped"`
	AccountsSkipped   int `json:"accountsSkipped"`
}

type MigrationItem struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Status string `json:"status"` // migrated | skipped | failed
	NewID  string `json:"newId,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// --- legacy config (docs/contracts/config-schema.json) ---

type legacyConfig struct {
	Version     int               `json:"version"`
	Server      legacyServer      `json:"server"`
	Upstreams   []legacyUpstream  `json:"upstreams"`
	Groups      []legacyGroup     `json:"groups"`
	GatewayKeys []json.RawMessage `json:"gatewayKeys"`
}

type legacyServer struct {
	Port        int      `json:"port"`
	LANEnabled  bool     `json:"lanEnabled"`
	CORSOrigins []string `json:"corsOrigins"`
}

type legacyUpstream struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Enabled         *bool             `json:"enabled"`
	AuthType        string            `json:"authType"`
	PresetID        string            `json:"presetId"`
	IconDataURL     string            `json:"iconDataUrl"`
	Protocols       map[string]string `json:"protocols"`
	APIKey          string            `json:"apiKey"`
	ExtraHeaders    map[string]string `json:"extraHeaders"`
	Models          []legacyModel     `json:"models"`
	Accounts        []legacyAccount   `json:"accounts"`
	AccountStrategy string            `json:"accountStrategy"`
	UserAgent       string            `json:"userAgent"`
	PassUserAgent   *bool             `json:"passUserAgent"`
	PassHeaders     []string          `json:"passHeaders"`
	ReplyHeaders    []string          `json:"replyHeaders"`
	ExtraBody       map[string]any    `json:"extraBody"`
	AuthHeader      string            `json:"authHeader"`
	FirstTokenSec   int               `json:"firstTokenSec"`
	RestCapMin      int               `json:"restCapMin"`
	LimitRestCapMin int               `json:"limitRestCapMin"`
	LimitRestOff    bool              `json:"limitRestOff"`
	RateRestOff     bool              `json:"rateRestOff"`
	QuotaRestMin    int               `json:"quotaRestMin"`
	UseFirst        bool              `json:"useFirst"`
	Sink            bool              `json:"sink"`
	NoStandIn       bool              `json:"noStandIn"`
	MaxConcurrency  int               `json:"maxConcurrency"`
	MaxRPM          int               `json:"maxRPM"`
	RetryPolicy     json.RawMessage   `json:"retryPolicy"`
	Note            string            `json:"note"`
	Category        string            `json:"category"`
}

type legacyModel struct {
	ID              string `json:"id"`
	Alias           string `json:"alias"`
	Name            string `json:"name"`
	ContextWindow   int    `json:"contextWindow"`
	MaxOutputTokens int    `json:"maxOutputTokens"`
	Reasoning       bool   `json:"reasoning"`
}

type legacyAccount struct {
	ID        string         `json:"id"`
	Label     string         `json:"label"`
	Enabled   *bool          `json:"enabled"`
	Weight    float64        `json:"weight"`
	TokenData map[string]any `json:"tokenData"`
}

type legacyGroup struct {
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Enabled       *bool              `json:"enabled"`
	Strategy      string             `json:"strategy"`
	Sticky        string             `json:"sticky"`
	CooldownSec   int                `json:"cooldownSec"`
	FirstTokenSec int                `json:"firstTokenSec"`
	PatienceSec   int                `json:"patienceSec"`
	Note          string             `json:"note"`
	ListedAs      string             `json:"listedAs"`
	Pick          string             `json:"pick"`
	Sink          bool               `json:"sink"`
	NoSink        bool               `json:"noSink"`
	WaitFull      bool               `json:"waitFull"`
	First         string             `json:"first"`
	Off           []string           `json:"off"`
	Weights       map[string]float64 `json:"weights"`
	Accounts      []json.RawMessage  `json:"accounts"`
	Keys          []string           `json:"keys"`
	Unlists       bool               `json:"unlists"`
	Context       int                `json:"context"`
	Output        int                `json:"output"`
	Levels        []string           `json:"levels"`
	Match         []string           `json:"match"`
	NoReroute     bool               `json:"noReroute"`
	Classifier    json.RawMessage    `json:"classifier"`
	Members       []legacyMember     `json:"members"`
	Rules         []json.RawMessage  `json:"rules"`
}

type legacyMember struct {
	Target  string  `json:"target"`
	Weight  float64 `json:"weight"`
	Enabled *bool   `json:"enabled"`
}

func boolOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

// migrationParams are the optional parameters of bridge.migration.
type migrationParams struct {
	// Only an explicit force can replay a completed import.
	Force bool `json:"force"`
}

// Absence or JSON null must not decode as a recorded false and authorize replay.
func readMigrationReport(data []byte) (MigrationReport, bool) {
	var r MigrationReport
	var required struct {
		StartedAt, FinishedAt time.Time
		OK, Migrated          *bool
		Source                struct{ ConfigFound *bool }
	}
	if json.Unmarshal(data, &required) != nil || required.OK == nil || required.Migrated == nil || required.Source.ConfigFound == nil ||
		required.StartedAt.IsZero() || required.FinishedAt.IsZero() || json.Unmarshal(data, &r) != nil {
		return r, false
	}
	if r.InProgress || r.Version != 1 || r.Source.ConfigPath == "" || r.Target.SettingsPath == "" || r.Errors == nil || r.OK != (len(r.Errors) == 0) {
		return r, false
	}
	if r.Migrated {
		return r, r.Source.ConfigFound && r.Source.ConfigVersion > 0
	}
	// A read/parse failure or a 0.3.1 no-op has no parsed config version.
	return r, r.Source.ConfigVersion == 0 && (!r.OK || !r.Source.ConfigFound)
}

func (b *Bridge) handleMigration(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var params migrationParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return b.migrate(ctx, params.Force, saveMigrationReport)
}

func saveMigrationReport(path string, report MigrationReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

func (b *Bridge) migrate(ctx context.Context, force bool, save func(string, MigrationReport) error) (map[string]any, error) {
	b.providersMu.Lock()
	defer b.providersMu.Unlock()
	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	path := filepath.Join(b.dataDir, migrationReport)
	previous, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var prior MigrationReport
	var completed bool
	if err == nil {
		var valid bool
		prior, valid = readMigrationReport(previous)
		// A failed run that reached live writes is not a retryable parse error.
		completed = valid && prior.Migrated && prior.OK
		if !force {
			if !valid || (prior.Migrated && !prior.OK) {
				return nil, rpcError(CodeConflict, "Unreadable or unfinished migration report; check it before forcing a new import", map[string]bool{"migrationReport": true})
			}
			if completed {
				return map[string]any{"report": prior, "skipped": true}, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report, legacy, before := b.prepareMigration()
	if report.OK && (report.Migrated || before.Port != report.Port.Target) {
		// Publish a replay barrier before the first provider, settings or group write.
		marker := report
		marker.OK, marker.InProgress = false, true
		if err := save(path, marker); err != nil {
			return nil, err
		}
		b.applyMigration(&report, legacy, before)
	} else if report.OK || (force && err == nil) {
		// A no-op or failed forced preflight must not displace an existing guard.
		report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		return map[string]any{"report": report}, nil
	}
	report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	final := report
	if completed && (!report.OK || !report.Migrated) {
		final = prior
	}
	if err := save(path, final); err != nil {
		return nil, err
	}
	b.emit.publish("migration.done", report)
	return map[string]any{"report": report}, nil
}

func (b *Bridge) prepareMigration() (MigrationReport, legacyConfig, settings.Settings) {
	now := time.Now().UTC()
	report := MigrationReport{
		Version:   1,
		StartedAt: now.Format(time.RFC3339),
		OK:        true,
		Items:     []MigrationItem{},
		Warnings:  []string{},
		Errors:    []string{},
		Source: MigrationSource{
			Dir:        b.dataDir,
			ConfigPath: filepath.Join(b.dataDir, legacyConfigFile),
		},
		Target: MigrationTarget{
			Dir:           settings.Dir(),
			SettingsPath:  settings.Path(),
			ProvidersPath: provider.Path(),
		},
	}
	report.Counts.UpstreamsTotal = 0

	// 1. Read the legacy config, if any.
	var legacy legacyConfig
	if raw, err := os.ReadFile(report.Source.ConfigPath); err == nil {
		report.Source.ConfigFound = true
		if err := json.Unmarshal(raw, &legacy); err != nil {
			report.OK = false
			report.Errors = append(report.Errors, "parse legacy config.json: "+err.Error())
		} else {
			if legacy.Version <= 0 {
				report.OK = false
				report.Errors = append(report.Errors, "missing legacy config version")
				return report, legacy, settings.Settings{}
			}
			report.Source.ConfigVersion = legacy.Version
			report.Migrated = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		report.OK = false
		report.Errors = append(report.Errors, "read legacy config.json: "+err.Error())
	}

	if !report.OK {
		return report, legacy, settings.Settings{}
	}
	// 2. Decide the port and update Magpie settings (settings.Port drives the
	// gateway listener; followSavedAddr hot-reloads it when the file changes).
	before := settings.Load()
	prevPort := portFromAddr(settings.SavedAddrOf(before))
	targetPort := DefaultPort
	if report.Migrated {
		if legacy.Server.Port >= 1024 && legacy.Server.Port <= 65535 {
			targetPort = legacy.Server.Port
		}
	} else if before.Port >= 1024 && before.Port <= 65535 {
		targetPort = before.Port
	}
	report.Port = MigrationPort{Previous: prevPort, Target: targetPort, Effective: targetPort}

	return report, legacy, before
}

func (b *Bridge) applyMigration(report *MigrationReport, legacy legacyConfig, before settings.Settings) {
	targetPort := report.Port.Target
	modelNames := map[string]string{}

	// 3. Migrate api_key upstreams into Magpie providers.
	upstreamMap := map[string]string{}          // legacy id -> Magpie provider id
	aliasMaps := map[string]map[string]string{} // legacy upstream id -> alias -> vendor model id
	usedProviderIDs := map[string]bool{}
	if report.Migrated {
		report.Counts.UpstreamsTotal = len(legacy.Upstreams)
		for _, u := range legacy.Upstreams {
			item, p, names, aliases, warnings, ok := migrateUpstream(u, usedProviderIDs)
			report.Warnings = append(report.Warnings, warnings...)
			if names != nil {
				for k, v := range names {
					modelNames[k] = v
				}
			}
			if !ok {
				report.Counts.UpstreamsSkipped++
				report.Items = append(report.Items, item)
				continue
			}
			if err := provider.Save(p); err != nil {
				item.Status = "failed"
				item.Reason = err.Error()
				report.Errors = append(report.Errors, fmt.Sprintf("upstream %s: %v", u.ID, err))
				report.Counts.UpstreamsSkipped++
				report.Items = append(report.Items, item)
				continue
			}
			usedProviderIDs[p.ID] = true
			upstreamMap[u.ID] = p.ID
			aliasMaps[u.ID] = aliases
			report.Counts.UpstreamsMigrated++
			report.Items = append(report.Items, item)
		}
		if n := len(legacy.GatewayKeys); n > 0 {
			report.Counts.KeysSkipped = n
			report.Warnings = append(report.Warnings, fmt.Sprintf("%d legacy gateway key(s) are stored as SHA-256 hashes and cannot be migrated; create new gateway keys in Magpie", n))
		}
		if legacy.Server.LANEnabled {
			report.Warnings = append(report.Warnings, "legacy server.lanEnabled was not migrated: Magpie LAN sharing requires named gateway keys, which cannot be imported")
		}
	}

	// 4. Persist Magpie settings: port (+ model display names).
	s := before
	s.Port = targetPort
	if len(modelNames) > 0 {
		if s.ModelNames == nil {
			s.ModelNames = map[string]string{}
		}
		for k, v := range modelNames {
			s.ModelNames[k] = v
		}
	}
	if err := settings.Save(s); err != nil {
		report.OK = false
		report.Errors = append(report.Errors, "save Magpie settings: "+err.Error())
	} else {
		report.Port.Written = true
		report.Port.Effective = targetPort
	}

	// 5. Migrate groups into Magpie routing groups.
	if report.Migrated {
		report.Counts.GroupsTotal = len(legacy.Groups)
		groupMap := map[string]string{}
		usedGroupIDs := map[string]bool{}
		// First pass: assign new ids so members can reference groups saved later.
		for _, g := range legacy.Groups {
			id := provider.GroupSlug(g.ID)
			if id == "" {
				id = provider.GroupSlug(g.Name)
			}
			if id == "" {
				id = "group-" + strconv.Itoa(len(groupMap)+1)
			}
			base := id
			for n := 2; usedGroupIDs[id]; n++ {
				id = base + "-" + strconv.Itoa(n)
			}
			usedGroupIDs[id] = true
			groupMap[g.ID] = id
		}
		for _, g := range legacy.Groups {
			if !boolOr(g.Enabled, true) {
				report.Counts.GroupsSkipped++
				report.Items = append(report.Items, MigrationItem{Kind: "group", ID: g.ID, Status: "skipped", Reason: "group is disabled in the legacy config"})
				continue
			}
			ng, item, warnings := migrateGroup(g, groupMap, upstreamMap, aliasMaps)
			report.Warnings = append(report.Warnings, warnings...)
			if item.Status == "skipped" {
				report.Counts.GroupsSkipped++
				report.Items = append(report.Items, item)
				continue
			}
			if err := provider.SaveGroup(ng); err != nil {
				item.Status = "failed"
				item.Reason = err.Error()
				report.Errors = append(report.Errors, fmt.Sprintf("group %s: %v", g.ID, err))
				report.Counts.GroupsSkipped++
				report.Items = append(report.Items, item)
				continue
			}
			report.Counts.GroupsMigrated++
			report.Items = append(report.Items, item)
		}
	}

	// Do not hold the write locks waiting for the asynchronous listener.
	addr := b.listening()
	report.Port.HotReload = addr != "" && portFromAddr(addr) == targetPort
	if len(report.Errors) > 0 {
		report.OK = false
	}
}

func migrateUpstream(u legacyUpstream, usedIDs map[string]bool) (MigrationItem, provider.Provider, map[string]string, map[string]string, []string, bool) {
	item := MigrationItem{Kind: "upstream", ID: u.ID}
	var warnings []string
	skip := func(reason string) (MigrationItem, provider.Provider, map[string]string, map[string]string, []string, bool) {
		item.Status = "skipped"
		item.Reason = reason
		return item, provider.Provider{}, nil, nil, warnings, false
	}
	if u.AuthType != "api_key" {
		return skip(fmt.Sprintf("authType %q is not migratable: Magpie keeps its own subscription accounts and cannot import legacy OAuth/CLI credentials", u.AuthType))
	}
	newID := provider.Slug(u.ID)
	if newID == "" {
		newID = provider.Slug(u.Name)
	}
	if newID == "" || newID == "magpie" || newID == "group" || newID == "auto" {
		return skip("provider id is not valid in Magpie")
	}
	base := newID
	for n := 2; usedIDs[newID]; n++ {
		newID = base + "-" + strconv.Itoa(n)
	}
	item.NewID = newID

	chat := strings.TrimSpace(u.Protocols["chat"])
	responses := strings.TrimSpace(u.Protocols["responses"])
	anthropic := strings.TrimSpace(u.Protocols["anthropic"])
	gemini := strings.TrimSpace(u.Protocols["gemini"])
	if chat == "" && responses == "" && anthropic == "" && gemini == "" {
		return skip("upstream has no protocol endpoints")
	}

	// Keys: accounts (api_key) win over the single apiKey.
	type keyEntry struct {
		name string
		key  string
		off  bool
	}
	var keys []keyEntry
	seenKeys := map[string]bool{}
	addKey := func(name, key string, off bool) {
		key = strings.TrimSpace(key)
		if key == "" || seenKeys[key] {
			return
		}
		seenKeys[key] = true
		keys = append(keys, keyEntry{name: strings.TrimSpace(name), key: key, off: off})
	}
	if len(u.Accounts) > 0 {
		for _, a := range u.Accounts {
			tok := ""
			if v, ok := a.TokenData["accessToken"].(string); ok {
				tok = v
			}
			name := a.Label
			if name == "" {
				name = a.ID
			}
			addKey(name, tok, !boolOr(a.Enabled, true))
		}
	} else {
		addKey("", u.APIKey, false)
	}
	if len(keys) == 0 {
		return skip("upstream has no API key or account token")
	}

	p := provider.Provider{
		ID:              newID,
		Name:            strings.TrimSpace(u.Name),
		Chat:            chat,
		Responses:       responses,
		Anthropic:       anthropic,
		Gemini:          gemini,
		Off:             !boolOr(u.Enabled, true),
		Routing:         strings.TrimSpace(u.AccountStrategy),
		Sink:            u.Sink,
		UseFirst:        u.UseFirst,
		NoStandIn:       u.NoStandIn,
		FirstToken:      u.FirstTokenSec,
		RestCap:         u.RestCapMin,
		LimitRestCap:    u.LimitRestCapMin,
		LimitRestOff:    u.LimitRestOff,
		RateRestOff:     u.RateRestOff,
		QuotaRest:       u.QuotaRestMin,
		AuthHeader:      strings.TrimSpace(u.AuthHeader),
		PassHeaders:     append([]string(nil), u.PassHeaders...),
		ReplyHeaders:    append([]string(nil), u.ReplyHeaders...),
		MagpieUserAgent: !boolOr(u.PassUserAgent, false),
	}
	if p.Name == "" {
		p.Name = u.ID
	}
	if u.MaxConcurrency > 0 {
		v := u.MaxConcurrency
		p.MaxConcurrency = &v
	}
	p.MaxRPM = u.MaxRPM

	// First on key becomes Key/KeyName, the rest Keys.
	first := -1
	for i, k := range keys {
		if !k.off {
			first = i
			break
		}
	}
	if first < 0 {
		first = 0
	}
	p.Key = keys[first].key
	p.KeyName = keys[first].name
	for i, k := range keys {
		if i == first {
			continue
		}
		p.Keys = append(p.Keys, provider.KeyAccount{Name: k.name, Key: k.key, Off: k.off})
	}

	// Headers and extra body.
	if len(u.ExtraHeaders) > 0 {
		p.Headers = make(map[string]string, len(u.ExtraHeaders))
		for k, v := range u.ExtraHeaders {
			p.Headers[k] = v
		}
	}
	if u.UserAgent != "" {
		if p.Headers == nil {
			p.Headers = map[string]string{}
		}
		if _, ok := p.Headers["User-Agent"]; !ok {
			p.Headers["User-Agent"] = u.UserAgent
		}
	}
	if len(u.ExtraBody) > 0 {
		eb := provider.ExtraBody{}
		for k, v := range u.ExtraBody {
			raw, err := json.Marshal(v)
			if err == nil {
				eb[k] = raw
			}
		}
		if len(eb) > 0 {
			p.ExtraBody = eb
		}
	}

	// Models: Magpie exposes "<provider>/<model>". Legacy aliases are kept as
	// the model's display name; the exposed id follows the vendor model id.
	names := map[string]string{}
	aliases := map[string]string{}
	var models []string
	seenModels := map[string]bool{}
	contexts := map[string]int{}
	for _, m := range u.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" || seenModels[id] {
			continue
		}
		seenModels[id] = true
		models = append(models, id)
		if m.Alias != "" {
			aliases[m.Alias] = id
			if m.Alias != id {
				warnings = append(warnings, fmt.Sprintf("upstream %s model %s: alias %q is kept as its display name; Magpie exposes it as %s/%s", u.ID, id, m.Alias, newID, id))
			}
		}
		display := m.Alias
		if display == "" {
			display = m.Name
		}
		if display != "" && display != id {
			names[newID+"/"+id] = display
		}
		if m.ContextWindow > 0 {
			contexts[id] = m.ContextWindow
		}
	}
	if len(models) > 0 {
		p.Models = models
		p.ListOff = true // legacy config declared the exact model list
	}
	if len(contexts) > 0 {
		p.Contexts = contexts
	}
	// Keep the legacy single model alias map available for group targets.
	if len(aliases) == 0 {
		aliases = nil
	}

	item.Status = "migrated"
	return item, p, names, aliases, warnings, true
}

func migrateGroup(g legacyGroup, groupMap, upstreamMap map[string]string, aliasMaps map[string]map[string]string) (provider.Group, MigrationItem, []string) {
	item := MigrationItem{Kind: "group", ID: g.ID}
	var warnings []string
	ng := provider.Group{
		ID:         groupMap[g.ID],
		Name:       strings.TrimSpace(g.Name),
		Note:       g.Note,
		ListedAs:   strings.TrimSpace(g.ListedAs),
		Routing:    strings.TrimSpace(g.Strategy),
		Sink:       g.Sink,
		NoSink:     g.NoSink,
		WaitFull:   g.WaitFull,
		FirstToken: g.FirstTokenSec,
		Patience:   g.PatienceSec,
		Context:    g.Context,
		Output:     g.Output,
		Levels:     append([]string(nil), g.Levels...),
		Match:      append([]string(nil), g.Match...),
		NoReroute:  g.NoReroute,
		Unlists:    g.Unlists,
	}
	if ng.Name == "" {
		ng.Name = g.ID
	}
	switch strings.ToLower(strings.TrimSpace(g.Sticky)) {
	case "turn":
		ng.Affinity = provider.AffinityTurn
	case "session":
		ng.Affinity = provider.AffinitySession
	case "off":
		ng.Affinity = provider.AffinityOff
	case "strict":
		ng.Affinity = provider.AffinityStrict
	case "auto", "":
		ng.Affinity = ""
	}
	item.NewID = ng.ID

	mapTarget := func(target string) (string, bool) {
		t := strings.TrimSpace(target)
		if t == "" {
			return "", false
		}
		if strings.HasPrefix(t, provider.GroupPrefix) {
			old := strings.TrimPrefix(t, provider.GroupPrefix)
			if nid, ok := groupMap[old]; ok {
				return provider.GroupPrefix + nid, true
			}
			if nid := provider.GroupSlug(old); nid != "" {
				return provider.GroupPrefix + nid, true
			}
			return "", false
		}
		if strings.HasPrefix(t, provider.AutoPrefix) {
			return t, true
		}
		pid, model, hasSlash := strings.Cut(t, "/")
		if !hasSlash || pid == "" || model == "" {
			return "", false
		}
		newPID, ok := upstreamMap[pid]
		if !ok {
			return "", false
		}
		if am := aliasMaps[pid]; am != nil {
			if real, ok := am[model]; ok {
				model = real
			}
		}
		return newPID + "/" + model, true
	}

	weights := map[string]int{}
	weightTenths := map[string]int{}
	setWeight := func(member string, w float64) {
		if w <= 0 || w == 1 {
			return
		}
		tenths := int(math.Round(w * 10))
		if tenths <= 0 {
			return
		}
		if tenths%10 == 0 {
			weights[member] = tenths / 10
		} else {
			weightTenths[member] = tenths
		}
	}

	for _, m := range g.Members {
		mapped, ok := mapTarget(m.Target)
		if !ok {
			if strings.HasPrefix(strings.TrimSpace(m.Target), provider.GroupPrefix) || strings.Contains(m.Target, "/") {
				// A member whose upstream was skipped (OAuth, invalid) is dropped.
				warnings = append(warnings, fmt.Sprintf("group %s: member %q dropped (upstream not migrated or unknown)", g.ID, m.Target))
				continue
			}
			warnings = append(warnings, fmt.Sprintf("group %s: member %q dropped (invalid target)", g.ID, m.Target))
			continue
		}
		ng.Members = append(ng.Members, mapped)
		if !boolOr(m.Enabled, true) {
			ng.Off = append(ng.Off, mapped)
		}
		setWeight(mapped, m.Weight)
	}
	for raw, w := range g.Weights {
		if mapped, ok := mapTarget(raw); ok {
			setWeight(mapped, w)
		}
	}
	for _, raw := range g.Off {
		if mapped, ok := mapTarget(raw); ok {
			ng.Off = append(ng.Off, mapped)
		}
	}
	if len(weights) > 0 {
		ng.Weights = weights
	}
	if len(weightTenths) > 0 {
		ng.WeightTenths = weightTenths
	}
	if g.Pick != "" {
		if mapped, ok := mapTarget(g.Pick); ok {
			ng.Pick = mapped
		}
	}
	if g.First != "" {
		if mapped, ok := mapTarget(g.First); ok {
			ng.First = mapped
		} else {
			warnings = append(warnings, fmt.Sprintf("group %s: first %q was not mapped", g.ID, g.First))
		}
	}
	if len(g.Rules) > 0 {
		warnings = append(warnings, fmt.Sprintf("group %s: %d rule(s) were not migrated", g.ID, len(g.Rules)))
	}
	if len(g.Keys) > 0 {
		warnings = append(warnings, fmt.Sprintf("group %s: legacy gateway key bindings were not migrated", g.ID))
	}
	if len(g.Accounts) > 0 {
		warnings = append(warnings, fmt.Sprintf("group %s: legacy account bindings were not migrated", g.ID))
	}

	if len(ng.Members) == 0 {
		item.Status = "skipped"
		item.Reason = "group has no migratable members"
		return ng, item, warnings
	}
	item.Status = "migrated"
	return ng, item, warnings
}
