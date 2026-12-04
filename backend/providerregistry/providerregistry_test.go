package providerregistry

import (
	"strings"
	"testing"
)

func withEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestNormalizeAndEnvName(t *testing.T) {
	cases := map[string]string{
		"Custom-1":   "custom_1",
		" custom 2 ": "custom_2",
		"Foo.Bar":    "foo_bar",
		"openai":     "openai",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Fatalf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := EnvName("Custom-1", "api_key"); got != "CUSTOM_1_API_KEY" {
		t.Fatalf("EnvName = %q", got)
	}
}

func TestNewRegistersBuiltins(t *testing.T) {
	r := New()
	for _, name := range []string{"openai", "openrouter", "ionos", "anthropic", "litellm", "msgmate_cluster"} {
		p, ok := r.Lookup(name)
		if !ok {
			t.Fatalf("builtin %s not registered", name)
		}
		if p.Custom {
			t.Fatalf("builtin %s reported as custom", name)
		}
	}
	if got := r.CustomNames(); len(got) != 0 {
		t.Fatalf("fresh registry has custom providers: %v", got)
	}
}

func TestRegisterCustomProviderWinsFirst(t *testing.T) {
	r := New()
	if err := r.Register(Config{Name: "Custom1", Endpoint: "https://custom1.example/v1/"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	p, ok := r.Custom("custom1")
	if !ok {
		t.Fatal("custom provider not found via Custom()")
	}
	if p.APIStyle != StyleOpenAI {
		t.Fatalf("default style = %q", p.APIStyle)
	}
	if names := r.CustomNames(); len(names) != 1 || names[0] != "custom1" {
		t.Fatalf("CustomNames = %v", names)
	}

	endpoint, err := r.ResolveEndpoint("custom1", "")
	if err != nil {
		t.Fatalf("resolve endpoint: %v", err)
	}
	if endpoint != "https://custom1.example/v1" {
		t.Fatalf("endpoint = %q", endpoint)
	}
}

func TestRegisterRejectsInvalidStyle(t *testing.T) {
	r := New()
	if err := r.Register(Config{Name: "x", APIStyle: "grpc"}); err == nil {
		t.Fatal("expected error for unsupported api style")
	}
	if err := r.Register(Config{Name: "  "}); err == nil {
		t.Fatal("expected error for missing name")
	}
}

func TestResolveEndpointPrecedence(t *testing.T) {
	r := New()
	if err := r.ApplyConfig([]Config{{
		Name:        "custom2",
		Endpoint:    "https://config.example/v1",
		EndpointEnv: []string{"CUSTOM2_DEFAULT_HOST"},
	}}); err != nil {
		t.Fatalf("apply config: %v", err)
	}

	// provider default/config endpoint
	got, err := r.ResolveEndpoint("custom2", "")
	if err != nil || got != "https://config.example/v1" {
		t.Fatalf("config endpoint = %q, %v", got, err)
	}

	// explicit env override from EndpointEnv
	withEnv(t, map[string]string{"CUSTOM2_DEFAULT_HOST": "https://env.example/v1"})
	got, _ = r.ResolveEndpoint("custom2", "")
	if got != "https://env.example/v1" {
		t.Fatalf("endpoint env = %q", got)
	}

	// generated per-name override wins over EndpointEnv
	withEnv(t, map[string]string{"CUSTOM2_API_URL": "https://api-url.example/v1/"})
	got, _ = r.ResolveEndpoint("custom2", "")
	if got != "https://api-url.example/v1" {
		t.Fatalf("per-name endpoint = %q", got)
	}

	// chat-config endpoint wins over the provider default but never over env
	got, _ = r.ResolveEndpoint("custom2", "https://chat.example/v1")
	if got != "https://api-url.example/v1" {
		t.Fatalf("env must win over chat config, got %q", got)
	}

	fresh := New()
	if err := fresh.Register(Config{Name: "custom3", Endpoint: "https://default.example/v1"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	got, _ = fresh.ResolveEndpoint("custom3", "https://chat.example/v1")
	if got != "https://chat.example/v1" {
		t.Fatalf("chat config endpoint = %q", got)
	}
}

func TestResolveEndpointRequireEndpoint(t *testing.T) {
	r := New()
	if err := r.Register(Config{Name: "strict", RequireEndpoint: true}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := r.ResolveEndpoint("strict", ""); err == nil {
		t.Fatal("expected error for missing endpoint")
	}
	// unknown providers fall through untouched
	if got, err := r.ResolveEndpoint("nope", ""); err != nil || got != "" {
		t.Fatalf("unknown provider = %q, %v", got, err)
	}
}

func TestResolveAPIKey(t *testing.T) {
	r := New()
	if err := r.Register(Config{Name: "keyed", APIKey: "literal-key", APIKeyEnv: []string{"SHARED_KEY"}}); err != nil {
		t.Fatalf("register: %v", err)
	}

	if got := r.ResolveAPIKey("keyed", ""); got != "literal-key" {
		t.Fatalf("literal key = %q", got)
	}
	withEnv(t, map[string]string{"SHARED_KEY": "from-shared"})
	if got := r.ResolveAPIKey("keyed", ""); got != "from-shared" {
		t.Fatalf("shared key = %q", got)
	}
	withEnv(t, map[string]string{"KEYED_API_KEY": "per-name"})
	if got := r.ResolveAPIKey("keyed", "configured"); got != "per-name" {
		t.Fatalf("per-name key = %q", got)
	}
}

func TestProviderStringRedactsKey(t *testing.T) {
	p := Provider{Name: "x", APIKey: "super-secret"}
	if s := p.String(); strings.Contains(s, "super-secret") {
		t.Fatalf("String() leaked the api key: %s", s)
	}
}

func TestLoadEnvDiscoversCustomProviders(t *testing.T) {
	SetEnviron([]string{
		"CUSTOM1_API_KEY=c1-secret",
		"CUSTOM1_API_URL=https://custom1.example/v1/",
		"CUSTOM2_API_KEY=c2-secret",
		"HOPST=nope",
		"OPENAI_API_KEY=builtin-secret",
		"UNRELATED=value",
	})
	t.Cleanup(func() { SetEnviron(nil) })

	r := New()
	if err := r.LoadEnv(); err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}

	p, ok := r.Custom("custom1")
	if !ok {
		t.Fatal("custom1 not discovered")
	}
	if p.APIStyle != StyleOpenAI {
		t.Fatalf("style = %q", p.APIStyle)
	}

	// the discovered endpoint is kept as the provider default
	endpoint, err := p.ResolveEndpoint("")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if endpoint != "https://custom1.example/v1" {
		t.Fatalf("custom1 endpoint = %q", endpoint)
	}

	if _, ok := r.Custom("openai"); ok {
		t.Fatal("builtin openai must not be re-registered as custom")
	}
	if _, ok := r.Custom("unrelated"); ok {
		t.Fatal("unrelated env var must not register a provider")
	}
	names := r.CustomNames()
	if len(names) != 2 || names[0] != "custom1" || names[1] != "custom2" {
		t.Fatalf("CustomNames = %v", names)
	}
}

func TestApplyConfigOpenChatYAML(t *testing.T) {
	r := New()
	err := r.ApplyConfig([]Config{
		{Name: "my-endpoint", APIStyle: "anthropic", Endpoint: "https://llm.internal/v1", APIKeyEnv: []string{"MY_ENDPOINT_TOKEN"}},
		{Name: "my-endpoint", Endpoint: "https://llm.internal/v2"}, // later wins
	})
	if err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	p, ok := r.Custom("my_endpoint")
	if !ok {
		t.Fatal("config provider not registered")
	}
	if p.Endpoint != "https://llm.internal/v2" {
		t.Fatalf("endpoint = %q", p.Endpoint)
	}
	if len(r.CustomNames()) != 1 {
		t.Fatalf("duplicate registration: %v", r.CustomNames())
	}
}
