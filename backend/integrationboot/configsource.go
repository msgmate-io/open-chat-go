// Package integrationboot exposes the pre-boot seam through which a
// compiled-in integration can supply the Open-Chat server config document.
//
// The core resolves its config from `--config`, `OPEN_CHAT_CONFIG` or a local
// `open-chat.yaml` — inputs that all live on the host filesystem. A deployment
// that keeps its server config in git (ci#1696) needs the document *before* the
// database and the integration runtime start, so the config source cannot be a
// ServerExtension: it has to answer during config resolution.
//
// An integration registers a ConfigSource from its package `init()` (every
// compiled-in integration runs `init()` before `main()`), and the core asks the
// registered sources only when no explicit config was supplied:
//
//	--config / OPEN_CHAT_CONFIG            (most explicit, always wins)
//	registered integration ConfigSources    (this package, by name order)
//	./open-chat.yaml & friends              (the historical fallback)
//
// A source that is not configured for the deployment reports Enabled() false
// and is skipped, so a build that includes the integration but does not set its
// env vars behaves exactly like a build without it.
package integrationboot

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// ConfigSource supplies the Open-Chat server config document.
//
// Load returns the document plus the filesystem path it was read from. The path
// is not decoration: the loader resolves `$file` references relative to the
// config's directory and uses it in error messages, so a source that
// materialises a checkout must return the real file path inside it.
type ConfigSource interface {
	// Name identifies the source in logs (never a secret).
	Name() string
	// Enabled reports whether the deployment configured this source.
	Enabled() bool
	// Load reads the config document. Provenance is a short, secret-free note
	// for the startup log (for example "git <repo>@<ref> <commit>").
	Load(ctx context.Context) (document []byte, path string, provenance string, err error)
}

var (
	mu      sync.RWMutex
	sources = map[string]ConfigSource{}
)

// RegisterConfigSource registers a source. Integrations call it from `init()`;
// a nil source, an empty name or a duplicate name is an error, which is
// reported by the caller's init (a duplicate registration is a build bug, not a
// runtime condition).
func RegisterConfigSource(source ConfigSource) error {
	if source == nil {
		return fmt.Errorf("integrationboot: config source is nil")
	}
	name := strings.ToLower(strings.TrimSpace(source.Name()))
	if name == "" {
		return fmt.Errorf("integrationboot: config source requires a non-empty name")
	}
	mu.Lock()
	defer mu.Unlock()
	if _, exists := sources[name]; exists {
		return fmt.Errorf("integrationboot: config source %q already registered", name)
	}
	sources[name] = source
	return nil
}

// MustRegisterConfigSource is RegisterConfigSource for an integration's init().
func MustRegisterConfigSource(source ConfigSource) {
	if err := RegisterConfigSource(source); err != nil {
		panic(err)
	}
}

// ConfigSources returns the registered sources ordered by name, so the
// resolution order does not depend on map iteration.
func ConfigSources() []ConfigSource {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ConfigSource, 0, len(names))
	for _, name := range names {
		out = append(out, sources[name])
	}
	return out
}

// FirstEnabledSource returns the source the core will use, if any. The name of
// the source that wins is logged at startup so an operator can tell where the
// running config came from.
func FirstEnabledSource() ConfigSource {
	for _, source := range ConfigSources() {
		if source.Enabled() {
			return source
		}
	}
	return nil
}

// LoadIntegrationConfigSource asks the first enabled source for the document.
//
// A source that returns an error aborts startup: silently falling back to an
// empty config would boot a server with no env, no bootstrap users and no
// integrations, which looks healthy and is not.
func LoadIntegrationConfigSource(ctx context.Context) (document []byte, path string, provenance string, err error) {
	source := FirstEnabledSource()
	if source == nil {
		return nil, "", "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	document, path, provenance, err = source.Load(ctx)
	if err != nil {
		return nil, "", "", fmt.Errorf("integrationboot: config source %q: %w", source.Name(), err)
	}
	if len(bytes.TrimSpace(document)) == 0 {
		return nil, "", "", fmt.Errorf("integrationboot: config source %q returned an empty config document", source.Name())
	}
	return document, path, provenance, nil
}
