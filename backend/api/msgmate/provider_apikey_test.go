package msgmate

import (
	"testing"

	"backend/providerregistry"
)

// installTestRegistry swaps the process-wide provider registry for one hydrated
// from the test environment and restores a pristine registry afterwards.
func installTestRegistry(t *testing.T) {
	t.Helper()
	reg := providerregistry.New()
	if err := reg.LoadEnv(); err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	providerregistry.SetDefault(reg)
	t.Cleanup(func() { providerregistry.SetDefault(providerregistry.New()) })
}

// TestResolveChatProviderAPIKeyCustomProviderEnv covers ci#1208: a provider that
// only exists in the environment (CUSTOM1_API_KEY / CUSTOM1_API_HOST) must
// authenticate with its own key instead of silently sending an empty bearer.
func TestResolveChatProviderAPIKeyCustomProviderEnv(t *testing.T) {
	t.Setenv("CUSTOM1_API_KEY", "sk-custom1")
	t.Setenv("CUSTOM1_API_HOST", "https://custom1.example.com/v1")
	installTestRegistry(t)

	if got := resolveChatProviderAPIKey("custom1", ""); got != "sk-custom1" {
		t.Fatalf("expected custom provider key from env, got %q", got)
	}
	// Model-config keys stay the fallback for unregistered providers.
	if got := resolveChatProviderAPIKey("some_unregistered_provider", "sk-config"); got != "sk-config" {
		t.Fatalf("expected configured fallback key, got %q", got)
	}
}

// TestResolveChatProviderAPIKeyCustomProviderWins verifies a custom provider's
// own env key wins over the key stored in the model config.
func TestResolveChatProviderAPIKeyCustomProviderWins(t *testing.T) {
	t.Setenv("CUSTOM2_API_KEY", "sk-custom2")
	installTestRegistry(t)

	if got := resolveChatProviderAPIKey("CUSTOM2", "sk-from-config"); got != "sk-custom2" {
		t.Fatalf("expected custom provider env key to win, got %q", got)
	}
}

// TestResolveChatProviderAPIKeyCustomEndpoint verifies the same registration is
// visible through the endpoint resolution path, without falling back to localai.
func TestResolveChatProviderAPIKeyCustomEndpoint(t *testing.T) {
	t.Setenv("CUSTOM1_API_KEY", "sk-custom1")
	t.Setenv("CUSTOM1_API_HOST", "https://custom1.example.com/v1/")
	installTestRegistry(t)

	got, err := resolveChatProviderEndpoint("custom1", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "https://custom1.example.com/v1" {
		t.Fatalf("expected registered custom endpoint without trailing slash, got %q", got)
	}
}

// TestResolveChatProviderAPIKeyBuiltinEnv verifies the built-in providers keep
// resolving their historic env var through the registry.
func TestResolveChatProviderAPIKeyBuiltinEnv(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-openai")
	installTestRegistry(t)

	if got := resolveChatProviderAPIKey("openai", ""); got != "sk-openai" {
		t.Fatalf("expected OPENAI_API_KEY, got %q", got)
	}
}
