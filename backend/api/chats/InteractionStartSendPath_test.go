package chats

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"backend/api/websocket"
	"backend/chatstate"
	"backend/database"
	"backend/workqueue"

	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

func interactionStartQueueForTest(t *testing.T) (*asynq.Client, *asynq.Inspector, func()) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Skipf("miniredis unavailable: %v", err)
	}
	connOpt := asynq.RedisClientOpt{Addr: mr.Addr()}
	client := asynq.NewClient(connOpt)
	inspector := asynq.NewInspector(connOpt)
	cleanup := func() {
		_ = client.Close()
		_ = inspector.Close()
		mr.Close()
	}
	return client, inspector, cleanup
}

func sendChatMessageRequestForTest(t *testing.T, DB *gorm.DB, owner *database.User, chatUUID string, body map[string]interface{}, client *asynq.Client, inspector *asynq.Inspector) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal send body: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/v1/chats/"+chatUUID+"/messages/send", bytes.NewReader(raw))
	req.SetPathValue("chat_uuid", chatUUID)
	req = withActionTasksUser(req, DB, owner)
	ctx := context.WithValue(req.Context(), "websocket", websocket.NewWebSocketHandler())
	ctx = context.WithValue(ctx, "asynq_client", client)
	ctx = context.WithValue(ctx, "asynq_inspector", inspector)
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()
	(&ChatsHandler{}).MessageSend(rr, req)
	return rr
}

// TestMessageSendHoldsUserMessagePendingForInteractionStart covers the message
// send path: with an uncompleted interaction_start the user message is returned
// marked pending and hidden from the transcript; a chat without the pipeline
// (or after its marker exists) is completely unchanged.
func TestMessageSendHoldsUserMessagePendingForInteractionStart(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "send-pending-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "send-pending-bot@example.com", false)
	bot.IsAutomated = true
	if err := DB.Save(bot).Error; err != nil {
		t.Fatalf("mark bot automated: %v", err)
	}
	client, inspector, cleanup := interactionStartQueueForTest(t)
	defer cleanup()

	chat := createChatOfType(t, DB, owner, bot, "interaction")
	configBytes, _ := json.Marshal(interactionStartTestConfig())
	shared := database.SharedChatConfig{ChatId: chat.ID, ConfigData: configBytes}
	if err := DB.Create(&shared).Error; err != nil {
		t.Fatalf("create shared config: %v", err)
	}
	if err := DB.Model(&chat).Update("shared_config_id", shared.ID).Error; err != nil {
		t.Fatalf("attach shared config: %v", err)
	}

	rr := sendChatMessageRequestForTest(t, DB, owner, chat.UUID, map[string]interface{}{"text": "start the task"}, client, inspector)
	if rr.Code != 200 {
		t.Fatalf("MessageSend status %d: %s", rr.Code, rr.Body.String())
	}
	var response ListedMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.MetaData == nil || !chatstate.IsInteractionStartPendingMetadata(response.MetaData) {
		t.Fatalf("send response did not mark the message pending: %#v", response.MetaData)
	}

	// Hidden from the transcript while startup runs.
	page, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(page.Rows) != 0 {
		t.Fatalf("pending user message appeared in transcript before startup: %#v", page.Rows)
	}
	// The bot reply task was enqueued for the pending message.
	if _, err := inspector.GetTaskInfo(workqueue.QueueDefault, workqueue.BotReplyTaskID(chat.UUID)); err != nil {
		t.Fatalf("bot reply task was not queued for the pending message: %v", err)
	}

	// Once the completion marker exists the next send is a normal visible message.
	marker, _ := json.Marshal(map[string]interface{}{
		chatstate.InteractionStartMarkerSettingsKey: map[string]interface{}{
			"completed_at": "2026-01-01T00:00:00Z",
		},
	})
	if err := DB.Create(&database.ChatSettings{ChatId: chat.ID, ConfigData: marker}).Error; err != nil {
		t.Fatalf("save marker: %v", err)
	}
	rr = sendChatMessageRequestForTest(t, DB, owner, chat.UUID, map[string]interface{}{"text": "second message"}, client, inspector)
	if rr.Code != 200 {
		t.Fatalf("second MessageSend status %d: %s", rr.Code, rr.Body.String())
	}
	var second ListedMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second response: %v", err)
	}
	if second.MetaData != nil && chatstate.IsInteractionStartPendingMetadata(second.MetaData) {
		t.Fatalf("message after completed startup must not be pending: %#v", second.MetaData)
	}
	page, _, _ = listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(page.Rows) != 1 || page.Rows[0].UUID != second.UUID {
		t.Fatalf("second message was not persisted normally: %#v", page.Rows)
	}
}

// TestMessageSendWithoutInteractionStartIsUnchanged is the explicit no-op
// contract for a chat without interaction_start.
func TestMessageSendWithoutInteractionStartIsUnchanged(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "send-plain-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "send-plain-bot@example.com", false)
	bot.IsAutomated = true
	if err := DB.Save(bot).Error; err != nil {
		t.Fatalf("mark bot automated: %v", err)
	}
	client, inspector, cleanup := interactionStartQueueForTest(t)
	defer cleanup()

	chat := createChatOfType(t, DB, owner, bot, "conversation")
	rr := sendChatMessageRequestForTest(t, DB, owner, chat.UUID, map[string]interface{}{"text": "plain message"}, client, inspector)
	if rr.Code != 200 {
		t.Fatalf("MessageSend status %d: %s", rr.Code, rr.Body.String())
	}
	var response ListedMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.MetaData != nil && chatstate.IsInteractionStartPendingMetadata(response.MetaData) {
		t.Fatalf("chat without interaction_start must not mark messages pending")
	}
	page, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=40")
	if len(page.Rows) != 1 || page.Rows[0].UUID != response.UUID {
		t.Fatalf("plain message was not persisted immediately: %#v", page.Rows)
	}
}
