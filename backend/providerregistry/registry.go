// Package providerregistry is the single registration point for the model
// providers the core can talk to (ci#1208).
//
// A chat selects its provider through the `backend` key of its shared config.
// Historically every usable provider was hard-coded: its backend name lived in
// a switch, its credential could only come from one fixed environment variable
// (OPENAI_API_KEY, LITELLM_API_KEY, ...) and its host from another
// (LITELLM_API_HOST, ...), so adding a provider always meant a core change.
//
// This package turns that into an explicit registry:
//
//   - Builtin providers keep their historical names, credential env vars and
//     host env vars, so existing deployments behave exactly as before.
//   - Custom providers are registered upfront - from an open-chat.yaml
//     `providers:` section or discovered from the environment - and are looked
//     up *first*, so a deployment can add a provider without touching the core.
//
// The uniform configuration contract for a custom provider is
// `<NAME>_API_KEY` for the credential and `<NAME>_API_HOST` for the base URL,
// e.g. CUSTOM1_API_KEY / CUSTOM1_API_HOST. A provider with only a host or only
// a key is still registered; the missing half is resolved lazily when a chat
// actually selects that backend.
//
// The registry never stores credentials. It stores the *name* of the env var a
// provider's key is read from and resolves the value on demand, so a secret
// cannot leak through a dump or a log line of a registered provider.
package providerregistry

import (
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
)

// Source records where a registration came from. It is what a diagnostics or
// admin view needs to explain why a provider name resolves.
const (
	// SourceBuiltin marks a provider compiled into the core.
	SourceBuiltin = "builtin"
	// SourceEnv marks a provider discovered from the environment
	// (`<NAME>_API_KEY` / `<NAME>_API_HOST`).
	SourceEnv = "env"
	// SourceConfig marks a provider declared in the open-chat config.
	SourceConfig = "config"
)

// Environment contract suffixes of a custom provider.
const (
	// APIKeyEnvSuffix suffixes the env var holding a provider's credential.
	APIKeyEnvSuffix = "_API_KEY"
	// HostEnvSuffix suffixes the env var holding a provider's base URL.
	HostEnvSuffix = "_API_HOST"
)

// Provider is one resolvable model provider.
type Provider struct {
	// Name is the canonical (lowercase) backend name a chat config selects.
	Name string
	// Host is the base API URL declared at registration time (custom
	// providers only; it may be empty and resolved from the host env var).
	Host string
	// APIKeyEnv is the env var the credential is read from.
	APIKeyEnv string
	// HostEnv is the env var that overrides the base URL.
	HostEnv string
	// DefaultHost is the public base URL used when neither a configured
	// endpoint nor a host env var is present.
	DefaultHost string
	// DefaultModel is an optional model hint for custom providers.
	DefaultModel string
	// Aliases are extra names that resolve to this provider (custom
	// providers only), so a deployment can keep a legacy backend name
	// working while pointing it at its own gateway.
	Aliases []string
	// Source is one of SourceBuiltin, SourceEnv or SourceConfig.
	Source string
}

// IsCustom reports whether the provider was registered at runtime instead of
// being compiled into the core.
func (p Provider) IsCustom() bool {
	return strings.TrimSpace(p.Source) != SourceBuiltin
}

// APIKeyEnvVar returns the env var this provider's credential is read from.
func (p Provider) APIKeyEnvVar() string {
	if env := strings.ToUpper(strings.TrimSpace(p.APIKeyEnv)); env != "" {
		return env
	}
	return strings.ToUpper(p.Name + APIKeyEnvSuffix)
}

// HostEnvVar returns the env var that overrides this provider's base URL.
func (p Provider) HostEnvVar() string {
	if env := strings.ToUpper(strings.TrimSpace(p.HostEnv)); env != "" {
		return env
	}
	return strings.ToUpper(p.Name + HostEnvSuffix)
}

// Config is a declarative custom provider definition, as authored in the
// open-chat.yaml `providers:` section. The credential itself is not part of the
// Config that reaches the registry: it is rendered into the `<NAME>_API_KEY`
// env var (see EnvUpdates) and only the env var name is registered.
type Config struct {
	Host         string
	APIKeyEnv    string
	DefaultModel string
	Aliases      []string
}

