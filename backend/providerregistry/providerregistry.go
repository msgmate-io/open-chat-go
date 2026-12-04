// Package providerregistry is the single place that knows which LLM providers
// this deployment can talk to (ci#1208).
//
// Historically every provider-specific rule lived in its own hardcoded switch:
// the endpoint resolution in api/msgmate, the API-key env mapping used by the
// default-bot model sync in database, the runtime env registration in cmd and
// the settings descriptions in integrationsettings. Adding a provider meant
// touching all of them.
//
// This package replaces those switches with a registry:
//
//   - The built-in providers (openai, anthropic, deepinfra, groq, litellm,
//     msgmate_cluster, openrouter, ionos) are registered with the endpoint and
//     API-key rules they always had, so existing deployments keep working
//     byte-for-byte.
//   - Custom providers can be registered explicitly (from the open-chat
//     config `providers` section) or implicitly by exporting the conventional
//     environment variables, eg `CUSTOM1_API_KEY` / `CUSTOM1_API_HOST`. Custom
//     providers are looked up first, so a deployment can add a provider
//     without a code change.
//
// Everything secret stays in the environment / runtime config: the registry
// only knows the *name* of the env var holding an API key, never the key.
package providerregistry

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"

	"backend/runtimecfg"
)

// Provider describes one LLM provider backend.
type Provider struct {
	// Name is the backend name model configs reference (lowercase).
	Name string
	// APIKeyEnv is the environment variable holding the provider API key.
	APIKeyEnv string
	// EndpointEnv is the environment variable that overrides the endpoint.
	EndpointEnv string
	// EndpointEnvAliases are additional accepted endpoint env var names.
	EndpointEnvAliases []string
	// DefaultEndpoint is used when neither an env host nor a configured
	// endpoint is present.
	DefaultEndpoint string
	// EndpointRequired marks providers that cannot fall back to the in-cluster
	// localai endpoint, so a missing host is an error.
	EndpointRequired bool
	// NormalizeEndpoint trims whitespace and trailing slashes from the
	// resolved endpoint.
	NormalizeEndpoint bool
	// Managed marks providers whose API-key availability drives the default
	// bot model assignment sync.
	Managed bool
	// Custom is true for providers registered at runtime.
	Custom bool
}

// Spec is the registration input for a custom provider.
type Spec struct {
	// Name is the provider backend name; it is normalized to lowercase.
	Name string
	// APIKeyEnv overrides the derived `<NAME>_API_KEY` env var name.
	APIKeyEnv string
	// EndpointEnv overrides the derived `<NAME>_API_HOST` env var name.
	EndpointEnv string
	// Endpoint is the provider base URL used when no env host is set.
	Endpoint string
	// Managed overrides whether API-key availability drives model assignment.
	Managed *bool
}

// builtinProviders is the historical provider set with the endpoint rules it
// always had (see resolveProviderEndpoint before ci#1208).
var builtinProviders = []Provider{
	{Name: "openai", APIKeyEnv: "OPENAI_API_KEY", EndpointEnv: "OPENAI_API_HOST", Managed: true},
	{
		Name:              "anthropic",
		APIKeyEnv:         "ANTHROPIC_API_KEY",
		EndpointEnv:       "ANTHROPIC_API_HOST",
		DefaultEndpoint:   "https://api.anthropic.com/v1",
		NormalizeEndpoint: true,
		Managed:           true,
	},
	{Name: "deepinfra", APIKeyEnv: "DEEPINFRA_API_KEY", EndpointEnv: "DEEPINFRA_API_HOST", Managed: true},
	{Name: "groq", APIKeyEnv: "GROQ_API_KEY", EndpointEnv: "GROQ_API_HOST", Managed: true},
	{
		Name:             "litellm",
		APIKeyEnv:        "LITELLM_API_KEY",
		EndpointEnv:      "LITELLM_API_HOST",
		EndpointRequired: true,
		Managed:          true,
	},
	{
		Name:             "msgmate_cluster",
		APIKeyEnv:        "MSGMATE_CLUSTER_API_KEY",
		EndpointEnv:      "MSGMATE_CLUSTER_HOST",
		EndpointRequired: true,
		Managed:          true,
	},
	{
		Name:            "openrouter",
		APIKeyEnv:       "OPENROUTER_API_KEY",
		EndpointEnv:     "OPENROUTER_API_HOST",
		DefaultEndpoint: "https://openrouter.ai/api/v1/",
		Managed:         true,
	},
	{
		Name:            "ionos",
		APIKeyEnv:       "IONOS_API_KEY",
		EndpointEnv:     "IONOS_API_HOST",
		DefaultEndpoint: "https://openai.inference.de-txl.ionos.com/v1/",
		Managed:         true,
	},
}

