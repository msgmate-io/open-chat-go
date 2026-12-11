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
	"encoding/json"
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
	// OpenAICompatible marks providers that speak the OpenAI request dialect
	// including its non-portable extras (files API, max_completion_tokens).
	OpenAICompatible bool
	// StreamUsage marks providers that accept stream_options.include_usage so
	// the final stream chunk carries token accounting.
	StreamUsage bool
	// MaxCompletionTokens marks providers that accept the newer
	// max_completion_tokens parameter instead of max_tokens.
	MaxCompletionTokens bool
	// AnthropicDialect marks providers that speak the Anthropic messages
	// dialect: they reject presence_penalty/frequency_penalty and must not be
	// sent a trailing assistant message (prefill).
	AnthropicDialect bool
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
		{Name: "openai", APIKeyEnv: "OPENAI_API_KEY", HostEnv: "OPENAI_API_HOST", OpenAICompatible: true, StreamUsage: true, MaxCompletionTokens: true},
		{Name: "anthropic", APIKeyEnv: "ANTHROPIC_API_KEY", HostEnv: "ANTHROPIC_API_HOST", BaseURL: "https://api.anthropic.com/v1", AnthropicDialect: true},
		{Name: "deepinfra", APIKeyEnv: "DEEPINFRA_API_KEY"},
		{Name: "groq", APIKeyEnv: "GROQ_API_KEY"},
		{Name: "litellm", APIKeyEnv: "LITELLM_API_KEY", HostEnv: "LITELLM_API_HOST", RequiresHost: true},
		{Name: "msgmate_cluster", APIKeyEnv: "MSGMATE_CLUSTER_API_KEY", HostEnv: "MSGMATE_CLUSTER_HOST", RequiresHost: true},
		{Name: "openrouter", APIKeyEnv: "OPENROUTER_API_KEY", HostEnv: "OPENROUTER_API_HOST", BaseURL: "https://openrouter.ai/api/v1/", StreamUsage: true},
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

