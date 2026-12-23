package chats

import (
	"backend/database"
	"backend/server/util"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"backend/logging"
)

type ListedMessage struct {
	UUID              string                  `json:"uuid"`
	SendAt            string                  `json:"send_at"`
	SenderID          uint                    `json:"sender_id"`
	ReceiverID        uint                    `json:"receiver_id"`
	SenderUUID        string                  `json:"sender_uuid"`
	SenderIsAutomated bool                    `json:"sender_is_automated"`
	DataType          string                  `json:"data_type"`
	Text              string                  `json:"text"`
	Reasoning         *[]string               `json:"reasoning"`
	ToolCalls         *[]interface{}          `json:"tool_calls"`
	MetaData          *map[string]interface{} `json:"meta_data"`
	// Truncation flags are set only by the compact list projection: they tell the
	// client that this row is abbreviated in the transcript and must be hydrated
	// through the detail endpoint before it is quoted or edited (ci#1273).
	TextTruncated      bool `json:"text_truncated,omitempty"`
	ReasoningTruncated bool `json:"reasoning_truncated,omitempty"`
	ToolCallsTruncated bool `json:"tool_calls_truncated,omitempty"`
}

type ListedMessagesPage struct {
	Limit      int             `json:"limit"`
	Page       int             `json:"page"`
	TotalPages int             `json:"total_pages"`
	Rows       []ListedMessage `json:"rows"`
	// NextBefore addresses the oldest row of this page on the cursor path and is
	// omitted when the transcript has no older rows. It is absent on the legacy
	// offset path, which still answers `page=` for one release (ci#1273).
	NextBefore string `json:"next_before,omitempty"`
	// HasMore is the cursor-path "an older page exists" flag. It is answered by
	// one extra row instead of a COUNT over the chat (ci#1273).
	HasMore bool `json:"has_more"`
}

// CompactFieldsQuery is the `?fields=` value that selects the compact
// transcript projection.
const CompactFieldsQuery = "compact"

// compactTextMaxBytes / compactReasoningMaxEntries / compactToolCallMaxBytes cap
// how much of a single row the compact list projection carries. A coder chat
// holds tool calls with multi-kilobyte arguments and long reasoning traces, none
// of which the transcript needs to paint the visible window; the detail row
// shape stays untouched so a client can still fetch a full body when it opens
// one message (ci#1273).
const (
	compactTextMaxBytes        = 2048
	compactReasoningMaxEntries = 4
	compactReasoningMaxBytes   = 512
	compactToolCallMaxEntries  = 3
	compactToolCallMaxBytes    = 512
)

// compactListedMessage trims a listed row for the list endpoint. The row keeps
// its identity and rendering-relevant fields; oversized text, reasoning and tool
// call arguments are shortened and flagged so the client knows it must hydrate
// that single message instead of re-fetching the transcript.
func compactListedMessage(listed ListedMessage) ListedMessage {
	if len(listed.Text) > compactTextMaxBytes {
		listed.Text = truncateUTF8(listed.Text, compactTextMaxBytes)
		listed.TextTruncated = true
	}
	if listed.Reasoning != nil {
		reasoning := *listed.Reasoning
		trimmed := make([]string, 0, min(len(reasoning), compactReasoningMaxEntries))
		for i, entry := range reasoning {
			if i >= compactReasoningMaxEntries {
				listed.ReasoningTruncated = true
				break
			}
			trimmed = append(trimmed, truncateUTF8(entry, compactReasoningMaxBytes))
		}
		if len(trimmed) < len(reasoning) {
			listed.ReasoningTruncated = true
		}
		listed.Reasoning = &trimmed
	}
	if listed.ToolCalls != nil {
		calls := *listed.ToolCalls
		trimmed := make([]interface{}, 0, min(len(calls), compactToolCallMaxEntries))
		for i, call := range calls {
			if i >= compactToolCallMaxEntries {
				listed.ToolCallsTruncated = true
				break
			}
			trimmed = append(trimmed, truncateToolCall(call))
		}
		if len(trimmed) < len(calls) {
			listed.ToolCallsTruncated = true
		}
		listed.ToolCalls = &trimmed
	}
	return listed
}

