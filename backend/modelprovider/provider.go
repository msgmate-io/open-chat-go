// Package modelprovider is the single registry of model provider backends the
// server can talk to (OpenAI-compatible chat-completions endpoints plus the
// Anthropic-style API).
//
// The historical implementation kept three separate hard-coded tables: the
// provider -> API-key-env mapping in the database package, the provider ->
// host-env/endpoint table in the API package and the env-var list in the server
// command. This package centralises them so a provider is described in exactly
// one place.
//
// # Custom providers
//
// Besides the built-in providers, deployments can register their own providers
// without touching the code:
//
//   - Declaratively through the environment. Any `<PREFIX>_API_KEY`,
//     `<PREFIX>_API_HOST` or `<PREFIX>_HOST_URL` pair of variables registers a
//     custom provider named `<prefix>` (lower-cased), e.g. `CUSTOM1_API_KEY`
//     and `CUSTOM1_API_HOST` expose the provider `custom1`.
//   - Declaratively through `open-chat.yaml` (`providers:`) - the bootstrap
//     loader flattens those entries into the very same `<PREFIX>_*` env vars so
//     sealed secret values, `--config-override-env` semantics and the admin
//     settings UI all keep working unchanged.
//   - Programmatically via Register (used by tests and integrations that need a
//     provider with a fixed host and no env plumbing).
//
// Custom providers are resolved before the built-in ones ("loaded and checked
// first"), except for names that are themselves built-in: a stray
// `OPENAI_API_HOST`/`GROQ_API_KEY` style variable never shadows a built-in
// provider, it is ignored.
package modelprovider

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"backend/runtimecfg"
)

// DefaultChatFallbackHost is returned by ResolveChatEndpoint when neither the
// provider nor the caller supplies a host. It preserves the historical
// in-cluster localai fallback.
const DefaultChatFallbackHost = "http://localai:8080"

const (
	apiKeySuffix  = "_API_KEY"
	apiHostSuffix = "_API_HOST"
	hostURLSuffix = "_HOST_URL"
)

// Provider describes one model provider backend.
type Provider struct {
	// Name is the provider backend name as used in a model config
	// (`configuration.backend`), lower-cased.
	Name string
	// APIKeyEnv is the environment variable holding the provider's API key.
	APIKeyEnv string
	// APIHostEnv is the environment variable that overrides the configured
	// endpoint. Matching values win over a model config's own endpoint.
	APIHostEnv string
	// DefaultHost is used when neither the environment nor the model config
	// supplies an endpoint.
	DefaultHost string
	// RequireHost makes endpoint resolution fail when no host can be
	// determined instead of silently falling back to localai.
	RequireHost bool
	// FixedHost marks DefaultHost as authoritative: it overrides the endpoint
	// carried by a model config (used by Register, where the host is the
	// reason the provider exists).
	FixedHost bool
	// TrimHost strips surrounding whitespace and trailing slashes from the
	// resolved endpoint (callers append `/chat/completions`).
	TrimHost bool
	// Custom marks providers that were registered by the deployment rather
	// than shipped built-in.
	Custom bool
}

// builtinProviders is the single source of truth for the providers that ship
// with the server. Keep this list mirrored in the runtime env declarations
// (backend/cmd/server.go) and the docs comment there.
var builtinProviders = []Provider{
	{Name: "openai", APIKeyEnv: "OPENAI_API_KEY"},
	{
		Name:        "anthropic",
		APIKeyEnv:   "ANTHROPIC_API_KEY",
		APIHostEnv:  "ANTHROPIC_API_HOST",
		DefaultHost: "https://api.anthropic.com/v1",
		TrimHost:    true,
	},
	{Name: "deepinfra", APIKeyEnv: "DEEPINFRA_API_KEY"},
	{Name: "groq", APIKeyEnv: "GROQ_API_KEY"},
	{
		Name:        "litellm",
		APIKeyEnv:   "LITELLM_API_KEY",
		APIHostEnv:  "LITELLM_API_HOST",
		RequireHost: true,
	},
	{
		Name:        "msgmate_cluster",
		APIKeyEnv:   "MSGMATE_CLUSTER_API_KEY",
		APIHostEnv:  "MSGMATE_CLUSTER_HOST",
		RequireHost: true,
	},
	{
		Name:        "openrouter",
		APIKeyEnv:   "OPENROUTER_API_KEY",
		APIHostEnv:  "OPENROUTER_API_HOST",
		DefaultHost: "https://openrouter.ai/api/v1/",
	},
	{
		Name:        "ionos",
		APIKeyEnv:   "IONOS_API_KEY",
		DefaultHost: "https://openai.inference.de-txl.ionos.com/v1/",
	},
}

