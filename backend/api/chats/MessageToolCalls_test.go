package chats

// ci#1283: the transcript list only carries a compact tool-call summary, so
// expanding a tool widget fetches the full payloads from this route. These
// tests pin the endpoint contract: participant scoping, hydration from
// message_tool_call_details, legacy inline messages, and the row cap.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/database"

	"gorm.io/gorm"
)

func seedToolCallsMessage(t *testing.T, DB *gorm.DB, chat database.Chat, sender, receiver *database.User, calls []json.RawMessage) database.Message {
	t.Helper()
	text := "coder turn"
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   sender.ID,
		ReceiverId: receiver.ID,
		DataType:   "text",
		Text:       &text,
		ToolCalls:  &calls,
	}
	if err := DB.Create(&message).Error; err != nil {
		t.Fatalf("failed to create message: %v", err)
	}
	return message
}

func rawToolCall(t *testing.T, id, name string, args map[string]interface{}, result interface{}) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(map[string]interface{}{
		"id":        id,
		"name":      name,
		"status":    "succeeded",
		"arguments": args,
		"result":    result,
	})
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	return encoded
}

func getToolCallsDetail(t *testing.T, DB *gorm.DB, user *database.User, chatUUID, messageUUID string) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/v1/chats/" + chatUUID + "/messages/" + messageUUID + "/tool-calls"
	req := httptest.NewRequest("GET", target, nil)
	req.SetPathValue("chat_uuid", chatUUID)
	req.SetPathValue("message_uuid", messageUUID)
	req = withActionTasksUser(req, DB, user)
	rr := httptest.NewRecorder()
	h := &ChatsHandler{}
	h.GetMessageToolCalls(rr, req)
	return rr
}

func decodeToolCallsDetail(t *testing.T, rr *httptest.ResponseRecorder) MessageToolCallsDetailResponse {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var out MessageToolCallsDetailResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	return out
}

func TestGetMessageToolCallsHydratesFullPayloads(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "toolcalls-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "toolcalls-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "interaction")

	calls := []json.RawMessage{
		rawToolCall(t, "call-1", "coder_bash", map[string]interface{}{"command": "go test ./..."}, `{"exit_code":0,"stdout":"ok"}`),
		rawToolCall(t, "call-2", "coder_read", map[string]interface{}{"path": "backend/main.go"}, "package main"),
	}
	message := seedToolCallsMessage(t, DB, chat, bot, owner, calls)

	// The write hook must have moved the blobs off the hot row; otherwise this
	// endpoint would not be needed and the test would pass for the wrong reason.
	var stored database.Message
	if err := DB.First(&stored, message.ID).Error; err != nil {
		t.Fatalf("reload message: %v", err)
	}
	if stored.ToolCalls == nil || len(*stored.ToolCalls) != len(calls) {
		t.Fatalf("summary lost tool calls: %+v", stored.ToolCalls)
	}
	var summaryEntry map[string]interface{}
	if err := json.Unmarshal((*stored.ToolCalls)[0], &summaryEntry); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if _, ok := summaryEntry["arguments"]; ok {
		t.Fatalf("summary still carries arguments: %s", (*stored.ToolCalls)[0])
	}

	out := decodeToolCallsDetail(t, getToolCallsDetail(t, DB, owner, chat.UUID, message.UUID))
	if out.MessageUUID != message.UUID {
		t.Fatalf("wrong message uuid echoed: %q", out.MessageUUID)
	}
	if out.Truncated {
		t.Fatal("expected both tool calls to fit")
	}
	if len(out.ToolCalls) != len(calls) {
		t.Fatalf("expected %d tool calls, got %d", len(calls), len(out.ToolCalls))
	}

	var first map[string]interface{}
	if err := json.Unmarshal(out.ToolCalls[0], &first); err != nil {
		t.Fatalf("decode hydrated call: %v", err)
	}
	args, ok := first["arguments"].(map[string]interface{})
	if !ok || args["command"] != "go test ./..." {
		t.Fatalf("hydrated call lost arguments: %#v", first)
	}
	if first["result"] != `{"exit_code":0,"stdout":"ok"}` {
		t.Fatalf("hydrated call lost result: %#v", first)
	}
	if _, ok := first["arguments_bytes"]; ok {
		t.Fatalf("hydrated call must not keep the summary byte marker: %#v", first)
	}
	if _, ok := first["result_bytes"]; ok {
		t.Fatalf("hydrated call must not keep the summary byte marker: %#v", first)
	}

	var second map[string]interface{}
	if err := json.Unmarshal(out.ToolCalls[1], &second); err != nil {
		t.Fatalf("decode hydrated call: %v", err)
	}
	if second["result"] != "package main" {
		t.Fatalf("second hydrated call lost result: %#v", second)
	}
}

