// Package providerregistry is the single place where LLM provider backends
// (openai, anthropic, litellm, ... and any user-defined provider) are
// described: which environment variable carries the API key, which one may
// override the API host, and what the provider's default base URL is.
//
// Before this abstraction existed the mapping lived in two hard-coded switches
// (database.managedProviderAPIKeyEnv and the msgmate provider host table), so
// only the pre-prepared provider names and their env vars could ever be used.
// The registry makes the built-in providers ordinary registrations and lets a
// deployment register custom ones (ci#1208):
//
//   - implicitly through the environment: any `<NAME>_API_KEY` variable that is
//     not a built-in registers a provider called `<name>` (so
//     `CUSTOM1_API_KEY` / `CUSTOM1_API_HOST` just work), and
//   - explicitly through the `providers:` block of open-chat.yaml.
//
// Custom providers are checked before the built-ins so a deployment can also
// reconfigure a built-in provider (e.g. point `openai` at a self-hosted
// gateway) without patching code.
package providerregistry

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"backend/runtimecfg"
)

// Provider describes one LLM provider backend.
type Provider struct {
	// Name is the lowercase backend identifier used in model configurations
	// (`configuration.backend`).
	Name string
	// APIKeyEnv is the environment variable holding the provider API key.
	APIKeyEnv string
	// APIKey is an explicitly configured key (open-chat.yaml). It is never
	// logged and takes precedence over the environment.
	APIKey string
	// HostEnv optionally names the environment variable that overrides the
	// provider's API host.
	HostEnv string
	// HostEnvAliases lists the further environment variables consulted for the
	// API host, in precedence order. Deployments use both the `<NAME>_API_HOST`
	// and the older `<NAME>_HOST_URL` spelling (e.g. `OPENAI_HOST_URL`), so both
	// are honoured for every registered provider (ci#1208).
	HostEnvAliases []string
	// BaseURL is the provider's default public API base URL.
	BaseURL string
	// RequiresHost marks providers without a usable default URL: an empty
	// endpoint is an error for them instead of falling back to localai.
	RequiresHost bool
	// Custom is true for providers registered by the deployment rather than
	// shipped as built-ins.
	Custom bool
}

// NormalizeName lower-cases and trims a backend name so lookups are stable.
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// EnvLookup resolves an environment variable. It is a field of the registry so
// tests can supply their own environment.
type EnvLookup func(string) string

// Registry holds the registered providers. The zero value is not usable; use
// New or Default.
type Registry struct {
	mu         sync.RWMutex
	providers  map[string]Provider
	discovered bool
	cfgVersion uint64
	env        EnvLookup
	environ    func() []string
}

// New returns an empty registry that reads the process environment.
func New() *Registry {
	return NewWithEnv(os.Getenv, os.Environ)
}

// NewWithEnv returns an empty registry reading variables through lookup and
// enumerating them through environ. Nil arguments fall back to the process
// environment.
func NewWithEnv(lookup EnvLookup, environ func() []string) *Registry {
	if lookup == nil {
		lookup = os.Getenv
	}
	if environ == nil {
		environ = os.Environ
	}
	return &Registry{providers: map[string]Provider{}, env: lookup, environ: environ}
}

// builtinProviders lists the providers the core knows about. Everything here is
// an ordinary registration; nothing else in the code base is allowed to switch
// on a provider name.
func builtinProviders() []Provider {
	return []Provider{
		{Name: "openai", APIKeyEnv: "OPENAI_API_KEY", HostEnv: "OPENAI_API_HOST"},
		{Name: "anthropic", APIKeyEnv: "ANTHROPIC_API_KEY", HostEnv: "ANTHROPIC_API_HOST", BaseURL: "https://api.anthropic.com/v1"},
		{Name: "deepinfra", APIKeyEnv: "DEEPINFRA_API_KEY"},
		{Name: "groq", APIKeyEnv: "GROQ_API_KEY"},
		{Name: "litellm", APIKeyEnv: "LITELLM_API_KEY", HostEnv: "LITELLM_API_HOST", RequiresHost: true},
		{Name: "msgmate_cluster", APIKeyEnv: "MSGMATE_CLUSTER_API_KEY", HostEnv: "MSGMATE_CLUSTER_HOST", RequiresHost: true},
		{Name: "openrouter", APIKeyEnv: "OPENROUTER_API_KEY", HostEnv: "OPENROUTER_API_HOST", BaseURL: "https://openrouter.ai/api/v1/"},
		{Name: "ionos", APIKeyEnv: "IONOS_API_KEY", BaseURL: "https://openai.inference.de-txl.ionos.com/v1/"},
	}
}

