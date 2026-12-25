package upstream

// Preset is one of the vendor, relay or local presets the UI offers in the "add upstream" sheet,
// mirrored from Magpie's internal/provider/presets.go. It is read-only metadata: the UI uses it to
// pre-fill a new upstream (id, name, presetId, endpoints, header hints, key/website links, regions).
type Preset struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Kind        string         `json:"kind"` // vendor | relay | local | remote
	Chat        string         `json:"chat,omitempty"`
	Responses   string         `json:"responses,omitempty"`
	Anthropic   string         `json:"anthropic,omitempty"`
	Gemini      string         `json:"gemini,omitempty"`
	NoKey       bool           `json:"noKey,omitempty"`
	KeyHint     string         `json:"keyHint,omitempty"`
	Website     string         `json:"website,omitempty"`
	KeysURL     string         `json:"keysUrl,omitempty"`
	HeaderHints []string       `json:"headerHints,omitempty"`
	Regions     []PresetRegion `json:"regions,omitempty"`
	Models      []string       `json:"models,omitempty"`
}

// PresetRegion is one base-URL choice of a preset that offers several (regional endpoints or plans).
type PresetRegion struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Chat      string `json:"chat,omitempty"`
	Responses string `json:"responses,omitempty"`
	Anthropic string `json:"anthropic,omitempty"`
}

// Presets returns a copy of the built-in preset inventory, in the order the picker shows them.
func Presets() []Preset {
	out := make([]Preset, len(builtinPresets))
	copy(out, builtinPresets)
	return out
}

// PresetByID finds a preset by its id.
func PresetByID(id string) (Preset, bool) {
	for _, p := range builtinPresets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}
