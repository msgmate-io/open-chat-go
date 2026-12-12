package database

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Streaming delta kinds (ci#1282).
const (
	StreamDeltaKindText      = "text"
	StreamDeltaKindReasoning = "reasoning"
	StreamDeltaKindToolCall  = "tool_call"
)

// StreamDeltaBatchInsertLimit caps rows per insert statement.
const StreamDeltaBatchInsertLimit = 100

// StreamDelta is one append-only live-streaming delta.
//
// Before ci#1282 every second of streaming rewrote the whole streaming_messages
// row (accumulated text plus the full reasoning/tool_calls JSONB arrays), which
// rewrote TOAST-chunked values and generated WAL for data the client already
// had. Deltas are inserted once per tick and folded back into the snapshot row
// only every checkpoint window, then deleted, so the table stays bounded.
type StreamDelta struct {
	Model
	ChatId uint `gorm:"index" json:"-"`
	// (session_id, seq, kind, item) is unique, so replaying a tick refreshes the
	// payload instead of inserting a duplicate: that is what keeps
	// `GET /messages/streaming?after_seq=N` free of dup/gap.
	SessionID string `gorm:"size:128;uniqueIndex:idx_stream_deltas_session_seq_kind,priority:1" json:"session_id"`
	Seq       int64  `gorm:"uniqueIndex:idx_stream_deltas_session_seq_kind,priority:2" json:"seq"`
	Kind      string `gorm:"size:32;uniqueIndex:idx_stream_deltas_session_seq_kind,priority:3" json:"kind"`
	Item      int    `gorm:"uniqueIndex:idx_stream_deltas_session_seq_kind,priority:4" json:"item"`
	Payload   string `gorm:"type:jsonb" json:"payload"`
}

// TableName pins the table name.
func (StreamDelta) TableName() string { return "stream_deltas" }

// AppendStreamDeltas inserts deltas in bounded batches; conflicting
// (session_id, seq, kind, item) rows are refreshed, so replays are idempotent.
func AppendStreamDeltas(db *gorm.DB, deltas []StreamDelta) error {
	if db == nil || len(deltas) == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "session_id"}, {Name: "seq"}, {Name: "kind"}, {Name: "item"}},
		DoUpdates: clause.AssignmentColumns([]string{"payload", "chat_id"}),
	}).CreateInBatches(&deltas, StreamDeltaBatchInsertLimit).Error
}

// StreamDeltasAfter returns the deltas of a session with seq > afterSeq in
// replay order, i.e. only what a reconnecting client missed.
func StreamDeltasAfter(db *gorm.DB, sessionID string, afterSeq int64, limit int) ([]StreamDelta, error) {
	if db == nil || sessionID == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var deltas []StreamDelta
	err := db.Where("session_id = ? AND seq > ?", sessionID, afterSeq).
		Order("seq ASC, item ASC, id ASC").
		Limit(limit).
		Find(&deltas).Error
	return deltas, err
}

// DeleteStreamDeltasThrough hard-deletes the deltas of a session up to seq.
// They are redundant once the checkpoint row carries that state.
func DeleteStreamDeltasThrough(db *gorm.DB, sessionID string, seq int64) error {
	if db == nil || sessionID == "" {
		return nil
	}
	return db.Unscoped().Where("session_id = ? AND seq <= ?", sessionID, seq).Delete(&StreamDelta{}).Error
}

// DeleteStreamDeltasForSession drops every delta of a session (stream end).
func DeleteStreamDeltasForSession(db *gorm.DB, sessionID string) error {
	if db == nil || sessionID == "" {
		return nil
	}
	return db.Unscoped().Where("session_id = ?", sessionID).Delete(&StreamDelta{}).Error
}

// PruneStreamDeltasBefore reaps deltas of streams that died without a dispose.
func PruneStreamDeltasBefore(db *gorm.DB, cutoff time.Time) (int64, error) {
	if db == nil {
		return 0, nil
	}
	result := db.Unscoped().Where("created_at < ?", cutoff).Delete(&StreamDelta{})
	return result.RowsAffected, result.Error
}
