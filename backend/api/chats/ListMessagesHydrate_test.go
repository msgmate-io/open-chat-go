package chats

import (
	"testing"

	"backend/database"
	"encoding/json"
)

// The transcript list projection deliberately keeps compact tool-call summaries
// (ci#1283), but the bot model-context builder replays tool calls to the
// provider and needs the full arguments/results. ?hydrate_tool_calls=true
// restores them from message_tool_call_details without changing the default
// transcript payload.
func TestListMessagesHydrateToolCallsQuery(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "hydrate-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "hydrate-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "interaction")

	raw := []json.RawMessage{
		json.RawMessage(`{"id":"call-1","name":"coder_read","arguments":{"path":"backend/main.go"},"result":"package main","status":"succeeded"}`),
	}
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   bot.ID,
		ReceiverId: owner.ID,
		DataType:   "text",
		ToolCalls:  &raw,
	}
	if err := DB.Create(&message).Error; err != nil {
		t.Fatalf("failed to create message: %v", err)
	}

	summaryPage, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=10")
	if len(summaryPage.Rows) != 1 || summaryPage.Rows[0].ToolCalls == nil || len(*summaryPage.Rows[0].ToolCalls) != 1 {
		t.Fatalf("expected one summary tool call, got %#v", summaryPage.Rows)
	}
	summaryCall, ok := (*summaryPage.Rows[0].ToolCalls)[0].(map[string]interface{})
	if !ok {
		t.Fatalf("summary tool call is not an object: %#v", (*summaryPage.Rows[0].ToolCalls)[0])
	}
	if _, hasArgs := summaryCall["arguments"]; hasArgs {
		t.Fatalf("default transcript list must stay compact and omit arguments: %#v", summaryCall)
	}

	hydratedPage, _, _ := listMessagesCursorQuery(t, DB, owner, chat.UUID, "limit=10&hydrate_tool_calls=true")
	if len(hydratedPage.Rows) != 1 || hydratedPage.Rows[0].ToolCalls == nil || len(*hydratedPage.Rows[0].ToolCalls) != 1 {
		t.Fatalf("expected one hydrated tool call, got %#v", hydratedPage.Rows)
	}
	hydratedCall, ok := (*hydratedPage.Rows[0].ToolCalls)[0].(map[string]interface{})
	if !ok {
		t.Fatalf("hydrated tool call is not an object: %#v", (*hydratedPage.Rows[0].ToolCalls)[0])
	}
	args, ok := hydratedCall["arguments"].(map[string]interface{})
	if !ok || args["path"] != "backend/main.go" {
		t.Fatalf("hydrated arguments lost: %#v", hydratedCall["arguments"])
	}
	if got, _ := hydratedCall["result"].(string); got != "package main" {
		t.Fatalf("hydrated result = %#v, want package main", hydratedCall["result"])
	}
	if _, hasBytes := hydratedCall["arguments_bytes"]; hasBytes {
		t.Fatalf("hydrated call must not keep the summary byte marker: %#v", hydratedCall)
	}
}