// EnvUpdates renders the env contract of a provider definition so the
// open-chat.yaml path and the plain environment path converge on the same
// variables: `<NAME>_API_HOST` always carries the host, and `<NAME>_API_KEY`
// the credential (unless the author pointed `api_key_env` at an existing
// variable). apiKey is the already resolved secret value; it is never part of
// the returned provider registration.
func (c Config) EnvUpdates(name, apiKey string) (map[string]string, error) {
	canonical, err := CanonicalName(name)
	if err != nil {
		return nil, err
	}
	host, err := NormalizeHost(c.Host)
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", canonical, err)
	}
	out := map[string]string{}
	if host != "" {
		out[strings.ToUpper(canonical+HostEnvSuffix)] = host
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		out[strings.ToUpper(canonical+APIKeyEnvSuffix)] = key
	}
	return out, nil
}

// builtinProviders is the compiled-in provider table. It carries no credential
// or endpoint values, only the names of the env vars that supply them, plus the
// public default host where the core historically shipped one.
//
// A missing DefaultHost is deliberate for the OpenAI-compatible providers that
// a deployment points at its own gateway: those keep falling back to the
// in-cluster endpoint when a chat config names no host.
var builtinProviders = map[string]Provider{
	"openai": {
		Name:      "openai",
		APIKeyEnv: "OPENAI_API_KEY",
		Source:    SourceBuiltin,
	},
	"anthropic": {
		Name:        "anthropic",
		APIKeyEnv:   "ANTHROPIC_API_KEY",
		HostEnv:     "ANTHROPIC_API_HOST",
		DefaultHost: "https://api.anthropic.com/v1",
		Source:      SourceBuiltin,
	},
	"deepinfra": {
		Name:      "deepinfra",
		APIKeyEnv: "DEEPINFRA_API_KEY",
		Source:    SourceBuiltin,
	},
	"groq": {
		Name:      "groq",
		APIKeyEnv: "GROQ_API_KEY",
		Source:    SourceBuiltin,
	},
	"litellm": {
		Name:      "litellm",
		APIKeyEnv: "LITELLM_API_KEY",
		HostEnv:   "LITELLM_API_HOST",
		Source:    SourceBuiltin,
	},
	"msgmate_cluster": {
		Name:      "msgmate_cluster",
		APIKeyEnv: "MSGMATE_CLUSTER_API_KEY",
		HostEnv:   "MSGMATE_CLUSTER_HOST",
		Source:    SourceBuiltin,
	},
	"openrouter": {
		Name:        "openrouter",
		APIKeyEnv:   "OPENROUTER_API_KEY",
		HostEnv:     "OPENROUTER_API_HOST",
		DefaultHost: "https://openrouter.ai/api/v1/",
		Source:      SourceBuiltin,
	},
	"ionos": {
		Name:        "ionos",
		APIKeyEnv:   "IONOS_API_KEY",
		DefaultHost: "https://openai.inference.de-txl.ionos.com/v1/",
		Source:      SourceBuiltin,
	},
}

