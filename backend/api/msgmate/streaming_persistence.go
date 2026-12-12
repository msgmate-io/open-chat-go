package msgmate

import (
	"encoding/json"
	"errors"
	"time"

	"backend/database"

	"gorm.io/gorm"

	"backend/logging"
)

const (
	// streamingSnapshotMinInterval throttles DB writes of the in-flight
	// streaming snapshot. One small row update per second per active stream
	// is negligible next to the SSE traffic itself.
	streamingSnapshotMinInterval = 1 * time.Second
	// streamingSnapshotStaleAfter marks hydrated snapshots as stale clientside.
	streamingSnapshotStaleAfter = 5 * time.Minute
)

// partialMessagePersister keeps a throttled snapshot of the currently
// streamed bot message in the streaming_messages table. It is a no-op when no
// global DB handle is available. All methods are safe to call on a nil
// receiver.
type partialMessagePersister struct {
	db        *gorm.DB
	chatUUID  string
	sessionID string
	senderID  uint
	chatID    uint
	rowID     uint
	lastFlush time.Time
	dirty     bool
}

// newPartialMessagePersister resolves the chat and creates (or resumes) the
// initial snapshot row. Returns nil when persistence is not possible (no DB
// handle, unknown chat); callers must therefore nil-check.
//
// ci#1284: live streaming_messages rows are unique per session
// (idx_streaming_messages_session_id_unique), so a duplicated stream start - a
// double POST, a retried completion after a worker restart, two workers racing
// on the same session - cannot leave two concurrent snapshots for one session.
// The start is therefore an idempotent "resume or create": the newest row of the
// session is reused (un-deleted if the sweeper soft-deleted it, ownership
// refreshed) instead of inserting a second row, and a concurrent create that
// loses the unique-index race is resolved by reading back the winner's row.
func newPartialMessagePersister(chatUUID, sessionID string, senderID uint) *partialMessagePersister {
	db := database.GetGlobalDB()
	if db == nil || chatUUID == "" || sessionID == "" {
		return nil
	}
	var chat database.Chat
	if err := db.Where("uuid = ?", chatUUID).First(&chat).Error; err != nil {
		return nil
	}
	row := &database.StreamingMessage{
		ChatId:    chat.ID,
		SessionID: sessionID,
		SenderId:  senderID,
	}
	if chat.User1Id == senderID {
		row.ReceiverId = chat.User2Id
	} else {
		row.ReceiverId = chat.User1Id
	}

	if existing, found := streamingSnapshotBySession(db, sessionID); found {
		resumeStreamingSnapshot(db, chatUUID, existing.ID, row)
		return newPersisterForRow(db, chatUUID, sessionID, senderID, chat.ID, existing.ID)
	}

	if err := db.Create(row).Error; err != nil {
		// A concurrent start won the unique-index race: resume its row instead
		// of reporting a persistence failure.
		if existing, found := streamingSnapshotBySession(db, sessionID); found {
			return newPersisterForRow(db, chatUUID, sessionID, senderID, chat.ID, existing.ID)
		}
		logging.Errorf("streaming persistence: failed to create snapshot row (chat %s): %v", chatUUID, err)
		return nil
	}
	return newPersisterForRow(db, chatUUID, sessionID, senderID, chat.ID, row.ID)
}

// newPersisterForRow binds a persister to an existing snapshot row.
func newPersisterForRow(db *gorm.DB, chatUUID, sessionID string, senderID, chatID, rowID uint) *partialMessagePersister {
	return &partialMessagePersister{
		db:        db,
		chatUUID:  chatUUID,
		sessionID: sessionID,
		senderID:  senderID,
		chatID:    chatID,
		rowID:     rowID,
		lastFlush: time.Now(),
	}
}

// streamingSnapshotBySession returns the newest snapshot row of a stream session.
// Unscoped on purpose: the sweeper soft-deletes abandoned snapshots, and a swept
// row must be resumed (not duplicated) when the same session starts again.
func streamingSnapshotBySession(db *gorm.DB, sessionID string) (*database.StreamingMessage, bool) {
	var existing database.StreamingMessage
	err := db.Unscoped().Where("session_id = ?", sessionID).Order("id DESC").First(&existing).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logging.Errorf("streaming persistence: failed to look up snapshot by session %s: %v", sessionID, err)
		}
		return nil, false
	}
	return &existing, true
}

// resumeStreamingSnapshot turns a resumed row back into the live snapshot of the
// current stream start: it un-deletes the row (a swept snapshot becomes live
// again) and keeps it pointing at the chat/participants of this start.
func resumeStreamingSnapshot(db *gorm.DB, chatUUID string, rowID uint, row *database.StreamingMessage) {
	err := db.Unscoped().Model(&database.StreamingMessage{}).Where("id = ?", rowID).Updates(map[string]interface{}{
		"chat_id":     row.ChatId,
		"sender_id":   row.SenderId,
		"receiver_id": row.ReceiverId,
		"deleted_at":  nil,
	}).Error
	if err != nil {
		logging.Errorf("streaming persistence: failed to resume snapshot row (chat %s): %v", chatUUID, err)
	}
}

