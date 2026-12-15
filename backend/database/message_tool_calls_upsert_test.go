package database

import (
	"testing"
)

// ci#1581: a second write of the same (message_id, ordinal) slot must converge
// instead of violating idx_message_tool_call_ordinal. This drives the upsert
// directly (no preceding hard delete) so the ON CONFLICT clause is what keeps
// the write idempotent when two writers race.
func TestUpsertToolCallDetailsReplacesConflictingRow(t *testing.T) {
	DB := toolCallDetailTestDB(t)

	first := []MessageToolCallDetail{{Ordinal: 0, CallId: "call-1", Name: "coder_bash", Status: "completed"}}
	if err := upsertToolCallDetails(DB, 90001, first); err != nil {
		t.Fatalf("first store failed: %v", err)
	}

	second := []MessageToolCallDetail{{Ordinal: 0, CallId: "call-1", Name: "coder_read", Status: "completed"}}
	if err := upsertToolCallDetails(DB, 90001, second); err != nil {
		t.Fatalf("re-store hit the unique index instead of upserting (ci#1581): %v", err)
	}

	var rows []MessageToolCallDetail
	if err := DB.Where("message_id = ?", 90001).Find(&rows).Error; err != nil {
		t.Fatalf("failed to read details: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected exactly one live detail row, got %d", len(rows))
	}
	if rows[0].Name != "coder_read" {
		t.Fatalf("upsert did not take the new value, name=%q", rows[0].Name)
	}
}

// ci#1581: the reported crash state is a soft-deleted tombstone on the unique
// index. Re-storing the same message must resurrect it, not panic at boot.
func TestUpsertToolCallDetailsResurrectsSoftDeletedTombstone(t *testing.T) {
	DB := toolCallDetailTestDB(t)

	seed := []MessageToolCallDetail{{Ordinal: 0, CallId: "call-1", Name: "coder_bash", Status: "completed"}}
	if err := upsertToolCallDetails(DB, 90002, seed); err != nil {
		t.Fatalf("seed store failed: %v", err)
	}

	// Soft delete: the row stays in the table and keeps occupying
	// (message_id, ordinal) because the index does not include deleted_at.
	if err := DB.Where("message_id = ?", 90002).Delete(&MessageToolCallDetail{}).Error; err != nil {
		t.Fatalf("failed to soft-delete the detail row: %v", err)
	}
	var tombstones int64
	if err := DB.Unscoped().Model(&MessageToolCallDetail{}).Where("message_id = ?", 90002).Count(&tombstones).Error; err != nil {
		t.Fatalf("failed to count tombstones: %v", err)
	}
	if tombstones != 1 {
		t.Fatalf("expected one tombstone row, got %d", tombstones)
	}

	replay := []MessageToolCallDetail{{Ordinal: 0, CallId: "call-1", Name: "coder_bash", Status: "completed"}}
	if err := upsertToolCallDetails(DB, 90002, replay); err != nil {
		t.Fatalf("re-store over a soft-deleted tombstone failed (ci#1581): %v", err)
	}

	var live []MessageToolCallDetail
	if err := DB.Where("message_id = ?", 90002).Find(&live).Error; err != nil {
		t.Fatalf("failed to read resurrected details: %v", err)
	}
	if len(live) != 1 {
		t.Fatalf("expected the tombstone to be resurrected, got %d live rows", len(live))
	}
}