// Builtins returns the compiled-in providers sorted by name.
func Builtins() []Provider {
	out := make([]Provider, 0, len(builtinProviders))
	for _, provider := range builtinProviders {
		out = append(out, provider)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Builtin looks a compiled-in provider up by name.
func Builtin(name string) (Provider, bool) {
	provider, ok := builtinProviders[NormalizeName(name)]
	return provider, ok
}

// IsBuiltin reports whether name is a compiled-in provider.
func IsBuiltin(name string) bool {
	_, ok := Builtin(name)
	return ok
}

// DefaultHost returns the compiled-in public base URL of a builtin provider, or
// an empty string when the provider has none.
func DefaultHost(name string) string {
	provider, ok := Builtin(name)
	if !ok {
		return ""
	}
	return provider.DefaultHost
}

// Registry holds the custom providers registered at runtime. The zero value is
// usable through NewRegistry; the package-level default registry is what the
// core wires up.
type Registry struct {
	mu      sync.RWMutex
	custom  map[string]Provider
	aliases map[string]string
	order   []string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{custom: map[string]Provider{}, aliases: map[string]string{}}
}

// Register adds (or replaces) a custom provider. A registration with a builtin
// name is allowed and then shadows the builtin definition, which is what makes
// "custom providers are checked first" hold for overrides too.
func (r *Registry) Register(provider Provider) (Provider, error) {
	canonical, err := CanonicalName(provider.Name)
	if err != nil {
		return Provider{}, err
	}
	host, err := NormalizeHost(provider.Host)
	if err != nil {
		return Provider{}, fmt.Errorf("custom provider %q: %w", canonical, err)
	}
	source := strings.TrimSpace(provider.Source)
	if source == "" || source == SourceBuiltin {
		source = SourceConfig
	}
	aliases, err := normalizeAliases(canonical, provider.Aliases)
	if err != nil {
		return Provider{}, err
	}
	registered := Provider{
		Name:         canonical,
		Host:         host,
		APIKeyEnv:    strings.ToUpper(strings.TrimSpace(provider.APIKeyEnv)),
		HostEnv:      strings.ToUpper(strings.TrimSpace(provider.HostEnv)),
		DefaultHost:  strings.TrimSpace(provider.DefaultHost),
		DefaultModel: strings.TrimSpace(provider.DefaultModel),
		Aliases:      aliases,
		Source:       source,
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.custom == nil {
		r.custom = map[string]Provider{}
	}
	if _, exists := r.custom[canonical]; !exists {
		r.order = append(r.order, canonical)
	}
	r.custom[canonical] = registered
	if r.aliases == nil {
		r.aliases = map[string]string{}
	}
	// Drop aliases the provider no longer claims, then (re)claim the current
	// ones. An alias is never allowed to shadow another registration's
	// canonical name, so explicit registrations always win over aliases.
	for alias, owner := range r.aliases {
		if owner == canonical {
			delete(r.aliases, alias)
		}
	}
	for _, alias := range aliases {
		if _, isCustom := r.custom[alias]; isCustom {
			continue
		}
		r.aliases[alias] = canonical
	}
	return registered, nil
}

// normalizeAliases validates the alias list of a registration and returns it
// de-duplicated and without the provider's own canonical name.
func normalizeAliases(canonical string, aliases []string) ([]string, error) {
	if len(aliases) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(aliases))
	seen := map[string]struct{}{}
	for _, raw := range aliases {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		alias, err := CanonicalName(raw)
		if err != nil {
			return nil, fmt.Errorf("custom provider %q: invalid alias: %w", canonical, err)
		}
		if alias == canonical {
			continue
		}
		if _, dup := seen[alias]; dup {
			continue
		}
		seen[alias] = struct{}{}
		out = append(out, alias)
	}
	sort.Strings(out)
	return out, nil
}

// Unregister removes a custom registration. It reports whether one existed.
func (r *Registry) Unregister(name string) bool {
	canonical := NormalizeName(name)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.custom[canonical]; !ok {
		return false
	}
	delete(r.custom, canonical)
	kept := r.order[:0]
	for _, entry := range r.order {
		if entry != canonical {
			kept = append(kept, entry)
		}
	}
	r.order = kept
	for alias, owner := range r.aliases {
		if owner == canonical {
			delete(r.aliases, alias)
		}
	}
	return true
}

// Reset drops every custom registration.
func (r *Registry) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.custom = map[string]Provider{}
	r.aliases = map[string]string{}
	r.order = nil
}

// CustomProvider looks a custom registration up. Only runtime registrations are
// reported, which is what callers use to decide "custom first". An alias
// resolves to the provider that claimed it.
func (r *Registry) CustomProvider(name string) (Provider, bool) {
	canonical := NormalizeName(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if provider, ok := r.custom[canonical]; ok {
		return provider, true
	}
	if owner, ok := r.aliases[canonical]; ok {
		if provider, exists := r.custom[owner]; exists {
			return provider, true
		}
	}
	return Provider{}, false
}

// Lookup resolves a provider name, checking custom registrations before the
// builtin table.
func (r *Registry) Lookup(name string) (Provider, bool) {
	if provider, ok := r.CustomProvider(name); ok {
		return provider, true
	}
	return Builtin(name)
}

// CustomProviders returns the custom registrations in registration order.
func (r *Registry) CustomProviders() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.order))
	for _, name := range r.order {
		if provider, ok := r.custom[name]; ok {
			out = append(out, provider)
		}
	}
	return out
}

