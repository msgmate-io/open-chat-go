package msgmate

import (
	"encoding/json"
	"testing"

	tooldefs "backend/api/msgmate/tools"
	"backend/database"
	integrationinterface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

type integrationConfirmationSessionAlias struct {
	database.Model
	ChatUUID    string `gorm:"size:64;index"`
	Interaction string `gorm:"size:32;default:interactive"`
	Trust       string `gorm:"size:16;default:manual"`
}

func (integrationConfirmationSessionAlias) TableName() string { return "coder_chat_sessions" }

func setupIntegrationConfirmationChat(t *testing.T, config map[string]interface{}) database.Chat {
	t.Helper()
	db := setupStreamingPersistenceTestDB(t)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })
	if err := db.AutoMigrate(&integrationConfirmationSessionAlias{}); err != nil {
		t.Fatalf("auto-migrate coder session table: %v", err)
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	shared := database.SharedChatConfig{ConfigData: encoded}
	if err := db.Create(&shared).Error; err != nil {
		t.Fatalf("create shared chat config: %v", err)
	}
	chat := database.Chat{
		Model:          database.Model{UUID: "chat-integration-confirm"},
		SharedConfigId: &shared.ID,
		ChatType:       "interaction",
	}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	return chat
}

func integrationConfirmationTool(def tooldefs.ToolDefinition, chatUUID string) Tool {
	tool := NewToolFromDefinition(def)
	tool.SetInitData(map[string]interface{}{
		integrationinterface.TrustedToolRuntimeKey: map[string]interface{}{"chat_uuid": chatUUID},
	})
	return tool
}

func confirmableIntegrationDefinition(run func(input interface{}, init map[string]interface{}) (string, error)) tooldefs.ToolDefinition {
	return tooldefs.ToolDefinition{
		Name:                           "git_clone",
		RequiresConfirmation:           true,
		StopOnFirstConfirmableToolCall: true,
		ConfirmationBlockMessage:       "This action requires confirmation.",
		InputType:                      map[string]interface{}{},
		RunFunction:                    run,
	}
}

func TestGenericToolConfirmableIntegrationToolHonoursChatAutonomy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]interface{}
		want   bool
	}{
		{
			name:   "interactive manual still confirms",
			config: map[string]interface{}{"coder_interaction": "interactive"},
			want:   true,
		},
		{
			name:   "autonomous chat skips confirmation",
			config: map[string]interface{}{"coder_interaction": "autonomous"},
			want:   false,
		},
		{
			name: "dispatch approve_confirmations skips confirmation",
			config: map[string]interface{}{
				"agent_dispatch": map[string]interface{}{"approve_confirmations": true},
			},
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := setupIntegrationConfirmationChat(t, tc.config)
			tool := integrationConfirmationTool(confirmableIntegrationDefinition(func(interface{}, map[string]interface{}) (string, error) {
				return "ran", nil
			}), chat.UUID)
			requires, resolved := tool.ResolveConfirmation(nil)
			if requires != tc.want {
				t.Fatalf("ResolveConfirmation requires=%v, want %v", requires, tc.want)
			}
			if resolved != "" {
				t.Fatalf("resolver must not auto-resolve a result, got %q", resolved)
			}
		})
	}
}

func TestGenericToolConfirmableIntegrationToolHonoursSessionTrust(t *testing.T) {
	db := setupStreamingPersistenceTestDB(t)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })
	if err := db.AutoMigrate(&integrationConfirmationSessionAlias{}); err != nil {
		t.Fatalf("auto-migrate coder session table: %v", err)
	}
	config, _ := json.Marshal(map[string]interface{}{"coder_interaction": "interactive"})
	shared := database.SharedChatConfig{ConfigData: config}
	if err := db.Create(&shared).Error; err != nil {
		t.Fatalf("create shared config: %v", err)
	}
	chat := database.Chat{Model: database.Model{UUID: "chat-session-trust"}, SharedConfigId: &shared.ID}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	if err := db.Create(&integrationConfirmationSessionAlias{
		ChatUUID:    chat.UUID,
		Interaction: "interactive",
		Trust:       "allow",
	}).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	tool := integrationConfirmationTool(confirmableIntegrationDefinition(func(interface{}, map[string]interface{}) (string, error) {
		return "ran", nil
	}), chat.UUID)
	if requires, _ := tool.ResolveConfirmation(nil); requires {
		t.Fatal("a trust=allow session must run a confirmable integration tool without confirmation")
	}
}

// Admin-password tools must pause even in an autonomous/trusted integration
// chat: trust/autonomous approval may skip the ordinary confirmation prompt but
// can never skip the admin-password step-up gate.
func TestGenericToolAdminPasswordPolicyOverridesAutonomyAndTrust(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]interface{}
	}{
		{name: "autonomous chat", config: map[string]interface{}{"coder_interaction": "autonomous"}},
		{name: "approve confirmations dispatch", config: map[string]interface{}{"agent_dispatch": map[string]interface{}{"approve_confirmations": true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := setupIntegrationConfirmationChat(t, tc.config)
			def := confirmableIntegrationDefinition(func(interface{}, map[string]interface{}) (string, error) {
				return "ran", nil
			})
			def.ConfirmationPolicy = &tooldefs.ConfirmationPolicy{
				RequireAdminPassword: true,
				AdminPasswordPrompt:  "Confirm config edit with admin password",
			}
			tool := integrationConfirmationTool(def, chat.UUID)
			requires, resolved := tool.ResolveConfirmation(nil)
			if !requires {
				t.Fatalf("admin-password tool must require confirmation despite %s", tc.name)
			}
			if resolved != "" {
				t.Fatalf("admin-password tool must not auto-resolve, got %q", resolved)
			}
			contract, _ := ResolveToolConfirmation(tool, nil)
			if contract.Outcome != tooldefs.ConfirmationRequired || !contract.RequireAdminPassword {
				t.Fatalf("admin-password contract = %+v, want required with admin step-up", contract)
			}
			if contract.AdminPasswordPrompt != "Confirm config edit with admin password" {
				t.Fatalf("admin password prompt lost: %+v", contract)
			}
		})
	}
}

func TestGenericToolExplicitResolverStillWinsOverAutonomyFallback(t *testing.T) {
	chat := setupIntegrationConfirmationChat(t, map[string]interface{}{"coder_interaction": "autonomous"})
	def := confirmableIntegrationDefinition(func(interface{}, map[string]interface{}) (string, error) { return "ran", nil })
	def.ResolveConfirmation = func(interface{}, map[string]interface{}) (bool, string) { return true, "" }
	tool := integrationConfirmationTool(def, chat.UUID)
	if requires, _ := tool.ResolveConfirmation(nil); !requires {
		t.Fatal("an explicit code-defined resolver must remain authoritative")
	}
}

func TestGenericToolConfirmableIntegrationToolInManualChatPauses(t *testing.T) {
	chat := setupIntegrationConfirmationChat(t, map[string]interface{}{"coder_interaction": "interactive"})
	def := confirmableIntegrationDefinition(func(interface{}, map[string]interface{}) (string, error) {
		t.Fatal("a confirmable tool must not execute before approval in an interactive manual chat")
		return "", nil
	})
	tool := integrationConfirmationTool(def, chat.UUID)
	contract, resolved := ResolveToolConfirmation(tool, nil)
	if !contract.BlocksExecution() || resolved != "" {
		t.Fatalf("manual interactive chat must still require confirmation: contract=%+v resolved=%q", contract, resolved)
	}
}
