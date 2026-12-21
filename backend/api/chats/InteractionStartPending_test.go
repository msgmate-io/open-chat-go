package chats

import (
	"encoding/json"
	"testing"
	"time"

	"backend/chatstate"
	"backend/database"
)

func interactionStartTestConfig() map[string]interface{} {
	return map[string]interface{}{
		"interaction_start": map[string]interface{}{
			"steps": []interface{}{
				map[string]interface{}{"id": "sandbox", "tool": "coder_select_workspace", "input": map[string]interface{}{}},
			},
		},
	}
}

// TestShouldDeferMessageForInteractionStart pins the gate: only a human->bot
// message in a chat with a configured startup that has not completed yet is
// held pending. A chat without interaction_start (or one whose marker exists)
// is completely unchanged.
func TestShouldDeferMessageForInteractionStart(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "defer-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "defer-bot@example.com", false)
	bot.IsAutomated = true
	if err := DB.Save(bot).Error; err != nil {
		t.Fatalf("mark bot automated: %v", err)
	}
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	config := interactionStartTestConfig()
	if !ShouldDeferMessageForInteractionStart(DB, chat.ID, config, false, true) {
		t.Fatalf("expected a human->bot message with interaction_start to be deferred")
	}
	if ShouldDeferMessageForInteractionStart(DB, chat.ID, map[string]interface{}{}, false, true) {
		t.Fatalf("a chat without interaction_start must not be deferred")
	}
	if ShouldDeferMessageForInteractionStart(DB, chat.ID, config, true, true) {
		t.Fatalf("a bot-originated message (e.g. a startup row) must not be deferred")
	}
	if ShouldDeferMessageForInteractionStart(DB, chat.ID, config, false, false) {
		t.Fatalf("a human->human message must not be deferred")
	}

	// Once the completion marker exists the next user turn is normal.
	markerBytes, _ := json.Marshal(map[string]interface{}{
		chatstate.InteractionStartMarkerSettingsKey: map[string]interface{}{
			"completed_at": time.Now().UTC().Format(time.RFC3339),
		},
	})
	if err := DB.Create(&database.ChatSettings{ChatId: chat.ID, ConfigData: markerBytes}).Error; err != nil {
		t.Fatalf("save marker settings: %v", err)
	}
	if ShouldDeferMessageForInteractionStart(DB, chat.ID, config, false, true) {
		t.Fatalf("a completed startup must not keep deferring later messages")
	}
}

