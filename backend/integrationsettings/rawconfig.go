package integrationsettings

import (
	"fmt"
	"os"
	"strings"

	"backend/integrationnames"
	"backend/runtimecfg"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

// RedactedValue is the sentinel written in place of sensitive values in the raw
// config view. When a document containing the sentinel is saved, the original
// value is restored from disk instead of persisting the sentinel itself.
const RedactedValue = "<redacted>"

// LoadConfigDocument reads and decodes the config document at source. Empty,
// inline and unreadable sources return ErrNotPersistable.
func LoadConfigDocument(source string) (map[string]interface{}, string, error) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" || strings.HasPrefix(trimmed, "inline") {
		return nil, "", fmt.Errorf("%w: no writable config path", ErrNotPersistable)
	}
	raw, err := os.ReadFile(trimmed)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrNotPersistable, err)
	}
	root, format, err := decodeConfigDocument(raw)
	if err != nil {
		return nil, "", err
	}
	return root, format, nil
}

// ParseConfigDocument parses an editor document (YAML or JSON) into a root map.
func ParseConfigDocument(raw string) (map[string]interface{}, error) {
	root, _, err := decodeConfigDocument([]byte(raw))
	if err != nil {
		return nil, err
	}
	return root, nil
}

// RenderConfigYAML serializes a config document for display in the raw editor.
func RenderConfigYAML(root map[string]interface{}) ([]byte, error) {
	return encodeConfigDocument(root, "yaml")
}

// EncodeConfigDocument serializes a config document in the requested format
// ("json" or "yaml"). It is used to mirror a saved config to a remote backing
// store (e.g. a kubernetes Secret).
func EncodeConfigDocument(root map[string]interface{}, format string) ([]byte, error) {
	return encodeConfigDocument(root, format)
}

// SaveConfigDocument writes root back to source, preserving the original
// document format (JSON vs YAML) and file permissions. The write is atomic.
func SaveConfigDocument(source string, root map[string]interface{}) (string, error) {
	configFileMu.Lock()
	defer configFileMu.Unlock()

	trimmed := strings.TrimSpace(source)
	if trimmed == "" || strings.HasPrefix(trimmed, "inline") {
		return "", fmt.Errorf("%w: no writable config path", ErrNotPersistable)
	}

	original, err := os.ReadFile(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotPersistable, err)
	}
	_, format, err := decodeConfigDocument(original)
	if err != nil {
		return "", err
	}

	encoded, err := encodeConfigDocument(root, format)
	if err != nil {
		return "", err
	}
	if err := writeConfigFileAtomic(trimmed, encoded); err != nil {
		return "", err
	}
	return format, nil
}

// BuildRuntimeConfigDocument reconstructs a best-effort config document from the
// effective runtime values and declared aliases. It is used as a fallback when
// no config file is available so the raw view is still populated.
func BuildRuntimeConfigDocument(defs []integrationinterface.Definition, values map[string]runtimecfg.Value) map[string]interface{} {
	type aliasTarget struct {
		name    string
		jsonKey string
	}
	aliasByEnvKey := map[string]aliasTarget{}
	for _, def := range defs {
		name := strings.ToLower(strings.TrimSpace(def.Name))
		for _, alias := range def.RuntimeConfigAliases {
			envKey := normalizeKey(alias.EnvKey)
			jsonKey := strings.TrimSpace(alias.JSONKey)
			if envKey == "" || jsonKey == "" {
				continue
			}
			aliasByEnvKey[envKey] = aliasTarget{name: name, jsonKey: jsonKey}
		}
	}

	env := map[string]interface{}{}
	integrations := map[string]interface{}{}
	for key, value := range values {
		normalized := normalizeKey(key)
		if normalized == "" {
			continue
		}
		if alias, ok := aliasByEnvKey[normalized]; ok {
			section, _ := integrations[alias.name].(map[string]interface{})
			if section == nil {
				section = map[string]interface{}{}
			}
			section[alias.jsonKey] = value.Value
			integrations[alias.name] = section
			continue
		}
		env[normalized] = value.Value
	}

	root := map[string]interface{}{}
	if len(env) > 0 {
		root["env"] = env
	}
	if len(integrations) > 0 {
		root["integrations"] = integrations
	}
	if models := runtimeModelDefaultsDocument(); models != nil {
		root["models"] = models
	}
	return root
}

