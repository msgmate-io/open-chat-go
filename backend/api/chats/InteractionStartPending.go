package chats

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"backend/chatstate"
	"backend/database"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ShouldDeferMessageForInteractionStart reports whether a user message sent
// into an interaction chat should be held pending until the config-declared
// interaction_start pipeline has run. It is true only for a human->bot send in
// a chat whose shared config declares interaction_start steps and whose
// completion marker has not been persisted yet. A chat without interaction_start
// (or whose startup already completed) is completely unchanged.
func ShouldDeferMessageForInteractionStart(DB *gorm.DB, chatID uint, config map[string]interface{}, senderIsAutomated, receiverIsAutomated bool) bool {
	if senderIsAutomated || !receiverIsAutomated {
		return false
	}
	if !chatstate.InteractionStartConfigured(config) {
		return false
	}
	if DB != nil && chatID != 0 && database.ChatSettingsHasKey(DB, chatID, chatstate.InteractionStartMarkerSettingsKey) {
		return false
	}
	return true
}

// IsInteractionStartPendingMessage reports whether a stored message row is a
// user message held hidden until interaction_start completes.
func IsInteractionStartPendingMessage(message database.Message) bool {
	if len(message.MetaData) == 0 {
		return false
	}
	meta := map[string]interface{}{}
	if err := json.Unmarshal(message.MetaData, &meta); err != nil {
		return false
	}
	return chatstate.IsInteractionStartPendingMetadata(&meta)
}

// MarkMessageInteractionStartPending stamps the pending marker into a message's
// metadata, preserving any existing keys.
func MarkMessageInteractionStartPending(message *database.Message) error {
	if message == nil {
		return fmt.Errorf("message is required")
	}
	meta := map[string]interface{}{}
	if len(message.MetaData) > 0 {
		if err := json.Unmarshal(message.MetaData, &meta); err != nil {
			return err
		}
	}
	if meta == nil {
		meta = map[string]interface{}{}
	}
	chatstate.MarkInteractionStartPending(meta)
	encoded, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	message.MetaData = database.JSONRaw(encoded)
	return nil
}

// PromoteInteractionStartPendingMessage reveals a pending user message after
// the startup rows were persisted: it un-deletes the row, clears the pending and
// queue markers, stamps created_at strictly after the newest visible row (so the
// transcript order startup rows -> user message is guaranteed by construction)
// and advances chat.latest_message_id. Calling it again for an already-visible
// row is an idempotent no-op.
func PromoteInteractionStartPendingMessage(DB *gorm.DB, chatID uint, messageUUID string) (database.Message, bool, error) {
	if DB == nil {
		return database.Message{}, false, fmt.Errorf("database is required")
	}
	var (
		promoted database.Message
		changed  bool
	)
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Serialize promotions per chat so two workers releasing queued
		// messages cannot pick the same created_at and interleave order.
		if tx.Dialector.Name() != "sqlite" {
			var chat database.Chat
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&chat, chatID).Error; err != nil {
				return err
			}
		}
		var row database.Message
		if err := tx.Unscoped().
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("uuid = ? AND chat_id = ?", messageUUID, chatID).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("pending message %s not found in chat %d", messageUUID, chatID)
			}
			return err
		}
		if !row.DeletedAt.Valid {
			promoted = row
			changed = false
			return nil
		}
		meta := map[string]interface{}{}
		if len(row.MetaData) > 0 {
			if err := json.Unmarshal(row.MetaData, &meta); err != nil {
				return err
			}
		}
		chatstate.ClearInteractionStartPending(meta)
		delete(meta, database.QueueStateMetaKey)
		encodedMeta, err := json.Marshal(meta)
		if err != nil {
			return err
		}

		// Order the revealed message after every visible row (the startup tool
		// calls/results were persisted while this row was hidden).
		var latest database.Message
		if err := tx.Select("id", "created_at").
			Where("chat_id = ?", chatID).
			Where("deleted_at IS NULL").
			Order("created_at DESC").
			Order("id DESC").
			Limit(1).
			Find(&latest).Error; err != nil {
			return err
		}
		// Use the database's local-zone wall clock (GORM writes created_at in the
		// process zone on SQLite; comparing a UTC string against a local one is
		// lexicographic and would sort the promoted row before the startup rows).
		createdAt := time.Now()
		if !latest.CreatedAt.IsZero() && !createdAt.After(latest.CreatedAt) {
			createdAt = latest.CreatedAt.Add(time.Millisecond)
		}
		updates := map[string]interface{}{
			"deleted_at": nil,
			"meta_data":  database.JSONRaw(encodedMeta),
			"created_at": createdAt,
			"updated_at": createdAt,
		}
		if err := tx.Unscoped().Model(&database.Message{}).Where("id = ?", row.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&database.Chat{}).Where("id = ?", chatID).Update("latest_message_id", row.ID).Error; err != nil {
			return err
		}
		row.DeletedAt = gorm.DeletedAt{}
		row.MetaData = database.JSONRaw(encodedMeta)
		row.CreatedAt = createdAt
		row.UpdatedAt = createdAt
		promoted = row
		changed = true
		return nil
	})
	if err != nil {
		return database.Message{}, false, err
	}
	return promoted, changed, nil
}
