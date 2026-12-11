package providerregistry

import (
	"encoding/json"
	"strings"
	"testing"

	"backend/runtimecfg"
)

// newTestRegistry builds a registry pre-loaded with the built-in providers (like
// Default) but reading the given environment instead of the process one.
func newTestRegistry(t *testing.T, environ []string) *Registry {
	t.Helper()
	values := map[string]string{}
	for _, entry := range environ {
		key, value, ok := splitEnvEntry(entry)
		if !ok {
			continue
		}
		values[key] = value
	}
	registry := NewWithEnv(func(key string) string { return values[key] }, func() []string { return environ })
	for _, provider := range builtinProviders() {
		registry.Register(provider)
	}
	return registry
}

func splitEnvEntry(entry string) (string, string, bool) {
	for i := 0; i < len(entry); i++ {
		if entry[i] == '=' {
			return entry[:i], entry[i+1:], true
		}
	}
	return "", "", false
}

// resetRuntimeConfig restores the process-wide runtime configuration after a
// test that registers custom providers.
func resetRuntimeConfig(t *testing.T) {
	t.Helper()
	prevValues := runtimecfg.GetAll()
	prevProviders := runtimecfg.GetCustomProviders()
	t.Cleanup(func() {
		runtimecfg.SetAll(prevValues)
		runtimecfg.SetCustomProviders(prevProviders)
	})
}

func TestBuiltinProvidersResolveKeyEnv(t *testing.T) {
	registry := newTestRegistry(t, []string{"OPENAI_API_KEY=sk-test"})

	env, ok := registry.APIKeyEnv("openai")
	if !ok || env != "OPENAI_API_KEY" {
		t.Fatalf("expected built-in openai to map to OPENAI_API_KEY, got %q (found=%v)", env, ok)
	}
	if got := registry.APIKey("openai"); got != "sk-test" {
		t.Fatalf("expected the openai key to resolve from the environment")
	}
}

func TestCustomProviderDiscoveredFromEnvironment(t *testing.T) {
	registry := newTestRegistry(t, []string{
		"CUSTOM1_API_KEY=custom-one-key",
		"CUSTOM2_API_KEY=custom-two-key",
		"CUSTOM2_API_HOST=https://custom2.internal/v1",
	})

	for _, name := range []string{"custom1", "custom2"} {
		provider, ok := registry.Lookup(name)
		if !ok {
			t.Fatalf("expected %s to be discovered from its API key variable", name)
		}
		if !provider.Custom {
			t.Fatalf("expected %s to be marked custom", name)
		}
		if provider.APIKeyEnv != DefaultAPIKeyEnv(name) {
			t.Fatalf("expected %s to use %s, got %s", name, DefaultAPIKeyEnv(name), provider.APIKeyEnv)
		}
	}

	if got := registry.APIKey("custom1"); got != "custom-one-key" {
		t.Fatalf("expected the custom1 key to resolve from the environment")
	}

	endpoint, err := registry.ResolveEndpoint("custom2", "")
	if err != nil {
		t.Fatalf("unexpected error resolving custom2 endpoint: %v", err)
	}
	if endpoint != "https://custom2.internal/v1" {
		t.Fatalf("expected the CUSTOM2_API_HOST override, got %q", endpoint)
	}
}