// CustomNames returns the registered custom provider names, sorted.
func (r *Registry) CustomNames() []string {
	providers := r.CustomProviders()
	names := make([]string, 0, len(providers))
	for _, provider := range providers {
		names = append(names, provider.Name)
	}
	sort.Strings(names)
	return names
}

// Names returns every resolvable provider name (custom and builtin), sorted.
func (r *Registry) Names() []string {
	seen := map[string]struct{}{}
	names := make([]string, 0, len(builtinProviders)+len(r.CustomProviders()))
	for name := range builtinProviders {
		seen[name] = struct{}{}
		names = append(names, name)
	}
	for _, provider := range r.CustomProviders() {
		if _, ok := seen[provider.Name]; ok {
			continue
		}
		seen[provider.Name] = struct{}{}
		names = append(names, provider.Name)
	}
	sort.Strings(names)
	return names
}

// RegisterFromEnv discovers custom providers from an environment listing in
// `os.Environ()` form: any `<NAME>_API_KEY` or `<NAME>_API_HOST` whose NAME is
// not a builtin provider registers a provider named NAME. Discovery is what
// lets a deployment add a provider with two env vars and no core change.
func (r *Registry) RegisterFromEnv(environ []string) ([]Provider, error) {
	candidates := map[string]struct{}{}
	for _, entry := range environ {
		key, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		key = strings.ToUpper(strings.TrimSpace(key))
		name := ""
		switch {
		case strings.HasSuffix(key, APIKeyEnvSuffix):
			name = strings.TrimSuffix(key, APIKeyEnvSuffix)
		case strings.HasSuffix(key, HostEnvSuffix):
			name = strings.TrimSuffix(key, HostEnvSuffix)
		default:
			continue
		}
		canonical := NormalizeName(name)
		if canonical == "" || IsBuiltin(canonical) {
			continue
		}
		if err := ValidateName(canonical); err != nil {
			continue
		}
		candidates[canonical] = struct{}{}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(candidates))
	for name := range candidates {
		names = append(names, name)
	}
	sort.Strings(names)

	registered := make([]Provider, 0, len(names))
	for _, name := range names {
		provider, err := r.Register(Provider{
			Name:      name,
			APIKeyEnv: name + APIKeyEnvSuffix,
			HostEnv:   name + HostEnvSuffix,
			Source:    SourceEnv,
		})
		if err != nil {
			return registered, err
		}
		registered = append(registered, provider)
	}
	return registered, nil
}

// EnsureRegistrations is the idempotent reload entry point: it registers the
// config-declared providers first (the more explicit statement, so it wins),
// then fills in whatever the environment offers, and finally re-applies the
// declarations over any auto-discovered registration of the same name.
//
// It returns the config-declared providers as they ended up registered, which
// is what the config loader uses to render the provider env contract.
func (r *Registry) EnsureRegistrations(configs map[string]Config, environ []string) ([]Provider, error) {
	if _, err := r.RegisterConfigs(configs); err != nil {
		return nil, err
	}
	fromEnv, err := r.RegisterFromEnv(environ)
	if err != nil {
		return nil, err
	}
	// Config declarations outrank the uniform env contract: a name that is
	// both declared and (accidentally) auto-discovered keeps its
	// declaration, including a custom `api_key_env`.
	for _, provider := range fromEnv {
		cfg, ok := configs[provider.Name]
		if !ok {
			continue
		}
		if _, err := r.Register(Provider{
			Name:         provider.Name,
			Host:         cfg.Host,
			APIKeyEnv:    cfg.APIKeyEnv,
			HostEnv:      provider.Name + HostEnvSuffix,
			DefaultModel: cfg.DefaultModel,
			Aliases:      cfg.Aliases,
			Source:       SourceConfig,
		}); err != nil {
			return nil, err
		}
	}

	declared := make([]Provider, 0, len(configs))
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		provider, ok := r.CustomProvider(name)
		if !ok {
			continue
		}
		declared = append(declared, provider)
	}
	return declared, nil
}

// RegisterConfigs registers the providers declared in an open-chat config
// document. A config registration always wins over an env registration of the
// same name because it is the more explicit statement.
func (r *Registry) RegisterConfigs(configs map[string]Config) ([]Provider, error) {
	if len(configs) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)

	registered := make([]Provider, 0, len(names))
	for _, name := range names {
		cfg := configs[name]
		provider, err := r.Register(Provider{
			Name:         name,
			Host:         cfg.Host,
			APIKeyEnv:    cfg.APIKeyEnv,
			HostEnv:      name + HostEnvSuffix,
			DefaultModel: cfg.DefaultModel,
			Aliases:      cfg.Aliases,
			Source:       SourceConfig,
		})
		if err != nil {
			return registered, err
		}
		registered = append(registered, provider)
	}
	return registered, nil
}

