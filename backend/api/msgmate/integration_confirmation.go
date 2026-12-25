package msgmate

import (
	"encoding/json"
	"strings"

	"backend/database"
	"git.msgmate.io/open-chat/open-chat-go-community-coder-integration/coder"
	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

// integrationToolAllowsTrust reports whether the chat bound to an integration
// tool call runs without per-action confirmations, so a confirmable tool that
// relies on its static RequiresConfirmation flag still honours the configured
// autonomous/approve_confirmations/trust policy. It reads only the trusted
// runtime chat UUID and persisted chat/session state, never model arguments;
// an unresolved chat or database fails closed (confirmation required).
func integrationToolAllowsTrust(initData map[string]interface{}) bool {
	chatUUID := integrationRuntimeChatUUID(initData)
	if chatUUID == "" {
		return false
	}
	db := database.GetGlobalDB()
	if db == nil {
		return false
	}
	var chat database.Chat
	if err := db.Where("uuid = ? AND deleted_at IS NULL", chatUUID).First(&chat).Error; err != nil {
		return false
	}
	if config := integrationChatSharedConfig(db, chat); config != nil {
		if coder.ResolveAutonomousPolicy(config).Enabled {
			return true
		}
	}
	if session, ok := integrationCoderSession(db, chatUUID); ok {
		if strings.EqualFold(strings.TrimSpace(session.Trust), "allow") {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(session.Interaction), "autonomous") {
			return true
		}
	}
	if integrationChatInitTrustAllows(db, chat.ID) {
		return true
	}
	return false
}

func integrationRuntimeChatUUID(initData map[string]interface{}) string {
	if initData == nil {
		return ""
	}
	runtimeRaw, _ := initData[integrationinterface.TrustedToolRuntimeKey].(map[string]interface{})
	if runtimeRaw == nil {
		return ""
	}
	chatUUID, _ := runtimeRaw["chat_uuid"].(string)
	return strings.TrimSpace(chatUUID)
}

func integrationChatSharedConfig(db *gorm.DB, chat database.Chat) map[string]interface{} {
	if chat.SharedConfigId == nil || *chat.SharedConfigId == 0 {
		return nil
	}
	var shared database.SharedChatConfig
	if err := db.First(&shared, "id = ?", *chat.SharedConfigId).Error; err != nil {
		return nil
	}
	if len(shared.ConfigData) == 0 {
		return nil
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(shared.ConfigData, &config); err != nil {
		return nil
	}
	return config
}

// integrationCoderSessionConfirmation is the subset of the msgmate_coder chat
// session row that carries the per-chat trust policy. Read via raw table access
// so the core does not depend on the private coder integration's Go types.
type integrationCoderSessionConfirmation struct {
	Interaction string `gorm:"column:interaction"`
	Trust       string `gorm:"column:trust"`
}

func integrationCoderSession(db *gorm.DB, chatUUID string) (integrationCoderSessionConfirmation, bool) {
	row := integrationCoderSessionConfirmation{}
	if !db.Migrator().HasTable("coder_chat_sessions") {
		return row, false
	}
	err := db.Table("coder_chat_sessions").
		Select("interaction, trust").
		Where("chat_uuid = ? AND deleted_at IS NULL", strings.TrimSpace(chatUUID)).
		Take(&row).Error
	if err != nil {
		return integrationCoderSessionConfirmation{}, false
	}
	return row, true
}

// integrationChatInitTrustAllows honours the user-selected trust persisted by
// the chat-init coder_select_workspace widget before a coder session row exists.
func integrationChatInitTrustAllows(db *gorm.DB, chatID uint) bool {
	if !db.Migrator().HasTable("tool_init_data") {
		return false
	}
	var row database.ToolInitData
	if err := db.Where("chat_id = ? AND tool_name = ?", chatID, "coder_select_workspace").First(&row).Error; err != nil {
		return false
	}
	init := map[string]interface{}{}
	if err := json.Unmarshal(row.InitData, &init); err != nil {
		return false
	}
	trust, _ := init["trust"].(string)
	return strings.EqualFold(strings.TrimSpace(trust), "allow")
}