// All returns every registered provider in name order. The providers carry
// their inline API keys, so callers that render or log them must go through
// Provider.Describe / Provider.MarshalJSON instead of the struct fields.
func (r *Registry) All() []Provider {
	r.ensureEnvDiscovery()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.providers))
	for _, provider := range r.providers {
		out = append(out, provider)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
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

// EnvDeclarations returns the environment variables read by the registered
// providers, mapped to whether their value is sensitive. It is the single
// source of truth for the provider variables a deployment may set, so the server
// declares them from the registry instead of a hard-coded per-provider list
// (ci#1208): registering a provider - through `providers:` in open-chat.yaml or
// through `<NAME>_API_KEY` in the environment - is enough for its variables to be
// declared. Only variable *names* are returned; values are never read here.
func (r *Registry) EnvDeclarations() map[string]bool {
	r.ensureEnvDiscovery()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]bool{}
	for _, provider := range r.providers {
		// The host override is accepted under more than one spelling (see
		// hostEnvCandidates), so every candidate is declared and sensitive.
		keys := append([]string{provider.APIKeyEnv}, hostEnvCandidates(provider)...)
		for _, key := range keys {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			// Provider credentials (key and host) are sensitive: render them
			// redacted in the admin settings view.
			out[key] = true
		}
	}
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

// IsOpenAICompatible reports whether the provider speaks the OpenAI request
// dialect (including the files API and max_completion_tokens). Unregistered
// providers are treated as non-compatible, which is the conservative default.
func (r *Registry) IsOpenAICompatible(name string) bool {
	provider, ok := r.Lookup(name)
	return ok && provider.OpenAICompatible
}

// SupportsStreamUsage reports whether the provider accepts
// stream_options.include_usage. Unregistered providers get false.
func (r *Registry) SupportsStreamUsage(name string) bool {
	provider, ok := r.Lookup(name)
	return ok && provider.StreamUsage
}

// SupportsMaxCompletionTokens reports whether the provider accepts the newer
// max_completion_tokens parameter instead of max_tokens.
func (r *Registry) SupportsMaxCompletionTokens(name string) bool {
	provider, ok := r.Lookup(name)
	return ok && provider.MaxCompletionTokens
}

// UsesAnthropicDialect reports whether the provider speaks the Anthropic
// messages dialect. Callers use it instead of comparing the backend name
// against "anthropic", so a custom provider (eg a self-hosted Anthropic-compatible
// gateway) can opt in through the open-chat.yaml `providers:` block.
func (r *Registry) UsesAnthropicDialect(name string) bool {
	provider, ok := r.Lookup(name)
	return ok && provider.AnthropicDialect
}

// ProviderNames is a convenience wrapper around Default().Names() for callers
// that only need the registered backend identifiers.
func ProviderNames() []string { return Default().Names() }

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
	// A host override may be spelled in more than one way: the explicitly
	// registered variable wins, then the conventional `<NAME>_API_HOST` and
	// `<NAME>_HOST_URL` spellings, in that order (ci#1208).
	for _, env := range hostEnvCandidates(provider) {
		if host := strings.TrimSpace(r.env(env)); host != "" {
			endpoint = host
			break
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

// reservedProviderNames lists the `<name>` values that must never become a model
// provider from a `<NAME>_API_KEY` variable, because that variable carries a
// credential of the server (or of an integration) rather than a model provider
// key (ci#1208). `OPEN_CHAT_API_KEY`/`OPEN_CHAT_API_TOKEN` is the server's own
// API token, so a deployment that sets it must not end up with a bogus
// `open_chat` model provider holding that token.
var reservedProviderNames = map[string]struct{}{
	"open_chat": {},
	"openchat":  {},
}

// isReservedProviderName reports whether name belongs to the server itself and
// therefore cannot be registered as a model provider by env discovery.
func isReservedProviderName(name string) bool {
	_, reserved := reservedProviderNames[NormalizeName(name)]
	return reserved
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
		if !ok || isReservedProviderName(name) {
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
		if !ok || isReservedProviderName(name) {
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
			Name:                name,
			APIKey:              strings.TrimSpace(custom.APIKey),
			APIKeyEnv:           strings.TrimSpace(custom.APIKeyEnv),
			HostEnv:             strings.TrimSpace(custom.HostEnv),
			HostEnvAliases:      hostEnvAliasesFor(name),
			BaseURL:             strings.TrimSpace(custom.BaseURL),
			RequiresHost:        custom.RequiresHost,
			OpenAICompatible:    custom.OpenAICompatible,
			StreamUsage:         custom.StreamUsage,
			MaxCompletionTokens: custom.MaxCompletionTokens,
			AnthropicDialect:    custom.AnthropicDialect,
			Custom:              true,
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

// hostURLEnvFor derives the legacy `<NAME>_HOST_URL` spelling of a provider's
// host override variable.
func hostURLEnvFor(name string) string {
	return envPrefixFor(name) + "_HOST_URL"
}

// hostEnvCandidates lists the environment variables that may override a
// provider's API host, in priority order: the explicitly registered variable,
// then the conventional spellings `<NAME>_API_HOST` and `<NAME>_HOST_URL`.
// Accepting both aliases keeps a custom provider configurable as either
// `CUSTOM1_API_HOST` or `CUSTOM1_HOST_URL` (ci#1208).
func hostEnvCandidates(provider Provider) []string {
	candidates := make([]string, 0, 3)
	seen := make(map[string]bool, 3)
	add := func(env string) {
		env = strings.TrimSpace(env)
		if env == "" || seen[env] {
			return
		}
		seen[env] = true
		candidates = append(candidates, env)
	}
	add(provider.HostEnv)
	add(hostEnvFor(provider.Name))
	add(hostURLEnvFor(provider.Name))
	return candidates
}

// HostEnvNames returns the environment variables that may carry a provider's API
// host, in priority order: the explicitly registered variable (when set), then
// the conventional `<NAME>_API_HOST` and `<NAME>_HOST_URL` spellings. Callers use
// it to document or mirror configuration; the values are never logged.
func HostEnvNames(provider Provider) []string {
	return hostEnvCandidates(provider)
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

// Describe renders a provider as one line that is safe to log or return over
// the API: name, the *name* of the key variable (never its value), whether an
// inline key is configured, the host variable, the base URL and the dialect
// flags. Custom providers are registered by the deployment, so rendering one
// must never leak its secret (ci#1208) - Describe and String are the only
// supported ways to render a Provider.
func (p Provider) Describe() string {
	parts := []string{"name=" + p.Name}
	if p.APIKeyEnv != "" {
		parts = append(parts, "api_key_env="+p.APIKeyEnv)
	}
	parts = append(parts, fmt.Sprintf("inline_api_key=%t", p.hasInlineAPIKey()))
	if p.HostEnv != "" {
		parts = append(parts, "host_env="+p.HostEnv)
	}
	if p.BaseURL != "" {
		parts = append(parts, "base_url="+p.BaseURL)
	}
	if p.RequiresHost {
		parts = append(parts, "requires_host=true")
	}
	if p.OpenAICompatible {
		parts = append(parts, "openai_compatible=true")
	}
	if p.StreamUsage {
		parts = append(parts, "stream_usage=true")
	}
	if p.MaxCompletionTokens {
		parts = append(parts, "max_completion_tokens=true")
	}
	if p.AnthropicDialect {
		parts = append(parts, "anthropic_dialect=true")
	}
	if p.Custom {
		parts = append(parts, "custom=true")
	}
	return strings.Join(parts, " ")
}

// String implements fmt.Stringer so that logging a provider by accident prints
// the redacted description instead of the struct (which holds the key).
func (p Provider) String() string { return p.Describe() }

// hasInlineAPIKey reports whether an explicit key was configured. The key
// itself is never handed to a renderer.
func (p Provider) hasInlineAPIKey() bool { return strings.TrimSpace(p.APIKey) != "" }

// MarshalJSON renders a provider with the inline API key omitted, so a custom
// provider can be exposed by an API handler without leaking the secret it was
// registered with.
func (p Provider) MarshalJSON() ([]byte, error) {
	type redacted struct {
		Name                string `json:"name"`
		APIKeyEnv           string `json:"api_key_env,omitempty"`
		InlineAPIKey        bool   `json:"inline_api_key"`
		HostEnv             string `json:"host_env,omitempty"`
		BaseURL             string `json:"base_url,omitempty"`
		RequiresHost        bool   `json:"requires_host,omitempty"`
		OpenAICompatible    bool   `json:"openai_compatible,omitempty"`
		StreamUsage         bool   `json:"stream_usage,omitempty"`
		MaxCompletionTokens bool   `json:"max_completion_tokens,omitempty"`
		AnthropicDialect    bool   `json:"anthropic_dialect,omitempty"`
		Custom              bool   `json:"custom,omitempty"`
	}
	return json.Marshal(redacted{
		Name:                p.Name,
		APIKeyEnv:           p.APIKeyEnv,
		InlineAPIKey:        p.hasInlineAPIKey(),
		HostEnv:             p.HostEnv,
		BaseURL:             p.BaseURL,
		RequiresHost:        p.RequiresHost,
		OpenAICompatible:    p.OpenAICompatible,
		StreamUsage:         p.StreamUsage,
		MaxCompletionTokens: p.MaxCompletionTokens,
		AnthropicDialect:    p.AnthropicDialect,
		Custom:              p.Custom,
	})
}

// Describe returns the redacted description of every registered provider in
// name order. Startup logging and admin surfaces use it instead of iterating
// the providers themselves.
func (r *Registry) Describe() []string {
	providers := r.All()
	out := make([]string, 0, len(providers))
	for _, provider := range providers {
		out = append(out, provider.Describe())
	}
	return out
}
