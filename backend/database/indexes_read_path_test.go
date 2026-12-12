package database

import (
	"strings"
	"testing"

	"gorm.io/gorm"
)

// TestReadPathHygieneIndexesCreated pins ci#1284: the read-path hygiene indexes
// must exist after the every-boot index migration.
func TestReadPathHygieneIndexesCreated(t *testing.T) {
	db := setupIndexMigrationTestDB(t)

	for _, idx := range readPathHygieneIndexes {
		if !db.Migrator().HasIndex(idx.Table, idx.Name) {
			t.Fatalf("expected index %s on table %s after migration", idx.Name, idx.Table)
		}
	}

	// The migration runs on every boot; a second pass must stay a no-op and must
	// not touch the data it deduped the first time around.
	before := countSnapshots(t, db, true)
	if err := (IndexMigration{}).Migrate(db); err != nil {
		t.Fatalf("second IndexMigration run failed: %v", err)
	}
	if after := countSnapshots(t, db, true); after != before {
		t.Fatalf("re-running the index migration changed the live snapshot count: %d -> %d", before, after)
	}
}

// countSnapshots counts live (or all, including soft-deleted) snapshots.
func countSnapshots(t *testing.T, db *gorm.DB, liveOnly bool) int64 {
	t.Helper()
	q := db.Model(&StreamingMessage{})
	if !liveOnly {
		q = q.Unscoped()
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	return n
}

// TestReadPathHygieneUniqueLiveSnapshotPerSession pins the uniqueness contract
// of ci#1284: at most one *live* snapshot row may exist per stream session, so a
// duplicated stream start cannot leave two concurrent snapshots. Soft-deleted
// history rows are excluded from the index on purpose - a session that was swept
// must be restartable.
func TestReadPathHygieneUniqueLiveSnapshotPerSession(t *testing.T) {
	db := setupIndexMigrationTestDB(t)

	live := &StreamingMessage{ChatId: 1, SessionID: "sess-dup", SenderId: 1, ReceiverId: 2}
	if err := db.Create(live).Error; err != nil {
		t.Fatalf("create first live snapshot: %v", err)
	}

	duplicate := &StreamingMessage{ChatId: 1, SessionID: "sess-dup", SenderId: 1, ReceiverId: 2}
	if err := db.Create(duplicate).Error; err == nil {
		t.Fatalf("a second live snapshot for the same session must be rejected by the unique index")
	}

	// Soft-deleting the live row (what the stale-snapshot sweeper does) frees
	// the session: a restart with the same session id must be insertable.
	if err := db.Unscoped().Delete(&StreamingMessage{}, live.ID).Error; err != nil {
		t.Fatalf("soft delete live snapshot: %v", err)
	}
	restart := &StreamingMessage{ChatId: 1, SessionID: "sess-dup", SenderId: 1, ReceiverId: 2}
	if err := db.Create(restart).Error; err != nil {
		t.Fatalf("a restart after the sweeper soft-deleted the snapshot must be allowed: %v", err)
	}

	// Empty session ids are not snapshots and stay unconstrained.
	for i := 0; i < 2; i++ {
		row := &StreamingMessage{ChatId: 1, SessionID: "", SenderId: 1, ReceiverId: 2}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("rows without a session id must not be subject to the unique index: %v", err)
		}
	}
}

// TestReadPathHygieneDedupePassOnLegacyDuplicates covers the upgrade path: a
// database written before ci#1284 may carry several live snapshots for one
// session. The migration must soft-delete all but the newest row and still create
// the unique index instead of failing startup.
func TestReadPathHygieneDedupePassOnLegacyDuplicates(t *testing.T) {
	db := setupIndexMigrationTestDB(t)

	// Simulate the pre-ci#1284 schema: no unique index yet.
	if err := db.Migrator().DropIndex("streaming_messages", "idx_streaming_messages_session_id_unique"); err != nil {
		t.Fatalf("drop unique index to simulate the legacy schema: %v", err)
	}
	for i := 0; i < 3; i++ {
		row := &StreamingMessage{ChatId: 1, SessionID: "legacy-sess", SenderId: 1, ReceiverId: 2, Seq: int64(i)}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("insert legacy duplicate snapshot %d: %v", i, err)
		}
	}

	if err := (IndexMigration{}).Migrate(db); err != nil {
		t.Fatalf("migration over legacy duplicates must succeed: %v", err)
	}
	if !db.Migrator().HasIndex("streaming_messages", "idx_streaming_messages_session_id_unique") {
		t.Fatalf("unique session index was not created over the deduped table")
	}

	var liveCount int64
	if err := db.Model(&StreamingMessage{}).Where("session_id = ?", "legacy-sess").Count(&liveCount).Error; err != nil {
		t.Fatalf("count live snapshots: %v", err)
	}
	if liveCount != 1 {
		t.Fatalf("expected exactly 1 live snapshot after the dedupe pass, got %d", liveCount)
	}

	// The surviving row must be the newest one - the start path resumes it.
	var survivor StreamingMessage
	if err := db.Where("session_id = ?", "legacy-sess").First(&survivor).Error; err != nil {
		t.Fatalf("reload surviving snapshot: %v", err)
	}
	if survivor.Seq != 2 {
		t.Fatalf("dedupe pass kept the wrong row: seq=%d, want 2 (newest)", survivor.Seq)
	}
}

// TestReadPathHygieneUsesUpdatedAtIndex pins the sweeper read path: the stale
// snapshot sweep filters on updated_at, and it used to be a full table scan.
func TestReadPathHygieneUsesUpdatedAtIndex(t *testing.T) {
	db := setupIndexMigrationTestDB(t)
	seedIndexMigrationRows(t, db)

	plan := explainQueryPlan(t, db,
		"SELECT id FROM streaming_messages WHERE deleted_at IS NULL AND updated_at < ?",
		"2000-01-01",
	)
	if !strings.Contains(plan, "idx_streaming_messages_updated_at") {
		t.Fatalf("expected the stale snapshot sweep to use an updated_at index, plan was:\n%s", plan)
	}
}
