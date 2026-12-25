package nativehost

import (
	"backend/runtimecfg"
	"encoding/json"
	"os"
	"testing"
)

func TestOpenChatBootstrapFromConfigIncludesSSHGrantSpecs(t *testing.T) {
	cfg := mobileOpenChatConfig{
		Bootstrap: &mobileOpenChatBootstrapConfig{
			SSH: &mobileOpenChatSSHBootstrapCfg{
				Owner:        "admin",
				Keys:         json.RawMessage(`[{"name":"deploy"}]`),
				Servers:      json.RawMessage(`[{"name":"prod"}]`),
				KeyGrants:    json.RawMessage(`[{"ssh_key_name":"deploy","grantee":"bot"}]`),
				ServerGrants: json.RawMessage(`[{"ssh_server_name":"prod","grantee":"bot@example.com"}]`),
			},
		},
	}

	out := openChatBootstrapFromConfig(cfg)
	if len(out.SSHDefaultOwners) != 1 || out.SSHDefaultOwners[0] != "admin" {
		t.Fatalf("unexpected SSHDefaultOwners: %+v", out.SSHDefaultOwners)
	}
	if len(out.SSHKeySpecs) != 1 || out.SSHKeySpecs[0] != `[{"name":"deploy"}]` {
		t.Fatalf("unexpected SSHKeySpecs: %+v", out.SSHKeySpecs)
	}
	if len(out.SSHServerSpecs) != 1 || out.SSHServerSpecs[0] != `[{"name":"prod"}]` {
		t.Fatalf("unexpected SSHServerSpecs: %+v", out.SSHServerSpecs)
	}
	if len(out.SSHKeyGrantSpecs) != 1 || out.SSHKeyGrantSpecs[0] != `[{"ssh_key_name":"deploy","grantee":"bot"}]` {
		t.Fatalf("unexpected SSHKeyGrantSpecs: %+v", out.SSHKeyGrantSpecs)
	}
	if len(out.SSHServerGrantSpecs) != 1 || out.SSHServerGrantSpecs[0] != `[{"ssh_server_name":"prod","grantee":"bot@example.com"}]` {
		t.Fatalf("unexpected SSHServerGrantSpecs: %+v", out.SSHServerGrantSpecs)
	}
}

func TestDecodeOpenChatConfigAcceptsOpencodeBootstrap(t *testing.T) {
	raw := []byte(`{
		"env": {"HOST": "127.0.0.1", "PORT": "1984"},
		"bootstrap": {
			"bots": [{"username": "bot"}],
			"ssh": {"owners": ["admin"], "keys": [{"name": "tim-lenovo"}]},
			"opencode": {
				"owners": ["admin"],
				"projects": [
					{
						"name": "open-chat-go",
						"mode": "managed_ssh",
						"ssh_server_name": "tim-lenovo",
						"project_path": "/home/tim/development/msgmate-io/open-chat-go",
						"model_provider_id": "deepinfra",
						"model_id": "Qwen/Qwen3.8-27B",
						"model_context_limit": 262144,
						"model_output_limit": 32768,
						"enabled": true
					}
				]
			}
		}
	}`)

	cfg, err := decodeOpenChatConfig(raw, "test-config")
	if err != nil {
		t.Fatalf("decodeOpenChatConfig rejected config with opencode bootstrap: %v", err)
	}
	if cfg.Bootstrap == nil || cfg.Bootstrap.Opencode == nil {
		t.Fatalf("expected opencode bootstrap to be parsed, got %+v", cfg.Bootstrap)
	}

	out := openChatBootstrapFromConfig(cfg)
	if len(out.OpencodeDefaultOwners) != 1 || out.OpencodeDefaultOwners[0] != "admin" {
		t.Fatalf("unexpected OpencodeDefaultOwners: %+v", out.OpencodeDefaultOwners)
	}
	if len(out.OpencodeProjectSpecs) != 1 {
		t.Fatalf("unexpected OpencodeProjectSpecs: %+v", out.OpencodeProjectSpecs)
	}

	var projects []map[string]interface{}
	if err := json.Unmarshal([]byte(out.OpencodeProjectSpecs[0]), &projects); err != nil {
		t.Fatalf("OpencodeProjectSpecs[0] is not valid JSON: %v", err)
	}
	if len(projects) != 1 || projects[0]["name"] != "open-chat-go" {
		t.Fatalf("unexpected parsed opencode projects: %+v", projects)
	}
}

func TestSyncProcessEnvFromRuntimeValuesSetsKeys(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("LITELLM_API_KEY", "")

	err := syncProcessEnvFromRuntimeValues(map[string]runtimecfg.Value{
		"OPENAI_API_KEY":  {Value: "openai-test-key", Sensitive: true},
		"LITELLM_API_KEY": {Value: "litellm-test-key", Sensitive: true},
	})
	if err != nil {
		t.Fatalf("syncProcessEnvFromRuntimeValues failed: %v", err)
	}

	if got := os.Getenv("OPENAI_API_KEY"); got != "openai-test-key" {
		t.Fatalf("expected OPENAI_API_KEY to be set, got %q", got)
	}
	if got := os.Getenv("LITELLM_API_KEY"); got != "litellm-test-key" {
		t.Fatalf("expected LITELLM_API_KEY to be set, got %q", got)
	}
}

// Device login (ci#1898) is enabled and expanded by default on every native
// shell (web/mobile/desktop) with a ten minute code lifetime.
func TestDefaultDeviceLoginRuntimeValuesEnabledByDefault(t *testing.T) {
	values := defaultDeviceLoginRuntimeValues()

	enabled, ok := values["OCI_DEVICE_LOGIN_ENABLED"]
	if !ok {
		t.Fatalf("expected OCI_DEVICE_LOGIN_ENABLED to be defaulted, got keys %v", values)
	}
	if enabled.Value != "true" {
		t.Fatalf("expected OCI_DEVICE_LOGIN_ENABLED to default to true, got %q", enabled.Value)
	}
	if enabled.Sensitive {
		t.Fatalf("expected OCI_DEVICE_LOGIN_ENABLED to be a non-sensitive flag")
	}

	visible, ok := values["OCI_DEVICE_LOGIN_VISIBLE_BY_DEFAULT"]
	if !ok {
		t.Fatalf("expected OCI_DEVICE_LOGIN_VISIBLE_BY_DEFAULT to be defaulted")
	}
	if visible.Value != "true" {
		t.Fatalf("expected OCI_DEVICE_LOGIN_VISIBLE_BY_DEFAULT to default to true, got %q", visible.Value)
	}

	ttl, ok := values["OCI_DEVICE_LOGIN_TTL_SECONDS"]
	if !ok {
		t.Fatalf("expected OCI_DEVICE_LOGIN_TTL_SECONDS to be defaulted")
	}
	if ttl.Value != "600" {
		t.Fatalf("expected OCI_DEVICE_LOGIN_TTL_SECONDS to default to 600, got %q", ttl.Value)
	}
}

// The device login flags must stay operator-overridable, otherwise a deployment
// could never turn the tile off.
func TestDeviceLoginRuntimeValuesAreNotProtected(t *testing.T) {
	protected := protectedRuntimeKeys()
	for key := range defaultDeviceLoginRuntimeValues() {
		if _, isProtected := protected[key]; isProtected {
			t.Fatalf("expected %s to be operator-overridable", key)
		}
	}
}
