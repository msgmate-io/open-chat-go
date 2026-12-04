package modelprovider

import (
	"errors"
	"os"
	"strings"
	"testing"

	"backend/runtimecfg"
)

func resetState(t *testing.T) {
	t.Helper()
	Reset()
	runtimecfg.SetAll(map[string]runtimecfg.Value{})
	t.Cleanup(func() {
		Reset()
		runtimecfg.SetAll(map[string]runtimecfg.Value{})
	})
}

func TestBuiltinProvidersExposeKeyAndHostEnv(t *testing.T) {
	resetState(t)

	cases := []struct {
		name     string
		apiKey   string
		apiHost  string
		defaultH string
	}{
		{name: "openai", apiKey: "OPENAI_API_KEY"},
		{name: "anthropic", apiKey: "ANTHROPIC_API_KEY", apiHost: "ANTHROPIC_API_HOST", defaultH: "https://api.anthropic.com/v1"},
		{name: "deepinfra", apiKey: "DEEPINFRA_API_KEY"},
		{name: "groq", apiKey: "GROQ_API_KEY"},
		{name: "litellm", apiKey: "LITELLM_API_KEY", apiHost: "LITELLM_API_HOST"},
		{name: "msgmate_cluster", apiKey: "MSGMATE_CLUSTER_API_KEY", apiHost: "MSGMATE_CLUSTER_HOST"},
		{name: "openrouter", apiKey: "OPENROUTER_API_KEY", apiHost: "OPENROUTER_API_HOST", defaultH: "https://openrouter.ai/api/v1/"},
		{name: "ionos", apiKey: "IONOS_API_KEY", defaultH: "https://openai.inference.de-txl.ionos.com/v1/"},
	}

	for _, tc := range cases {
		provider, ok := Lookup(tc.name)
		if !ok {
			t.Fatalf("builtin provider %q not registered", tc.name)
		}
		if provider.Custom {
			t.Fatalf("builtin provider %q reported as custom", tc.name)
		}
		if provider.APIKeyEnv != tc.apiKey {
			t.Fatalf("%s APIKeyEnv = %q, want %q", tc.name, provider.APIKeyEnv, tc.apiKey)
		}
		if provider.APIHostEnv != tc.apiHost {
			t.Fatalf("%s APIHostEnv = %q, want %q", tc.name, provider.APIHostEnv, tc.apiHost)
		}
		if provider.DefaultHost != tc.defaultH {
			t.Fatalf("%s DefaultHost = %q, want %q", tc.name, provider.DefaultHost, tc.defaultH)
		}
		if env, ok := APIKeyEnv(tc.name); !ok || env != tc.apiKey {
			t.Fatalf("APIKeyEnv(%s) = %q, %v", tc.name, env, ok)
		}
	}
}

func TestAPIKeyEnvForUnknownBackendIsUnmanaged(t *testing.T) {
	resetState(t)
	if env, ok := APIKeyEnv("mystery"); ok || env != "" {
		t.Fatalf("APIKeyEnv(mystery) = %q, %v, want unmapped", env, ok)
	}
}

func TestCustomProviderFromEnvIsDiscovered(t *testing.T) {
	resetState(t)
	t.Setenv("CUSTOM1_API_KEY", "sk-custom-1")
	t.Setenv("CUSTOM1_API_HOST", "https://custom1.example.com/v1")

	provider, ok := Lookup("custom1")
	if !ok {
		t.Fatal("custom1 provider was not discovered from env")
	}
	if !provider.Custom {
		t.Fatal("custom1 must be marked custom")
	}
	if provider.APIKeyEnv != "CUSTOM1_API_KEY" {
		t.Fatalf("APIKeyEnv = %q", provider.APIKeyEnv)
	}
	if provider.APIHostEnv != "CUSTOM1_API_HOST" {
		t.Fatalf("APIHostEnv = %q", provider.APIHostEnv)
	}
	if env, ok := APIKeyEnv("CUSTOM1"); !ok || env != "CUSTOM1_API_KEY" {
		t.Fatalf("APIKeyEnv(CUSTOM1) = %q, %v", env, ok)
	}

	endpoint, err := ResolveEndpoint("custom1", "")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if endpoint != "https://custom1.example.com/v1" {
		t.Fatalf("endpoint = %q", endpoint)
	}
}

