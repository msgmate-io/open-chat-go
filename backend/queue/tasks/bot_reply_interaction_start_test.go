package tasks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"backend/api/chats"
	"backend/database"
	"backend/workqueue"
)

// TestHandleBotReplyHoldsPendingMessageUntilInteractionStartCompletes covers
// the ci#1760 ordering failure path: a user message persisted pending because
// the chat declares interaction_start is loaded un-scoped, the startup runs
// first, and when a step fails with fail_on_error=true the pending user message
// is never promoted (it stays hidden) while the failure is posted visibly.
func TestHandleBotReplyHoldsPendingMessageUntilInteractionStartCompletes(t *testing.T) {
	cfg := database.DBConfig{
		Backend:  "sqlite",
		FilePath: filepath.Join(t.TempDir(), "tasks_interaction_start.db"),
		Debug:    false,
		ResetDB:  true,
	}
	db := database.SetupTestDatabase(t, cfg)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })

	owner := database.User{Name: "Owner", Username: "owner-pending", Email: "owner-pending@example.com"}
	bot := database.User{Name: "Bot", Username: "bot-pending", Email: "bot-pending@example.com", IsAutomated: true}
	for _, user := range []*database.User{&owner, &bot} {
		if err := db.Create(user).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
	}
	chat := database.Chat{User1Id: owner.ID, User2Id: bot.ID, ChatType: "interaction"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	configJSON, _ := json.Marshal(map[string]interface{}{
		"interaction_start": map[string]interface{}{
			"fail_on_error": true,
			"steps": []interface{}{
				map[string]interface{}{"id": "sandbox", "tool": "interaction_start_task_test_unregistered_tool"},
			},
		},
	})
	shared := database.SharedChatConfig{ChatId: chat.ID, ConfigData: configJSON}
	if err := db.Create(&shared).Error; err != nil {
		t.Fatalf("create shared config: %v", err)
	}
	if err := db.Model(&chat).Update("shared_config_id", shared.ID).Error; err != nil {
		t.Fatalf("attach shared config: %v", err)
	}

	userText := "build the pending feature"
	pending := database.Message{
		ChatId:     chat.ID,
		SenderId:   owner.ID,
		ReceiverId: bot.ID,
		DataType:   "text",
		Text:       &userText,
	}
	if err := chats.MarkMessageInteractionStartPending(&pending); err != nil {
		t.Fatalf("mark pending: %v", err)
	}
	if err := db.Create(&pending).Error; err != nil {
		t.Fatalf("create pending message: %v", err)
	}
	if err := db.Delete(&pending).Error; err != nil {
		t.Fatalf("soft-delete pending message: %v", err)
	}

	var (
		mu       sync.Mutex
		failures []map[string]interface{}
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]interface{}
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		failures = append(failures, payload)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"uuid":"sent","text":"ok","send_at":"now"}`))
	}))
	defer server.Close()

	task, err := workqueue.NewBotReplyTask(workqueue.BotReplyPayload{
		ChatUUID:    chat.UUID,
		MessageUUID: pending.UUID,
		BotUserID:   bot.ID,
	})
	if err != nil {
		t.Fatalf("build task: %v", err)
	}
	err = HandleBotReply(context.Background(), task, Deps{DB: db, BackendHost: server.URL})
	if err == nil {
		t.Fatalf("expected the failing startup to fail the bot reply task")
	}

	// The pending user message must remain hidden (soft-deleted), never
	// promoted as if the turn were normal.
	var visible database.Message
	if findErr := db.Where("uuid = ?", pending.UUID).First(&visible).Error; findErr == nil {
		t.Fatalf("pending user message became visible after startup failure: %#v", visible)
	}
	var hidden database.Message
	if err := db.Unscoped().Where("uuid = ?", pending.UUID).First(&hidden).Error; err != nil {
		t.Fatalf("hidden pending row disappeared: %v", err)
	}
	if !hidden.DeletedAt.Valid || !chats.IsInteractionStartPendingMessage(hidden) {
		t.Fatalf("pending user row was modified after startup failure: %#v", hidden)
	}

	// The failure was posted visibly as a bot error message.
	mu.Lock()
	defer mu.Unlock()
	if len(failures) == 0 {
		t.Fatalf("no failure message was posted after startup failure")
	}
	foundError := false
	for _, payload := range failures {
		text, _ := payload["text"].(string)
		meta, _ := payload["meta_data"].(map[string]interface{})
		if strings.Contains(text, "interaction_start_task_test_unregistered_tool") && meta["error"] == true {
			foundError = true
		}
	}
	if !foundError {
		t.Fatalf("failure messages did not carry the startup error visibly: %#v", failures)
	}
}