// TestPendingInteractionStartMessageIsHiddenThenPromotedAfterStartupRows is the
// ci#1760 ordering contract at the persistence layer: the pending user message
// is hidden from the transcript while startup runs, the startup rows are
// persisted first, and the promoted user message gets a created_at after them
// so the API transcript renders startup rows -> user message.
func TestPendingInteractionStartMessageIsHiddenThenPromotedAfterStartupRows(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "pending-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "pending-bot@example.com", false)
	bot.IsAutomated = true
	if err := DB.Save(bot).Error; err != nil {
		t.Fatalf("mark bot automated: %v", err)
	}
	chat := createChatOfType(t, DB, owner, bot, "interaction")

	userText := "please implement the feature"
	pending := database.Message{
		ChatId:     chat.ID,
		SenderId:   owner.ID,
		ReceiverId: bot.ID,
		DataType:   "text",
		Text:       &userText,
	}
	if err := MarkMessageInteractionStartPending(&pending); err != nil {
		t.Fatalf("mark pending: %v", err)
	}
	if err := DB.Create(&pending).Error; err != nil {
		t.Fatalf("create pending message: %v", err)
	}
	if err := DB.Delete(&pending).Error; err != nil {
		t.Fatalf("soft-delete pending message: %v", err)
	}
	if !IsInteractionStartPendingMessage(pending) {
		t.Fatalf("pending message metadata was not recognised")
	}

	// While startup runs the pending user message is invisible to the API.
	page, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(page.Rows) != 0 {
		t.Fatalf("pending user message leaked into the transcript: %#v", page.Rows)
	}

	// Startup rows are persisted by the bot before the user message is released.
	startupCallMeta := `{"context":{"exclude":true},"interaction_start":{"step":"sandbox","tool":"coder_select_workspace"}}`
	startupResultMeta := `{"context":{"exclude":true},"interaction_start":{"step":"sandbox","tool":"coder_select_workspace"},"status":"succeeded"}`
	callText := ""
	callMsg := database.Message{
		ChatId:     chat.ID,
		SenderId:   bot.ID,
		ReceiverId: owner.ID,
		DataType:   "text",
		Text:       &callText,
		MetaData:   database.JSONRaw(startupCallMeta),
	}
	if err := DB.Create(&callMsg).Error; err != nil {
		t.Fatalf("create startup tool call row: %v", err)
	}
	resultText := `{"workspace_uuid":"ws-1"}`
	resultMsg := database.Message{
		ChatId:     chat.ID,
		SenderId:   bot.ID,
		ReceiverId: owner.ID,
		DataType:   "text",
		Text:       &resultText,
		MetaData:   database.JSONRaw(startupResultMeta),
	}
	if err := DB.Create(&resultMsg).Error; err != nil {
		t.Fatalf("create startup tool result row: %v", err)
	}

	promoted, changed, err := PromoteInteractionStartPendingMessage(DB, chat.ID, pending.UUID)
	if err != nil {
		t.Fatalf("promote pending message: %v", err)
	}
	if !changed {
		t.Fatalf("promotion reported no change for a pending row")
	}
	if IsInteractionStartPendingMessage(promoted) {
		t.Fatalf("promoted message still carries the pending marker")
	}
	if promoted.CreatedAt.Before(resultMsg.CreatedAt) || promoted.CreatedAt.Equal(resultMsg.CreatedAt) {
		t.Fatalf("promoted user message created_at %v must be after the last startup row %v", promoted.CreatedAt, resultMsg.CreatedAt)
	}

	// Reload the chat and check the preview pointer moved to the user message.
	var reloadedChat database.Chat
	if err := DB.First(&reloadedChat, chat.ID).Error; err != nil {
		t.Fatalf("reload chat: %v", err)
	}
	if reloadedChat.LatestMessageId == nil || *reloadedChat.LatestMessageId != promoted.ID {
		t.Fatalf("chat latest_message_id = %v, want %d", reloadedChat.LatestMessageId, promoted.ID)
	}

	// API page is newest-first: user message first, then the startup rows. In
	// transcript (oldest-first) render order that is startup rows -> user message.
	page, _, _ = listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(page.Rows) != 3 {
		t.Fatalf("expected 3 visible rows (2 startup + user), got %d: %#v", len(page.Rows), page.Rows)
	}
	if page.Rows[0].UUID != pending.UUID {
		t.Fatalf("newest row = %s, want the promoted user message %s", page.Rows[0].UUID, pending.UUID)
	}
	if page.Rows[1].UUID != resultMsg.UUID || page.Rows[2].UUID != callMsg.UUID {
		t.Fatalf("startup rows are not ordered before the user message: %s, %s, %s", page.Rows[0].UUID, page.Rows[1].UUID, page.Rows[2].UUID)
	}
	if !chatstate.IsContextExcludedMetadata(page.Rows[1].MetaData) || !chatstate.IsContextExcludedMetadata(page.Rows[2].MetaData) {
		t.Fatalf("startup rows lost their context exclusion metadata")
	}

	// Idempotency: promoting the same row again is a no-op and cannot duplicate.
	again, changedAgain, err := PromoteInteractionStartPendingMessage(DB, chat.ID, pending.UUID)
	if err != nil {
		t.Fatalf("second promote: %v", err)
	}
	if changedAgain {
		t.Fatalf("second promote reported a change")
	}
	if again.UUID != pending.UUID || again.ID != promoted.ID {
		t.Fatalf("second promote returned the wrong row: %#v", again)
	}
	var count int64
	if err := DB.Model(&database.Message{}).Where("chat_id = ?", chat.ID).Where("deleted_at IS NULL").Count(&count).Error; err != nil {
		t.Fatalf("count visible rows: %v", err)
	}
	if count != 3 {
		t.Fatalf("second promote changed the row count to %d, want 3", count)
	}
}

// TestPendingMessageStaysHiddenOnStartupFailure pins the failure contract: when
// a startup fails with fail_on_error=true the pending user message is never
// promoted, so it cannot appear as if the turn were normal.
func TestPendingMessageStaysHiddenOnStartupFailure(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "failure-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "failure-bot@example.com", false)
	bot.IsAutomated = true
	if err := DB.Save(bot).Error; err != nil {
		t.Fatalf("mark bot automated: %v", err)
	}
	chat := createChatOfType(t, DB, owner, bot, "interaction")

	text := "never delivered"
	pending := database.Message{
		ChatId:     chat.ID,
		SenderId:   owner.ID,
		ReceiverId: bot.ID,
		DataType:   "text",
		Text:       &text,
	}
	if err := MarkMessageInteractionStartPending(&pending); err != nil {
		t.Fatalf("mark pending: %v", err)
	}
	if err := DB.Create(&pending).Error; err != nil {
		t.Fatalf("create pending message: %v", err)
	}
	if err := DB.Delete(&pending).Error; err != nil {
		t.Fatalf("soft-delete pending message: %v", err)
	}

	// A visible error row (what the worker posts on a startup failure) is the
	// newest row; the pending user message must stay out of the transcript.
	errText := "interaction_start step sandbox failed"
	errMsg := database.Message{
		ChatId:     chat.ID,
		SenderId:   bot.ID,
		ReceiverId: owner.ID,
		DataType:   "text",
		Text:       &errText,
		MetaData:   database.JSONRaw(`{"finished":true,"error":true}`),
	}
	if err := DB.Create(&errMsg).Error; err != nil {
		t.Fatalf("create error row: %v", err)
	}
	page, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(page.Rows) != 1 || page.Rows[0].UUID != errMsg.UUID {
		t.Fatalf("transcript after failed startup = %#v, want only the visible error row", page.Rows)
	}
}
