package database

import (
	"encoding/json"

	"gorm.io/gorm"
)

// ChatSettingsHasKey reports whether the chat's ChatSettings.ConfigData row
// carries the given top-level key. A missing settings row or no database handle
// is reported as absent.
func ChatSettingsHasKey(db *gorm.DB, chatID uint, key string) bool {
	if db == nil || chatID == 0 || key == "" {
		return false
	}
	var settings ChatSettings
	if err := db.Where("chat_id = ?", chatID).First(&settings).Error; err != nil {
		return false
	}
	if len(settings.ConfigData) == 0 {
		return false
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(settings.ConfigData, &config); err != nil {
		return false
	}
	_, exists := config[key]
	return exists
}
