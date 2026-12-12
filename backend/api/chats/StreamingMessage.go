package chats

import (
	"encoding/json"
	"net/http"
	"time"

	"backend/database"
	"backend/server/util"
)

// StreamingMessageResponse mirrors a database.StreamingMessage row for the
// client, so it can hydrate the currently-streaming bot message after a page
// reload while the completion is still in flight.
type StreamingMessageResponse struct {
	UUID       string        `json:"uuid"`
	SessionID  string        `json:"session_id"`
	SenderUUID string        `json:"sender_uuid"`
	Text       string        `json:"text"`
	Reasoning  []string      `json:"reasoning"`
	ToolCalls  []interface{} `json:"tool_calls"`
	Seq        int64         `json:"seq"`
	UpdatedAt  time.Time     `json:"updated_at"`
}

// streamingSnapshotStaleAfter mirrors msgmate.streamingSnapshotStaleAfter: a
// snapshot that has not been updated for this long can no longer represent a
// live stream. Serving it would rehydrate a dead partial bubble as if it were
// still streaming, so it is reported as absent instead (ci#1272).
const streamingSnapshotStaleAfter = 5 * time.Minute

// streamingSnapshotIsStale reports whether updatedAt is too old to still be
// treated as a live stream. A zero timestamp is always stale.
func streamingSnapshotIsStale(updatedAt, now time.Time) bool {
	if updatedAt.IsZero() {
		return true
	}
	return now.Sub(updatedAt) > streamingSnapshotStaleAfter
}

// parseStreamingToolCalls decodes the persisted tool-call blobs. Every entry is
// decoded on its own so a single malformed tool call cannot drop the rest of
// the snapshot (ci#1272).
func parseStreamingToolCalls(raw []json.RawMessage) []interface{} {
	toolCalls := make([]interface{}, 0, len(raw))
	for _, toolCall := range raw {
		if len(toolCall) == 0 {
			continue
		}
		var toolCallData interface{}
		if err := json.Unmarshal(toolCall, &toolCallData); err != nil {
			continue
		}
		if toolCallData == nil {
			continue
		}
		toolCalls = append(toolCalls, toolCallData)
	}
	return toolCalls
}

// GetStreamingMessage returns the (optional) snapshot of the message that is
// currently being streamed into this chat. Responds with 204 when no stream
// is in flight. Stale snapshots (no updates for streamingSnapshotStaleAfter)
// are cleaned up and treated as absent.
//
//	@Summary      Get currently streaming message snapshot
//	@Description  Returns the throttled snapshot of the bot message currently being streamed, if any
//	@Tags         messages
//	@Produce      json
//	@Param        chat_uuid path string true "Chat UUID"
//	@Success      200 {object} chats.StreamingMessageResponse
//	@Success      204 {string} string "No streaming message in flight"
//	@Failure      400 {string} string "Invalid request"
//	@Router       /api/v1/chats/{chat_uuid}/messages/streaming [get]
func (h *ChatsHandler) GetStreamingMessage(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeChatErrorJSON(w, http.StatusBadRequest, "Unable to get database or user")
		return
	}

	chatUuid, chatUuidErr := parseChatUUID(r)
	if chatUuidErr != nil {
		writeChatErrorJSON(w, http.StatusBadRequest, "Invalid chat UUID")
		return
	}

	var chat database.Chat
	if err := scopedChatQuery(DB, user).Where("uuid = ?", chatUuid).
		First(&chat).Error; err != nil {
		writeChatErrorJSON(w, http.StatusBadRequest, "Invalid chat UUID")
		return
	}

	// Stale snapshots are swept off the request path by
	// msgmate.StartStreamingSnapshotSweeper; this GET never writes.
	var snapshot database.StreamingMessage
	if err := DB.Preload("Sender").
		Where("chat_id = ?", chat.ID).
		Order("updated_at DESC").
		First(&snapshot).Error; err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// A snapshot that has not been refreshed for streamingSnapshotStaleAfter
	// can no longer represent a live stream (the sweeper may simply not have
	// run yet). Report it as absent so the client does not rehydrate a dead
	// partial bubble as if it were still streaming (ci#1272).
	if streamingSnapshotIsStale(snapshot.UpdatedAt, time.Now()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	toolCalls := parseStreamingToolCalls(snapshot.ToolCalls)

	response := StreamingMessageResponse{
		UUID:       snapshot.UUID,
		SessionID:  snapshot.SessionID,
		SenderUUID: snapshot.Sender.UUID,
		Text:       snapshot.Text,
		Reasoning:  snapshot.Reasoning,
		ToolCalls:  toolCalls,
		Seq:        snapshot.Seq,
		UpdatedAt:  snapshot.UpdatedAt,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}
