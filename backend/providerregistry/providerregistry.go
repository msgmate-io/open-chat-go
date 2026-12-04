// Package providerregistry is a small, dependency-free abstraction that lets
// deployments register additional ("custom") LLM providers next to the
// built-in ones and configure those custom providers cleanly.
//
// Historically the set of usable providers was baked into call sites: a
// provider name only worked when it appeared in a hard-coded switch and its
// host / API key could only be supplied through the matching built-in env var
// (OPENAI_API_KEY, OPENAI_HOST_URL, LITELLM_API_HOST, ...). This package
// replaces that with a registry:
//
//   - built-in providers are pre-registered so existing behaviour is unchanged,
//   - custom providers are consulted FIRST (a custom provider always wins over
//     a built-in provider with the same name - so do not reuse built-in names),
//   - custom providers can be registered programmatically (Register), from
//     config (open-chat.yaml `providers:`, via ApplyConfig) or discovered from
//     the environment with LoadEnv: any `<NAME>_API_KEY` plus optional
//     `<NAME>_API_HOST` / `<NAME>_HOST_URL` / `<NAME>_API_URL` /
//     `<NAME>_ENDPOINT` registers provider `<name>` (for example
//     CUSTOM1_API_KEY + CUSTOM1_API_URL).
//
// API keys are secrets: they are never rendered by the String helper.
package providerregistry

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// APIStyle selects the wire format a provider speaks.
type APIStyle string

const (
	// StyleOpenAI is the OpenAI-compatible /chat/completions wire format.
	StyleOpenAI APIStyle = "openai"
	// StyleAnthropic is the native Anthropic messages wire format.
	StyleAnthropic APIStyle = "anthropic"
)

