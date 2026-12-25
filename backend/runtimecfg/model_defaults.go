package runtimecfg

import (
	"fmt"
	"strings"
)

// ModelConfigEntry is one `models.extra` entry from the open-chat config file.
// It mirrors the legacy `modelConfigFileEntry` JSON shape while allowing the
// model configuration to be authored as a native YAML mapping instead of a
// JSON string. The loader normalizes ModelID and Configuration["model"] to the
// same value (see Normalize).
type ModelConfigEntry struct {
	Title         string                 `json:"title,omitempty"`
	Description   string                 `json:"description,omitempty"`
	ModelID       string                 `json:"model_id,omitempty"`
	BotUsernames  []string               `json:"bot_usernames,omitempty"`
	IsPublic      *bool                  `json:"is_public,omitempty"`
	Configuration map[string]interface{} `json:"configuration,omitempty"`
}

// ModelDefaults is the runtime bridge for the open-chat config `models:`
// section. ExtraConfigured distinguishes an explicitly configured (possibly
// empty) models.extra list from an absent one, so an explicit empty list wins
// over the legacy EXTRA_MODELS_JSON source while an absent section preserves
// the legacy behaviour byte-for-byte.
type ModelDefaults struct {
	Extra           []ModelConfigEntry `json:"extra,omitempty"`
	Allowlist       []string           `json:"allowlist,omitempty"`
	ExtraConfigured bool               `json:"-"`
}

var modelDefaults ModelDefaults

// NormalizeModelAllowlist trims, de-duplicates and drops empty entries from a
// model allowlist. Each input entry may itself contain comma/whitespace
// separated values so it matches ParseModelAllowlist's string semantics.
func NormalizeModelAllowlist(entries []string) []string {
	out := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		fields := strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == '\t' || r == ' '
		})
		for _, field := range fields {
			modelID := strings.TrimSpace(field)
			if modelID == "" {
				continue
			}
			if _, exists := seen[modelID]; exists {
				continue
			}
			seen[modelID] = struct{}{}
			out = append(out, modelID)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Normalize validates a single models.extra entry and normalizes its model id:
// model_id is optional only when configuration.model is set; when both are set
// they must match; configuration.model is always set to the resolved id.
func (e *ModelConfigEntry) Normalize(index int) error {
	where := fmt.Sprintf("models.extra[%d]", index)
	if title := strings.TrimSpace(e.Title); title != "" {
		where += fmt.Sprintf(" (%q)", title)
	}
	modelID := strings.TrimSpace(e.ModelID)
	configID := ""
	hasConfigID := false
	if raw, exists := e.Configuration["model"]; exists && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return fmt.Errorf("%s: configuration.model must be a string", where)
		}
		value = strings.TrimSpace(value)
		if value != "" {
			configID = value
			hasConfigID = true
		}
	}
	switch {
	case modelID != "" && hasConfigID:
		if modelID != configID {
			return fmt.Errorf("%s: model_id %q does not match configuration.model %q", where, modelID, configID)
		}
	case modelID == "" && hasConfigID:
		modelID = configID
	case modelID == "" && !hasConfigID:
		return fmt.Errorf("%s: model_id or configuration.model is required", where)
	}
	e.ModelID = modelID
	if e.Configuration == nil {
		e.Configuration = map[string]interface{}{}
	}
	e.Configuration["model"] = modelID
	return nil
}

// Normalize validates/normalizes the models section in place and records
// whether models.extra was explicitly present.
func (d *ModelDefaults) Normalize() error {
	if d == nil {
		return nil
	}
	d.ExtraConfigured = d.Extra != nil
	for idx := range d.Extra {
		if err := d.Extra[idx].Normalize(idx); err != nil {
			return err
		}
	}
	d.Allowlist = NormalizeModelAllowlist(d.Allowlist)
	return nil
}

func cloneModelValue(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			out[key] = cloneModelValue(item)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(typed))
		for idx, item := range typed {
			out[idx] = cloneModelValue(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}

func cloneModelDefaults(in ModelDefaults) ModelDefaults {
	out := ModelDefaults{
		Allowlist:       append([]string(nil), in.Allowlist...),
		ExtraConfigured: in.ExtraConfigured,
	}
	if in.Extra != nil {
		out.Extra = make([]ModelConfigEntry, len(in.Extra))
		for idx, entry := range in.Extra {
			cloned := entry
			cloned.BotUsernames = append([]string(nil), entry.BotUsernames...)
			if entry.IsPublic != nil {
				isPublic := *entry.IsPublic
				cloned.IsPublic = &isPublic
			}
			if entry.Configuration != nil {
				cloned.Configuration = cloneModelValue(entry.Configuration).(map[string]interface{})
			}
			out.Extra[idx] = cloned
		}
	}
	return out
}

// SetModelDefaults replaces the model defaults parsed from the open-chat config.
func SetModelDefaults(next ModelDefaults) {
	mu.Lock()
	defer mu.Unlock()
	modelDefaults = cloneModelDefaults(next)
}

// GetModelDefaults returns a copy of the configured model defaults.
func GetModelDefaults() ModelDefaults {
	mu.RLock()
	defer mu.RUnlock()
	return cloneModelDefaults(modelDefaults)
}
