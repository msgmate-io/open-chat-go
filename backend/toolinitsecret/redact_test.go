package toolinitsecret

import (
	"reflect"
	"testing"
)

func TestIsSensitiveKey(t *testing.T) {
	for _, key := range []string{"token", "access_token", "forgejo_token", "api_key", "password", "client_secret", "authorization"} {
		if !IsSensitiveKey(key) {
			t.Errorf("expected %q to be sensitive", key)
		}
	}
	for _, key := range []string{"token_budget", "max_tokens", "repository_name", "model", "base_url"} {
		if IsSensitiveKey(key) {
			t.Errorf("expected %q not to be sensitive", key)
		}
	}
}

func TestRedactConfigMasksSecretsAndPreservesShape(t *testing.T) {
	config := map[string]interface{}{
		"model": "m",
		"tool_init": map[string]interface{}{
			"git_auth_status": map[string]interface{}{
				"token":           "secret-value",
				"provider":        "forgejo",
				"repository_name": "open-chat/open-chat-go",
			},
		},
	}
	out := RedactConfig(config)
	init := out["tool_init"].(map[string]interface{})["git_auth_status"].(map[string]interface{})
	if init["token"] != RedactedPlaceholder {
		t.Fatalf("token = %v, want placeholder", init["token"])
	}
	if init["provider"] != "forgejo" || init["repository_name"] != "open-chat/open-chat-go" {
		t.Fatalf("non-secret values changed: %#v", init)
	}
	original := config["tool_init"].(map[string]interface{})["git_auth_status"].(map[string]interface{})
	if original["token"] != "secret-value" {
		t.Fatal("RedactConfig mutated its input")
	}
}

func TestRedactConfigLeavesNonToolInitSubtreesIntact(t *testing.T) {
	config := map[string]interface{}{
		"mcp_tools": map[string]interface{}{
			"mcp:open-chat:search": map[string]interface{}{
				"auth_data": map[string]interface{}{"bearer_token": "runtime-secret"},
			},
		},
		"tool_init": map[string]interface{}{
			"git_auth_status": map[string]interface{}{"token": "tool-secret"},
		},
	}
	out := RedactConfig(config)
	auth := out["mcp_tools"].(map[string]interface{})["mcp:open-chat:search"].(map[string]interface{})["auth_data"].(map[string]interface{})
	if auth["bearer_token"] != "runtime-secret" {
		t.Fatalf("mcp_tools bearer_token must stay intact for the runtime, got %v", auth["bearer_token"])
	}
	init := out["tool_init"].(map[string]interface{})["git_auth_status"].(map[string]interface{})
	if init["token"] != RedactedPlaceholder {
		t.Fatalf("tool_init token = %v, want placeholder", init["token"])
	}
}

func TestPreserveRedactedValues(t *testing.T) {
	incoming := map[string]interface{}{
		"tool_init": map[string]interface{}{
			"git_auth_status": map[string]interface{}{
				"token":    RedactedPlaceholder,
				"provider": "forgejo",
			},
		},
	}
	existing := map[string]interface{}{
		"tool_init": map[string]interface{}{
			"git_auth_status": map[string]interface{}{
				"token":    "secret-value",
				"provider": "old",
			},
		},
	}
	out := PreserveRedactedValues(incoming, existing).(map[string]interface{})
	init := out["tool_init"].(map[string]interface{})["git_auth_status"].(map[string]interface{})
	if init["token"] != "secret-value" {
		t.Fatalf("placeholder should preserve existing secret, got %#v", init["token"])
	}
	if init["provider"] != "forgejo" {
		t.Fatalf("non-secret update should win, got %#v", init)
	}
	if !reflect.DeepEqual(existing["tool_init"].(map[string]interface{})["git_auth_status"].(map[string]interface{})["token"], "secret-value") {
		t.Fatal("existing config mutated")
	}
}