// Config is the declarative description of a provider. It is the shape used by
// programmatic registration and by the open-chat.yaml `providers:` block.
type Config struct {
	// Name is the provider/backend name used in model configs (for example
	// "custom1"). It is matched case-insensitively.
	Name string `json:"name" yaml:"name"`
	// APIStyle is "openai" (default) or "anthropic".
	APIStyle string `json:"api_style,omitempty" yaml:"api_style,omitempty"`
	// Endpoint is the base URL used when no env override is set.
	Endpoint string `json:"endpoint,omitempty" yaml:"endpoint,omitempty"`
	// EndpointEnv lists extra env vars that override Endpoint. The generated
	// per-name vars (<NAME>_API_HOST, <NAME>_HOST_URL, <NAME>_API_URL,
	// <NAME>_ENDPOINT) are always honoured first.
	EndpointEnv []string `json:"endpoint_env,omitempty" yaml:"endpoint_env,omitempty"`
	// RequireEndpoint makes an unresolvable endpoint a hard error.
	RequireEndpoint bool `json:"require_endpoint,omitempty" yaml:"require_endpoint,omitempty"`
	// APIKey is a literal key (discouraged; prefer env vars).
	APIKey string `json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// APIKeyEnv names env vars consulted for the key. The generated per-name
	// var <NAME>_API_KEY is always consulted first.
	APIKeyEnv []string `json:"api_key_env,omitempty" yaml:"api_key_env,omitempty"`
}

// Provider is a registered, resolved provider descriptor.
type Provider struct {
	Name            string
	APIStyle        APIStyle
	Endpoint        string
	EndpointEnv     []string
	RequireEndpoint bool
	APIKey          string
	APIKeyEnv       []string
	// Custom is true for providers registered on top of the built-ins
	// (environment, open-chat.yaml or programmatic registrations).
	Custom bool
}

// String redacts the API key so descriptors are safe to log.
func (p Provider) String() string {
	key := ""
	if p.APIKey != "" {
		key = "<redacted>"
	}
	return fmt.Sprintf("provider{name=%s style=%s endpoint=%s key=%s custom=%t}",
		p.Name, p.APIStyle, p.Endpoint, key, p.Custom)
}

// EnvAPIKey returns the generated per-name API key env var.
func (p Provider) EnvAPIKey() string { return EnvName(p.Name, "API_KEY") }

// EnvAPIHosts returns the generated per-name endpoint env vars in precedence
// order (the first one that is set wins).
func (p Provider) EnvAPIHosts() []string {
	return []string{
		EnvName(p.Name, "API_HOST"),
		EnvName(p.Name, "HOST_URL"),
		EnvName(p.Name, "API_URL"),
		EnvName(p.Name, "ENDPOINT"),
	}
}

// ResolveEndpoint returns the effective endpoint: env overrides (per-name vars
// first, then EndpointEnv) win over the endpoint from the chat/model config,
// which wins over the provider default. The result is trimmed and has no
// trailing slash because callers append "/chat/completions".
func (p Provider) ResolveEndpoint(configured string) (string, error) {
	endpoint := strings.TrimSpace(configured)
	for _, envName := range append(p.EnvAPIHosts(), p.EndpointEnv...) {
		envName = strings.TrimSpace(envName)
		if envName == "" {
			continue
		}
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			endpoint = v
			break
		}
	}
	if endpoint == "" {
		endpoint = strings.TrimSpace(p.Endpoint)
	}
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" && p.RequireEndpoint {
		return "", fmt.Errorf("missing API host for %s provider", p.Name)
	}
	return endpoint, nil
}

// ResolveAPIKey returns the effective API key: an env override (per-name var
// first, then APIKeyEnv) wins over the key from the model config, which wins
// over the literal Config.APIKey.
func (p Provider) ResolveAPIKey(configured string) string {
	for _, envName := range append([]string{p.EnvAPIKey()}, p.APIKeyEnv...) {
		envName = strings.TrimSpace(envName)
		if envName == "" {
			continue
		}
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v
		}
	}
	if key := strings.TrimSpace(configured); key != "" {
		return key
	}
	return strings.TrimSpace(p.APIKey)
}

// EnvName builds `<NAME>_<SUFFIX>` for a provider name.
func EnvName(name, suffix string) string {
	return strings.ToUpper(NormalizeName(name)) + "_" + strings.ToUpper(suffix)
}

// NormalizeName lowercases a provider name and folds '-', '.' and ' ' into '_'
// so "Custom-1", "custom 1" and "custom_1" name the same provider.
func NormalizeName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(n)
	return strings.Trim(n, "_")
}

// Registry holds the built-in providers plus every registered custom provider.
type Registry struct {
	mu      sync.RWMutex
	ordered []string
	byName  map[string]Provider
}

// New returns a registry pre-populated with the built-in providers.
func New() *Registry {
	r := &Registry{byName: map[string]Provider{}}
	for _, cfg := range builtinConfigs() {
		_ = r.register(cfg) // built-ins are valid by construction
	}
	return r
}

var (
	defaultOnce sync.Once
	defaultReg  *Registry
)

// Default returns the process-wide registry, hydrated once from the
// environment so `<NAME>_API_KEY` style custom providers are usable without any
// code change. Env discovery is best effort: a malformed custom provider is
// skipped instead of taking the process down.
func Default() *Registry {
	defaultOnce.Do(func() {
		defaultReg = New()
		_ = defaultReg.LoadEnv()
	})
	return defaultReg
}

// SetDefault replaces the process-wide registry (used by hosts that build their
// registry from open-chat.yaml before serving and by tests). A nil registry
// installs the default registry.
func SetDefault(r *Registry) {
	defaultOnce.Do(func() {})
	if r == nil {
		r = New()
	}
	defaultReg = r
}

// Register adds or replaces a provider descriptor. Registering a name again
// replaces the previous descriptor (later registrations win).
func (r *Registry) Register(cfg Config) error { return r.register(cfg) }

func (r *Registry) register(cfg Config) error {
	name := NormalizeName(cfg.Name)
	if name == "" {
		return fmt.Errorf("provider registration requires a name")
	}
	style := APIStyle(strings.ToLower(strings.TrimSpace(cfg.APIStyle)))
	switch style {
	case "":
		style = StyleOpenAI
	case StyleOpenAI, StyleAnthropic:
	default:
		return fmt.Errorf("provider %s: unsupported api style %q", name, cfg.APIStyle)
	}

	p := Provider{
		Name:            name,
		APIStyle:        style,
		Endpoint:        strings.TrimSpace(cfg.Endpoint),
		EndpointEnv:     cleanList(cfg.EndpointEnv),
		RequireEndpoint: cfg.RequireEndpoint,
		APIKey:          strings.TrimSpace(cfg.APIKey),
		APIKeyEnv:       cleanList(cfg.APIKeyEnv),
		Custom:          !isBuiltin(name),
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byName == nil {
		r.byName = map[string]Provider{}
	}
	if _, ok := r.byName[name]; !ok {
		r.ordered = append(r.ordered, name)
	}
	r.byName[name] = p
	return nil
}

// ApplyConfig registers every provider from a declarative config slice, for
// example the `providers:` block of open-chat.yaml. Later entries win.
func (r *Registry) ApplyConfig(cfgs []Config) error {
	for _, cfg := range cfgs {
		if err := r.register(cfg); err != nil {
			return err
		}
	}
	return nil
}

// Lookup returns a provider by name (case and separator insensitive).
func (r *Registry) Lookup(name string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byName[NormalizeName(name)]
	return p, ok
}

// Custom returns a provider only when it is a custom (non built-in) provider.
// Callers consult this first: a custom provider always wins over a built-in
// provider with the same name.
func (r *Registry) Custom(name string) (Provider, bool) {
	p, ok := r.Lookup(name)
	if !ok || !p.Custom {
		return Provider{}, false
	}
	return p, true
}

// ResolveEndpoint resolves the endpoint for a provider name. Unknown names are
// returned unchanged so callers keep their historic fallbacks.
func (r *Registry) ResolveEndpoint(name, endpoint string) (string, error) {
	if p, ok := r.Lookup(name); ok {
		return p.ResolveEndpoint(endpoint)
	}
	return endpoint, nil
}

// ResolveAPIKey resolves the API key for a provider name. Unknown names are
// returned unchanged so callers keep their historic behaviour.
func (r *Registry) ResolveAPIKey(name, configured string) string {
	if p, ok := r.Lookup(name); ok {
		return p.ResolveAPIKey(configured)
	}
	return configured
}

// Names returns all registered provider names, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := append([]string(nil), r.ordered...)
	sort.Strings(names)
	return names
}

// CustomNames returns the registered custom provider names, sorted.
func (r *Registry) CustomNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.ordered))
	for _, name := range r.ordered {
		if p, ok := r.byName[name]; ok && p.Custom {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// envSuffixes are the env suffixes that identify a custom provider from the
// environment alone; the suffix decides how the provider is configured.
var envSuffixes = []string{
	"API_KEY",
	"API_HOST",
	"API_URL",
	"HOST_URL",
	"ENDPOINT",
	"API_STYLE",
	"REQUIRE_ENDPOINT",
}

// LoadEnv discovers custom providers from the process environment: every
// `<NAME>_API_KEY` (or `<NAME>_API_HOST`, `<NAME>_API_URL`, ...) var registers
// provider `<name>` configured from its sibling vars. Names of built-in
// providers are never treated as custom, so OPENAI_API_KEY keeps configuring
// the built-in openai provider.
func (r *Registry) LoadEnv() error {
	discovered := map[string]map[string]string{}
	for _, kv := range currentEnviron() {
		idx := strings.Index(kv, "=")
		if idx <= 0 {
			continue
		}
		envName, value := kv[:idx], kv[idx+1:]
		for _, suffix := range envSuffixes {
			needle := "_" + suffix
			if !strings.HasSuffix(envName, needle) {
				continue
			}
			name := NormalizeName(strings.TrimSuffix(envName, needle))
			if name == "" || isBuiltin(name) {
				break
			}
			if discovered[name] == nil {
				discovered[name] = map[string]string{}
			}
			discovered[name][suffix] = strings.TrimSpace(value)
			break
		}
	}

	names := make([]string, 0, len(discovered))
	for name := range discovered {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		vals := discovered[name]
		if vals["API_KEY"] == "" && vals["API_HOST"] == "" && vals["HOST_URL"] == "" &&
			vals["API_URL"] == "" && vals["ENDPOINT"] == "" {
			// Style/require switches alone do not define a provider.
			continue
		}
		cfg := Config{
			Name:            name,
			APIStyle:        vals["API_STYLE"],
			APIKeyEnv:       []string{EnvName(name, "API_KEY")},
			EndpointEnv:     []string{EnvName(name, "API_HOST"), EnvName(name, "HOST_URL"), EnvName(name, "API_URL"), EnvName(name, "ENDPOINT")},
			RequireEndpoint: isTruthy(vals["REQUIRE_ENDPOINT"]),
		}
		// Values discovered now are kept as defaults so the provider can be
		// resolved even when LoadEnv was fed an injected environment; the
		// per-name vars still take precedence at resolve time.
		if vals["API_KEY"] != "" {
			cfg.APIKey = vals["API_KEY"]
		}
		for _, key := range []string{"API_HOST", "HOST_URL", "API_URL", "ENDPOINT"} {
			if v := vals[key]; v != "" {
				cfg.Endpoint = v
				break
			}
		}
		if err := r.register(cfg); err != nil {
			return err
		}
	}
	return nil
}

var (
	envMu       sync.RWMutex
	envOverride []string
	envIsForced bool
)

// SetEnviron injects an environment for LoadEnv without touching the process
// environment (tests). Pass nil to go back to os.Environ.
func SetEnviron(entries []string) {
	envMu.Lock()
	defer envMu.Unlock()
	if entries == nil {
		envOverride, envIsForced = nil, false
		return
	}
	envOverride, envIsForced = append([]string(nil), entries...), true
}

func currentEnviron() []string {
	envMu.RLock()
	defer envMu.RUnlock()
	if envIsForced {
		return append([]string(nil), envOverride...)
	}
	return os.Environ()
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// builtinConfigs describes the providers that used to be hard-coded. They stay
// registered with their historic env vars and public defaults.
func builtinConfigs() []Config {
	return []Config{
		{
			Name:        "openai",
			EndpointEnv: []string{"OPENAI_HOST_URL", "OPENAI_API_URL"},
			APIKeyEnv:   []string{"OPENAI_API_KEY"},
		},
		{
			Name:        "openrouter",
			Endpoint:    "https://openrouter.ai/api/v1/",
			EndpointEnv: []string{"OPENROUTER_API_HOST"},
			APIKeyEnv:   []string{"OPENROUTER_API_KEY"},
		},
		{
			Name:      "ionos",
			Endpoint:  "https://openai.inference.de-txl.ionos.com/v1/",
			APIKeyEnv: []string{"IONOS_API_KEY"},
		},
		{
			Name:        "anthropic",
			APIStyle:    string(StyleAnthropic),
			Endpoint:    "https://api.anthropic.com/v1",
			EndpointEnv: []string{"ANTHROPIC_API_HOST"},
			APIKeyEnv:   []string{"ANTHROPIC_API_KEY"},
		},
		{
			Name:            "litellm",
			EndpointEnv:     []string{"LITELLM_API_HOST"},
			APIKeyEnv:       []string{"LITELLM_API_KEY"},
			RequireEndpoint: true,
		},
		{
			Name:            "msgmate_cluster",
			EndpointEnv:     []string{"MSGMATE_CLUSTER_HOST"},
			APIKeyEnv:       []string{"MSGMATE_CLUSTER_API_KEY"},
			RequireEndpoint: true,
		},
	}
}

// builtinNames is derived once from builtinConfigs.
var builtinNames = func() map[string]struct{} {
	out := make(map[string]struct{})
	for _, cfg := range builtinConfigs() {
		out[NormalizeName(cfg.Name)] = struct{}{}
	}
	return out
}()

// IsBuiltin reports whether name is one of the pre-registered providers.
func IsBuiltin(name string) bool { return isBuiltin(name) }

func isBuiltin(name string) bool {
	_, ok := builtinNames[NormalizeName(name)]
	return ok
}