var (
	registryMu   sync.RWMutex
	explicitReg  = map[string]Provider{}
	builtinOnce  sync.Once
	builtinIndex = map[string]Provider{}
)

// EnvVar describes an environment variable a provider consumes so the admin
// settings API can surface (and seal) it.
type EnvVar struct {
	Key         string
	Description string
	Sensitive   bool
}

func normalizeName(name string) string {
	return sanitizeName(name)
}

// sanitizeName lower-cases a provider name and maps every character that is not
// a letter or digit to `_`, so a config key like `custom-1` and the env prefix
// `CUSTOM_1` address the same provider.
func sanitizeName(name string) string {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func normalizeProvider(p Provider) Provider {
	p.Name = normalizeName(p.Name)
	p.APIKeyEnv = strings.ToUpper(strings.TrimSpace(p.APIKeyEnv))
	p.APIHostEnv = strings.ToUpper(strings.TrimSpace(p.APIHostEnv))
	p.DefaultHost = strings.TrimSpace(p.DefaultHost)
	if p.RequireHost {
		p.TrimHost = true
	}
	return p
}

// envPrefix returns the `<PREFIX>` convention used for a provider's env vars.
func envPrefix(name string) string {
	return strings.ToUpper(normalizeName(name))
}

// Register registers (or replaces) a custom provider. Providers registered
// here are resolved before env-derived and built-in providers, so an
// integration can pin a provider's host without any env plumbing. Missing env
// names are derived from the provider name (`<PREFIX>_API_KEY` /
// `<PREFIX>_API_HOST`), keeping the env configuration path available.
func Register(p Provider) error {
	p = normalizeProvider(p)
	if p.Name == "" {
		return fmt.Errorf("model provider registration requires a name")
	}
	p.Custom = true
	if p.DefaultHost != "" {
		// A registered default host is authoritative over a model config's
		// stale endpoint; the `<PREFIX>_API_HOST` env var can still override
		// it for per-deployment routing.
		p.FixedHost = true
	}
	if p.APIKeyEnv == "" {
		p.APIKeyEnv = envPrefix(p.Name) + apiKeySuffix
	}
	if p.APIHostEnv == "" {
		p.APIHostEnv = envPrefix(p.Name) + apiHostSuffix
	}
	registryMu.Lock()
	explicitReg[p.Name] = p
	registryMu.Unlock()
	return nil
}

// Reset drops every provider registered via Register. It exists for tests and
// for reloading bootstrap configuration in-process.
func Reset() {
	registryMu.Lock()
	explicitReg = map[string]Provider{}
	registryMu.Unlock()
}

func initBuiltins() {
	builtinOnce.Do(func() {
		for _, p := range builtinProviders {
			p.Custom = false
			builtinIndex[normalizeName(p.Name)] = normalizeProvider(p)
		}
	})
}

// builtins returns a copy of the built-in provider index.
func builtins() map[string]Provider {
	initBuiltins()
	out := make(map[string]Provider, len(builtinIndex))
	for name, p := range builtinIndex {
		out[name] = p
	}
	return out
}

func explicitProviders() map[string]Provider {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make(map[string]Provider, len(explicitReg))
	for name, p := range explicitReg {
		out[name] = p
	}
	return out
}

// NormalizeName returns the canonical provider name for a config key or env
// prefix: lower-cased, with every non-alphanumeric character mapped to `_`, so
// `Custom-1` and `CUSTOM_1` collapse onto the same provider while `custom1`
// stays a distinct provider from `custom_1`.
func NormalizeName(name string) string {
	return sanitizeName(name)
}

// EnvPrefix returns the `<PREFIX>` part of a provider's `<PREFIX>_API_KEY` /
// `<PREFIX>_API_HOST` env vars.
func EnvPrefix(name string) string {
	return envPrefix(name)
}

// APIKeySuffix / APIHostSuffix / HostURLSuffix are the env var suffixes a
// custom provider uses (`<PREFIX>_API_KEY`, `<PREFIX>_API_HOST` and the
// accepted `<PREFIX>_HOST_URL` alias).
const (
	APIKeySuffix  = apiKeySuffix
	APIHostSuffix = apiHostSuffix
	HostURLSuffix = hostURLSuffix
)

// IsBuiltin reports whether name is a provider that ships with the server.
func IsBuiltin(name string) bool {
	initBuiltins()
	_, ok := builtinIndex[normalizeName(name)]
	return ok
}

// Lookup resolves a provider by name, checking registered custom providers
// first, then env-derived custom providers, then the built-in table.
func Lookup(name string) (Provider, bool) {
	n := normalizeName(name)
	if n == "" {
		return Provider{}, false
	}
	if p, ok := explicitProviders()[n]; ok {
		return p, true
	}
	if p, ok := customFromEnv()[n]; ok {
		return p, true
	}
	initBuiltins()
	p, ok := builtinIndex[n]
	return p, ok
}

// List returns every known provider (built-ins plus custom ones), sorted by
// name. Custom providers override a built-in of the same name.
func List() []Provider {
	all := builtins()
	for name, p := range customFromEnv() {
		all[name] = p
	}
	for name, p := range explicitProviders() {
		all[name] = p
	}
	out := make([]Provider, 0, len(all))
	for _, p := range all {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// CustomProviders returns every registered custom provider, sorted by name.
func CustomProviders() []Provider {
	out := make([]Provider, 0, 4)
	for _, p := range List() {
		if p.Custom {
			out = append(out, p)
		}
	}
	return out
}

// APIKeyEnv returns the environment variable holding provider name's API key.
func APIKeyEnv(name string) (string, bool) {
	p, ok := Lookup(name)
	if !ok || p.APIKeyEnv == "" {
		return "", false
	}
	return p.APIKeyEnv, true
}

// ResolveEndpoint resolves the effective endpoint for provider name: a matching
// host env var wins over the configured endpoint, then the provider default is
// used, then the configured value is passed through (unknown providers are
// returned unchanged so existing deployments keep working).
func ResolveEndpoint(name, configured string) (string, error) {
	p, ok := Lookup(name)
	if !ok {
		return configured, nil
	}
	return p.resolveEndpoint(configured)
}

// ResolveChatEndpoint resolves the endpoint a chat caller appends
// `/chat/completions` to. After the provider-specific rules of ResolveEndpoint
// it strips trailing slashes and falls back to the in-cluster localai host, so
// a public provider default such as openrouter's never yields a double slash.
func ResolveChatEndpoint(name, configured string) (string, error) {
	resolved, err := ResolveEndpoint(name, configured)
	if err != nil {
		return "", err
	}
	resolved = strings.TrimRight(strings.TrimSpace(resolved), "/")
	if resolved == "" {
		resolved = DefaultChatFallbackHost
	}
	return resolved, nil
}

func (p Provider) resolveEndpoint(configured string) (string, error) {
	if p.FixedHost {
		// An explicitly registered host is authoritative: it wins over a model
		// config's stale endpoint and over the `<PREFIX>_API_HOST` env var,
		// because registering the provider with that host is the reason it
		// exists (a deployment that wants env routing registers no host).
		return normalizeHost(p.DefaultHost, p)
	}
	endpoint := strings.TrimSpace(configured)
	if p.APIHostEnv != "" {
		if host := envValue(p.APIHostEnv); host != "" {
			endpoint = host
		}
	}
	if endpoint == "" {
		endpoint = p.DefaultHost
	}
	return normalizeHost(endpoint, p)
}

// normalizeHost applies the provider's host hygiene rules and reports a missing
// host for providers that cannot work without one.
func normalizeHost(endpoint string, p Provider) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if p.TrimHost || p.RequireHost {
		endpoint = strings.TrimRight(endpoint, "/")
	}
	if endpoint == "" && p.RequireHost {
		return "", fmt.Errorf("missing API host for %s provider", p.Name)
	}
	return endpoint, nil
}

// EnvDeclarations returns the env vars of every registered custom provider so
// the runtime settings surface (and the admin UI) can list them without a code
// change.
func EnvDeclarations() []EnvVar {
	out := make([]EnvVar, 0, 4)
	for _, p := range CustomProviders() {
		if p.APIKeyEnv != "" {
			out = append(out, EnvVar{
				Key:         p.APIKeyEnv,
				Description: fmt.Sprintf("API key for the %s custom model provider.", p.Name),
				Sensitive:   true,
			})
		}
		if p.APIHostEnv != "" {
			out = append(out, EnvVar{
				Key:         p.APIHostEnv,
				Description: fmt.Sprintf("API base URL for the %s custom model provider.", p.Name),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// EnvDescription returns a human readable description for a provider env var.
func EnvDescription(key string) string {
	normalized := strings.ToUpper(strings.TrimSpace(key))
	if normalized == "" {
		return ""
	}
	for _, decl := range EnvDeclarations() {
		if decl.Key == normalized {
			return decl.Description
		}
	}
	initBuiltins()
	for _, p := range builtinIndex {
		switch normalized {
		case p.APIKeyEnv:
			return fmt.Sprintf("API key for the %s model provider.", p.Name)
		case p.APIHostEnv:
			return fmt.Sprintf("API base URL for the %s model provider.", p.Name)
		}
	}
	return ""
}

// envValue resolves an env var the same way model configuration does: the
// managed runtime settings store wins over the process environment.
func envValue(key string) string {
	key = strings.ToUpper(strings.TrimSpace(key))
	if key == "" {
		return ""
	}
	if values := runtimecfg.GetAll(); values != nil {
		if value, ok := values[key]; ok {
			return strings.TrimSpace(value.Value)
		}
	}
	return strings.TrimSpace(os.Getenv(key))
}

// effectiveEnv merges the managed runtime settings store with the process
// environment (store wins) so provider discovery sees admin-updated values.
func effectiveEnv() map[string]string {
	out := map[string]string{}
	for key, value := range runtimecfg.GetAll() {
		out[strings.ToUpper(strings.TrimSpace(key))] = value.Value
	}
	for _, entry := range os.Environ() {
		key, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		key = strings.ToUpper(strings.TrimSpace(key))
		if _, exists := out[key]; exists {
			continue
		}
		out[key] = value
	}
	return out
}

// splitProviderEnvKey classifies a provider env var key as
// (`<PREFIX>`, apiKey|apiHost).
func splitProviderEnvKey(key string) (string, string, bool) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if key == "" {
		return "", "", false
	}
	var prefix, kind string
	switch {
	case strings.HasSuffix(key, apiKeySuffix):
		prefix, kind = strings.TrimSuffix(key, apiKeySuffix), "key"
	case strings.HasSuffix(key, apiHostSuffix):
		prefix, kind = strings.TrimSuffix(key, apiHostSuffix), "host"
	case strings.HasSuffix(key, hostURLSuffix):
		prefix, kind = strings.TrimSuffix(key, hostURLSuffix), "host"
	default:
		return "", "", false
	}
	prefix = strings.Trim(prefix, "_")
	if prefix == "" {
		return "", "", false
	}
	// Namespaced keys belong to other subsystems: OCI_* are the declared
	// integration runtime settings and OPEN_CHAT_* the core's own knobs.
	if strings.HasPrefix(prefix, "OCI_") || strings.HasPrefix(prefix, "OPEN_CHAT_") {
		return "", "", false
	}
	return prefix, kind, true
}

// customFromEnv discovers custom providers from `<PREFIX>_API_KEY` /
// `<PREFIX>_API_HOST` / `<PREFIX>_HOST_URL` env vars. Built-in names are never
// shadowed by an env var, so an accidental `OPENAI_API_HOST` cannot reroute the
// built-in openai provider.
func customFromEnv() map[string]Provider {
	initBuiltins()
	env := effectiveEnv()
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	type discovery struct {
		apiKeyEnv  string
		apiHostEnv string
		apiHost    string
	}
	found := map[string]*discovery{}
	for _, key := range keys {
		value := strings.TrimSpace(env[key])
		if value == "" {
			continue
		}
		prefix, kind, ok := splitProviderEnvKey(key)
		if !ok {
			continue
		}
		name := strings.ToLower(prefix)
		if _, isBuiltin := builtinIndex[name]; isBuiltin {
			continue
		}
		d, exists := found[name]
		if !exists {
			d = &discovery{}
			found[name] = d
		}
		switch kind {
		case "key":
			d.apiKeyEnv = key
		case "host":
			// `<PREFIX>_API_HOST` wins over the `<PREFIX>_HOST_URL` alias.
			if d.apiHostEnv == "" || key == envPrefix(name)+apiHostSuffix || !strings.HasSuffix(d.apiHostEnv, apiHostSuffix) {
				d.apiHostEnv = key
				d.apiHost = value
			}
		}
	}

	out := make(map[string]Provider, len(found))
	for name, d := range found {
		p := Provider{
			Name:        name,
			APIKeyEnv:   envPrefix(name) + apiKeySuffix,
			APIHostEnv:  envPrefix(name) + apiHostSuffix,
			DefaultHost: d.apiHost,
			RequireHost: true,
			Custom:      true,
		}
		if d.apiKeyEnv != "" {
			p.APIKeyEnv = d.apiKeyEnv
		}
		if d.apiHostEnv != "" {
			p.APIHostEnv = d.apiHostEnv
		}
		out[name] = p
	}
	return out
}