// snapshot persists the accumulated stream state, throttled to at most one
// write per streamingSnapshotMinInterval. seq is the current partial-message
// sequence number so clients can reconcile hydrated snapshots with
// subsequent live deltas.
//
// It reports whether this call actually flushed, which is what the fine
// grained stream channel (ci#1104) uses as its reconcile floor: the existing
// 1s persistence tick doubles as the snapshot cadence, so no second timer is
// introduced.
func (p *partialMessagePersister) snapshot(seq int64, text string, reasoning []string, toolCalls []interface{}) bool {
	if p == nil {
		return false
	}
	p.dirty = true
	if time.Since(p.lastFlush) < streamingSnapshotMinInterval {
		return false
	}
	p.flush(seq, text, reasoning, toolCalls)
	return true
}

// flushNow writes the snapshot regardless of throttling.
func (p *partialMessagePersister) flushNow(seq int64, text string, reasoning []string, toolCalls []interface{}) {
	if p == nil {
		return
	}
	p.flush(seq, text, reasoning, toolCalls)
}

func (p *partialMessagePersister) flush(seq int64, text string, reasoning []string, toolCalls []interface{}) {
	toolCallsJSON := make([]json.RawMessage, 0, len(toolCalls))
	for _, toolCall := range toolCalls {
		encoded, err := json.Marshal(toolCall)
		if err != nil {
			continue
		}
		toolCallsJSON = append(toolCallsJSON, encoded)
	}

	updates := map[string]interface{}{
		"seq":  seq,
		"text": text,
	}
	// GORM map updates bypass the struct field JSON serializers, so []string /
	// []json.RawMessage values reach the driver as raw slices. SQLite rejects
	// that with "SQL logic error: row value misused (1)" and silently drops the
	// snapshot, which loses the tool-call state for every tool-using bot. Marshal
	// the JSON columns explicitly so the stored text matches what the field
	// serializer writes and reads back.
	if reasoningJSON, err := json.Marshal(reasoning); err != nil {
		logging.Errorf("streaming persistence: failed to marshal reasoning (chat %s): %v", p.chatUUID, err)
	} else {
		updates["reasoning"] = string(reasoningJSON)
	}
	if len(toolCallsJSON) > 0 {
		if encoded, err := json.Marshal(toolCallsJSON); err != nil {
			logging.Errorf("streaming persistence: failed to marshal tool calls (chat %s): %v", p.chatUUID, err)
		} else {
			updates["tool_calls"] = string(encoded)
		}
	}

	result := p.db.Model(&database.StreamingMessage{}).Where("id = ?", p.rowID).Updates(updates)
	if result.Error != nil {
		logging.Errorf("streaming persistence: failed to update snapshot (chat %s): %v", p.chatUUID, result.Error)
		return
	}
	p.lastFlush = time.Now()
	p.dirty = false
}

// dispose removes the snapshot row once the final message has been persisted.
func (p *partialMessagePersister) dispose() {
	if p == nil {
		return
	}
	if err := p.db.Unscoped().Delete(&database.StreamingMessage{}, p.rowID).Error; err != nil {
		logging.Errorf("streaming persistence: failed to delete snapshot row (chat %s): %v", p.chatUUID, err)
	}
}

// CleanStaleStreamingMessages removes snapshot rows that were never disposed
// (e.g. after a worker crash) and are older than streamingSnapshotStaleAfter.
//
// It runs off the request path (see StartStreamingSnapshotSweeper): the
// streaming GET used to run this DELETE on every request, which turned a
// latency-critical read into a write and locked streaming_messages rows.
func CleanStaleStreamingMessages() {
	db := database.GetGlobalDB()
	if db == nil {
		return
	}
	cutoff := time.Now().Add(-streamingSnapshotStaleAfter)
	if err := db.Unscoped().Where("updated_at < ?", cutoff).Delete(&database.StreamingMessage{}).Error; err != nil {
		logging.Errorf("streaming persistence: stale snapshot cleanup failed: %v", err)
	}
}

// DefaultStreamingSnapshotSweepInterval is how often abandoned streaming
// snapshots are removed. Stale rows are older than streamingSnapshotStaleAfter,
// so a minute is safely below that window.
const DefaultStreamingSnapshotSweepInterval = time.Minute

// StartStreamingSnapshotSweeper sweeps abandoned streaming snapshots on a
// ticker off the request path. It runs once immediately, then every interval.
// The returned function stops the sweeper.
func StartStreamingSnapshotSweeper(interval time.Duration) func() {
	if interval <= 0 {
		interval = DefaultStreamingSnapshotSweepInterval
	}
	CleanStaleStreamingMessages()
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				CleanStaleStreamingMessages()
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop) }
}
