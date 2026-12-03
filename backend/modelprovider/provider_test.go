package modelprovider

import (
	"os"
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