// truncateUTF8 cuts a string to at most maxBytes without splitting a rune.
func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := value[:maxBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// truncateToolCall shortens the JSON arguments of one tool call, keeping the
// function name so the transcript can still label the row.
func truncateToolCall(call interface{}) interface{} {
	data, ok := call.(map[string]interface{})
	if !ok {
		return call
	}
	fn, ok := data["function"].(map[string]interface{})
	if !ok {
		return data
	}
	if args, ok := fn["arguments"].(string); ok && len(args) > compactToolCallMaxBytes {
		fn["arguments"] = truncateUTF8(args, compactToolCallMaxBytes)
	}
	return data
}

func convertMessageToListedMessage(message database.Message) ListedMessage {
	messageMetaData := map[string]interface{}{}
	json.Unmarshal(message.MetaData, &messageMetaData)

	text := ""
	if message.Text != nil {
		text = *message.Text
	}

	toolCalls := []interface{}{}
	if message.ToolCalls != nil {
		for _, toolCall := range *message.ToolCalls {
			var toolCallData map[string]interface{}
			json.Unmarshal(toolCall, &toolCallData)
			toolCalls = append(toolCalls, toolCallData)
		}
	}

	return ListedMessage{
		UUID:              message.UUID,
		SendAt:            message.CreatedAt.String(),
		SenderID:          message.SenderId,
		ReceiverID:        message.ReceiverId,
		SenderUUID:        message.Sender.UUID,
		SenderIsAutomated: message.Sender.IsAutomated,
		DataType:          message.DataType,
		Text:              text,
		Reasoning:         message.Reasoning,
		ToolCalls:         &toolCalls,
		MetaData:          &messageMetaData,
	}
}

// List returns a list of messages for a specified chat ( owned by the user).
//
//	@Summary      Get Chat messages
//	@Description  Retrieve a list of messages associated with a specific chat UUID
//	@Tags         messages
//	@Accept       json
//	@Produce      json
//	@Param        page  query  int  false  "Page number"  default(1)
//	@Param        limit query  int  false  "Page size"     default(10)
//	@Param        chat_uuid path string true "Chat UUID"
//	@Success      200 {object} chats.ListedMessagesPage "Paginated list of messages"
//	@Failure      400 {string} string "Invalid user ID"
//	@Failure      500 {string} string "Internal server error"
//	@Router       /api/v1/chats/{chat_uuid}/messages/list [get]
func (h *ChatsHandler) ListMessages(w http.ResponseWriter, r *http.Request) {
	var messages []database.Message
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

	pagination := database.Pagination{Page: 1, Limit: DefaultMessageListLimit, Sort: messageListSort}
	if pageParam := r.URL.Query().Get("page"); pageParam != "" {
		if page, err := strconv.Atoi(pageParam); err == nil && page > 0 {
			pagination.Page = page
		}
	}

	if limitParam := r.URL.Query().Get("limit"); limitParam != "" {
		if limit, err := strconv.Atoi(limitParam); err == nil && limit > 0 {
			pagination.Limit = clampMessageListLimit(limit)
		}
	}

	// `?fields=compact` selects the transcript projection: text, reasoning and
	// tool-call arguments are capped so the first paint of a heavy chat transfers
	// the visible transcript instead of every payload it contains (ci#1273).
	compactFields := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("fields")), CompactFieldsQuery)
	// `?hydrate_tool_calls=1` asks for the full arguments/results of every tool
	// call in the page. The default transcript list stays on the compact summary
	// (arguments/results live in message_tool_call_details, ci#1283), while the
	// bot model-context builder needs the full call payloads to replay valid
	// assistant tool_calls + tool results to the provider.
	hydrateToolCalls := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("hydrate_tool_calls"))) {
	case "1", "true", "yes":
		hydrateToolCalls = true
	}

	// `?before=` (or a request without `page`) is the cursor path: newest window
	// otherwise, older window relative to the cursor, and never a COUNT. `page=`
	// keeps the legacy offset path alive for one release (ci#1273).
	beforeParam := strings.TrimSpace(r.URL.Query().Get("before"))
	useCursorPaging := beforeParam != "" || r.URL.Query().Get("page") == ""

	// First find the chat by its id and user.ID
	var chat database.Chat
	result := scopedChatQuery(DB, user).
		Preload("User1").
		Preload("User2").
		Where("uuid = ?", chatUuid).
		First(&chat)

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

	// Cursor path: no COUNT, one extra row decides "is there an older page", and
	// the response carries `next_before` for the next request. The offset path
	// below keeps working for one release for clients that still send `page=`
	// (ci#1273).
	response := ListedMessagesPage{Limit: pagination.Limit, Page: pagination.Page}

	if useCursorPaging {
		var before *messageCursor
		if beforeParam != "" {
			cursor, ok := resolveMessageCursor(DB, chat.ID, beforeParam)
			if !ok {
				writeChatErrorJSON(w, http.StatusBadRequest, "Invalid message cursor")
				return
			}
			before = &cursor
		}

		cursorRows, nextBefore, err := listMessagesCursorPage(DB, chat.ID, before, pagination.Limit)
		if err != nil {
			logging.Errorf("Failed to list messages for chat %s: %v", chatUuid, err)
			writeChatErrorJSON(w, http.StatusInternalServerError, "Internal server error")
			return
		}

		response.Rows = listedMessagesFromRows(DB, cursorRows, compactFields, hydrateToolCalls)
		response.NextBefore = nextBefore
		response.HasMore = nextBefore != ""

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
		return
	}

	// The chat filter has to exist BEFORE pagination runs: Paginate derives
	// TotalPages from the count of the handle it receives, and counting the bare
	// DB handle described every message in the database rather than this chat's,
	// so a short chat advertised hundreds of pages and clients kept paging into
	// empty ones (ci#789, ci#825). Build the filtered query first - the same
	// shape backend/api/chats/List.go uses - and paginate that.
	messageQuery := messageListQuery(DB, chat.ID)

	// Now list the messages paginated. The projection leaves `content` (legacy
	// bytea payload, never read here) on the row instead of detoasting it for
	// every listed message (ci#1284).
	result = messageQuery.Scopes(database.Paginate(&messages, &pagination, messageQuery)).
		Select(messageListColumns).
		Preload("Sender").
		Find(&messages)

	if result.Error != nil {
		logging.Errorf("Failed to list messages for chat %s: %v", chatUuid, result.Error)
		writeChatErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}

	response.TotalPages = pagination.TotalPages
	response.Rows = listedMessagesFromRows(DB, messages, compactFields, hydrateToolCalls)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)

}

// listedMessagesFromRows converts DB rows to the list projection. The compact
// projection only trims the optional, potentially huge payload fields; identity,
// order and rendering metadata stay identical so the transcript can paint the
// page without a second request per row (ci#1273).
func listedMessagesFromRows(DB *gorm.DB, messages []database.Message, compact bool, hydrateToolCalls bool) []ListedMessage {
	listedMessages := make([]ListedMessage, len(messages))
	for i, message := range messages {
		listed := convertMessageToListedMessage(message)
		if hydrateToolCalls && message.ToolCalls != nil && len(*message.ToolCalls) > 0 {
			hydrated, err := database.HydrateMessageToolCalls(DB, &messages[i])
			if err != nil {
				logging.Errorf("Failed to hydrate tool calls of message %s: %v", message.UUID, err)
			} else if len(hydrated) > 0 {
				calls := make([]interface{}, 0, len(hydrated))
				for _, raw := range hydrated {
					var call map[string]interface{}
					if err := json.Unmarshal(raw, &call); err != nil || call == nil {
						continue
					}
					calls = append(calls, call)
				}
				listed.ToolCalls = &calls
			}
		}
		if compact {
			listed = compactListedMessage(listed)
		}
		listedMessages[i] = listed
	}
	return listedMessages
}