func TestCustomProviderHostURLAlias(t *testing.T) {
	resetState(t)
	t.Setenv("CUSTOM2_HOST_URL", "https://custom2.example.com/v1/")

	endpoint, err := ResolveChatEndpoint("custom2", "")
	if err != nil {
		t.Fatalf("ResolveChatEndpoint: %v", err)
	}
	if endpoint != "https://custom2.example.com/v1" {
		t.Fatalf("endpoint = %q", endpoint)
	}
}

func TestCustomProviderPrefersAPIHostOverHostURLAlias(t *testing.T) {
	resetState(t)
	t.Setenv("CUSTOM3_HOST_URL", "https://alias.example.com/v1")
	t.Setenv("CUSTOM3_API_HOST", "https://canonical.example.com/v1")

	provider, ok := Lookup("custom3")
	if !ok {
		t.Fatal("custom3 not discovered")
	}
	if provider.APIHostEnv != "CUSTOM3_API_HOST" {
		t.Fatalf("APIHostEnv = %q, want CUSTOM3_API_HOST", provider.APIHostEnv)
	}
}

func TestEnvVarNeverShadowsBuiltinProvider(t *testing.T) {
	resetState(t)
	// A stray host variable for a built-in provider must not register a
	// custom "openai" provider nor change the built-in defaults.
	t.Setenv("OPENAI_API_HOST", "https://proxy.example.com/v1")

	provider, ok := Lookup("openai")
	if !ok || provider.Custom {
		t.Fatalf("openai = %+v, custom=%v", provider, provider.Custom)
	}
	if provider.APIHostEnv != "" {
		t.Fatalf("builtin openai gained an APIHostEnv: %q", provider.APIHostEnv)
	}
	for _, custom := range CustomProviders() {
		if custom.Name == "openai" {
			t.Fatal("openai must never be a custom provider")
		}
	}
}

func TestNamespacedEnvKeysAreIgnored(t *testing.T) {
	resetState(t)
	t.Setenv("OCI_SOMETHING_API_KEY", "value")
	t.Setenv("OPEN_CHAT_SEAL_KEY", "value")

	if _, ok := Lookup("oci_something"); ok {
		t.Fatal("OCI_ namespaced keys must not register providers")
	}
	if _, ok := Lookup("open_chat_seal"); ok {
		t.Fatal("OPEN_CHAT_ namespaced keys must not register providers")
	}
}