// namePattern is the accepted shape of a provider backend name.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// envPrefixUnsupported mirrors the derived env prefix shape: a provider name
// must round-trip through EnvPrefix.
var envPrefixUnsupported = regexp.MustCompile(`[^A-Z0-9]+`)

// envPrefixDenylist lists env prefixes that look like providers but are core
// settings, so the env scan must never register them.
var envPrefixDenylist = map[string]struct{}{
	"OPEN_CHAT": {},
	"OCI":       {},
}

var (
	mu       sync.RWMutex
	custom   = map[string]Provider{}
	builtins = func() map[string]Provider {
		out := make(map[string]Provider, len(builtinProviders))
		for _, provider := range builtinProviders {
			out[provider.Name] = provider
		}
		return out
	}()
)

// EnvPrefix renders the conventional env prefix of a provider name, eg
// "custom1" -> "CUSTOM1" and "my-provider" -> "MY_PROVIDER".
func EnvPrefix(name string) string {
	normalized := strings.ToUpper(strings.TrimSpace(name))
	return envPrefixUnsupported.ReplaceAllString(normalized, "_")
}

// NormalizeName lowercases and trims a provider backend name.
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// ValidateName reports whether a provider backend name is usable.
func ValidateName(name string) error {
	normalized := NormalizeName(name)
	if normalized == "" {
		return fmt.Errorf("provider name is required")
	}
	if !namePattern.MatchString(normalized) {
		return fmt.Errorf("provider name %q must match %s", name, namePattern.String())
	}
	return nil
}

// Builtins returns the built-in providers sorted by name.
func Builtins() []Provider {
	out := make([]Provider, 0, len(builtins))
	for _, provider := range builtins {
		out = append(out, provider)
	}
	sortProviders(out)
	return out
}

// Custom returns the runtime-registered providers sorted by name.
func Custom() []Provider {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Provider, 0, len(custom))
	for _, provider := range custom {
		out = append(out, provider)
	}
	sortProviders(out)
	return out
}

// All returns built-in and custom providers sorted by name.
func All() []Provider {
	out := append(Builtins(), Custom()...)
	sortProviders(out)
	return out
}

func sortProviders(providers []Provider) {
	sort.Slice(providers, func(i, j int) bool { return providers[i].Name < providers[j].Name })
}

// Lookup returns a provider by backend name, custom providers first.
func Lookup(name string) (Provider, bool) {
	normalized := NormalizeName(name)
	if normalized == "" {
		return Provider{}, false
	}
	mu.RLock()
	provider, ok := custom[normalized]
	mu.RUnlock()
	if ok {
		return provider, true
	}
	provider, ok = builtins[normalized]
	return provider, ok
}

// RegisterCustom registers (or replaces) a custom provider. Built-in provider
// names are reserved and rejected so a config typo can never silently change
// how a known provider behaves.
func RegisterCustom(spec Spec) (Provider, error) {
	if err := ValidateName(spec.Name); err != nil {
		return Provider{}, err
	}
	name := NormalizeName(spec.Name)
	if _, reserved := builtins[name]; reserved {
		return Provider{}, fmt.Errorf("provider %q is built in and cannot be re-registered", name)
	}

	prefix := EnvPrefix(name)
	provider := Provider{
		Name:              name,
		APIKeyEnv:         strings.TrimSpace(spec.APIKeyEnv),
		EndpointEnv:       strings.TrimSpace(spec.EndpointEnv),
		DefaultEndpoint:   strings.TrimSpace(spec.Endpoint),
		NormalizeEndpoint: true,
		Managed:           true,
		Custom:            true,
	}
	if provider.APIKeyEnv == "" {
		provider.APIKeyEnv = prefix + "_API_KEY"
	}
	if provider.EndpointEnv == "" {
		provider.EndpointEnv = prefix + "_API_HOST"
	}
	provider.EndpointEnvAliases = endpointEnvAliases(prefix, provider.EndpointEnv)
	if spec.Managed != nil {
		provider.Managed = *spec.Managed
	}

	mu.Lock()
	custom[name] = provider
	mu.Unlock()
	return provider, nil
}