func TestUnknownProviderKeepsEndpoint(t *testing.T) {
	registry := newTestRegistry(t, nil)

	endpoint, err := registry.ResolveEndpoint("not-registered", "https://example.invalid/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://example.invalid/v1" {
		t.Fatalf("expected the configured endpoint to be untouched, got %q", endpoint)
	}
}

func TestBuiltinHostOverrideWins(t *testing.T) {
	registry := newTestRegistry(t, []string{"OPENAI_API_HOST=https://openai-gateway.internal/v1/"})

	endpoint, err := registry.ResolveEndpoint("openai", "https://api.openai.com/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://openai-gateway.internal/v1" {
		t.Fatalf("expected the host override without a trailing slash, got %q", endpoint)
	}
}

// The ticket spells the built-in host override `<NAME>_HOST_URL`, so both
// spellings must configure a provider (ci#1208).
func TestBuiltinHostURLAliasIsAccepted(t *testing.T) {
	registry := newTestRegistry(t, []string{"OPENAI_HOST_URL=https://openai-host-url.internal/v1/"})

	endpoint, err := registry.ResolveEndpoint("openai", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://openai-host-url.internal/v1" {
		t.Fatalf("expected OPENAI_HOST_URL to override the endpoint, got %q", endpoint)
	}
}

func TestHostAPIHostWinsOverHostURLAlias(t *testing.T) {
	registry := newTestRegistry(t, []string{
		"OPENAI_API_HOST=https://api-host.internal/v1",
		"OPENAI_HOST_URL=https://host-url.internal/v1",
	})

	endpoint, err := registry.ResolveEndpoint("openai", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://api-host.internal/v1" {
		t.Fatalf("expected OPENAI_API_HOST to win over OPENAI_HOST_URL, got %q", endpoint)
	}
}

// A custom provider registered from `<NAME>_API_KEY` must accept either host
// spelling, because deployments already use `<NAME>_HOST_URL`.
func TestCustomProviderHostURLAliasIsAccepted(t *testing.T) {
	registry := newTestRegistry(t, []string{
		"CUSTOM3_API_KEY=custom-three-key",
		"CUSTOM3_HOST_URL=https://custom3.internal/v1/",
	})

	provider, ok := registry.Lookup("custom3")
	if !ok {
		t.Fatalf("expected custom3 to be discovered from its API key variable")
	}
	if !provider.Custom {
		t.Fatalf("expected custom3 to be marked custom")
	}

	endpoint, err := registry.ResolveEndpoint("custom3", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://custom3.internal/v1" {
		t.Fatalf("expected the CUSTOM3_HOST_URL override, got %q", endpoint)
	}

	hosts := HostEnvNames(provider)
	want := []string{"CUSTOM3_API_HOST", "CUSTOM3_HOST_URL"}
	if len(hosts) != len(want) {
		t.Fatalf("expected host candidates %v, got %v", want, hosts)
	}
	for i, env := range want {
		if hosts[i] != env {
			t.Fatalf("expected host candidates %v, got %v", want, hosts)
		}
	}
}

func TestRequiresHostProviderFailsWithoutHost(t *testing.T) {
	registry := newTestRegistry(t, nil)

	if _, err := registry.ResolveEndpoint("litellm", ""); err == nil {
		t.Fatalf("expected litellm to require an explicit host")
	}
}

func TestCustomProvidersFromRuntimeConfig(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, nil)

	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{
		{
			Name:    "Custom Gateway",
			BaseURL: "https://gateway.internal/v1",
			APIKey:  "inline-key",
		},
		{
			Name:      "litellm",
			BaseURL:   "https://overridden-litellm.internal/v1",
			APIKeyEnv: "MY_LITELLM_KEY",
		},
	})

	provider, ok := registry.Lookup("custom gateway")
	if !ok {
		t.Fatalf("expected the configured custom provider to be registered")
	}
	if !provider.Custom {
		t.Fatalf("expected a config-registered provider to be marked custom")
	}
	if got := registry.APIKey("custom gateway"); got != "inline-key" {
		t.Fatalf("expected the configured inline key to be used")
	}
	endpoint, err := registry.ResolveEndpoint("custom gateway", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://gateway.internal/v1" {
		t.Fatalf("expected the configured base URL, got %q", endpoint)
	}

	// A config registration may reconfigure a built-in provider.
	litellm, ok := registry.Lookup("litellm")
	if !ok {
		t.Fatalf("expected litellm to stay registered")
	}
	if litellm.APIKeyEnv != "MY_LITELLM_KEY" {
		t.Fatalf("expected the explicit key env to win, got %q", litellm.APIKeyEnv)
	}
	endpoint, err = registry.ResolveEndpoint("litellm", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://overridden-litellm.internal/v1" {
		t.Fatalf("expected the configured litellm base URL, got %q", endpoint)
	}
}

