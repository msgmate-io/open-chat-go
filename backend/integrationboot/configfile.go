package integrationboot

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// ConfigFileRequest describes one "$file.<path>" link the core is about to
// resolve while loading the open-chat config document.
//
// Raw is the already-read, path-checked file content. A resolver only decides
// whether that content is one of its own formats and, if so, transforms it
// (for example decrypting an encrypted config file with the boot secret
// password). Returning handled=false leaves the default plaintext handling in
// place, so existing "$file." links keep working unchanged.
type ConfigFileRequest struct {
	// Path is the relative link path exactly as written after "$file." (the
	// whitespace-trimmed suffix). An encrypted format should bind this path as
	// associated data so ciphertext cannot be swapped between config paths.
	Path string
	// BaseDir is the directory "$file." links resolve against (the config
	// document's directory, or "." for an inline document).
	BaseDir string
	// ConfigSource is the config document's source path/label.
	ConfigSource string
	// Raw is the file content read from disk. The core has already enforced
	// that it stays inside BaseDir and is a text file.
	Raw []byte
	// BootPassword returns the secret password used to unseal config secrets.
	// It is lazy so plaintext configs never prompt for a password, may be nil
	// in tests/library calls, and must fail closed when no password is available.
	BootPassword func() (string, error)
}

// ConfigFileResolver lets a compiled-in integration own a "$file." content
// format (for example a tvault-encrypted envelope) during pre-boot config
// loading, before the database and integration runtime exist.
//
// Resolvers are consulted in name order for every "$file." link. A resolver
// that returns an error aborts startup; one that returns handled=false is
// skipped. The registry is process-global and populated from integration
// package init() functions.
type ConfigFileResolver interface {
	// Name identifies the resolver in errors/logs (never a secret).
	Name() string
	// Enabled reports whether this resolver is usable in this build/config.
	Enabled() bool
	// ResolveFile inspects req.Raw. When it owns the content it returns the
	// resolved plaintext with handled=true. When the content is not its format
	// it returns handled=false and a nil error so the next resolver or the
	// default filesystem value is used.
	ResolveFile(ctx context.Context, req ConfigFileRequest) (plaintext []byte, handled bool, err error)
}

var (
	fileResolversMu sync.RWMutex
	fileResolvers   = map[string]ConfigFileResolver{}
)

// RegisterConfigFileResolver registers a resolver from an integration's init().
// Names are case-insensitive identities; nil, empty or duplicate names are errors.
func RegisterConfigFileResolver(resolver ConfigFileResolver) error {
	if resolver == nil {
		return fmt.Errorf("integrationboot: config file resolver is nil")
	}
	name := strings.ToLower(strings.TrimSpace(resolver.Name()))
	if name == "" {
		return fmt.Errorf("integrationboot: config file resolver requires a non-empty name")
	}
	fileResolversMu.Lock()
	defer fileResolversMu.Unlock()
	if _, exists := fileResolvers[name]; exists {
		return fmt.Errorf("integrationboot: config file resolver %q already registered", name)
	}
	fileResolvers[name] = resolver
	return nil
}

// MustRegisterConfigFileResolver is RegisterConfigFileResolver for an
// integration's init().
func MustRegisterConfigFileResolver(resolver ConfigFileResolver) {
	if err := RegisterConfigFileResolver(resolver); err != nil {
		panic(err)
	}
}

// ConfigFileResolvers returns the registered resolvers ordered by name so the
// resolution order does not depend on map iteration.
func ConfigFileResolvers() []ConfigFileResolver {
	fileResolversMu.RLock()
	defer fileResolversMu.RUnlock()
	names := make([]string, 0, len(fileResolvers))
	for name := range fileResolvers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ConfigFileResolver, 0, len(names))
	for _, name := range names {
		out = append(out, fileResolvers[name])
	}
	return out
}