func TestGetMessageToolCallsSupportsLegacyInlineMessages(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "toolcalls-legacy-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "toolcalls-legacy-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	inline := []json.RawMessage{
		rawToolCall(t, "call-legacy", "coder_bash", map[string]interface{}{"command": "pwd"}, "ok"),
	}
	text := "legacy"
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   bot.ID,
		ReceiverId: owner.ID,
		DataType:   "text",
		Text:       &text,
		ToolCalls:  &inline,
	}
	message.UUID = "11111111-1111-4111-8111-111111111111"
	// Skip the AfterCreate hook so the row keeps the legacy inline payload and
	// has no detail rows, like a message written before ci#1283.
	if err := DB.Session(&gorm.Session{SkipHooks: true}).Create(&message).Error; err != nil {
		t.Fatalf("create legacy message: %v", err)
	}

	out := decodeToolCallsDetail(t, getToolCallsDetail(t, DB, owner, chat.UUID, message.UUID))
	if len(out.ToolCalls) != 1 {
		t.Fatalf("expected the legacy call to pass through, got %d", len(out.ToolCalls))
	}
	var call map[string]interface{}
	if err := json.Unmarshal(out.ToolCalls[0], &call); err != nil {
		t.Fatalf("decode legacy call: %v", err)
	}
	if call["result"] != "ok" {
		t.Fatalf("legacy inline result was lost: %#v", call)
	}
}

func TestGetMessageToolCallsScopesToParticipants(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "toolcalls-scope-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "toolcalls-scope-bot@example.com", false)
	stranger := createUserForChatsTest(t, DB, "toolcalls-scope-stranger@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")
	message := seedToolCallsMessage(t, DB, chat, bot, owner, []json.RawMessage{
		rawToolCall(t, "call-1", "coder_bash", map[string]interface{}{"command": "ls"}, "ok"),
	})

	// The partner can read the same message.
	out := decodeToolCallsDetail(t, getToolCallsDetail(t, DB, bot, chat.UUID, message.UUID))
	if len(out.ToolCalls) != 1 {
		t.Fatalf("partner should see the tool call, got %d", len(out.ToolCalls))
	}

	// A non-participant cannot resolve the chat; the scoped lookup reports it
	// as invalid rather than leaking its existence.
	rr := getToolCallsDetail(t, DB, stranger, chat.UUID, message.UUID)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a non-participant, got %d: %s", rr.Code, rr.Body.String())
	}

	// A message uuid from another chat is not found under this chat.
	otherChat := createChatOfType(t, DB, owner, bot, "conversation")
	foreign := seedToolCallsMessage(t, DB, otherChat, bot, owner, []json.RawMessage{
		rawToolCall(t, "call-2", "coder_bash", map[string]interface{}{"command": "id"}, "ok"),
	})
	rr = getToolCallsDetail(t, DB, owner, chat.UUID, foreign.UUID)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for a foreign message, got %d: %s", rr.Code, rr.Body.String())
	}

	// Malformed uuids are rejected before any query runs.
	rr = getToolCallsDetail(t, DB, owner, "not-a-uuid", message.UUID)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a malformed chat uuid, got %d", rr.Code)
	}
	rr = getToolCallsDetail(t, DB, owner, chat.UUID, "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a missing message uuid, got %d", rr.Code)
	}
	rr = getToolCallsDetail(t, DB, owner, chat.UUID, "not-a-uuid")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a malformed message uuid, got %d", rr.Code)
	}
}

func TestGetMessageToolCallsCapsLargeTurns(t *testing.T) {
	DB := setupChatsTestDB(t)
	owner := createUserForChatsTest(t, DB, "toolcalls-cap-owner@example.com", false)
	bot := createUserForChatsTest(t, DB, "toolcalls-cap-bot@example.com", false)
	chat := createChatOfType(t, DB, owner, bot, "conversation")

	calls := make([]json.RawMessage, 0, MessageToolCallsMaxRows+1)
	for i := 0; i < MessageToolCallsMaxRows+1; i++ {
		calls = append(calls, rawToolCall(
			t,
			fmt.Sprintf("call-%d", i),
			"coder_bash",
			map[string]interface{}{"command": fmt.Sprintf("echo %d", i)},
			"ok",
		))
	}
	message := seedToolCallsMessage(t, DB, chat, bot, owner, calls)

	out := decodeToolCallsDetail(t, getToolCallsDetail(t, DB, owner, chat.UUID, message.UUID))
	if len(out.ToolCalls) != MessageToolCallsMaxRows {
		t.Fatalf("expected the row cap %d, got %d", MessageToolCallsMaxRows, len(out.ToolCalls))
	}
	if !out.Truncated {
		t.Fatal("expected truncated=true when more calls exist than the row cap")
	}
}