// runtimeModelDefaultsDocument renders the effective `models:` section from the
// runtime model defaults so a synthesized config document (inline/read-only
// source fallback) preserves it on save instead of dropping it.
func runtimeModelDefaultsDocument() map[string]interface{} {
	defaults := runtimecfg.GetModelDefaults()
	if !defaults.ExtraConfigured && len(defaults.Extra) == 0 && len(defaults.Allowlist) == 0 {
		return nil
	}
	models := map[string]interface{}{}
	if defaults.ExtraConfigured || len(defaults.Extra) > 0 {
		entries := make([]interface{}, 0, len(defaults.Extra))
		for _, entry := range defaults.Extra {
			row := map[string]interface{}{}
			if entry.Title != "" {
				row["title"] = entry.Title
			}
			if entry.Description != "" {
				row["description"] = entry.Description
			}
			if entry.ModelID != "" {
				row["model_id"] = entry.ModelID
			}
			if len(entry.BotUsernames) > 0 {
				botUsernames := make([]interface{}, len(entry.BotUsernames))
				for idx, username := range entry.BotUsernames {
					botUsernames[idx] = username
				}
				row["bot_usernames"] = botUsernames
			}
			if entry.IsPublic != nil {
				row["is_public"] = *entry.IsPublic
			}
			if entry.Configuration != nil {
				row["configuration"] = entry.Configuration
			}
			entries = append(entries, row)
		}
		models["extra"] = entries
	}
	if len(defaults.Allowlist) > 0 {
		allowlist := make([]interface{}, len(defaults.Allowlist))
		for idx, modelID := range defaults.Allowlist {
			allowlist[idx] = modelID
		}
		models["allowlist"] = allowlist
	}
	if len(models) == 0 {
		return nil
	}
	return models
}

// RedactConfig returns a deep copy of root with sensitive env values and
// sensitive integration alias values replaced by RedactedValue.
func RedactConfig(root map[string]interface{}, values map[string]runtimecfg.Value, defs []integrationinterface.Definition) map[string]interface{} {
	out := deepCopyMap(root)
	envSensitive, integrationSensitive := sensitiveLocations(defs, values)

	if env, ok := out["env"].(map[string]interface{}); ok {
		for key := range env {
			if envSensitive[normalizeKey(key)] {
				env[key] = RedactedValue
			}
		}
	}

	if integrations, ok := out["integrations"].(map[string]interface{}); ok {
		for name, sectionRaw := range integrations {
			section, ok := sectionRaw.(map[string]interface{})
			if !ok {
				continue
			}
			canonicalName, _ := integrationnames.Resolve(name)
			sensitive := integrationSensitive[canonicalName]
			if len(sensitive) == 0 {
				continue
			}
			for key := range section {
				if sensitive[normalizeAliasJSONKey(key)] {
					section[key] = RedactedValue
				}
			}
		}
	}

	// Custom provider registrations may carry an inline API key; never hand it
	// back through the settings API (ci#1208).
	redactProviderAPIKeys(out)

	return out
}

// RestoreRedactedConfig replaces RedactedValue entries in incoming with the
// matching value from original (dropping the key when the original had none).
func RestoreRedactedConfig(original, incoming map[string]interface{}, values map[string]runtimecfg.Value, defs []integrationinterface.Definition) map[string]interface{} {
	out := deepCopyMap(incoming)
	envSensitive, integrationSensitive := sensitiveLocations(defs, values)

	if env, ok := out["env"].(map[string]interface{}); ok {
		originalEnv, _ := original["env"].(map[string]interface{})
		for key, value := range env {
			if !envSensitive[normalizeKey(key)] || value != RedactedValue {
				continue
			}
			if originalValue, ok := originalEnv[key]; ok {
				env[key] = originalValue
			} else {
				delete(env, key)
			}
		}
	}

	if integrations, ok := out["integrations"].(map[string]interface{}); ok {
		originalIntegrations, _ := original["integrations"].(map[string]interface{})
		for name, sectionRaw := range integrations {
			section, ok := sectionRaw.(map[string]interface{})
			if !ok {
				continue
			}
			canonicalName, _ := integrationnames.Resolve(name)
			sensitive := integrationSensitive[canonicalName]
			if len(sensitive) == 0 {
				continue
			}
			originalSection, _ := originalIntegrations[name].(map[string]interface{})
			for key, value := range section {
				if !sensitive[normalizeAliasJSONKey(key)] || value != RedactedValue {
					continue
				}
				if originalValue, ok := originalSection[key]; ok {
					section[key] = originalValue
				} else {
					delete(section, key)
				}
			}
		}
	}

	restoreProviderAPIKeys(original, out)

	return out
}