var (
	defaultOnce     sync.Once
	defaultRegistry *Registry
)

// Default returns the process-wide registry pre-loaded with the built-in
// providers. Custom providers registered through the environment or through
// open-chat.yaml are merged into it and always win over a built-in of the same
// name.
func Default() *Registry {
	defaultOnce.Do(func() {
		defaultRegistry = New()
		for _, provider := range builtinProviders() {
			defaultRegistry.Register(provider)
		}
	})
	return defaultRegistry
}

// Register adds or replaces a provider. The name is normalized; empty names are
// ignored. Registering an existing name overwrites it, which is how a custom
// registration can reconfigure a built-in provider.
func (r *Registry) Register(provider Provider) {
	name := NormalizeName(provider.Name)
	if name == "" {
		return
	}
	provider.Name = name
	if provider.HostEnv == "" {
		provider.HostEnv = hostEnvFor(name)
	}
	if len(provider.HostEnvAliases) == 0 {
		provider.HostEnvAliases = hostEnvAliasesFor(name)
	}
	if provider.APIKeyEnv == "" && provider.APIKey == "" {
		provider.APIKeyEnv = apiKeyEnvFor(name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil {
		r.providers = map[string]Provider{}
	}
	r.providers[name] = provider
}

// Lookup returns the provider registered under name.
func (r *Registry) Lookup(name string) (Provider, bool) {
	r.ensureEnvDiscovery()
	r.mu.RLock()
	defer r.mu.RUnlock()
	provider, ok := r.providers[NormalizeName(name)]
	return provider, ok
}

// Names returns the registered provider names in sorted order.
func (r *Registry) Names() []string {
	r.ensureEnvDiscovery()
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.providers))
	for name := range r.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CustomProviders returns the providers registered by the deployment (through
// `<NAME>_API_KEY` environment variables or the open-chat config `providers:`
// block) in name order. Callers use it to mirror, document or validate the
// configuration of custom providers without knowing their names up front.
func (r *Registry) CustomProviders() []Provider {
	r.ensureEnvDiscovery()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.providers))
	for _, provider := range r.providers {
		if provider.Custom {
			out = append(out, provider)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// APIKeyEnv returns the environment variable that carries the provider API key
// and whether the provider is registered at all.
func (r *Registry) APIKeyEnv(name string) (string, bool) {
	provider, ok := r.Lookup(name)
	if !ok {
		return "", false
	}
	return provider.APIKeyEnv, true
}

// APIKey resolves the provider API key: an explicitly configured key first,
// then the runtime config (admin settings / open-chat.yaml env block), then the
// process environment. The value is returned to the caller only; callers must
// never log it.
func (r *Registry) APIKey(name string) string {
	provider, ok := r.Lookup(name)
	if !ok {
		return ""
	}
	if key := strings.TrimSpace(provider.APIKey); key != "" {
		return key
	}
	if provider.APIKeyEnv == "" {
		return ""
	}
	if values := runtimecfg.GetAll(); values != nil {
		if value, exists := values[provider.APIKeyEnv]; exists {
			if trimmed := strings.TrimSpace(value.Value); trimmed != "" {
				return trimmed
			}
		}
	}
	return strings.TrimSpace(r.env(provider.APIKeyEnv))
}

// HasAPIKey reports whether a usable API key is configured for the provider.
func (r *Registry) HasAPIKey(name string) bool {
	return r.APIKey(name) != ""
}

// ResolveEndpoint applies the provider's endpoint rules to the endpoint stored
// in a model configuration. A host env override wins over the configured
// endpoint, an empty endpoint falls back to the provider's default base URL and
// providers that require an explicit host fail when neither is set. Unknown
// providers keep their endpoint untouched, exactly as before the registry
// existed.
func (r *Registry) ResolveEndpoint(name, endpoint string) (string, error) {
	provider, ok := r.Lookup(name)
	if !ok {
		return endpoint, nil
	}
	overridden := false
	if provider.HostEnv != "" {
		if host := strings.TrimSpace(r.env(provider.HostEnv)); host != "" {
			endpoint = host
			overridden = true
		}
	}
	// Aliases are only a fallback: the primary `<NAME>_API_HOST` variable (or an
	// explicitly configured HostEnv) always wins over `<NAME>_HOST_URL`.
	if !overridden {
		for _, alias := range provider.HostEnvAliases {
			if alias == "" || alias == provider.HostEnv {
				continue
			}
			if host := strings.TrimSpace(r.env(alias)); host != "" {
				endpoint = host
				break
			}
		}
	}
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		endpoint = strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
	}
	if endpoint == "" && provider.RequiresHost {
		return "", fmt.Errorf("missing API host for %s provider", provider.Name)
	}
	return endpoint, nil
}

// Refresh rediscovers custom providers from the environment. New variables are
// merged in; already registered providers are never removed.
func (r *Registry) Refresh() {
	r.mu.Lock()
	r.discovered = false
	r.mu.Unlock()
	r.ensureEnvDiscovery()
}

// ensureEnvDiscovery registers providers implied by the environment exactly
// once per registry and re-runs when the runtime configuration changed (admin
// settings can add a `<NAME>_API_KEY` live). A `<NAME>_API_KEY` variable whose
// name is not already registered becomes provider `<name>`, using
// `<NAME>_API_HOST` / `<NAME>_HOST_URL` as optional host overrides.
func (r *Registry) ensureEnvDiscovery() {
	cfgVersion := runtimecfg.Version()
	r.mu.RLock()
	done := r.discovered && r.cfgVersion == cfgVersion
	r.mu.RUnlock()
	if done {
		return
	}

	discovered := map[string]Provider{}
	for _, entry := range r.environment() {
		name, ok := providerNameFromEnvKey(entry)
		if !ok {
			continue
		}
		if _, exists := discovered[name]; exists {
			continue
		}
		discovered[name] = Provider{
			Name:           name,
			APIKeyEnv:      strings.ToUpper(name) + "_API_KEY",
			HostEnv:        hostEnvFor(name),
			HostEnvAliases: hostEnvAliasesFor(name),
			Custom:         true,
		}
	}
	// Runtime config values may name a provider without being exported to the
	// process environment (admin settings, config file env block).
	for key := range runtimecfg.GetAll() {
		name, ok := providerNameFromEnvKey(key + "=")
		if !ok {
			continue
		}
		if _, exists := discovered[name]; exists {
			continue
		}
		discovered[name] = Provider{
			Name:           name,
			APIKeyEnv:      strings.ToUpper(name) + "_API_KEY",
			HostEnv:        hostEnvFor(name),
			HostEnvAliases: hostEnvAliasesFor(name),
			Custom:         true,
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil {
		r.providers = map[string]Provider{}
	}
	for name, provider := range discovered {
		if _, exists := r.providers[name]; exists {
			continue
		}
		r.providers[name] = provider
	}
	// Explicit custom providers (open-chat config `providers:` block) override
	// both discovered and built-in registrations of the same name.
	for _, custom := range runtimecfg.GetCustomProviders() {
		name := NormalizeName(custom.Name)
		if name == "" {
			continue
		}
		provider := Provider{
			Name:           name,
			APIKey:         strings.TrimSpace(custom.APIKey),
			APIKeyEnv:      strings.TrimSpace(custom.APIKeyEnv),
			HostEnv:        strings.TrimSpace(custom.HostEnv),
			BaseURL:        strings.TrimSpace(custom.BaseURL),
			RequiresHost:   custom.RequiresHost,
			HostEnvAliases: hostEnvAliasesFor(name),
			Custom:         true,
		}
		if provider.HostEnv == "" {
			provider.HostEnv = hostEnvFor(name)
		}
		if provider.APIKeyEnv == "" && provider.APIKey == "" {
			provider.APIKeyEnv = apiKeyEnvFor(name)
		}
		r.providers[name] = provider
	}
	r.discovered = true
	r.cfgVersion = cfgVersion
}

// environ returns the KEY=VALUE pairs of the environment the registry reads.
func (r *Registry) environment() []string {
	if r.environ == nil {
		return os.Environ()
	}
	return r.environ()
}

// providerNameFromEnvKey extracts `<name>` from a `<NAME>_API_KEY` variable.
func providerNameFromEnvKey(entry string) (string, bool) {
	key, _, ok := strings.Cut(strings.TrimSpace(entry), "=")
	if !ok {
		return "", false
	}
	upper := strings.ToUpper(key)
	if !strings.HasSuffix(upper, "_API_KEY") {
		return "", false
	}
	name := NormalizeName(strings.TrimSuffix(upper, "_API_KEY"))
	if name == "" {
		return "", false
	}
	return name, true
}

// hostEnvFor derives the primary host override variable of a provider name.
func hostEnvFor(name string) string {
	return envPrefixFor(name) + "_API_HOST"
}

// envPrefixFor returns the upper-case, underscore separated variable prefix of a
// provider name (`custom-1` -> `CUSTOM_1`).
func envPrefixFor(name string) string {
	return strings.ToUpper(strings.ReplaceAll(NormalizeName(name), "-", "_"))
}

// hostEnvAliasesFor returns the host override variables honoured for a provider,
// in precedence order: the primary `<NAME>_API_HOST` first, then the older
// `<NAME>_HOST_URL` spelling used by some deployments (ci#1208).
func hostEnvAliasesFor(name string) []string {
	prefix := envPrefixFor(name)
	return []string{prefix + "_API_HOST", prefix + "_HOST_URL"}
}

// HostEnvNames exposes the environment variables that can override a provider's
// API host in precedence order. Callers use it to document configuration; they
// never log values.
func HostEnvNames(name string) []string {
	return hostEnvAliasesFor(name)
}

// apiKeyEnvFor derives the API key variable of a provider name.
func apiKeyEnvFor(name string) string {
	return envPrefixFor(name) + "_API_KEY"
}

// DefaultHostEnv exposes the derived host override variable name for callers
// that document or log configuration (never values).
func DefaultHostEnv(name string) string { return hostEnvFor(name) }

// DefaultAPIKeyEnv exposes the derived API key variable name for callers that
// document or log configuration (never values).
func DefaultAPIKeyEnv(name string) string { return apiKeyEnvFor(name) }

// FallbackBackendSuffix is appended to a provider name to name its documented
// budget fallback provider (ci#1288): `openrouter` -> `openrouter_fallback`.
const FallbackBackendSuffix = "_fallback"

// BudgetFallbackBackend returns the provider that takes over when primary runs
// out of budget, and whether one is configured (ci#1288).
//
// A per-key spend limit on the deployment key takes every agent turn down at
// once, so a deployment registers a second key as an ordinary provider - the
// environment discovery above already does that:
// `OPENROUTER_FALLBACK_API_KEY` registers the provider `openrouter_fallback`
// (plus `OPENROUTER_FALLBACK_API_HOST` / its `_HOST_URL` alias when the host
// differs from the primary's). Nothing has to be hard-coded per provider here;
// any provider name gets the same treatment.
//
// The helper reports the backend name only; it never reads or returns a key
// value.
func (r *Registry) BudgetFallbackBackend(primary string) (string, bool) {
	primary = NormalizeName(primary)
	if primary == "" || strings.HasSuffix(primary, FallbackBackendSuffix) {
		// A fallback provider has no fallback of its own: no chains.
		return "", false
	}
	candidate := primary + FallbackBackendSuffix
	if !r.HasAPIKey(candidate) {
		return "", false
	}
	return candidate, true
}

// BudgetFallbackBackend is the Default()-registry convenience wrapper around
// (*Registry).BudgetFallbackBackend.
func BudgetFallbackBackend(primary string) (string, bool) {
	return Default().BudgetFallbackBackend(primary)
}

// FallbackEndpoint resolves the endpoint a budget fallback provider should use.
// A fallback that configures its own host (or has a default base URL) wins;
// otherwise the primary's resolved endpoint is reused, because a fallback is
// normally a second key for the same provider host (ci#1288).
func (r *Registry) FallbackEndpoint(primary, fallback, primaryEndpoint string) (string, error) {
	endpoint, err := r.ResolveEndpoint(fallback, "")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = strings.TrimRight(strings.TrimSpace(primaryEndpoint), "/")
	}
	if endpoint == "" {
		if _, ok := r.Lookup(primary); !ok {
			return "", fmt.Errorf("missing API host for %s fallback provider", NormalizeName(primary))
		}
		return "", fmt.Errorf("missing API host for %s fallback provider", NormalizeName(fallback))
	}
	return endpoint, nil
}
