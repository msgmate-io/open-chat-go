package chats

import (
	"strconv"
	"strings"
	"time"

	"backend/database"

	"gorm.io/gorm"
)

// DefaultMessageListLimit is the transcript window the UI paints first.
const DefaultMessageListLimit = 40

// messageCursor addresses one row in the shared `(created_at, id)` message order.
// It is the keyset equivalent of an OFFSET: "older than this row" stays stable
// while new messages are appended at the other end of the ordering (ci#1273).
type messageCursor struct {
	createdAt time.Time
	id        uint
}

// encode renders the cursor in the opaque `<created_at>|<id>` form returned as
// `next_before` and accepted as `?before=`.
func (c messageCursor) encode() string {
	return c.createdAt.UTC().Format(time.RFC3339Nano) + "|" + strconv.FormatUint(uint64(c.id), 10)
}

// parseMessageCursor parses the opaque `<created_at>|<id>` cursor form.
func parseMessageCursor(raw string) (messageCursor, bool) {
	raw = strings.TrimSpace(raw)
	sep := strings.LastIndex(raw, "|")
	if sep <= 0 || sep == len(raw)-1 {
		return messageCursor{}, false
	}
	createdAt, err := time.Parse(time.RFC3339Nano, raw[:sep])
	if err != nil {
		return messageCursor{}, false
	}
	id, err := strconv.ParseUint(raw[sep+1:], 10, 64)
	if err != nil || id == 0 {
		return messageCursor{}, false
	}
	return messageCursor{createdAt: createdAt, id: uint(id)}, true
}

// resolveMessageCursor accepts either cursor form: the opaque tuple this
// endpoint returns, or a plain message UUID looked up inside the chat so a
// client can page relative to a row it already holds. An unknown or foreign
// UUID is rejected instead of silently restarting from the newest page.
func resolveMessageCursor(DB *gorm.DB, chatID uint, raw string) (messageCursor, bool) {
	if cursor, ok := parseMessageCursor(raw); ok {
		return cursor, true
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return messageCursor{}, false
	}
	var message database.Message
	if err := DB.Where("chat_id = ?", chatID).Where("uuid = ?", raw).First(&message).Error; err != nil {
		return messageCursor{}, false
	}
	return messageCursor{createdAt: message.CreatedAt, id: message.ID}, true
}

// listMessagesCursorPage loads up to `limit` rows ordered strictly before the
// cursor (nil = newest page) and returns the cursor that addresses the oldest
// returned row. It runs no COUNT at all: one extra row answers "is there
// more", which is all a cursor client needs (ci#1273).
func listMessagesCursorPage(DB *gorm.DB, chatID uint, before *messageCursor, limit int) ([]database.Message, string, error) {
	rows := make([]database.Message, 0, limit+1)
	query := messageListQuery(DB, chatID)
	if before != nil {
		query = restrictToOlderThan(DB, query, *before)
	}
	if err := query.Order(messageListSort).Limit(limit + 1).Preload("Sender").Find(&rows).Error; err != nil {
		return nil, "", err
	}
	nextBefore := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		nextBefore = messageCursor{createdAt: last.CreatedAt, id: last.ID}.encode()
	}
	return rows, nextBefore, nil
}

// restrictToOlderThan restricts the query to rows strictly older than the
// cursor on the shared `(created_at, id)` order.
//
// SQLite has no native timestamp type: the driver stores and compares
// `created_at` as *text* in the process's local zone, so a bound value that is
// normalised to UTC is compared lexicographically against a row written as
// "2026-12-12 04:08:51+01:00" and sorts before it - page two matched nothing and
// the transcript silently stopped after the first window whenever the host was
// not running in UTC. Compare parsed `julianday()` values on SQLite (they honour
// the stored offset) and keep the plain comparison on Postgres, whose
// timestamptz column compares instants correctly (ci#1273).
func restrictToOlderThan(DB *gorm.DB, query *gorm.DB, cursor messageCursor) *gorm.DB {
	at := cursor.createdAt.UTC()
	if DB.Dialector.Name() == "sqlite" {
		return query.Where(
			"(julianday(created_at) < julianday(?) OR (julianday(created_at) = julianday(?) AND id < ?))",
			at, at, cursor.id)
	}
	return query.Where("(created_at < ? OR (created_at = ? AND id < ?))", at, at, cursor.id)
}

// messageListQuery is the chat-scoped transcript query shared by the offset and
// cursor paths. The filter has to exist before pagination runs: an unscoped
// handle counted every row in the shared messages table (ci#825).
func messageListQuery(DB *gorm.DB, chatID uint) *gorm.DB {
	return DB.Model(&database.Message{}).
		Where("chat_id = ?", chatID).
		Where("deleted_at IS NULL")
}