func TestRegisterCustomProviderWithFixedHost(t *testing.T) {
	resetState(t)
	if err := Register(Provider{Name: "Acme", DefaultHost: "https://acme.example.com/v1", RequireHost: true}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	provider, ok := Lookup("acme")
	if !ok || !provider.Custom {
		t.Fatalf("acme = %+v, ok=%v", provider, ok)
	}
	if provider.APIKeyEnv != "ACME_API_KEY" || provider.APIHostEnv != "ACME_API_HOST" {
		t.Fatalf("derived env names = %q / %q", provider.APIKeyEnv, provider.APIHostEnv)
	}

	endpoint, err := ResolveEndpoint("acme", "https://ignored.example.com")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if endpoint != "https://acme.example.com/v1" {
		t.Fatalf("endpoint = %q", endpoint)
	}
}

func TestRegisterCustomProviderOverridesEnvDerivedProvider(t *testing.T) {
	resetState(t)
	t.Setenv("ACME_API_HOST", "https://env.example.com/v1")
	if err := Register(Provider{Name: "acme", DefaultHost: "https://registered.example.com/v1", RequireHost: true}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	endpoint, err := ResolveEndpoint("acme", "")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	// An explicitly registered provider keeps its fixed host even when an env
	// host is present, unless it declares that env host itself.
	if endpoint != "https://registered.example.com/v1" {
		t.Fatalf("endpoint = %q", endpoint)
	}
}

func TestRegisterRequiresName(t *testing.T) {
	resetState(t)
	if err := Register(Provider{APIKeyEnv: "X_API_KEY"}); err == nil {
		t.Fatal("expected an error for a provider without a name")
	}
}

func TestRuntimeSettingsOverrideProcessEnv(t *testing.T) {
	resetState(t)
	runtimecfg.SetAll(map[string]runtimecfg.Value{
		"CUSTOM4_API_KEY":  {Value: "from-runtime", Sensitive: true},
		"CUSTOM4_API_HOST": {Value: "https://runtime.example.com/v1"},
	})

	provider, ok := Lookup("custom4")
	if !ok {
		t.Fatal("custom4 was not discovered from the runtime settings store")
	}
	endpoint, err := ResolveEndpoint("custom4", "")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if endpoint != "https://runtime.example.com/v1" {
		t.Fatalf("endpoint = %q", endpoint)
	}
	if provider.APIKeyEnv != "CUSTOM4_API_KEY" {
		t.Fatalf("APIKeyEnv = %q", provider.APIKeyEnv)
	}
}

func TestRequireHostProvidersFailWithoutHost(t *testing.T) {
	resetState(t)
	if _, err := ResolveEndpoint("litellm", ""); err == nil {
		t.Fatal("litellm must require a host")
	}
	if _, err := ResolveEndpoint("msgmate_cluster", "  "); err == nil {
		t.Fatal("msgmate_cluster must require a host")
	}
	if _, err := ResolveEndpoint("custom_unknown", ""); err != nil {
		t.Fatalf("unknown providers must pass through: %v", err)
	}
}

func TestPublicDefaultsAndTrailingSlashNormalization(t *testing.T) {
	resetState(t)

	openrouter, err := ResolveChatEndpoint("openrouter", "")
	if err != nil {
		t.Fatalf("ResolveChatEndpoint: %v", err)
	}
	if openrouter != "https://openrouter.ai/api/v1" {
		t.Fatalf("openrouter = %q", openrouter)
	}

	t.Setenv("OPENROUTER_API_HOST", "https://eu.openrouter.ai/api/v1")
	openrouter, err = ResolveChatEndpoint("openrouter", "")
	if err != nil {
		t.Fatalf("ResolveChatEndpoint: %v", err)
	}
	if openrouter != "https://eu.openrouter.ai/api/v1" {
		t.Fatalf("openrouter env override = %q", openrouter)
	}

	ionos, err := ResolveChatEndpoint("ionos", "")
	if err != nil {
		t.Fatalf("ResolveChatEndpoint: %v", err)
	}
	if ionos != "https://openai.inference.de-txl.ionos.com/v1" {
		t.Fatalf("ionos = %q", ionos)
	}

	anthropic, err := ResolveChatEndpoint("anthropic", "")
	if err != nil {
		t.Fatalf("ResolveChatEndpoint: %v", err)
	}
	if anthropic != "https://api.anthropic.com/v1" {
		t.Fatalf("anthropic = %q", anthropic)
	}

	fallback, err := ResolveChatEndpoint("openai", "")
	if err != nil {
		t.Fatalf("ResolveChatEndpoint: %v", err)
	}
	if fallback != DefaultChatFallbackHost {
		t.Fatalf("openai fallback = %q", fallback)
	}
}

func TestEnvDeclarationsCoverCustomProviders(t *testing.T) {
	resetState(t)
	t.Setenv("CUSTOM5_API_KEY", "sk-custom-5")
	t.Setenv("CUSTOM5_API_HOST", "https://custom5.example.com/v1")

	declared := map[string]EnvVar{}
	for _, decl := range EnvDeclarations() {
		declared[decl.Key] = decl
	}
	if !declared["CUSTOM5_API_KEY"].Sensitive {
		t.Fatal("custom provider API keys must be marked sensitive")
	}
	if _, ok := declared["CUSTOM5_API_HOST"]; !ok {
		t.Fatal("custom provider host must be declared")
	}
	if desc := EnvDescription("CUSTOM5_API_KEY"); desc == "" {
		t.Fatal("expected a description for CUSTOM5_API_KEY")
	}
	if desc := EnvDescription("GROQ_API_KEY"); desc == "" {
		t.Fatal("expected a description for GROQ_API_KEY")
	}
	if desc := EnvDescription("UNRELATED"); desc != "" {
		t.Fatalf("unexpected description %q", desc)
	}
}

func TestCustomProviderEnvWithEmptyValueIsIgnored(t *testing.T) {
	resetState(t)
	if err := os.Setenv("CUSTOM6_API_KEY", ""); err != nil {
		t.Fatalf("Setenv: %v", err)
	}
	defer os.Unsetenv("CUSTOM6_API_KEY")

	if _, ok := Lookup("custom6"); ok {
		t.Fatal("empty env values must not register a provider")
	}
}

func TestListIncludesBuiltinsAndCustoms(t *testing.T) {
	resetState(t)
	t.Setenv("CUSTOM7_API_KEY", "sk-custom-7")

	names := map[string]bool{}
	for _, provider := range List() {
		names[provider.Name] = true
	}
	if !names["openai"] || !names["custom7"] {
		t.Fatalf("List missing providers: %v", names)
	}
	customs := CustomProviders()
	if len(customs) != 1 || customs[0].Name != "custom7" {
		t.Fatalf("CustomProviders = %+v", customs)
	}
}

func TestCustomProviderSpecNormalize(t *testing.T) {
	t.Run("derives prefix env names", func(t *testing.T) {
		got, err := CustomProviderSpec{Name: "Custom-1", Host: " https://custom1.example.com/v1 "}.Normalize()
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if got.Name != "custom_1" {
			t.Fatalf("expected normalized name custom_1, got %q", got.Name)
		}
		if got.Host != "https://custom1.example.com/v1" {
			t.Fatalf("expected trimmed host, got %q", got.Host)
		}
		if got.APIKeyEnv != "CUSTOM_1_API_KEY" || got.APIHostEnv != "CUSTOM_1_API_HOST" {
			t.Fatalf("expected derived env names, got %+v", got)
		}
	})

	t.Run("keeps explicit env names", func(t *testing.T) {
		got, err := CustomProviderSpec{Name: "gw", APIKeyEnv: " gw_token ", APIHostEnv: "gw_host"}.Normalize()
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if got.APIKeyEnv != "GW_TOKEN" || got.APIHostEnv != "GW_HOST" {
			t.Fatalf("expected upper-cased explicit env names, got %+v", got)
		}
	})

	t.Run("rejects an empty name", func(t *testing.T) {
		if _, err := (CustomProviderSpec{Name: "  "}).Normalize(); err == nil {
			t.Fatal("expected an empty provider name to be rejected")
		}
	})
}

func TestSpecsEnvUpdatesEmitsHostOnly(t *testing.T) {
	updates, err := SpecsEnvUpdates(
		CustomProviderSpec{Name: "custom1", Host: "https://custom1.example.com/v1", APIKeyEnv: "CUSTOM1_TOKEN"},
		CustomProviderSpec{Name: "custom2"},
	)
	if err != nil {
		t.Fatalf("SpecsEnvUpdates: %v", err)
	}
	if got := updates["CUSTOM1_API_HOST"]; got != "https://custom1.example.com/v1" {
		t.Fatalf("expected the derived host env var, got %q", got)
	}
	if _, ok := updates["CUSTOM1_TOKEN"]; ok {
		t.Fatal("expected no api key env var to be emitted")
	}
	if _, ok := updates["CUSTOM2_API_HOST"]; ok {
		t.Fatal("expected a spec without a host to emit nothing")
	}
}

func TestRegisterSpecsPinsHostAndResolvesFirst(t *testing.T) {
	resetState(t)
	t.Setenv("ACME_API_HOST", "https://env.example.com/v1")

	registered, err := RegisterSpecs(CustomProviderSpec{
		Name: "Acme",
		Host: "https://acme.example.com/v1",
	})
	if err != nil {
		t.Fatalf("RegisterSpecs: %v", err)
	}
	if len(registered) != 1 || registered[0].Name != "acme" || !registered[0].Custom {
		t.Fatalf("expected one registered custom provider named acme, got %+v", registered)
	}
	if _, ok := Lookup("ACME"); !ok {
		t.Fatal("expected the registered spec to be resolvable")
	}
	host, err := ResolveEndpoint("acme", "")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	if host != "https://acme.example.com/v1" {
		t.Fatalf("expected the registered host to win over the env var, got %q", host)
	}
}

func TestRegisterSpecsIsAllOrNothing(t *testing.T) {
	resetState(t)

	if _, err := RegisterSpecs(
		CustomProviderSpec{Name: "good", Host: "https://good.example.com/v1"},
		CustomProviderSpec{Name: "  "},
	); err == nil {
		t.Fatal("expected an invalid spec to fail the registration")
	}
	if _, ok := Lookup("good"); ok {
		t.Fatal("expected a failed batch to register nothing")
	}
}

func TestConfigProviderEntrySpec(t *testing.T) {
	t.Run("host wins over the host_url alias", func(t *testing.T) {
		spec, err := ConfigProviderEntry{
			Host:    "https://primary.example.com/v1",
			HostURL: "https://alias.example.com/v1",
		}.Spec("Custom-1")
		if err != nil {
			t.Fatalf("Spec: %v", err)
		}
		if spec.Name != "custom_1" || spec.Host != "https://primary.example.com/v1" {
			t.Fatalf("unexpected spec: %+v", spec)
		}
	})

	t.Run("alias is used when host is empty", func(t *testing.T) {
		spec, err := ConfigProviderEntry{HostURL: " https://alias.example.com/v1 "}.Spec("gw")
		if err != nil {
			t.Fatalf("Spec: %v", err)
		}
		if spec.Host != "https://alias.example.com/v1" {
			t.Fatalf("expected the host_url alias to be used, got %q", spec.Host)
		}
	})

	t.Run("rejects an empty name", func(t *testing.T) {
		if _, err := (ConfigProviderEntry{}).Spec("  "); err == nil {
			t.Fatal("expected an empty config key to be rejected")
		}
	})
}

func TestConfigProvidersSpecsIsDeterministic(t *testing.T) {
	specs, err := ConfigProvidersSpecs(map[string]ConfigProviderEntry{
		"custom2": {Host: "https://custom2.example.com/v1"},
		"custom1": {Host: "https://custom1.example.com/v1"},
	})
	if err != nil {
		t.Fatalf("ConfigProvidersSpecs: %v", err)
	}
	if len(specs) != 2 || specs[0].Name != "custom1" || specs[1].Name != "custom2" {
		t.Fatalf("expected sorted specs, got %+v", specs)
	}
	if _, err := ConfigProvidersSpecs(map[string]ConfigProviderEntry{"": {}}); err == nil {
		t.Fatal("expected an invalid entry to be reported")
	}
}

func TestConfigProviderEnvUpdates(t *testing.T) {
	resolve := func(ref string) (string, error) {
		if ref == "unresolvable" {
			return "", errors.New("sealed reference not found")
		}
		return "resolved-" + ref, nil
	}

	t.Run("flattens hosts and resolves literal keys", func(t *testing.T) {
		updates, err := ConfigProviderEnvUpdates(map[string]ConfigProviderEntry{
			"custom-1": {Host: " https://custom1.example.com/v1 ", APIKey: "literal"},
			"custom2":  {HostURL: "https://custom2.example.com/v1", APIKeyEnv: "custom2_token"},
		}, resolve)
		if err != nil {
			t.Fatalf("ConfigProviderEnvUpdates: %v", err)
		}
		if updates["CUSTOM_1_API_HOST"] != "https://custom1.example.com/v1" {
			t.Fatalf("expected the normalized host env var, got %#v", updates)
		}
		if updates["CUSTOM_1_API_KEY"] != "resolved-literal" {
			t.Fatalf("expected the resolved key, got %#v", updates)
		}
		if updates["CUSTOM2_API_HOST"] != "https://custom2.example.com/v1" {
			t.Fatalf("expected the host_url alias to flatten, got %#v", updates)
		}
		if _, ok := updates["CUSTOM2_TOKEN"]; ok {
			t.Fatalf("expected api_key_env to write nothing, got %#v", updates)
		}
	})

	t.Run("reports an unresolvable key with the config path", func(t *testing.T) {
		_, err := ConfigProviderEnvUpdates(map[string]ConfigProviderEntry{
			"custom1": {APIKey: "unresolvable"},
		}, resolve)
		if err == nil {
			t.Fatal("expected the resolver error to surface")
		}
		if !strings.Contains(err.Error(), "providers.custom1.api_key") {
			t.Fatalf("expected the error to name the entry, got %v", err)
		}
	})

	t.Run("requires a resolver for literal keys only", func(t *testing.T) {
		if _, err := ConfigProviderEnvUpdates(map[string]ConfigProviderEntry{
			"custom1": {APIKey: "literal"},
		}, nil); err == nil {
			t.Fatal("expected a missing resolver to be reported")
		}
		if _, err := ConfigProviderEnvUpdates(map[string]ConfigProviderEntry{
			"custom1": {Host: "https://custom1.example.com/v1"},
		}, nil); err != nil {
			t.Fatalf("expected a key-less entry to need no resolver, got %v", err)
		}
	})

	t.Run("empty section is a no-op", func(t *testing.T) {
		updates, err := ConfigProviderEnvUpdates(nil, resolve)
		if err != nil || updates != nil {
			t.Fatalf("expected (nil, nil), got (%#v, %v)", updates, err)
		}
	})

	t.Run("rejects an empty provider key", func(t *testing.T) {
		if _, err := ConfigProviderEnvUpdates(map[string]ConfigProviderEntry{"  ": {}}, resolve); err == nil {
			t.Fatal("expected an empty config key to be rejected")
		}
	})
}
