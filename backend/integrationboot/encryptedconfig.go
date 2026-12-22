package integrationboot

import (
	"path"
	"sort"
	"strings"
	"sync"
)

// EncryptedConfigDeclaration declares that an integration can store config
// values as encrypted tvault blocks and look them up on demand. Keys are the
// lower-case JSON keys under `integrations.<name>` that accept a `$tvault`
// block reference; "*" matches every key and simple glob patterns are
// supported via path.Match.
//
// For a declared key the host does not eagerly decrypt the referenced block at
// boot: it passes the stable `tvault://<ref>` reference through to the
// integration, which resolves it when needed (see backend/secretstore
// ResolveConfigValue). Undeclared values keep the historical boot-decrypt
// behavior. This lets a deployment keep startup-required values encrypted at
// boot while leaving dynamic blocks unopened until an explicit on-demand
// lookup/reveal.
type EncryptedConfigDeclaration struct {
	Integration string   `json:"integration"`
	Keys        []string `json:"keys"`
}

type encryptedConfigSupport struct {
	order int
	keys  []string
}

var (
	encryptedConfigMu    sync.RWMutex
	encryptedConfigDecls = map[string]encryptedConfigSupport{}
	encryptedConfigSeq   int
)

// RegisterEncryptedConfigSupport declares that integration accepts `$tvault`
// block references for the given config keys. It is safe to call from an
// integration's package init. Calling it again for the same integration merges
// the new key patterns into the existing declaration.
func RegisterEncryptedConfigSupport(integration string, keys ...string) {
	name := strings.ToLower(strings.TrimSpace(integration))
	if name == "" {
		return
	}
	cleaned := make([]string, 0, len(keys))
	for _, key := range keys {
		trimmed := strings.ToLower(strings.TrimSpace(key))
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return
	}
	encryptedConfigMu.Lock()
	defer encryptedConfigMu.Unlock()
	existing, ok := encryptedConfigDecls[name]
	if !ok {
		encryptedConfigSeq++
		existing.order = encryptedConfigSeq
	}
	seen := map[string]struct{}{}
	for _, key := range existing.keys {
		seen[key] = struct{}{}
	}
	for _, key := range cleaned {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		existing.keys = append(existing.keys, key)
	}
	encryptedConfigDecls[name] = existing
}

// IntegrationSupportsEncryptedConfigKey reports whether integration declared
// support for a `$tvault` block reference at config key.
func IntegrationSupportsEncryptedConfigKey(integration, key string) bool {
	name := strings.ToLower(strings.TrimSpace(integration))
	trimmedKey := strings.ToLower(strings.TrimSpace(key))
	if name == "" || trimmedKey == "" {
		return false
	}
	encryptedConfigMu.RLock()
	decl, ok := encryptedConfigDecls[name]
	encryptedConfigMu.RUnlock()
	if !ok {
		return false
	}
	for _, pattern := range decl.keys {
		if pattern == "*" || pattern == trimmedKey {
			return true
		}
		if matched, err := path.Match(pattern, trimmedKey); err == nil && matched {
			return true
		}
	}
	return false
}

// EncryptedConfigDeclarations returns declarations in registration order.
func EncryptedConfigDeclarations() []EncryptedConfigDeclaration {
	encryptedConfigMu.RLock()
	type entry struct {
		name  string
		order int
		keys  []string
	}
	entries := make([]entry, 0, len(encryptedConfigDecls))
	for name, decl := range encryptedConfigDecls {
		keys := append([]string(nil), decl.keys...)
		sort.Strings(keys)
		entries = append(entries, entry{name: name, order: decl.order, keys: keys})
	}
	encryptedConfigMu.RUnlock()
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].order < entries[j].order })
	out := make([]EncryptedConfigDeclaration, 0, len(entries))
	for _, item := range entries {
		out = append(out, EncryptedConfigDeclaration{Integration: item.name, Keys: item.keys})
	}
	return out
}

// ClearEncryptedConfigSupportForTests resets the declaration registry.
func ClearEncryptedConfigSupportForTests() {
	encryptedConfigMu.Lock()
	encryptedConfigDecls = map[string]encryptedConfigSupport{}
	encryptedConfigSeq = 0
	encryptedConfigMu.Unlock()
}