// ResetCustom drops every runtime-registered provider (tests, reloads).
func ResetCustom() {
	mu.Lock()
	custom = map[string]Provider{}
	mu.Unlock()
}

func endpointEnvAliases(prefix, endpointEnv string) []string {
	aliases := make([]string, 0, 2)
	for _, candidate := range []string{prefix + "_API_URL", prefix + "_BASE_URL"} {
		if candidate == endpointEnv {
			continue
		}
		aliases = append(aliases, candidate)
	}
	return aliases
}

// ImplicitCustom derives a custom provider description from a backend name
// without registering it. It lets env-only deployments (eg only
// `CUSTOM1_API_KEY` exported) resolve endpoints and keys without an explicit
// registration step.
func ImplicitCustom(name string) Provider {
	normalized := NormalizeName(name)
	prefix := EnvPrefix(normalized)
	provider := Provider{
		Name:              normalized,
		APIKeyEnv:         prefix + "_API_KEY",
		EndpointEnv:       prefix + "_API_HOST",
		NormalizeEndpoint: true,
		Managed:           true,
		Custom:            true,
	}
	provider.EndpointEnvAliases = endpointEnvAliases(prefix, provider.EndpointEnv)
	return provider
}

// resolve returns the provider description for a backend name, falling back to
// the implicit env-derived description for unregistered names.
func resolve(name string) Provider {
	if provider, ok := Lookup(name); ok {
		return provider
	}
	return ImplicitCustom(name)
}

// EnvKeys returns every env var name this provider reads.
func (p Provider) EnvKeys() []string {
	keys := make([]string, 0, 3+len(p.EndpointEnvAliases))
	seen := map[string]struct{}{}
	for _, key := range append([]string{p.APIKeyEnv, p.EndpointEnv}, p.EndpointEnvAliases...) {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		keys = append(keys, trimmed)
	}
	return keys
}

// EnvKeySensitive reports whether an env key of this provider holds a secret.
func (p Provider) EnvKeySensitive(key string) bool {
	return strings.EqualFold(strings.TrimSpace(key), p.APIKeyEnv)
}

// EndpointEnvKeys returns the endpoint override env var names in priority
// order.
func (p Provider) EndpointEnvKeys() []string {
	keys := make([]string, 0, 1+len(p.EndpointEnvAliases))
	if env := strings.TrimSpace(p.EndpointEnv); env != "" {
		keys = append(keys, env)
	}
	for _, alias := range p.EndpointEnvAliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	return keys
}

// EnvValue reads a configuration value: the runtime config (admin settings)
// wins over the process environment.
func EnvValue(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	if value, ok := runtimecfg.GetAll()[trimmed]; ok {
		return strings.TrimSpace(value.Value)
	}
	return strings.TrimSpace(os.Getenv(trimmed))
}

// APIKeyEnvFor returns the env var holding the provider API key and whether the
// provider is managed by the API-key driven model sync. Providers without a
// known key env (and no exported conventional key) are unmanaged.
func APIKeyEnvFor(name string) (string, bool) {
	if provider, ok := Lookup(name); ok {
		if strings.TrimSpace(provider.APIKeyEnv) == "" || !provider.Managed {
			return "", false
		}
		return provider.APIKeyEnv, true
	}
	// Unregistered custom provider: it is managed as soon as its conventional
	// key env var actually carries a value, so an arbitrary backend name never
	// makes model sync believe it has credentials.
	implicit := ImplicitCustom(name)
	if EnvValue(implicit.APIKeyEnv) == "" {
		return "", false
	}
	return implicit.APIKeyEnv, true
}

