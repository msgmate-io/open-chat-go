package providerregistry

import (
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

// A second key registered as an ordinary env-discovered provider is the
// documented budget fallback of its primary (ci#1288).
func TestBudgetFallbackBackendFromEnvironment(t *testing.T) {
	resetRuntimeConfig(t)
	runtimecfg.SetCustomProviders(nil)

	registry := newTestRegistry(t, []string{"OPENROUTER_FALLBACK_API_KEY=sk-fallback"})
	fallback, ok := registry.BudgetFallbackBackend("openrouter")
	if !ok || fallback != "openrouter_fallback" {
		t.Fatalf("expected openrouter_fallback to be the budget fallback, got %q (found=%v)", fallback, ok)
	}
	if got := registry.APIKey(fallback); got != "sk-fallback" {
		t.Fatalf("expected the fallback key to resolve from the environment")
	}

	// The fallback is itself a plain provider, but it has no fallback of its
	// own: no chains, so routing can never loop.
	if nested, ok := registry.BudgetFallbackBackend("openrouter_fallback"); ok {
		t.Fatalf("a fallback provider must not chain to %q", nested)
	}
}

// Without a second key there is no fallback, and the caller keeps the primary.
func TestBudgetFallbackBackendAbsent(t *testing.T) {
	resetRuntimeConfig(t)
	runtimecfg.SetCustomProviders(nil)

	registry := newTestRegistry(t, nil)
	if fallback, ok := registry.BudgetFallbackBackend("openrouter"); ok {
		t.Fatalf("expected no budget fallback, got %q", fallback)
	}
	if _, ok := registry.BudgetFallbackBackend(""); ok {
		t.Fatal("expected no budget fallback for an empty provider name")
	}
}

// The fallback reuses the primary endpoint (a second key for the same host)
// unless it configures its own host.
func TestFallbackEndpointReusesPrimaryHost(t *testing.T) {
	resetRuntimeConfig(t)
	runtimecfg.SetCustomProviders(nil)

	registry := newTestRegistry(t, []string{"CUSTOM1_FALLBACK_API_KEY=sk-fallback"})
	endpoint, err := registry.FallbackEndpoint("custom1", "custom1_fallback", "https://custom1.example/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://custom1.example/v1" {
		t.Fatalf("expected the primary endpoint to be reused, got %q", endpoint)
	}

	registry = newTestRegistry(t, []string{
		"CUSTOM1_FALLBACK_API_KEY=sk-fallback",
		"CUSTOM1_FALLBACK_API_HOST=https://fallback.example/v1",
	})
	endpoint, err = registry.FallbackEndpoint("custom1", "custom1_fallback", "https://custom1.example/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if endpoint != "https://fallback.example/v1" {
		t.Fatalf("expected the fallback host override to win, got %q", endpoint)
	}
}