// TestCapabilityFlagsReplaceProviderNameSwitches pins the abstraction that lets
// custom providers opt into the OpenAI dialect: callers ask the registry about a
// capability instead of comparing the backend name against "openai".
func TestCapabilityFlagsReplaceProviderNameSwitches(t *testing.T) {
	registry := newTestRegistry(t, nil)

	if !registry.IsOpenAICompatible("openai") {
		t.Fatal("expected the built-in openai provider to be OpenAI compatible")
	}
	if registry.IsOpenAICompatible("openrouter") {
		t.Fatal("expected openrouter not to be marked OpenAI compatible (no files API)")
	}
	if registry.IsOpenAICompatible("not-registered") {
		t.Fatal("expected an unregistered provider to be treated as not OpenAI compatible")
	}
	if !registry.SupportsStreamUsage("openai") || !registry.SupportsStreamUsage("openrouter") {
		t.Fatal("expected openai and openrouter to support stream usage accounting")
	}
	if registry.SupportsStreamUsage("anthropic") {
		t.Fatal("expected anthropic not to advertise stream_options.include_usage")
	}
	if !registry.SupportsMaxCompletionTokens("openai") {
		t.Fatal("expected openai to accept max_completion_tokens")
	}
	if registry.SupportsMaxCompletionTokens("openrouter") {
		t.Fatal("expected openrouter to keep max_tokens")
	}
	if !registry.UsesAnthropicDialect("anthropic") {
		t.Fatal("expected the built-in anthropic provider to declare the anthropic dialect")
	}
	if registry.UsesAnthropicDialect("openai") || registry.UsesAnthropicDialect("not-registered") {
		t.Fatal("expected only the anthropic dialect provider to declare it")
	}
}

// TestCustomProviderCapabilitiesFromRuntimeConfig verifies that a custom
// provider registered through the open-chat.yaml `providers:` block can declare
// the same capabilities as a built-in one.
func TestCustomProviderCapabilitiesFromRuntimeConfig(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, nil)

	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{{
		Name:                "custom gateway",
		BaseURL:             "https://gateway.internal/v1",
		APIKeyEnv:           "CUSTOM_GATEWAY_API_KEY",
		OpenAICompatible:    true,
		StreamUsage:         true,
		MaxCompletionTokens: true,
	}})

	if !registry.IsOpenAICompatible("custom gateway") {
		t.Fatal("expected the configured capability flags to register a compatible provider")
	}
	if !registry.SupportsStreamUsage("custom gateway") {
		t.Fatal("expected the configured stream usage flag to be honoured")
	}
	if !registry.SupportsMaxCompletionTokens("custom gateway") {
		t.Fatal("expected the configured max_completion_tokens flag to be honoured")
	}

	// An Anthropic-compatible gateway can opt into that dialect by config, so
	// the sampling/message normalisation is no longer keyed on the name.
	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{{
		Name:             "custom anthropic gateway",
		BaseURL:          "https://claude.internal/v1",
		AnthropicDialect: true,
	}})
	if !registry.UsesAnthropicDialect("custom anthropic gateway") {
		t.Fatal("expected the configured anthropic dialect flag to be honoured")
	}
	if registry.UsesAnthropicDialect("custom gateway") {
		t.Fatal("expected providers without the flag to keep the OpenAI-style defaults")
	}

	// A provider discovered purely from `<NAME>_API_KEY` keeps the conservative
	// defaults: no capability is inferred from the name.
	envRegistry := newTestRegistry(t, []string{"CUSTOM3_API_KEY=custom-three-key"})
	if envRegistry.IsOpenAICompatible("custom3") || envRegistry.SupportsStreamUsage("custom3") {
		t.Fatal("expected an env-discovered provider to declare no capabilities")
	}
}

// TestHostURLEnvAliasIsHonoured covers the historic `<NAME>_HOST_URL` spelling
// next to the derived `<NAME>_API_HOST` variable.
func TestHostURLEnvAliasIsHonoured(t *testing.T) {
	registry := newTestRegistry(t, []string{"OPENAI_HOST_URL=https://openai-url-alias.internal/v1/"})

	endpoint, err := registry.ResolveEndpoint("openai", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://openai-url-alias.internal/v1" {
		t.Fatalf("expected the _HOST_URL alias to override the endpoint, got %q", endpoint)
	}

	// The configured host variable still wins over the alias.
	both := newTestRegistry(t, []string{
		"OPENAI_API_HOST=https://openai-api-host.internal/v1",
		"OPENAI_HOST_URL=https://openai-url-alias.internal/v1",
	})
	endpoint, err = both.ResolveEndpoint("openai", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://openai-api-host.internal/v1" {
		t.Fatalf("expected _API_HOST to win over the alias, got %q", endpoint)
	}
}