// ValidateConfigDocument checks the raw config document shape: only known
// top-level keys, mapping sections, and integration entries that map to a
// declared runtime env var (direct key, alias or derived OCI_ key).
func ValidateConfigDocument(root map[string]interface{}, defs []integrationinterface.Definition) []string {
	errs := []string{}

	for key := range root {
		switch key {
		case "env", "integrations", "bootstrap", "anchors", "providers", "models", "secrets":
		default:
			errs = append(errs, fmt.Sprintf("unknown top-level key %q (allowed: env, integrations, bootstrap, anchors, providers, models, secrets)", key))
		}
	}

	for _, section := range []string{"env", "integrations", "bootstrap", "providers", "models", "secrets"} {
		raw, ok := root[section]
		if !ok || raw == nil {
			continue
		}
		if isConfigIncludeMarker(raw) {
			continue
		}
		if _, ok := raw.(map[string]interface{}); !ok {
			errs = append(errs, fmt.Sprintf("%s must be a mapping", section))
		}
	}

	errs = append(errs, validateProviderRegistrations(root)...)
	errs = append(errs, validateModelDefaults(root)...)

	byName := map[string]integrationinterface.Definition{}
	for _, def := range defs {
		byName[strings.ToLower(strings.TrimSpace(def.Name))] = def
	}

	integrationsRaw, ok := root["integrations"].(map[string]interface{})
	if !ok {
		return errs
	}
	for name, sectionRaw := range integrationsRaw {
		canonicalName, _ := integrationnames.Resolve(name)
		def, known := byName[canonicalName]
		if !known {
			errs = append(errs, fmt.Sprintf("integrations.%s: unknown integration", name))
			continue
		}
		if len(def.RuntimeEnvVars) == 0 {
			errs = append(errs, fmt.Sprintf("integrations.%s: integration has no declared runtime env vars", name))
			continue
		}
		section, ok := sectionRaw.(map[string]interface{})
		if !ok {
			if sectionRaw != nil {
				errs = append(errs, fmt.Sprintf("integrations.%s must be a mapping", name))
			}
			continue
		}
		for key := range section {
			if resolveEnvKey(def, key) == "" {
				errs = append(errs, fmt.Sprintf("integrations.%s.%s does not map to a declared runtime env var", name, key))
			}
		}
	}

	return errs
}

// isConfigIncludeMarker reports whether a raw config value is an
// "$include.<path>" config-fragment marker. The raw document editor preserves
// such markers verbatim instead of rejecting the section as the wrong shape.
func isConfigIncludeMarker(value interface{}) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "$include.") && len(trimmed) > len("$include.")
}

// modelDefaultEntryKeys lists the fields a `models.extra` entry may set. Keep
// in sync with runtimecfg.ModelConfigEntry / backend/main.go.
var modelDefaultEntryKeys = map[string]struct{}{
	"title":         {},
	"description":   {},
	"model_id":      {},
	"bot_usernames": {},
	"is_public":     {},
	"configuration": {},
}

func validateModelStringList(path string, value interface{}) []string {
	if value == nil {
		return nil
	}
	if isConfigIncludeMarker(value) {
		return nil
	}
	switch typed := value.(type) {
	case []interface{}:
		errs := []string{}
		for idx, item := range typed {
			if _, ok := item.(string); !ok {
				errs = append(errs, fmt.Sprintf("%s[%d] must be a string", path, idx))
			}
		}
		return errs
	case []string:
		return nil
	default:
		return []string{fmt.Sprintf("%s must be a list of strings", path)}
	}
}

