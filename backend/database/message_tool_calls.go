package database

import (
	"encoding/json"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ci#1283: tool-call arguments and results are the largest and most numerous
// fields in coder chats (args + bash/read output + nested logs). Keeping them
// inline in `messages.tool_calls` made every transcript load detoast megabytes
// of JSONB even though the UI only needs a compact summary until a widget is
// expanded. The blobs now live in `message_tool_call_details` (one row per
// call, keyed by message_id + ordinal) and `messages.tool_calls` keeps a small
// summary array (everything except the two blobs, plus their byte sizes).
const (
	// MessageToolCallArgsCapBytes caps a stored argument blob. Arguments are
	// small in practice; a runaway one is truncated with a preview.
	MessageToolCallArgsCapBytes = 16 << 10
	// MessageToolCallResultCapBytes caps a stored tool result. A result above
	// the cap is stored as a truncated preview plus its original size, so one
	// runaway tool can never create a 10 MB row. The UI offers "view full
	// result" only when the detail row is complete (ResultTruncated false).
	MessageToolCallResultCapBytes = 64 << 10
	// MessageToolCallPreviewBytes is how much of an over-cap blob is kept.
	MessageToolCallPreviewBytes = 4 << 10
)

// MessageToolCallDetail holds the full arguments/result of a single tool call
// of one message. It is only read on demand (expanded widget, model context),
// never by the transcript list projection.
type MessageToolCallDetail struct {
	Model
	MessageId          uint    `json:"-" gorm:"uniqueIndex:idx_message_tool_call_ordinal"`
	Ordinal            int     `json:"ordinal" gorm:"uniqueIndex:idx_message_tool_call_ordinal"`
	CallId             string  `json:"call_id"`
	Name               string  `json:"name"`
	Status             string  `json:"status"`
	Arguments          JSONRaw `json:"arguments,omitempty" gorm:"type:jsonb"`
	ArgumentsBytes     int     `json:"arguments_bytes"`
	ArgumentsTruncated bool    `json:"arguments_truncated,omitempty"`
	Result             JSONRaw `json:"result,omitempty" gorm:"type:jsonb"`
	ResultBytes        int     `json:"result_bytes"`
	ResultTruncated    bool    `json:"result_truncated,omitempty"`
}

func (MessageToolCallDetail) TableName() string { return "message_tool_call_details" }

// isCompactToolCall reports whether a tool-call entry already carries no full
// blob, i.e. it was produced by SplitMessageToolCalls.
func isCompactToolCall(entry map[string]interface{}) bool {
	_, hasArgs := entry["arguments"]
	_, hasResult := entry["result"]
	return !hasArgs && !hasResult
}

// capJSONBlob returns a JSON-valid value for a blob above capBytes: a preview
// object that keeps the original size so the UI can offer a "view full" path.
// Values at or under the cap are returned unchanged.
func capJSONBlob(encoded json.RawMessage, capBytes int) (json.RawMessage, int, bool) {
	size := len(encoded)
	if capBytes <= 0 || size <= capBytes {
		return encoded, size, false
	}
	preview := encoded
	if len(preview) > MessageToolCallPreviewBytes {
		preview = preview[:MessageToolCallPreviewBytes]
	}
	truncated, err := json.Marshal(map[string]interface{}{
		"truncated":     true,
		"bytes":         size,
		"preview":       string(preview),
		"preview_bytes": len(preview),
	})
	if err != nil {
		return encoded, size, false
	}
	return truncated, size, true
}

// SplitMessageToolCalls splits a legacy `messages.tool_calls` array into the
// compact summary that stays on the hot message row and the detail rows that
// hold the blobs. All other fields of a call (id, name, status, confirmation,
// timing info, ...) stay in the summary so existing readers keep working.
//
// The function is idempotent: already compact entries pass through unchanged
// and produce no detail rows.
func SplitMessageToolCalls(raw []json.RawMessage) ([]json.RawMessage, []MessageToolCallDetail, error) {
	if len(raw) == 0 {
		return nil, nil, nil
	}
	summary := make([]json.RawMessage, 0, len(raw))
	details := make([]MessageToolCallDetail, 0, len(raw))

	for ordinal, entry := range raw {
		var parsed map[string]interface{}
		if err := json.Unmarshal(entry, &parsed); err != nil || parsed == nil {
			// Unparseable legacy entry: keep it verbatim, it is already small
			// by definition of being broken.
			summary = append(summary, entry)
			continue
		}
		if isCompactToolCall(parsed) {
			summary = append(summary, entry)
			continue
		}

		detail := MessageToolCallDetail{Ordinal: ordinal}
		if id, ok := parsed["id"].(string); ok {
			detail.CallId = id
		}
		if name, ok := parsed["name"].(string); ok {
			detail.Name = name
		}
		if status, ok := parsed["status"].(string); ok {
			detail.Status = status
		}

		delete(parsed, "arguments")
		delete(parsed, "result")

		if args, ok := extractBlob(entry, "arguments"); ok {
			capped, size, truncated := capJSONBlob(args, MessageToolCallArgsCapBytes)
			detail.Arguments = JSONRaw(capped)
			detail.ArgumentsBytes = size
			detail.ArgumentsTruncated = truncated
			if !truncated {
				parsed["arguments_bytes"] = size
			}
		}
		if res, ok := extractBlob(entry, "result"); ok {
			capped, size, truncated := capJSONBlob(res, MessageToolCallResultCapBytes)
			detail.Result = JSONRaw(capped)
			detail.ResultBytes = size
			detail.ResultTruncated = truncated
			parsed["result_bytes"] = size
			if truncated {
				parsed["result_truncated"] = true
			}
		}

		compact, err := json.Marshal(parsed)
		if err != nil {
			summary = append(summary, entry)
			continue
		}
		summary = append(summary, compact)
		details = append(details, detail)
	}

	return summary, details, nil
}

// extractBlob re-encodes one field of a raw tool-call entry so the detail row
// stores a normalized JSON value (strings stay strings, objects stay objects).
func extractBlob(entry json.RawMessage, field string) (json.RawMessage, bool) {
	var holder map[string]json.RawMessage
	if err := json.Unmarshal(entry, &holder); err != nil {
		return nil, false
	}
	value, ok := holder[field]
	if !ok || len(value) == 0 || string(value) == "null" {
		return nil, false
	}
	return value, true
}

// HydrateMessageToolCalls rebuilds the full tool-call array (arguments and
// result included) for a message by merging its compact summary with the
// detail rows. It is used by the on-demand detail endpoint and by model-context
// rebuilding, so both keep seeing exactly what was stored before ci#1283.
func HydrateMessageToolCalls(db *gorm.DB, message *Message) ([]json.RawMessage, error) {
	if message == nil || message.ToolCalls == nil || len(*message.ToolCalls) == 0 {
		return nil, nil
	}
	var details []MessageToolCallDetail
	if err := db.Where("message_id = ?", message.ID).Order("ordinal ASC").Find(&details).Error; err != nil {
		return nil, err
	}
	byOrdinal := make(map[int]MessageToolCallDetail, len(details))
	for _, detail := range details {
		byOrdinal[detail.Ordinal] = detail
	}

	out := make([]json.RawMessage, 0, len(*message.ToolCalls))
	for ordinal, entry := range *message.ToolCalls {
		detail, hasDetail := byOrdinal[ordinal]
		if !hasDetail || len(detail.Arguments) == 0 && len(detail.Result) == 0 {
			out = append(out, entry)
			continue
		}
		var parsed map[string]interface{}
		if err := json.Unmarshal(entry, &parsed); err != nil || parsed == nil {
			out = append(out, entry)
			continue
		}
		delete(parsed, "arguments_bytes")
		delete(parsed, "result_bytes")
		delete(parsed, "result_truncated")
		if len(detail.Arguments) > 0 {
			parsed["arguments"] = json.RawMessage(detail.Arguments)
		}
		if len(detail.Result) > 0 {
			parsed["result"] = json.RawMessage(detail.Result)
		}
		merged, err := json.Marshal(parsed)
		if err != nil {
			out = append(out, entry)
			continue
		}
		out = append(out, merged)
	}
	return out, nil
}

// StoreMessageToolCallDetails replaces the detail rows of one message and
// rewrites `messages.tool_calls` with the compact summary. It is the write-side
// counterpart of SplitMessageToolCalls and is safe to call repeatedly.
func StoreMessageToolCallDetails(tx *gorm.DB, messageID uint, raw []json.RawMessage) error {
	if tx == nil || messageID == 0 || len(raw) == 0 {
		return nil
	}
	summary, details, err := SplitMessageToolCalls(raw)
	if err != nil {
		return err
	}
	if len(details) == 0 {
		return nil
	}

	// Hard-delete: the unique index on (message_id, ordinal) does not include
	// deleted_at, so a soft delete leaves the tombstone occupying the index and
	// the following Create fails with SQLSTATE 23505 - which is how the boot
	// migration crash-looped on ci (message 49402).
	if err := tx.Unscoped().Where("message_id = ?", messageID).Delete(&MessageToolCallDetail{}).Error; err != nil {
		return err
	}
	if err := upsertToolCallDetails(tx, messageID, details); err != nil {
		return err
	}

	encoded, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	// UpdateColumn skips hooks and timestamps: the row must not look touched
	// just because its payload was normalized.
	return tx.Model(&Message{}).Where("id = ?", messageID).UpdateColumn("tool_calls", string(encoded)).Error
}

// AfterCreate compacts the tool calls of a freshly written message so a new
// coder turn never puts its blobs on the hot row in the first place.
func (m *Message) AfterCreate(tx *gorm.DB) error {
	if m == nil || m.ID == 0 || m.ToolCalls == nil || len(*m.ToolCalls) == 0 {
		return nil
	}
	hasBlob := false
	for _, entry := range *m.ToolCalls {
		var parsed map[string]interface{}
		if err := json.Unmarshal(entry, &parsed); err != nil || parsed == nil {
			continue
		}
		if !isCompactToolCall(parsed) {
			hasBlob = true
			break
		}
	}
	if !hasBlob {
		return nil
	}
	if err := StoreMessageToolCallDetails(tx, m.ID, *m.ToolCalls); err != nil {
		return err
	}
	// Keep the in-memory copy compact so a caller that re-reads the struct sees
	// the same shape the row now has.
	if summary, _, err := SplitMessageToolCalls(*m.ToolCalls); err == nil {
		m.ToolCalls = &summary
	}
	return nil
}

// MessageToolCallDetailMigration creates the detail table and moves the
// already stored blobs off `messages.tool_calls`. It is idempotent: rows whose
// summary no longer carries arguments/result are skipped, so an interrupted
// pass is simply resumed on the next boot.
type MessageToolCallDetailMigration struct{}

func (MessageToolCallDetailMigration) Migrate(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if err := db.AutoMigrate(&MessageToolCallDetail{}); err != nil {
		return fmt.Errorf("failed to create message_tool_call_details: %w", err)
	}
	if !db.Migrator().HasTable("messages") || !db.Migrator().HasColumn(&Message{}, "tool_calls") {
		return nil
	}

	batch := make([]Message, 0, 64)
	return db.Model(&Message{}).
		Select("id", "tool_calls").
		Where("tool_calls IS NOT NULL").
		FindInBatches(&batch, 64, func(tx *gorm.DB, _ int) error {
			for _, message := range batch {
				if message.ToolCalls == nil || len(*message.ToolCalls) == 0 {
					continue
				}
				if _, details, err := SplitMessageToolCalls(*message.ToolCalls); err != nil || len(details) == 0 {
					continue
				}
				if err := StoreMessageToolCallDetails(tx, message.ID, *message.ToolCalls); err != nil {
					return err
				}
			}
			return nil
		}).Error
}

// upsertToolCallDetails writes the detail rows of one message and keeps the
// write idempotent (ci#1581).
//
// StoreMessageToolCallDetails hard-deletes the previous rows first, but
// delete-then-insert is not atomic against a second writer: two pods replaying
// the boot migration during a rolling restart (or a replay racing a live
// update) can both pass the delete and one of them then hits
// `idx_message_tool_call_ordinal` with SQLSTATE 23505, which crash-looped the
// backend at boot. The index does not include `deleted_at`, so a soft-deleted
// tombstone occupies the (message_id, ordinal) slot as well.
//
// ON CONFLICT (message_id, ordinal) DO UPDATE makes the write converge instead
// of failing, and clears `deleted_at` (UpdateAll maps every non-PK column to
// the incoming row) so a tombstone is resurrected rather than left invisible.
func upsertToolCallDetails(tx *gorm.DB, messageID uint, details []MessageToolCallDetail) error {
	for i := range details {
		details[i].MessageId = messageID
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "message_id"}, {Name: "ordinal"}},
		UpdateAll: true,
	}).Create(&details).Error; err != nil {
		return fmt.Errorf("failed to store tool-call details for message %d: %w", messageID, err)
	}
	return nil
}