func TestCustomProviderRegisteredLiveIsPickedUp(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, nil)

	if _, ok := registry.Lookup("liveprovider"); ok {
		t.Fatalf("provider must not be registered before the setting exists")
	}

	runtimecfg.SetValue("LIVEPROVIDER_API_KEY", runtimecfg.Value{Value: "live-key", Sensitive: true})

	provider, ok := registry.Lookup("liveprovider")
	if !ok {
		t.Fatalf("expected a runtime-config API key to register the provider")
	}
	if provider.APIKeyEnv != "LIVEPROVIDER_API_KEY" {
		t.Fatalf("unexpected key env %q", provider.APIKeyEnv)
	}
	if got := registry.APIKey("liveprovider"); got != "live-key" {
		t.Fatalf("expected the runtime-config key to resolve")
	}
}

func TestCustomProvidersListedSeparatelyFromBuiltins(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, []string{"CUSTOM2_API_KEY=custom-two-key"})
	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{{Name: "custom1", BaseURL: "https://custom1.internal/v1"}})

	custom := registry.CustomProviders()
	if len(custom) != 2 {
		t.Fatalf("expected 2 custom providers, got %d (%v)", len(custom), custom)
	}
	if custom[0].Name != "custom1" || custom[1].Name != "custom2" {
		t.Fatalf("expected providers in name order, got %q and %q", custom[0].Name, custom[1].Name)
	}
	for _, provider := range custom {
		if !provider.Custom {
			t.Fatalf("expected %s to be marked custom", provider.Name)
		}
	}
	for _, name := range registry.Names() {
		if name == "openai" {
			return
		}
	}
	t.Fatal("expected the built-in providers to stay registered")
}

func TestReservedServerCredentialIsNotRegisteredAsProvider(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, []string{
		"OPEN_CHAT_API_KEY=server-token",
		"CUSTOM1_API_KEY=custom-one-key",
	})

	if _, ok := registry.Lookup("open_chat"); ok {
		t.Fatalf("OPEN_CHAT_API_KEY is the server token and must not register a provider")
	}
	for _, provider := range registry.CustomProviders() {
		if provider.APIKeyEnv == "OPEN_CHAT_API_KEY" {
			t.Fatalf("the server token leaked into the provider %q", provider.Name)
		}
	}
	if _, ok := registry.Lookup("custom1"); !ok {
		t.Fatalf("expected the ordinary custom provider to stay registered")
	}
}

func TestReservedServerCredentialIsNotDiscoveredFromRuntimeConfig(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, nil)
	runtimecfg.SetValue("OPEN_CHAT_API_KEY", runtimecfg.Value{Value: "server-token", Sensitive: true})

	if _, ok := registry.Lookup("open_chat"); ok {
		t.Fatalf("a runtime-config server token must not register a provider")
	}
	if names := registry.Names(); len(names) != len(builtinProviders()) {
		t.Fatalf("expected only the built-in providers, got %v", names)
	}
}

// TestProviderRenderingNeverLeaksCustomSecrets pins the redaction surface used
// by startup logging and admin handlers: a custom provider registered with an
// inline key may be described or marshalled, but the key itself must never show
// up in the rendered output (ci#1208).
func TestProviderRenderingNeverLeaksCustomSecrets(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, []string{"CUSTOM1_API_KEY=custom-one-key"})
	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{{
		Name:             "custom gateway",
		BaseURL:          "https://gateway.internal/v1",
		APIKey:           "inline-secret-value",
		APIKeyEnv:        "CUSTOM_GATEWAY_API_KEY",
		OpenAICompatible: true,
	}})

	rendered := strings.Join(registry.Describe(), "\n")
	if strings.Contains(rendered, "inline-secret-value") || strings.Contains(rendered, "custom-one-key") {
		t.Fatalf("provider description leaked an API key: %s", rendered)
	}
	if !strings.Contains(rendered, "api_key_env=CUSTOM_GATEWAY_API_KEY") {
		t.Fatalf("expected the key variable name to be documented, got %s", rendered)
	}

	providers := registry.All()
	if len(providers) != len(registry.Names()) {
		t.Fatalf("All() returned %d providers, Names() %d", len(providers), len(registry.Names()))
	}
	for i := 1; i < len(providers); i++ {
		if providers[i-1].Name > providers[i].Name {
			t.Fatalf("All() must be sorted by name, got %q before %q", providers[i-1].Name, providers[i].Name)
		}
	}
	for _, provider := range providers {
		if strings.Contains(provider.String(), "inline-secret-value") {
			t.Fatalf("String() leaked the API key of %q", provider.Name)
		}
		encoded, err := json.Marshal(provider)
		if err != nil {
			t.Fatalf("marshalling %q: %v", provider.Name, err)
		}
		if strings.Contains(string(encoded), "inline-secret-value") {
			t.Fatalf("JSON rendering leaked the API key of %q: %s", provider.Name, encoded)
		}
	}
}

