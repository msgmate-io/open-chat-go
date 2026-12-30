package chats

import (
	"backend/database"
	"encoding/json"
	"testing"
)

// TestListedChatRedactsToolInitButKeepsRuntimeMCPTools guards the split between
// user-facing secret redaction and the runtime chat config: tool_init secrets
// are masked before the API response, while the synced mcp_tools snapshot keeps
// its in-process bearer credential because LocalInteractionClient.GetChat reads
// this same response to configure the runtime tool loop.
func TestListedChatRedactsToolInitButKeepsRuntimeMCPTools(t *testing.T) {
	owner := database.User{Username: "owner"}
	owner.ID = 1
	bot := database.User{Username: "coder-bot"}
	bot.ID = 2

	raw, err := json.Marshal(map[string]interface{}{
		"model": "test-model",
		"tool_init": map[string]interface{}{
			"git_auth_status": map[string]interface{}{"token": "tool-secret", "provider": "forgejo"},
		},
		"mcp_tools": map[string]interface{}{
			"mcp:open-chat:search": map[string]interface{}{
				"auth_data": map[string]interface{}{"bearer_token": "mcp-runtime-token"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	chat := database.Chat{
		User1Id:  owner.ID,
		User2Id:  bot.ID,
		User1:    owner,
		User2:    bot,
		ChatType: "interaction",
		SharedConfig: &database.SharedChatConfig{
			ChatId:     1,
			ConfigData: raw,
		},
	}

	listed := convertChatToListedChat(&owner, chat)
	config, ok := listed.Config.(map[string]interface{})
	if !ok {
		t.Fatalf("expected config map, got %#v", listed.Config)
	}
	init := config["tool_init"].(map[string]interface{})["git_auth_status"].(map[string]interface{})
	if init["token"] != "••••••••" {
		t.Fatalf("tool_init token = %v, want redacted placeholder", init["token"])
	}
	mcp := config["mcp_tools"].(map[string]interface{})["mcp:open-chat:search"].(map[string]interface{})
	auth := mcp["auth_data"].(map[string]interface{})
	if auth["bearer_token"] != "mcp-runtime-token" {
		t.Fatalf("mcp_tools bearer token = %v, want runtime token intact", auth["bearer_token"])
	}
}
