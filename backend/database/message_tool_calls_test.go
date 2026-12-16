package database

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

func toolCallDetailTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	DB := SetupTestDatabase(t, DBConfig{Backend: "sqlite", FilePath: filepath.Join(t.TempDir(), "tool-calls.db")})
	if err := DB.AutoMigrate(&User{}, &Chat{}, &Message{}, &MessageToolCallDetail{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	return DB
}

// legacyToolCalls is the pre-ci#1283 shape: arguments and result live inline on
// the message row, which is exactly what inflated every transcript scan.
func legacyToolCalls(t *testing.T) []json.RawMessage {
	t.Helper()
	result := "x"
	for i := 0; i < MessageToolCallResultCapBytes/64; i++ {
		result += "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	}
	encoded, err := json.Marshal([]map[string]interface{}{
		{
			"id":        "call-1",
			"name":      "coder_bash",
			"status":    "completed",
			"arguments": map[string]interface{}{"commands": []string{"ls"}},
			"result":    result,
		},
		{
			"id":        "call-2",
			"name":      "coder_read",
			"status":    "completed",
			"arguments": map[string]interface{}{"path": "main.go"},
			"result":    "package main",
		},
	})
	if err != nil {
		t.Fatalf("marshal legacy tool calls: %v", err)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("unmarshal legacy tool calls: %v", err)
	}
	return raw
}

func seedToolCallMessage(t *testing.T, DB *gorm.DB, raw []json.RawMessage) Message {
	t.Helper()
	sender := User{Username: "sender"}
	sender.UUID = "sender-uuid"
	if err := DB.Create(&sender).Error; err != nil {
		t.Fatalf("create sender: %v", err)
	}
	chat := Chat{User1Id: sender.ID, User2Id: sender.ID}
	if err := DB.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	message := Message{SenderId: sender.ID, ReceiverId: sender.ID, ChatId: chat.ID, ToolCalls: &raw}
	message.UUID = "message-a"
	if err := DB.Create(&message).Error; err != nil {
		t.Fatalf("create message: %v", err)
	}
	return message
}

// TestMessageToolCallSplitMovesBlobsOffTheRow is the ci#1283 core assertion:
// the hot row keeps a compact summary, the blobs move to the detail table, and
// hydrating gives back the identical user-visible structure.
func TestMessageToolCallSplitMovesBlobsOffTheRow(t *testing.T) {
	DB := toolCallDetailTestDB(t)
	raw := legacyToolCalls(t)
	message := seedToolCallMessage(t, DB, raw)

	var stored Message
	if err := DB.First(&stored, message.ID).Error; err != nil {
		t.Fatalf("reload message: %v", err)
	}
	if stored.ToolCalls == nil || len(*stored.ToolCalls) != 2 {
		t.Fatalf("summary lost tool calls: %+v", stored.ToolCalls)
	}
	compactBytes := 0
	for _, entry := range *stored.ToolCalls {
		compactBytes += len(entry)
		var parsed map[string]interface{}
		if err := json.Unmarshal(entry, &parsed); err != nil {
			t.Fatalf("summary entry is not json: %v", err)
		}
		if _, ok := parsed["arguments"]; ok {
			t.Fatalf("summary still carries arguments: %s", entry)
		}
		if _, ok := parsed["result"]; ok {
			t.Fatalf("summary still carries result: %s", entry)
		}
		if parsed["name"] == nil || parsed["status"] == nil {
			t.Fatalf("summary lost the fields the UI needs: %s", entry)
		}
	}
	legacyBytes := 0
	for _, entry := range raw {
		legacyBytes += len(entry)
	}
	if compactBytes*5 > legacyBytes {
		t.Fatalf("summary is not at least 80%% smaller: %d vs %d bytes", compactBytes, legacyBytes)
	}

	var details []MessageToolCallDetail
	if err := DB.Where("message_id = ?", message.ID).Order("ordinal ASC").Find(&details).Error; err != nil {
		t.Fatalf("load details: %v", err)
	}
	if len(details) != 2 {
		t.Fatalf("expected 2 detail rows, got %d", len(details))
	}
	if details[0].Name != "coder_bash" || details[0].CallId != "call-1" {
		t.Fatalf("detail lost identity: %+v", details[0])
	}
	if details[1].ResultTruncated {
		t.Fatalf("a small result must not be truncated")
	}
	if !details[0].ResultTruncated {
		t.Fatalf("an over-cap result must be truncated")
	}
	if details[0].ResultBytes <= MessageToolCallResultCapBytes {
		t.Fatalf("detail must keep the original byte size, got %d", details[0].ResultBytes)
	}

	hydrated, err := HydrateMessageToolCalls(DB, &stored)
	if err != nil {
		t.Fatalf("hydrate: %v", err)
	}
	if len(hydrated) != 2 {
		t.Fatalf("hydration lost tool calls: %d", len(hydrated))
	}
	var call map[string]interface{}
	if err := json.Unmarshal(hydrated[0], &call); err != nil {
		t.Fatalf("hydrated entry is not json: %v", err)
	}
	if call["arguments"] == nil {
		t.Fatalf("hydration lost arguments: %s", hydrated[0])
	}
	if _, ok := call["result"]; !ok {
		t.Fatalf("hydration lost the result: %s", hydrated[0])
	}
	var second map[string]interface{}
	if err := json.Unmarshal(hydrated[1], &second); err != nil {
		t.Fatalf("hydrated entry is not json: %v", err)
	}
	if second["result"] != "package main" {
		t.Fatalf("hydration changed a complete result: %v", second["result"])
	}
}

// TestMessageToolCallSplitIsIdempotent guards the backfill: running the
// migration twice must not duplicate or re-shrink anything.
func TestMessageToolCallSplitIsIdempotent(t *testing.T) {
	DB := toolCallDetailTestDB(t)
	message := seedToolCallMessage(t, DB, legacyToolCalls(t))

	if err := (MessageToolCallDetailMigration{}).Migrate(DB); err != nil {
		t.Fatalf("migration: %v", err)
	}
	var before []MessageToolCallDetail
	DB.Where("message_id = ?", message.ID).Find(&before)

	if err := (MessageToolCallDetailMigration{}).Migrate(DB); err != nil {
		t.Fatalf("second migration: %v", err)
	}
	var after []MessageToolCallDetail
	DB.Where("message_id = ?", message.ID).Find(&after)
	if len(before) != len(after) || len(after) != 2 {
		t.Fatalf("detail rows changed across migration passes: %d -> %d", len(before), len(after))
	}
}

// TestCapJSONBlobKeepsSmallPayloads pins the cap semantics used by the write
// guard: small values pass through untouched, over-cap values become a preview
// envelope that still reports its original size.
func TestCapJSONBlobKeepsSmallPayloads(t *testing.T) {
	small := json.RawMessage(`{"path":"main.go"}`)
	out, size, truncated := capJSONBlob(small, MessageToolCallResultCapBytes)
	if truncated || size != len(small) || string(out) != string(small) {
		t.Fatalf("small payload must pass through: %s %d %v", out, size, truncated)
	}

	big := json.RawMessage(`"` + repeatByte('a', MessageToolCallResultCapBytes*2) + `"`)
	out, size, truncated = capJSONBlob(big, MessageToolCallResultCapBytes)
	if !truncated || size != len(big) {
		t.Fatalf("over-cap payload must be truncated and sized: %d %d %v", len(out), size, truncated)
	}
	var envelope map[string]interface{}
	if err := json.Unmarshal(out, &envelope); err != nil {
		t.Fatalf("preview envelope is not json: %v", err)
	}
	if envelope["truncated"] != true {
		t.Fatalf("preview envelope lost the truncation flag: %s", out)
	}
}

// TestStoreMessageToolCallDetailsTwiceIsIdempotent is the ci#1581 regression
// guard. The boot migration re-stores the details of every message that still
// carries inline `arguments`/`result` blobs. The unique index on
// (message_id, ordinal) does not include deleted_at, so detail rows removed by
// a previous store kept occupying the index as soft-deleted tombstones and the
// re-insert died with SQLSTATE 23505, crash-looping the restarted pod on
// message 49402. Re-storing the same message must therefore stay collision
// free and leave no tombstones behind.
func TestStoreMessageToolCallDetailsTwiceIsIdempotent(t *testing.T) {
	DB := toolCallDetailTestDB(t)

	// Mirror the production constraint: a soft-deleted row still occupies the
	// unique index, which is what made the second store collide.
	if err := DB.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_message_tool_call_ordinal ON message_tool_call_details (message_id, ordinal)").Error; err != nil {
		t.Fatalf("create unique index: %v", err)
	}

	raw := legacyToolCalls(t)
	message := seedToolCallMessage(t, DB, raw)

	for attempt := 1; attempt <= 3; attempt++ {
		if err := StoreMessageToolCallDetails(DB, message.ID, raw); err != nil {
			t.Fatalf("store attempt %d: %v", attempt, err)
		}
	}

	var live []MessageToolCallDetail
	if err := DB.Where("message_id = ?", message.ID).Find(&live).Error; err != nil {
		t.Fatalf("load details: %v", err)
	}
	// legacyToolCalls holds two tool calls; repeated stores must not duplicate
	// or drop either of them.
	if len(live) != 2 {
		t.Fatalf("want 2 detail rows after repeated stores, got %d", len(live))
	}

	// A tombstone left behind would keep occupying the unique index and make
	// the next restart's re-store collide again.
	var tombstones int64
	if err := DB.Unscoped().Model(&MessageToolCallDetail{}).
		Where("message_id = ? AND deleted_at IS NOT NULL", message.ID).
		Count(&tombstones).Error; err != nil {
		t.Fatalf("count tombstones: %v", err)
	}
	if tombstones != 0 {
		t.Fatalf("store left %d soft-deleted detail row(s) behind", tombstones)
	}
}

func repeatByte(c byte, n int) string {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = c
	}
	return string(buf)
}
