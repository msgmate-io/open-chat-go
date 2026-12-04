package providerregistry

import "testing"

func TestRegisterFromEnvDiscoversCustomProviders(t *testing.T) {
	registry := NewRegistry()
	registered, err := registry.RegisterFromEnv([]string{
		"CUSTOM1_API_KEY=secret-one",
		"CUSTOM2_API_HOST=https://custom2.example.com/v1",
		"OPENAI_API_KEY=ignored-builtin",
		"PATH=/usr/bin",
	})
	if err != nil {
		t.Fatalf("RegisterFromEnv: %v", err)
	}
	if len(registered) != 2 {
		t.Fatalf("expected 2 custom providers, got %d: %+v", len(registered), registered)
	}
	if registered[0].Name != "custom1" || registered[1].Name != "custom2" {
		t.Fatalf("unexpected registration order: %v", registry.CustomNames())
	}
	if _, ok := registry.CustomProvider("openai"); ok {
		t.Fatal("builtin providers must not be re-registered from the environment")
	}
}

func TestCustomProviderShadowsBuiltin(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Register(Provider{Name: "OpenAI", Host: "https://proxy.example.com/v1/"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	provider, ok := registry.Lookup("openai")
	if !ok {
		t.Fatal("expected openai to resolve")
	}
	if provider.Source != SourceConfig || provider.Host != "https://proxy.example.com/v1" {
		t.Fatalf("custom definition must win, got %+v", provider)
	}
	if _, ok := Builtin("openai"); !ok {
		t.Fatal("builtin table must stay intact")
	}
}

func TestResolveEndpointPrecedence(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Register(Provider{Name: "custom1", Host: "https://registered.example.com/v1"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	env := map[string]string{}

	endpoint, handled, err := registry.ResolveEndpoint("custom1", "", func(key string) string { return env[key] })
	if err != nil || !handled || endpoint != "https://registered.example.com/v1" {
		t.Fatalf("registered host not used: %q handled=%v err=%v", endpoint, handled, err)
	}

	endpoint, _, err = registry.ResolveEndpoint("custom1", "https://chat.example.com/v1", nil)
	if err != nil || endpoint != "https://chat.example.com/v1" {
		t.Fatalf("configured endpoint must win over registered host: %q err=%v", endpoint, err)
	}

	env["CUSTOM1_API_HOST"] = "https://env.example.com/v1"
	endpoint, _, err = registry.ResolveEndpoint("custom1", "https://chat.example.com/v1", func(key string) string { return env[key] })
	if err != nil || endpoint != "https://env.example.com/v1" {
		t.Fatalf("host env must win over everything: %q err=%v", endpoint, err)
	}

	if _, handled, err = registry.ResolveEndpoint("openai", "", nil); handled || err != nil {
		t.Fatalf("builtin providers must be left to the caller, handled=%v err=%v", handled, err)
	}
}

func TestResolveEndpointRequiresHost(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Register(Provider{Name: "hostless"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	_, handled, err := registry.ResolveEndpoint("hostless", "", func(string) string { return "" })
	if !handled || err == nil {
		t.Fatalf("expected a hard error for a hostless custom provider, handled=%v err=%v", handled, err)
	}
}

func TestRegisterConfigs(t *testing.T) {
	registry := NewRegistry()
	registered, err := registry.RegisterConfigs(map[string]Config{
		"custom1": {Host: "https://c1.example.com/v1", DefaultModel: "m1"},
	})
	if err != nil {
		t.Fatalf("RegisterConfigs: %v", err)
	}
	if len(registered) != 1 || registered[0].Source != SourceConfig {
		t.Fatalf("unexpected registrations: %+v", registered)
	}
	if env, ok := registry.APIKeyEnvOf("custom1"); !ok || env != "CUSTOM1_API_KEY" {
		t.Fatalf("expected CUSTOM1_API_KEY, got %q (%v)", env, ok)
	}
	if desc, ok := registry.DescribeEnvKey("custom1_api_key"); !ok || desc == "" {
		t.Fatalf("expected a description for the custom provider env var, got %q", desc)
	}
}

func TestCustomProviderAliases(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Register(Provider{Name: "my-gateway", Host: "https://gw.example.com/v1", Aliases: []string{"openai", "Custom1"}}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, alias := range []string{"openai", "custom1", "CUSTOM1"} {
		if provider, ok := registry.Lookup(alias); !ok || provider.Name != "my-gateway" {
			t.Fatalf("alias %q did not resolve to the custom provider: %+v (%v)", alias, provider, ok)
		}
	}
	// An explicit registration always wins over an alias of another provider.
	if _, err := registry.Register(Provider{Name: "custom1", Host: "https://c1.example.com/v1"}); err != nil {
		t.Fatalf("Register custom1: %v", err)
	}
	if provider, ok := registry.Lookup("custom1"); !ok || provider.Name != "custom1" {
		t.Fatalf("canonical registration must win over an alias, got %+v (%v)", provider, ok)
	}
	if provider, ok := registry.Lookup("openai"); !ok || provider.Name != "my-gateway" {
		t.Fatalf("unrelated alias lost: %+v (%v)", provider, ok)
	}
	// Removing a provider drops its aliases.
	if !registry.Unregister("my-gateway") {
		t.Fatalf("expected the provider to be removed")
	}
	if _, ok := registry.CustomProvider("openai"); ok {
		t.Fatalf("aliases must not survive Unregister")
	}
}

func TestEnsureRegistrationsConfigWinsOverEnv(t *testing.T) {
	registry := NewRegistry()
	declared, err := registry.EnsureRegistrations(
		map[string]Config{
			"custom1": {Host: "https://config.example.com/v1", APIKeyEnv: "CUSTOM1_TOKEN", DefaultModel: "cfg-model"},
			"custom2": {Host: "https://config2.example.com/v1"},
		},
		[]string{
			"CUSTOM1_API_KEY=from-env",
			"CUSTOM1_API_HOST=https://env.example.com/v1",
			"CUSTOM2_API_KEY=env2",
			"CUSTOM3_API_KEY=env3",
		},
	)
	if err != nil {
		t.Fatalf("EnsureRegistrations: %v", err)
	}
	if len(declared) != 2 {
		t.Fatalf("expected both declarations, got %+v", declared)
	}
	if provider, ok := registry.Lookup("custom1"); !ok || provider.Host != "https://config.example.com/v1" {
		t.Fatalf("config host must win over the env host: %+v (%v)", provider, ok)
	}
	if env, ok := registry.APIKeyEnvOf("custom1"); !ok || env != "CUSTOM1_TOKEN" {
		t.Fatalf("declared api_key_env lost: %q (%v)", env, ok)
	}
	if provider, ok := registry.Lookup("custom3"); !ok || provider.Source != SourceEnv {
		t.Fatalf("env-only provider must still be discovered: %+v (%v)", provider, ok)
	}
	if names := registry.CustomNames(); len(names) != 3 {
		t.Fatalf("expected custom1, custom2, custom3, got %v", names)
	}
	// Reloading the same declarations is idempotent.
	if _, err := registry.EnsureRegistrations(map[string]Config{"custom1": {Host: "https://config.example.com/v1"}}, nil); err != nil {
		t.Fatalf("second EnsureRegistrations: %v", err)
	}
	if names := registry.CustomNames(); len(names) != 3 {
		t.Fatalf("reload must not duplicate registrations, got %v", names)
	}
}

func TestRegisterRejectsInvalidAlias(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Register(Provider{Name: "custom1", Host: "https://c1.example.com/v1", Aliases: []string{"bad alias!"}}); err == nil {
		t.Fatalf("expected an invalid alias to be rejected")
	}
}

func TestConfigEnvUpdates(t *testing.T) {
	updates, err := (Config{Host: "https://c1.example.com/v1/"}).EnvUpdates("custom1", "secret")
	if err != nil {
		t.Fatalf("EnvUpdates: %v", err)
	}
	if updates["CUSTOM1_API_HOST"] != "https://c1.example.com/v1" || updates["CUSTOM1_API_KEY"] != "secret" {
		t.Fatalf("unexpected env updates: %v", updates)
	}
}

func TestAPIKeyIsReadLazilyFromEnv(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Register(Provider{Name: "custom1"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	env := map[string]string{"CUSTOM1_API_KEY": "secret"}
	if key := registry.APIKey("custom1", func(k string) string { return env[k] }); key != "secret" {
		t.Fatalf("expected the lazily resolved key, got %q", key)
	}
	if key := registry.APIKey("unknown", nil); key != "" {
		t.Fatalf("unknown providers must not resolve a key, got %q", key)
	}
}

func TestValidateNameAndHost(t *testing.T) {
	for _, name := range []string{"custom1", "my-provider_x", "a1"} {
		if _, err := CanonicalName(name); err != nil {
			t.Fatalf("%q should be valid: %v", name, err)
		}
	}
	for _, name := range []string{"", "1custom", "-custom", "custom.provider", "custom provider"} {
		if _, err := CanonicalName(name); err == nil {
			t.Fatalf("%q should be rejected", name)
		}
	}
	for _, host := range []string{"https://example.com/v1", "http://localhost:8080"} {
		if _, err := NormalizeHost(host); err != nil {
			t.Fatalf("%q should be valid: %v", host, err)
		}
	}
	for _, host := range []string{"example.com/v1", "ftp://example.com", "https://"} {
		if _, err := NormalizeHost(host); err == nil {
			t.Fatalf("%q should be rejected", host)
		}
	}
	if host, err := NormalizeHost("  "); err != nil || host != "" {
		t.Fatalf("empty host must stay empty: %q err=%v", host, err)
	}
}

func TestBuiltinsKeepHistoricalEnvContract(t *testing.T) {
	cases := map[string]string{
		"openai":          "OPENAI_API_KEY",
		"anthropic":       "ANTHROPIC_API_KEY",
		"litellm":         "LITELLM_API_KEY",
		"openrouter":      "OPENROUTER_API_KEY",
		"deepinfra":       "DEEPINFRA_API_KEY",
		"groq":            "GROQ_API_KEY",
		"ionos":           "IONOS_API_KEY",
		"msgmate_cluster": "MSGMATE_CLUSTER_API_KEY",
	}
	for name, want := range cases {
		got, ok := BuiltinAPIKeyEnv(name)
		if !ok || got != want {
			t.Fatalf("%s: expected %s, got %q", name, want, got)
		}
	}
	if !IsBuiltin("OpenAI") {
		t.Fatal("builtin lookup must be case insensitive")
	}
}