// validateModelDefaults checks the shape of the first-class `models:` section
// (models.extra entries and models.allowlist) so the raw config editor accepts
// and preserves it instead of rejecting or dropping the section.
func validateModelDefaults(root map[string]interface{}) []string {
	raw, ok := root["models"]
	if !ok || raw == nil || isConfigIncludeMarker(raw) {
		return nil
	}
	models, ok := raw.(map[string]interface{})
	if !ok {
		return nil // section-level mapping check already reports this
	}
	errs := []string{}
	for key := range models {
		switch key {
		case "extra", "allowlist":
		default:
			errs = append(errs, fmt.Sprintf("models.%s: unknown field (allowed: extra, allowlist)", key))
		}
	}
	if extraRaw, exists := models["extra"]; exists && extraRaw != nil && !isConfigIncludeMarker(extraRaw) {
		switch typed := extraRaw.(type) {
		case []interface{}:
			for idx, item := range typed {
				entry, ok := item.(map[string]interface{})
				if !ok {
					errs = append(errs, fmt.Sprintf("models.extra[%d] must be a mapping", idx))
					continue
				}
				for key, value := range entry {
					if _, known := modelDefaultEntryKeys[key]; !known {
						errs = append(errs, fmt.Sprintf("models.extra[%d].%s: unknown field", idx, key))
						continue
					}
					switch key {
					case "title", "description", "model_id":
						if value != nil {
							if _, ok := value.(string); !ok {
								errs = append(errs, fmt.Sprintf("models.extra[%d].%s must be a string", idx, key))
							}
						}
					case "bot_usernames":
						errs = append(errs, validateModelStringList(fmt.Sprintf("models.extra[%d].bot_usernames", idx), value)...)
					case "is_public":
						if value != nil {
							if _, ok := value.(bool); !ok {
								errs = append(errs, fmt.Sprintf("models.extra[%d].is_public must be a boolean", idx))
							}
						}
					case "configuration":
						if value != nil && !isConfigIncludeMarker(value) {
							if _, ok := value.(map[string]interface{}); !ok {
								errs = append(errs, fmt.Sprintf("models.extra[%d].configuration must be a mapping", idx))
							}
						}
					}
				}
			}
		case map[string]interface{}:
			// allow-list? no: extra must be a list.
			errs = append(errs, "models.extra must be a list")
		default:
			errs = append(errs, "models.extra must be a list")
		}
	}
	if allowlistRaw, exists := models["allowlist"]; exists && allowlistRaw != nil {
		errs = append(errs, validateModelStringList("models.allowlist", allowlistRaw)...)
	}
	return errs
}

// sensitiveLocations returns the sensitive env keys and (per integration) the
// sensitive alias JSON keys derived from runtime sensitivity flags and the
// integration declarations.
func sensitiveLocations(defs []integrationinterface.Definition, values map[string]runtimecfg.Value) (map[string]bool, map[string]map[string]bool) {
	envSensitive := map[string]bool{}
	for key, value := range values {
		if value.Sensitive {
			envSensitive[normalizeKey(key)] = true
		}
	}
	for _, def := range defs {
		for _, decl := range def.RuntimeEnvVars {
			if decl.Sensitive {
				envSensitive[normalizeKey(decl.Key)] = true
			}
		}
	}

	integrationSensitive := map[string]map[string]bool{}
	for _, def := range defs {
		name := strings.ToLower(strings.TrimSpace(def.Name))
		for _, alias := range def.RuntimeConfigAliases {
			envKey := normalizeKey(alias.EnvKey)
			jsonKey := normalizeAliasJSONKey(alias.JSONKey)
			if envKey == "" || jsonKey == "" || !envSensitive[envKey] {
				continue
			}
			if integrationSensitive[name] == nil {
				integrationSensitive[name] = map[string]bool{}
			}
			integrationSensitive[name][jsonKey] = true
		}
	}
	return envSensitive, integrationSensitive
}

// resolveEnvKey mirrors flattenConfigEnv's key resolution: a direct declared env
// key, a declared alias JSON key, or a derived OCI_<INTEGRATION>_<KEY> key.
func resolveEnvKey(def integrationinterface.Definition, key string) string {
	declared := map[string]bool{}
	for _, decl := range def.RuntimeEnvVars {
		declared[normalizeKey(decl.Key)] = true
	}

	direct := normalizeKey(key)
	if declared[direct] {
		return direct
	}
	for _, alias := range def.RuntimeConfigAliases {
		if normalizeAliasJSONKey(alias.JSONKey) == normalizeAliasJSONKey(key) {
			return normalizeKey(alias.EnvKey)
		}
	}
	derived := deriveIntegrationEnvKey(def.Name, key)
	if declared[derived] {
		return derived
	}
	return ""
}

func deriveIntegrationEnvKey(integrationName, key string) string {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(key)), "OCI_") {
		return strings.ToUpper(strings.TrimSpace(key))
	}
	integrationPart := normalizeTokenForEnv(integrationName)
	keyPart := normalizeTokenForEnv(key)
	if integrationPart == "" || keyPart == "" {
		return ""
	}
	return "OCI_" + integrationPart + "_" + keyPart
}

