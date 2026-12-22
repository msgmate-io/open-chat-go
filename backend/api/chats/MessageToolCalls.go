package chats

import (
	"backend/database"
	"backend/logging"
	"backend/server/util"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ci#1283: the transcript list projection only carries the compact tool-call
// summary (identity/status/name plus byte sizes) because the arguments and
// results are the largest payloads in coder chats. This endpoint is the lazy
// detail load behind an expanded tool widget: it hydrates the full blobs from
// `message_tool_call_details` for exactly one message, so opening a widget costs
// one small request instead of detoasting every blob on every list scan.
const (
	// MessageToolCallsMaxRows caps how many detail rows one response returns,
	// so a pathological turn cannot stream an unbounded payload.
	MessageToolCallsMaxRows = 200
)

// MessageToolCallsDetailResponse is the body of the detail endpoint. Entries
// have the exact shape of the pre-ci#1283 inline `tool_calls` array, so the
// widget renders identically after the payload was moved off the message row.
type MessageToolCallsDetailResponse struct {
	MessageUUID string            `json:"message_uuid"`
	ToolCalls   []json.RawMessage `json:"tool_calls"`
	// Truncated is set when the message carries more calls than
	// MessageToolCallsMaxRows; the caller sees the first page only.
	Truncated bool `json:"truncated,omitempty"`
}

// parseMessageUUID validates the {message_uuid} path parameter the same way
// parseChatUUID validates a chat id: it must parse as a UUID, otherwise it
// cannot identify a stored message.
func parseMessageUUID(r *http.Request) (string, error) {
	raw := strings.TrimSpace(r.PathValue("message_uuid"))
	if raw == "" {
		return "", errors.New("missing message uuid")
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return "", err
	}
	return parsed.String(), nil
}

// GetMessageToolCalls serves GET /chats/{chat_uuid}/messages/{message_uuid}/tool-calls.
//
// It is chat-scoped through scopedChatQuery, so a message uuid from another
// user's chat resolves to no row and answers 404 instead of leaking payloads.
//
//	@Summary      Get message tool-call details
//	@Description  Hydrate the full arguments/results of one message's tool calls; the messages list only carries the compact summary.
//	@Tags         messages
//	@Produce      json
//	@Param        chat_uuid path string true "Chat UUID"
//	@Param        message_uuid path string true "Message UUID"
//	@Success      200 {object} chats.MessageToolCallsDetailResponse "Full tool calls"
//	@Failure      400 {string} string "Invalid chat or message UUID"
//	@Failure      404 {string} string "Message not found"
//	@Failure      500 {string} string "Internal server error"
//	@Router       /api/v1/chats/{chat_uuid}/messages/{message_uuid}/tool-calls [get]
func (h *ChatsHandler) GetMessageToolCalls(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeChatErrorJSON(w, http.StatusBadRequest, "Unable to get database or user")
		return
	}

	chatUuid, err := parseChatUUID(r)
	if err != nil {
		writeChatErrorJSON(w, http.StatusBadRequest, "Invalid chat UUID")
		return
	}

	messageUuid, err := parseMessageUUID(r)
	if err != nil {
		writeChatErrorJSON(w, http.StatusBadRequest, "Invalid message UUID")
		return
	}

	var chat database.Chat
	result := scopedChatQuery(DB, user).Where("uuid = ?", chatUuid).First(&chat)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			writeChatErrorJSON(w, http.StatusBadRequest, "Invalid chat UUID")
			return
		}
		logging.Errorf("Failed to load chat %s: %v", chatUuid, result.Error)
		writeChatErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}

	if !enforceBrowserTokenInteractionChat(w, r, chat.ChatType) {
		return
	}

	// The summary array is tiny: select only the columns this endpoint needs so
	// the message row is never scanned for its (larger) text payload.
	var message database.Message
	result = DB.Where("chat_id = ? AND uuid = ?", chat.ID, messageUuid).
		Select("id, uuid, chat_id, tool_calls").
		First(&message)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			writeChatErrorJSON(w, http.StatusNotFound, "Invalid message UUID")
			return
		}
		logging.Errorf("Failed to load message %s of chat %s: %v", messageUuid, chatUuid, result.Error)
		writeChatErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}

	response := MessageToolCallsDetailResponse{MessageUUID: message.UUID}
	if message.ToolCalls != nil && len(*message.ToolCalls) > 0 {
		hydrated, err := database.HydrateMessageToolCalls(DB, &message)
		if err != nil {
			logging.Errorf("Failed to hydrate tool calls of message %s: %v", messageUuid, err)
			writeChatErrorJSON(w, http.StatusInternalServerError, "Internal server error")
			return
		}
		if len(hydrated) > MessageToolCallsMaxRows {
			hydrated = hydrated[:MessageToolCallsMaxRows]
			response.Truncated = true
		}
		response.ToolCalls = hydrated
	}

	w.Header().Set("Content-Type", "application/json")
	// Tool-call blobs are immutable once the message is written, so the detail
	// can be cached briefly without risking a stale expansion.
	w.Header().Set("Cache-Control", "private, max-age=300")
	json.NewEncoder(w).Encode(response)
}
