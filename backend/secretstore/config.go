package secretstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// RefScheme is the canonical string form of a reference to a sealed block.
// Integrations that declare encrypted-config support receive values in this
// form and resolve them on demand (see ResolveConfigValue).
const RefScheme = "tvault://"

// BlockRefFromString reports whether value is a tvault://<ref> reference.
func BlockRefFromString(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(trimmed, RefScheme) {
		return "", false
	}
	ref := strings.TrimSpace(strings.TrimPrefix(trimmed, RefScheme))
	if ref == "" {
		return "", false
	}
	return ref, true
}

// BlockRefString renders a block ref in the canonical deferred-reference form.
func BlockRefString(ref string) string {
	return RefScheme + strings.TrimSpace(ref)
}

var (
	configBlocksMu sync.RWMutex
	configBlocks   = map[string]Block{}
)

// SetConfigBlocks records the current config document's `secrets:` blocks so
// integrations (for example tvault's overview/reveal API) can list them and
// resolve unreferenced blocks on demand. It replaces the previous snapshot.
func SetConfigBlocks(blocks map[string]Block) {
	copied := make(map[string]Block, len(blocks))
	for ref, block := range blocks {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			continue
		}
		if strings.TrimSpace(block.Ref) == "" {
			block.Ref = trimmed
		}
		block.Data = append([]byte(nil), block.Data...)
		copied[trimmed] = block
	}
	configBlocksMu.Lock()
	configBlocks = copied
	configBlocksMu.Unlock()
}

// ConfigBlocks returns a copy of the loaded config document's secret blocks.
func ConfigBlocks() map[string]Block {
	configBlocksMu.RLock()
	out := make(map[string]Block, len(configBlocks))
	for ref, block := range configBlocks {
		block.Data = append([]byte(nil), block.Data...)
		out[ref] = block
	}
	configBlocksMu.RUnlock()
	return out
}

// LookupConfigBlock returns one loaded config block by ref.
func LookupConfigBlock(ref string) (Block, bool) {
	configBlocksMu.RLock()
	block, ok := configBlocks[strings.TrimSpace(ref)]
	configBlocksMu.RUnlock()
	if !ok {
		return Block{}, false
	}
	block.Data = append([]byte(nil), block.Data...)
	return block, true
}

// ConfigBlockMetadata returns the loaded config blocks without ciphertext.
func ConfigBlockMetadata() map[string]Block {
	configBlocksMu.RLock()
	out := make(map[string]Block, len(configBlocks))
	for ref, block := range configBlocks {
		block.Data = nil
		out[ref] = block
	}
	configBlocksMu.RUnlock()
	return out
}

// BootConfigValue is a config block value that was decrypted at startup because
// it is required before the database/runtime exists (an env value, a bootstrap
// value, or a non-deferred integration value). Source names where it was
// referenced ("env", "bootstrap", "integration").
type BootConfigValue struct {
	Value  string
	Source string
}

var (
	bootConfigMu     sync.RWMutex
	bootConfigValues = map[string]BootConfigValue{}
)

// SetBootDecryptedConfigValues records the blocks that were decrypted at boot
// so an integration's secret overview can show startup-required values as
// plaintext with a "decrypted at boot" label while leaving dynamic blocks
// encrypted. It replaces the previous snapshot (and clears it when nil).
func SetBootDecryptedConfigValues(values map[string]BootConfigValue) {
	copied := make(map[string]BootConfigValue, len(values))
	for ref, value := range values {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			continue
		}
		value.Source = strings.TrimSpace(value.Source)
		copied[trimmed] = value
	}
	bootConfigMu.Lock()
	bootConfigValues = copied
	bootConfigMu.Unlock()
}

// BootDecryptedConfigValue returns the plaintext recorded for a config block
// that was decrypted at boot, and where it was referenced.
func BootDecryptedConfigValue(ref string) (BootConfigValue, bool) {
	bootConfigMu.RLock()
	value, ok := bootConfigValues[strings.TrimSpace(ref)]
	bootConfigMu.RUnlock()
	return value, ok
}