// APIKeyFor returns the provider API key from its env var. It is only ever used
// to build outbound requests; callers must never log the value.
func APIKeyFor(name string) string {
	provider := resolve(name)
	return EnvValue(provider.APIKeyEnv)
}

// EndpointFor returns the effective endpoint env override for a provider, if
// any is set.
func EndpointFor(name string) string {
	provider := resolve(name)
	for _, key := range provider.EndpointEnvKeys() {
		if value := EnvValue(key); value != "" {
			return value
		}
	}
	return ""
}

// ResolveEndpoint resolves the effective provider endpoint. An env host always
// wins over the endpoint stored in a chat/model config, then the configured
// endpoint, then the provider default. Providers that declare a required
// endpoint error out instead of silently falling back to the in-cluster
// localai.
func ResolveEndpoint(name, configured string) (string, error) {
	provider := resolve(name)

	endpoint := configured
	if host := EndpointFor(provider.Name); host != "" {
		endpoint = host
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = provider.DefaultEndpoint
	}
	if provider.NormalizeEndpoint || provider.EndpointRequired {
		endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	}
	if endpoint == "" && provider.EndpointRequired {
		return "", fmt.Errorf("missing API host for %s provider", provider.Name)
	}
	return endpoint, nil
}

// RegisterFromEnv registers every custom provider that is configured through
// the conventional env vars (`<NAME>_API_KEY`, `<NAME>_API_HOST`,
// `<NAME>_API_URL`). Built-in providers and denied prefixes are skipped, and
// already registered custom providers are left untouched so an explicit config
// registration always wins.
func RegisterFromEnv(environ []string) []Provider {
	values := map[string]string{}
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = value
	}

	prefixes := map[string]struct{}{}
	for key, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		upper := strings.ToUpper(key)
		for _, suffix := range []string{"_API_KEY", "_API_HOST", "_API_URL"} {
			if !strings.HasSuffix(upper, suffix) {
				continue
			}
			prefix := strings.TrimSuffix(upper, suffix)
			if prefix == "" {
				continue
			}
			prefixes[prefix] = struct{}{}
		}
	}

	registered := make([]Provider, 0, len(prefixes))
	names := make([]string, 0, len(prefixes))
	for prefix := range prefixes {
		names = append(names, prefix)
	}
	sort.Strings(names)

	for _, prefix := range names {
		if _, denied := envPrefixDenylist[prefix]; denied {
			continue
		}
		name := NormalizeName(prefix)
		if _, isBuiltin := builtins[name]; isBuiltin {
			continue
		}
		if err := ValidateName(name); err != nil {
			continue
		}
		mu.RLock()
		_, exists := custom[name]
		mu.RUnlock()
		if exists {
			continue
		}
		provider, err := RegisterCustom(Spec{
			Name:      name,
			APIKeyEnv: prefix + "_API_KEY",
			EndpointEnv: firstEnvKey(values, []string{
				prefix + "_API_HOST",
				prefix + "_API_URL",
			}),
		})
		if err != nil {
			continue
		}
		registered = append(registered, provider)
	}
	return registered
}

// firstEnvKey returns the first candidate env key present in values, falling
// back to the first candidate.
func firstEnvKey(values map[string]string, candidates []string) string {
	for _, candidate := range candidates {
		if _, ok := values[candidate]; ok {
			return candidate
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

// EnvDescription returns a human readable description for a provider env var,
// used by the admin settings UI for custom providers.
func EnvDescription(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	for _, provider := range All() {
		switch {
		case strings.EqualFold(trimmed, provider.APIKeyEnv):
			return fmt.Sprintf("%s API key (%s model provider).", displayName(provider.Name), provider.Name)
		case strings.EqualFold(trimmed, provider.EndpointEnv):
			return fmt.Sprintf("%s API base URL (%s model provider).", displayName(provider.Name), provider.Name)
		}
		for _, alias := range provider.EndpointEnvAliases {
			if strings.EqualFold(trimmed, alias) {
				return fmt.Sprintf("%s API base URL alias (%s model provider).", displayName(provider.Name), provider.Name)
			}
		}
	}
	return ""
}

// displayName renders "custom1" as "Custom1".
func displayName(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}