func normalizeTokenForEnv(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	upper := strings.ToUpper(trimmed)
	b := strings.Builder{}
	lastUnderscore := false
	for _, r := range upper {
		isAlpha := r >= 'A' && r <= 'Z'
		isDigit := r >= '0' && r <= '9'
		if isAlpha || isDigit {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteRune('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func deepCopyMap(root map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(root))
	for key, value := range root {
		out[key] = deepCopyValue(value)
	}
	return out
}

func deepCopyValue(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		return deepCopyMap(typed)
	case []interface{}:
		out := make([]interface{}, len(typed))
		for i, item := range typed {
			out[i] = deepCopyValue(item)
		}
		return out
	default:
		return value
	}
}

// providerRegistrationKeys lists the fields a `providers:` entry may set
// (ci#1208). Keep in sync with openChatProviderConfig in backend/main.go.
var providerRegistrationKeys = map[string]struct{}{
	"api_key":       {},
	"api_key_env":   {},
	"api_host_env":  {},
	"host_env":      {},
	"base_url":      {},
	"requires_host": {},
}

// providerRegistrations returns the `providers:` block of a config document.
func providerRegistrations(root map[string]interface{}) map[string]interface{} {
	providers, ok := root["providers"].(map[string]interface{})
	if !ok {
		return nil
	}
	return providers
}

// redactProviderAPIKeys replaces every inline `providers.<name>.api_key` with
// the redaction sentinel so the settings API never returns the credential.
func redactProviderAPIKeys(root map[string]interface{}) {
	for _, sectionRaw := range providerRegistrations(root) {
		section, ok := sectionRaw.(map[string]interface{})
		if !ok {
			continue
		}
		if _, exists := section["api_key"]; exists {
			section["api_key"] = RedactedValue
		}
	}
}

// restoreProviderAPIKeys puts the original inline provider key back when the
// incoming document still carries the redaction sentinel, and drops the field
// when the original document had no key either.
func restoreProviderAPIKeys(original, incoming map[string]interface{}) {
	incomingProviders := providerRegistrations(incoming)
	if incomingProviders == nil {
		return
	}
	originalProviders := providerRegistrations(original)
	for name, sectionRaw := range incomingProviders {
		section, ok := sectionRaw.(map[string]interface{})
		if !ok {
			continue
		}
		value, exists := section["api_key"]
		if !exists || value != RedactedValue {
			continue
		}
		originalSection, _ := originalProviders[name].(map[string]interface{})
		if originalValue, ok := originalSection["api_key"]; ok {
			section["api_key"] = originalValue
			continue
		}
		delete(section, "api_key")
	}
}

// validateProviderRegistrations checks the shape of the `providers:` block:
// each entry is a mapping of known fields to scalar values. Inline provider
// credentials are rejected (ci#1952): the key must live in the backend
// environment and be referenced by name through api_key_env.
func validateProviderRegistrations(root map[string]interface{}) []string {
	providers, ok := root["providers"].(map[string]interface{})
	if !ok {
		return nil
	}
	errs := []string{}
	for name, sectionRaw := range providers {
		if strings.TrimSpace(name) == "" {
			errs = append(errs, "providers: provider name must not be empty")
			continue
		}
		section, ok := sectionRaw.(map[string]interface{})
		if !ok {
			if sectionRaw != nil {
				errs = append(errs, fmt.Sprintf("providers.%s must be a mapping", name))
			}
			continue
		}
		for key, value := range section {
			normalizedKey := strings.ToLower(strings.TrimSpace(key))
			if _, known := providerRegistrationKeys[normalizedKey]; !known {
				errs = append(errs, fmt.Sprintf("providers.%s.%s: unknown provider field", name, key))
				continue
			}
			switch value.(type) {
			case nil, string, bool:
			default:
				errs = append(errs, fmt.Sprintf("providers.%s.%s must be a string or boolean", name, key))
				continue
			}
			// ci#1952: an inline key would be readable by every agent that can
			// see the shared config, so only the env-var reference is accepted.
			// The redaction sentinel written by the settings API still
			// round-trips, so saving a redacted document is not an error.
			if normalizedKey == "api_key" {
				if text, ok := value.(string); ok {
					trimmed := strings.TrimSpace(text)
					if trimmed != "" && trimmed != RedactedValue {
						errs = append(errs, fmt.Sprintf("providers.%s.%s: inline provider API keys are not allowed; remove the key and reference it from the backend environment with api_key_env", name, key))
					}
				}
			}
		}
	}
	return errs
}