// ResolveEndpoint resolves the base URL of a *custom* provider. handled is
// false when name is not a custom registration, in which case the caller keeps
// applying its own builtin rules.
//
// Host precedence mirrors the builtin providers: the provider's host env var
// wins over the endpoint stored in the chat config, which wins over the host
// declared at registration time. A custom provider without any of the three is
// a hard error, because a custom provider has no public default to fall back
// to.
func (r *Registry) ResolveEndpoint(name, configuredEndpoint string, lookup func(string) string) (endpoint string, handled bool, err error) {
	provider, ok := r.CustomProvider(name)
	if !ok {
		return "", false, nil
	}
	lookup = envLookup(lookup)

	if hostEnv := strings.TrimSpace(lookup(provider.HostEnvVar())); hostEnv != "" {
		configuredEndpoint = hostEnv
	}
	if strings.TrimSpace(configuredEndpoint) == "" {
		configuredEndpoint = provider.Host
	}
	host, err := NormalizeHost(configuredEndpoint)
	if err != nil {
		return "", true, fmt.Errorf("custom provider %s: %w", provider.Name, err)
	}
	if host == "" {
		return "", true, fmt.Errorf("missing API host for custom provider %s (set %s or the provider host in the open-chat config)", provider.Name, provider.HostEnvVar())
	}
	return host, true, nil
}

// APIKey returns the credential of a provider by reading the env var its
// registration names. lookup may be nil to read the process environment.
func (r *Registry) APIKey(name string, lookup func(string) string) string {
	provider, ok := r.Lookup(name)
	if !ok {
		return ""
	}
	return strings.TrimSpace(envLookup(lookup)(provider.APIKeyEnvVar()))
}

// APIKeyEnvOf reports the env var a provider's credential is read from, for
// callers that need to check presence themselves.
func (r *Registry) APIKeyEnvOf(name string) (string, bool) {
	provider, ok := r.Lookup(name)
	if !ok {
		return "", false
	}
	return provider.APIKeyEnvVar(), true
}

// HostEnvOf reports the env var that overrides a provider's base URL. It is
// only reported when the provider actually honours one.
func (r *Registry) HostEnvOf(name string) (string, bool) {
	provider, ok := r.Lookup(name)
	if !ok {
		return "", false
	}
	if strings.TrimSpace(provider.HostEnv) == "" {
		return "", false
	}
	return provider.HostEnvVar(), true
}

// DescribeEnvKey returns a human readable description for an env var that
// belongs to a registered custom provider, so the admin settings view can
// explain `<NAME>_API_KEY` / `<NAME>_API_HOST` like the builtin ones.
func (r *Registry) DescribeEnvKey(key string) (string, bool) {
	normalized := strings.ToUpper(strings.TrimSpace(key))
	if normalized == "" {
		return "", false
	}
	for _, provider := range r.CustomProviders() {
		switch normalized {
		case provider.APIKeyEnvVar():
			return fmt.Sprintf("API key for the custom %s model provider.", provider.Name), true
		case provider.HostEnvVar():
			return fmt.Sprintf("API base URL for the custom %s model provider.", provider.Name), true
		}
	}
	return "", false
}

var (
	defaultRegistry = NewRegistry()
	// EnvProvidersRegistered is set once the environment has been scanned, so
	// the core can scan cheaply from several entry points.
	envScanOnce sync.Once
)

// Default returns the process-wide registry the core wires up.
func Default() *Registry { return defaultRegistry }

// Register adds a provider to the default registry.
func Register(provider Provider) (Provider, error) { return defaultRegistry.Register(provider) }

// RegisterConfigs registers config-declared providers on the default registry.
func RegisterConfigs(configs map[string]Config) ([]Provider, error) {
	return defaultRegistry.RegisterConfigs(configs)
}

// Lookup resolves a name on the default registry (custom first, builtin after).
func Lookup(name string) (Provider, bool) { return defaultRegistry.Lookup(name) }

