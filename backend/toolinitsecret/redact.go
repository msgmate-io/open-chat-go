// Package toolinitsecret redacts secret-looking values from shared-config and
// tool-init payloads before they leave the API. It is deliberately dependency
// free so both the chat and bot handlers can share one redaction policy.
package toolinitsecret

import "strings"

// RedactedPlaceholder is the value returned instead of a stored secret. The
// frontend renders the same placeholder for secret tool-init properties.
const RedactedPlaceholder = "••••••••"

// IsSensitiveKey reports whether a config/tool-init key holds secret material.
// It matches exact names and common suffixes, while leaving unrelated keys such
// as token_budget or max_tokens visible.
func IsSensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return false
	}
	switch normalized {
	case "token", "access_token", "api_token", "auth_token", "oauth_token",
		"refresh_token", "bearer_token", "git_token", "forgejo_token",
		"github_token", "password", "passwd", "secret", "client_secret",
		"api_key", "apikey", "private_key", "credential", "credentials",
		"authorization":
		return true
	}
	for _, suffix := range []string{
		"_token", "_password", "_passwd", "_secret", "_api_key", "_apikey",
		"_private_key", "_credential", "_credentials",
	} {
		if strings.HasSuffix(normalized, suffix) {
			return true
		}
	}
	return false
}

// RedactValue returns a deep copy of value with sensitive map leaves replaced
// by RedactedPlaceholder. Non-secret values are preserved.
func RedactValue(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, nested := range typed {
			if IsSensitiveKey(key) {
				if nested == nil {
					out[key] = nil
					continue
				}
				if s, ok := nested.(string); ok && strings.TrimSpace(s) == "" {
					out[key] = ""
					continue
				}
				out[key] = RedactedPlaceholder
				continue
			}
			out[key] = RedactValue(nested)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(typed))
		for i, nested := range typed {
			out[i] = RedactValue(nested)
		}
		return out
	default:
		return value
	}
}

// RedactConfig returns a copy of a decoded shared-config object with the
// secrets inside its `tool_init` subtree masked. Other config subtrees (for
// example the synced `mcp_tools` snapshot, which carries the in-process bearer
// credential the runtime needs) are deliberately left untouched so the API
// response remains usable as the runtime's own chat-config source.
func RedactConfig(config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return nil
	}
	out := make(map[string]interface{}, len(config))
	for key, value := range config {
		if key == "tool_init" {
			out[key] = RedactValue(value)
			continue
		}
		out[key] = value
	}
	return out
}

// PreserveSharedConfig carries stored tool_init secrets forward when an update
// sends back the redacted placeholder inside the shared config's `tool_init`
// subtree.
func PreserveSharedConfig(incoming, existing map[string]interface{}) map[string]interface{} {
	if incoming == nil {
		return nil
	}
	out := make(map[string]interface{}, len(incoming))
	for key, value := range incoming {
		if key == "tool_init" && existing != nil {
			out[key] = PreserveRedactedValues(value, existing[key])
			continue
		}
		out[key] = value
	}
	return out
}

// PreserveRedactedValues carries an existing secret forward when an update
// sends back the redacted placeholder untouched. Non-placeholder incoming
// values win, so a newly supplied secret is still saved.
func PreserveRedactedValues(incoming, existing interface{}) interface{} {
	switch incomingTyped := incoming.(type) {
	case map[string]interface{}:
		existingMap, _ := existing.(map[string]interface{})
		out := make(map[string]interface{}, len(incomingTyped))
		for key, nested := range incomingTyped {
			if IsSensitiveKey(key) && nested == RedactedPlaceholder {
				if existingMap != nil {
					if old, ok := existingMap[key]; ok {
						out[key] = old
						continue
					}
				}
				out[key] = nested
				continue
			}
			out[key] = PreserveRedactedValues(nested, existingMap[key])
		}
		return out
	case []interface{}:
		existingSlice, _ := existing.([]interface{})
		out := make([]interface{}, len(incomingTyped))
		for i, nested := range incomingTyped {
			var old interface{}
			if i < len(existingSlice) {
				old = existingSlice[i]
			}
			out[i] = PreserveRedactedValues(nested, old)
		}
		return out
	default:
		return incoming
	}
}