func TestEnvDeclarationsCoverBuiltinAndCustomProviders(t *testing.T) {
	resetRuntimeConfig(t)
	registry := newTestRegistry(t, []string{"CUSTOM1_API_KEY=custom-one-key"})
	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{{
		Name:      "gateway",
		APIKeyEnv: "GATEWAY_TOKEN",
		HostEnv:   "GATEWAY_HOST",
	}})

	declarations := registry.EnvDeclarations()
	// Built-in providers must declare their variables so a deployment keeps
	// configuring them exactly as before the provider abstraction (ci#1208).
	for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_API_HOST", "OPENROUTER_API_KEY"} {
		sensitive, ok := declarations[key]
		if !ok {
			t.Fatalf("expected the built-in variable %s to be declared, got %v", key, declarations)
		}
		if !sensitive {
			t.Fatalf("expected %s to be declared sensitive", key)
		}
	}
	// Custom providers registered through the environment and through the
	// open-chat config block must declare their own variables.
	for _, key := range []string{"CUSTOM1_API_KEY", "GATEWAY_TOKEN", "GATEWAY_HOST"} {
		if _, ok := declarations[key]; !ok {
			t.Fatalf("expected the custom variable %s to be declared, got %v", key, declarations)
		}
	}
	// The historic `_HOST_URL` spelling is accepted by the registry, so it must
	// be declarable too.
	if _, ok := declarations["OPENAI_HOST_URL"]; !ok {
		t.Fatalf("expected the OPENAI_HOST_URL alias to be declared, got %v", declarations)
	}
	for key := range declarations {
		if strings.Contains(key, "custom-one-key") {
			t.Fatalf("EnvDeclarations leaked a value: %s", key)
		}
	}
}

func TestRuntimeConfigVersionAdvancesOnMutation(t *testing.T) {
	resetRuntimeConfig(t)

	before := runtimecfg.Version()
	runtimecfg.SetCustomProviders([]runtimecfg.CustomProvider{{Name: "versioned"}})
	if runtimecfg.Version() == before {
		t.Fatalf("expected the runtime config version to advance")
	}
}

// A custom provider registered through `<NAME>_API_KEY` also accepts the older
// `<NAME>_HOST_URL` host variable, and the primary `<NAME>_API_HOST` still wins
// when both are set (ci#1208).
func TestCustomProviderHostURLAlias(t *testing.T) {
	resetRuntimeConfig(t)
	runtimecfg.SetCustomProviders(nil)

	registry := newTestRegistry(t, []string{
		"CUSTOM1_API_KEY=sk-custom1",
		"CUSTOM1_HOST_URL=https://custom1.example/v1/",
	})
	endpoint, err := registry.ResolveEndpoint("custom1", "")
	if err != nil {
		t.Fatalf("unexpected error resolving the endpoint: %v", err)
	}
	if endpoint != "https://custom1.example/v1" {
		t.Fatalf("expected the CUSTOM1_HOST_URL override, got %q", endpoint)
	}

	registry = newTestRegistry(t, []string{
		"CUSTOM1_API_KEY=sk-custom1",
		"CUSTOM1_HOST_URL=https://custom1.example/v1",
		"CUSTOM1_API_HOST=https://custom1-api.example/v1",
	})
	endpoint, err = registry.ResolveEndpoint("custom1", "")
	if err != nil {
		t.Fatalf("unexpected error resolving the endpoint: %v", err)
	}
	if endpoint != "https://custom1-api.example/v1" {
		t.Fatalf("expected CUSTOM1_API_HOST to win over the alias, got %q", endpoint)
	}
}
