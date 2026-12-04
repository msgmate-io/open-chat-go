package backend

import (
	"encoding/json"
	"testing"
)

// TestFlattenConfigProvidersWiresEnv proves the open-chat config `providers:`
// section is flattened into the very env vars the modelprovider registry
// discovers on its own, so a deployment can register a custom provider without
// patching the binary (ci#1208).
func TestFlattenConfigProvidersWiresEnv(t *testing.T) {
	updates, err := flattenConfigProviders(map[string]openChatProviderConfig{
		// Host only: the key stays a deployment-owned env var.
		"custom1": {Host: "https://custom1.example/v1"},
		// `host_url` alias, an inline key reference and an explicit key env name.
		"custom-2": {
			HostURL:   "https://custom2.example/v1",
			APIKey:    "tvault://custom2",
			APIKeyEnv: "custom_two_key",
		},
		// Only names env vars, declares no value of its own.
		"custom3": {APIHostEnv: "CUSTOM3_HOST"},
	}, map[string]string{"custom2": "resolved-secret"})
	if err != nil {
		t.Fatalf("flattenConfigProviders: %v", err)
	}
	// Names are normalized like the registry's env prefixes, so `custom-2`
	// addresses the CUSTOM_2_API_HOST variable.
	want := map[string]string{
		"CUSTOM1_API_HOST":  "https://custom1.example/v1",
		"CUSTOM_2_API_HOST": "https://custom2.example/v1",
		"CUSTOM_TWO_KEY":    "resolved-secret",
	}
	for key, value := range want {
		if got := updates[key]; got != value {
			t.Fatalf("expected %s=%q, got %q (updates: %v)", key, value, got, updates)
		}
	}
	for _, key := range []string{"CUSTOM1_API_KEY", "CUSTOM3_HOST", "CUSTOM3_API_KEY", "CUSTOM_2_API_KEY"} {
		if value, ok := updates[key]; ok {
			t.Fatalf("expected %s to stay unset, got %q", key, value)
		}
	}
}

// TestFlattenConfigProvidersEmptyIsNoop keeps deployments without a providers
// section untouched.
func TestFlattenConfigProvidersEmptyIsNoop(t *testing.T) {
	updates, err := flattenConfigProviders(nil, nil)
	if err != nil {
		t.Fatalf("flattenConfigProviders(nil): %v", err)
	}
	if len(updates) != 0 {
		t.Fatalf("expected no env updates, got %v", updates)
	}
}

// TestFlattenConfigProvidersResolvesSecretReference proves a sealed secret
// reference is resolved instead of passing the marker through, and that an
// unresolvable reference is a config error rather than a silently empty key.
func TestFlattenConfigProvidersResolvesSecretReference(t *testing.T) {
	if _, err := flattenConfigProviders(map[string]openChatProviderConfig{
		"custom5": {APIKey: "tvault://missing"},
	}, nil); err == nil {
		t.Fatal("expected an unresolvable secret reference to be a config error")
	}
}

// TestProvidersSectionDecodes proves the section is part of the open-chat
// config schema and that the documented keys decode.
func TestProvidersSectionDecodes(t *testing.T) {
	raw := []byte(`{"providers":{"custom1":{"host_url":"https://custom1.example/v1","api_key_env":"CUSTOM1_API_KEY"}}}`)
	var cfg openChatConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal providers section: %v", err)
	}
	provider, ok := cfg.Providers["custom1"]
	if !ok {
		t.Fatalf("expected custom1 in the providers section, got %+v", cfg.Providers)
	}
	if provider.HostURL != "https://custom1.example/v1" || provider.APIKeyEnv != "CUSTOM1_API_KEY" {
		t.Fatalf("unexpected providers section: %+v", provider)
	}
}