// ResolveConfigValue resolves a deferred tvault://<ref> string against the
// loaded config blocks. Plain values pass through unchanged. It is the
// on-demand counterpart of boot-time resolution for integrations that declared
// encrypted-config support.
func ResolveConfigValue(ctx context.Context, value string) (string, error) {
	ref, ok := BlockRefFromString(value)
	if !ok {
		return value, nil
	}
	plaintext, err := ResolveConfigBlock(ctx, ref)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// ResolveConfigBlock unseals one loaded config block by ref using the active
// provider and the authorization attached to ctx (or the boot authorization
// for boot-decryptable owner-less blocks).
func ResolveConfigBlock(ctx context.Context, ref string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	block, ok := LookupConfigBlock(ref)
	if !ok {
		return nil, fmt.Errorf("secretstore: config block %q not found", strings.TrimSpace(ref))
	}
	if len(block.Data) == 0 {
		return nil, ErrBlockDataRequired
	}
	provider, err := Resolve(block.Algorithm)
	if err != nil {
		return nil, err
	}
	return provider.Unseal(ctx, block)
}

// ResolveBlockRefs unseals only the referenced blocks. Blocks bound to a named
// key (Block.KeyRef != "") are not decryptable with the boot password and are
// rejected; integrations/UI reveal them on demand instead. When password is
// non-empty and the active provider requires one, the boot authorization is
// cached even when refs is empty so deferrable boot blocks can still be
// resolved later on demand; no block is decrypted in that case.
func ResolveBlockRefs(ctx context.Context, blocks map[string]Block, password string, refs []string) (map[string]string, error) {
	if len(blocks) == 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	provider := Active()
	if provider == nil {
		return nil, ErrNoProvider
	}

	unique := make([]string, 0, len(refs))
	seen := map[string]struct{}{}
	for _, ref := range refs {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		unique = append(unique, trimmed)
	}
	sort.Strings(unique)

	if ProviderRequiresPassword(provider) && (len(unique) > 0 || strings.TrimSpace(password) != "") {
		if strings.TrimSpace(password) == "" && len(unique) > 0 {
			return nil, fmt.Errorf("secret blocks require a boot password but none was provided")
		}
		if _, err := provider.Authorize(ctx, AuthParams{SessionKey: BootSessionKey, Password: password}); err != nil {
			return nil, err
		}
	}

	out := make(map[string]string, len(unique))
	for _, ref := range unique {
		block, ok := blocks[ref]
		if !ok {
			return nil, fmt.Errorf("$tvault reference %q has no matching entry under `secrets`", ref)
		}
		if strings.TrimSpace(block.Ref) == "" {
			block.Ref = ref
		}
		if strings.TrimSpace(block.KeyRef) != "" {
			return nil, fmt.Errorf("secret block %q is bound to key %q and cannot be decrypted at boot; unlock the key and reveal it on demand", ref, block.KeyRef)
		}
		plaintext, err := Unseal(ctx, block)
		if err != nil {
			return nil, fmt.Errorf("failed to unseal secret block %q: %w", ref, err)
		}
		out[ref] = string(plaintext)
	}
	return out, nil
}

// ResolveBlocks authorizes the active provider for the boot session and unseals
// every block, returning ref -> plaintext. It is kept for callers that
// explicitly need every block; boot config loading uses ResolveBlockRefs so
// unreferenced/dynamic blocks are never decrypted eagerly.
func ResolveBlocks(ctx context.Context, blocks map[string]Block, password string) (map[string]string, error) {
	if len(blocks) == 0 {
		return nil, nil
	}
	refs := make([]string, 0, len(blocks))
	for ref, block := range blocks {
		if strings.TrimSpace(block.Ref) != "" {
			refs = append(refs, strings.TrimSpace(block.Ref))
			continue
		}
		refs = append(refs, ref)
	}
	// Callers of ResolveBlocks expect every block to unseal with the boot
	// password; key-bound blocks are refused by ResolveBlockRefs.
	return ResolveBlockRefs(ctx, blocks, password, refs)
}