// IsCustom reports whether a name is a custom registration.
func IsCustom(name string) bool {
	_, ok := defaultRegistry.CustomProvider(name)
	return ok
}

// CustomProviders returns the custom providers of the default registry.
func CustomProviders() []Provider { return defaultRegistry.CustomProviders() }

// Names returns every resolvable provider name of the default registry.
func Names() []string { return defaultRegistry.Names() }

// BuiltinAPIKeyEnv returns the builtin credential env var of a provider.
func BuiltinAPIKeyEnv(name string) (string, bool) {
	provider, ok := Builtin(name)
	if !ok {
		return "", false
	}
	return provider.APIKeyEnvVar(), true
}

// APIKeyEnvFor reports the credential env var of any provider (custom first).
func APIKeyEnvFor(name string) (string, bool) { return defaultRegistry.APIKeyEnvOf(name) }

// HostEnvFor reports the host override env var of any provider (custom first).
func HostEnvFor(name string) (string, bool) { return defaultRegistry.HostEnvOf(name) }

// RegisterFromEnv scans the process environment for custom providers.
func RegisterFromEnv(environ []string) ([]Provider, error) {
	return defaultRegistry.RegisterFromEnv(environ)
}

// EnsureLoadedFromEnv scans the process environment exactly once. It is safe to
// call from several startup paths.
func EnsureLoadedFromEnv() {
	envScanOnce.Do(func() {
		if _, err := defaultRegistry.RegisterFromEnv(os.Environ()); err != nil {
			// Registration failures are validation errors on an env var name
			// the operator chose; surfacing them as a boot failure would make
			// an unrelated `FOO_API_KEY` fatal. The provider simply stays
			// unregistered.
			_ = err
		}
	})
}

// EnsureRegistrations registers config-declared providers on the default
// registry, then the environment providers, and returns the declarations. A
// config declaration wins over an env-discovered registration of the same name.
func EnsureRegistrations(configs map[string]Config, environ []string) ([]Provider, error) {
	return defaultRegistry.EnsureRegistrations(configs, environ)
}

// ResolveEndpoint resolves a custom provider endpoint on the default registry.
func ResolveEndpoint(name, configuredEndpoint string, lookup func(string) string) (string, bool, error) {
	return defaultRegistry.ResolveEndpoint(name, configuredEndpoint, lookup)
}

// DescribeEnvKey describes a custom provider env var on the default registry.
func DescribeEnvKey(key string) (string, bool) { return defaultRegistry.DescribeEnvKey(key) }

// Reset clears the default registry. It exists for tests and for reloading a
// changed configuration.
func Reset() {
	defaultRegistry.Reset()
	envScanOnce = sync.Once{}
}

func envLookup(lookup func(string) string) func(string) string {
	if lookup != nil {
		return lookup
	}
	return os.Getenv
}

// NormalizeName lowercases and trims a backend name. It never fails: an invalid
// name simply does not resolve.
func NormalizeName(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ValidateName rejects backend names that cannot be expressed as an env var
// prefix: a custom provider name is also the `<NAME>` of `<NAME>_API_KEY`.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("provider name is required")
	}
	if len(name) > 63 {
		return fmt.Errorf("provider name %q is too long (max 63 characters)", name)
	}
	for idx, char := range name {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
		case char == '_' || char == '-':
			if idx == 0 {
				return fmt.Errorf("provider name %q must start with a letter", name)
			}
		default:
			return fmt.Errorf("provider name %q may only contain a-z, 0-9, '_' and '-'", name)
		}
	}
	if name[0] < 'a' || name[0] > 'z' {
		return fmt.Errorf("provider name %q must start with a letter", name)
	}
	return nil
}

// CanonicalName normalizes and validates a provider name.
func CanonicalName(raw string) (string, error) {
	canonical := NormalizeName(raw)
	if err := ValidateName(canonical); err != nil {
		return "", err
	}
	return canonical, nil
}

// NormalizeHost validates an http(s) base URL and returns it without a trailing
// slash. An empty input is not an error: it means "no host was declared here".
func NormalizeHost(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid API host %q: %w", trimmed, err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("invalid API host %q: scheme must be http or https", trimmed)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return "", fmt.Errorf("invalid API host %q: missing host", trimmed)
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}
