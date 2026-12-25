// Package integrationnames owns the low-level canonicalization and legacy
// aliases for integration identifiers. It deliberately depends on the standard
// library only: both the integration registry and the config editor use it,
// and the config editor must never import backend/integrations (which imports
// the compiled integrations, including the admin integration that calls the
// config editor).
package integrationnames

import "strings"

// Normalize returns the case/space normalized integration name.
func Normalize(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// legacyAliases maps deprecated integration names to their canonical identity
// for compatibility with existing config/bot state. Aliases are never
// registered as separate integrations (that would duplicate settings/access
// rows).
var legacyAliases = map[string]string{
	"docker_sandbox": "msgmate_sandboxes",
}

// Resolve maps a deprecated integration name to its canonical name and reports
// whether it was a legacy alias.
func Resolve(name string) (string, bool) {
	normalized := Normalize(name)
	if canonical, ok := legacyAliases[normalized]; ok {
		return canonical, true
	}
	return normalized, false
}
