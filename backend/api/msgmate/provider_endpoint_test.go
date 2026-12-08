package msgmate

import (
	"strings"
	"testing"
)

func TestResolveProviderEndpointMsgmateCluster(t *testing.T) {
	t.Run("env host overrides config endpoint", func(t *testing.T) {
		t.Setenv("MSGMATE_CLUSTER_HOST", "https://cluster.example.com/v1")
		got, err := resolveProviderEndpoint("msgmate_cluster", "https://config.example.com/v1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "https://cluster.example.com/v1" {
			t.Fatalf("expected env host, got %q", got)
		}
	})

	t.Run("config endpoint used when env host unset", func(t *testing.T) {
		t.Setenv("MSGMATE_CLUSTER_HOST", "")
		got, err := resolveProviderEndpoint("msgmate_cluster", "https://config.example.com/v1/")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "https://config.example.com/v1" {
			t.Fatalf("expected trimmed config endpoint, got %q", got)
		}
	})

	t.Run("missing host errors", func(t *testing.T) {
		t.Setenv("MSGMATE_CLUSTER_HOST", "")
		if _, err := resolveProviderEndpoint("msgmate_cluster", ""); err == nil {
			t.Fatalf("expected error for missing cluster host")
		} else if !strings.Contains(err.Error(), "msgmate_cluster") {
			t.Fatalf("expected error to name the provider, got %v", err)
		}
	})
}

func TestResolveProviderEndpointLitellm(t *testing.T) {
	t.Setenv("LITELLM_API_HOST", "https://litellm.example.com/v1")
	got, err := resolveProviderEndpoint("litellm", "https://config.example.com/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://litellm.example.com/v1" {
		t.Fatalf("expected env host, got %q", got)
	}
}

func TestResolveProviderEndpointAnthropicFallback(t *testing.T) {
	t.Setenv("ANTHROPIC_API_HOST", "")
	got, err := resolveProviderEndpoint("anthropic", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://api.anthropic.com/v1" {
		t.Fatalf("expected anthropic public api fallback, got %q", got)
	}
}

func TestResolveProviderEndpointPassthrough(t *testing.T) {
	got, err := resolveProviderEndpoint("deepinfra", "https://api.deepinfra.com/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://api.deepinfra.com/v1" {
		t.Fatalf("expected passthrough endpoint, got %q", got)
	}
}

func TestResolveProviderEndpointOpenRouterDefault(t *testing.T) {
	t.Setenv("OPENROUTER_API_HOST", "")
	got, err := resolveProviderEndpoint("openrouter", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://openrouter.ai/api/v1/" {
		t.Fatalf("expected default openrouter endpoint, got %q", got)
	}
}

func TestResolveProviderEndpointIonosDefault(t *testing.T) {
	got, err := resolveProviderEndpoint("ionos", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://openai.inference.de-txl.ionos.com/v1/" {
		t.Fatalf("expected default ionos endpoint, got %q", got)
	}
}

func TestResolveProviderEndpointOpenRouterCustomWins(t *testing.T) {
	t.Setenv("OPENROUTER_API_HOST", "")
	got, err := resolveProviderEndpoint("openrouter", "https://custom.example/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://custom.example/v1" {
		t.Fatalf("expected custom endpoint to win, got %q", got)
	}
}

// TestResolveProviderEndpointOpenRouterEnvOverride verifies a deployment may
// override the OpenRouter base URL (e.g. to route to the EU-only cloud) without
// editing every bot config: OPENROUTER_API_HOST wins over a configured endpoint.
func TestResolveProviderEndpointOpenRouterEnvOverride(t *testing.T) {
	t.Setenv("OPENROUTER_API_HOST", "https://eu.openrouter.ai/api/v1")
	got, err := resolveProviderEndpoint("openrouter", "https://openrouter.ai/api/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://eu.openrouter.ai/api/v1" {
		t.Fatalf("expected env host override, got %q", got)
	}
}

// TestResolveChatProviderEndpointOpenRouterEUOverride verifies the EU base URL
// survives normalization (no trailing slash) so callers append
// "/chat/completions" correctly.
func TestResolveChatProviderEndpointOpenRouterEUOverride(t *testing.T) {
	t.Setenv("OPENROUTER_API_HOST", "https://eu.openrouter.ai/api/v1/")
	got, err := resolveChatProviderEndpoint("openrouter", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://eu.openrouter.ai/api/v1" {
		t.Fatalf("expected EU endpoint without trailing slash, got %q", got)
	}
}

func TestResolveChatProviderEndpointOpenRouterAvoidsLocalAIDefault(t *testing.T) {
	t.Setenv("OPENROUTER_API_HOST", "")
	got, err := resolveChatProviderEndpoint("openrouter", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://openrouter.ai/api/v1" {
		t.Fatalf("expected openrouter public endpoint without trailing slash, got %q", got)
	}
}

func TestResolveChatProviderEndpointTrimsTrailingSlash(t *testing.T) {
	got, err := resolveChatProviderEndpoint("ionos", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://openai.inference.de-txl.ionos.com/v1" {
		t.Fatalf("expected ionos public endpoint without trailing slash, got %q", got)
	}
}

func TestResolveChatProviderEndpointLocalAIFallback(t *testing.T) {
	got, err := resolveChatProviderEndpoint("deepinfra", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "http://localai:8080" {
		t.Fatalf("expected localai fallback for endpoint-less provider, got %q", got)
	}
}

func TestResolveChatProviderEndpointCustomWins(t *testing.T) {
	got, err := resolveChatProviderEndpoint("deepinfra", "https://api.deepinfra.com/v1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://api.deepinfra.com/v1" {
		t.Fatalf("expected custom endpoint, got %q", got)
	}
}

// TestResolveChatProviderEndpointAddsMissingV1 pins the fix for the empty-body
// 404: a base configured as the bare host or the canonical `/api` root must
// gain `/v1` before callers append `/chat/completions`.
func TestResolveChatProviderEndpointAddsMissingV1(t *testing.T) {
	cases := map[string]string{
		"https://openrouter.ai/api":  "https://openrouter.ai/api/v1",
		"https://openrouter.ai":      "https://openrouter.ai/v1",
		"https://openrouter.ai/api/": "https://openrouter.ai/api/v1",
	}
	for in, want := range cases {
		t.Setenv("OPENROUTER_API_HOST", in)
		got, err := resolveChatProviderEndpoint("openrouter", "")
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", in, err)
		}
		if got != want {
			t.Fatalf("%s: expected %q, got %q", in, want, got)
		}
	}
}

func TestResolveChatProviderEndpointKeepsVersionedPath(t *testing.T) {
	t.Setenv("OPENROUTER_API_HOST", "https://my-proxy.example/llm")
	got, err := resolveChatProviderEndpoint("openrouter", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://my-proxy.example/llm" {
		t.Fatalf("custom path must be preserved, got %q", got)
	}
}
