package chats

import (
	wsapi "backend/api/websocket"
	"backend/chatstate"
	"backend/database"
	"backend/server/util"
	"backend/workqueue"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"gorm.io/gorm"

	"backend/logging"

	"backend/toolinitsecret"
)

// TODO: allow different message types
type SendMessage struct {
	Text        string                  `json:"text"`
	Reasoning   *[]string               `json:"reasoning,omitempty"`
	MetaData    *map[string]interface{} `json:"meta_data,omitempty"`
	ToolInit    map[string]interface{}  `json:"tool_init,omitempty"`
	ToolCalls   *[]interface{}          `json:"tool_calls,omitempty"`
	Attachments *[]FileAttachment       `json:"attachments,omitempty"`
	// DataType selects the stored message type. Currently supported: "text"
	// (default) and "event" (system/widget messages such as provider retry
	// indicators). Unknown values fall back to "text".
	DataType *string `json:"data_type,omitempty"`
	// DeliveryMode selects how the message is delivered when the chat is
	// already running a bot turn (ci#656): "queued" (default) answers it after
	// the live turn completes, "interrupt" stops the live turn and starts the
	// new one immediately. Interrupt mode is what the "Send now" affordance
	// sends; the work the stopped turn already persisted is preserved. An
	// unknown value is rejected instead of silently guessing a mode.
	DeliveryMode string `json:"delivery_mode,omitempty"`
}

type SendMessageWithReasoning struct {
	Text        string                  `json:"text"`
	Reasoning   []string                `json:"reasoning"`
	MetaData    *map[string]interface{} `json:"meta_data,omitempty"`
	ToolInit    map[string]interface{}  `json:"tool_init,omitempty"`
	ToolCalls   *[]interface{}          `json:"tool_calls,omitempty"`
	Attachments *[]FileAttachment       `json:"attachments,omitempty"`
	// See SendMessage.DataType.
	DataType *string `json:"data_type,omitempty"`
}

// supportedSendMessageDataTypes lists the data types a client may request via
// messages/send. Anything else is stored as a regular text message.
var supportedSendMessageDataTypes = map[string]bool{"text": true, "event": true}

type FileAttachment struct {
	FileID      string `json:"file_id"`
	DisplayName string `json:"display_name,omitempty"`
	FileName    string `json:"file_name,omitempty"`
	FileSize    int64  `json:"file_size,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
}

// MessageData interface for different message types
type MessageData interface {
	GetText() string
	GetReasoning() []string
	GetMetaData() *map[string]interface{}
	GetToolCalls() *[]interface{}
	GetAttachments() *[]FileAttachment
	GetDataType() string
}

// Add GetText and GetReasoning methods to both types
func (m SendMessage) GetText() string {
	return m.Text
}

func (m SendMessage) GetToolCalls() *[]interface{} {
	return m.ToolCalls
}

func (m SendMessage) GetReasoning() []string {
	if m.Reasoning == nil {
		return nil
	}
	return *m.Reasoning
}

func (m SendMessage) GetMetaData() *map[string]interface{} {
	return m.MetaData
}

func (m SendMessage) GetAttachments() *[]FileAttachment {
	return m.Attachments
}

func (m SendMessage) GetDataType() string {
	if m.DataType == nil {
		return "text"
	}
	return strings.TrimSpace(strings.ToLower(*m.DataType))
}

func (m SendMessageWithReasoning) GetText() string {
	return m.Text
}

func (m SendMessageWithReasoning) GetReasoning() []string {
	return m.Reasoning
}

func (m SendMessageWithReasoning) GetMetaData() *map[string]interface{} {
	return m.MetaData
}

func (m SendMessageWithReasoning) GetToolCalls() *[]interface{} {
	return m.ToolCalls
}

func (m SendMessageWithReasoning) GetAttachments() *[]FileAttachment {
	return m.Attachments
}

func (m SendMessageWithReasoning) GetDataType() string {
	if m.DataType == nil {
		return "text"
	}
	return strings.TrimSpace(strings.ToLower(*m.DataType))
}

// Send a message to a chat
//
//	@Summary      Send a message
//	@Description  Send a message to a chat
//	@Tags         messages
//	@Accept       json
//	@Produce      json
//	@Param        text body SendMessage true "Message content"
//	@Param        chat_uuid path string true "Chat UUID"
//	@Router       /api/v1/chats/{chat_uuid}/messages/send [post]
func (h *ChatsHandler) MessageSend(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)

	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	ch, err := util.GetWebsocket(r)
	if err != nil {
		http.Error(w, "Unable to get websocket", http.StatusBadRequest)
		return
	}

	var data SendMessage
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	chatUuid, err := parseChatUUID(r)
	if err != nil {
		http.Error(w, "Invalid chat UUID", http.StatusBadRequest)
		return
	}

	// ci#656: the client chooses how a message sent into a chat that is already
	// running a turn is delivered. An unknown mode is a client bug, so reject it
	// instead of silently falling back and losing the sender's intent.
	deliveryMode, modeOK := workqueue.ParseBotReplyDeliveryMode(data.DeliveryMode)
	if !modeOK {
		http.Error(w, "Invalid delivery_mode", http.StatusBadRequest)
		return
	}

	// First find the chat by its id and user.ID
	var chat database.Chat
	result := DB.Preload("User1").
		Preload("User2").
		Preload("SharedConfig").
		Preload("LatestMessage").
		Where("uuid = ? AND (user1_id = ? OR user2_id = ?)", chatUuid, user.ID, user.ID).
		First(&chat)

	if result.Error != nil {
		http.Error(w, "Invalid chat UUID", http.StatusBadRequest)
		return
	}

	var receiverId uint
	var receiver database.User
	if chat.User1.ID == user.ID {
		receiverId = chat.User2.ID
		receiver = chat.User2
	} else {
		receiverId = chat.User1.ID
		receiver = chat.User1
	}

	// ci#1760 ordering: when the chat declares an interaction_start pipeline
	// that has not completed yet, the human message is persisted as a hidden
	// pending row and released only after the startup rows, so the startup tool
	// calls/results are the first messages of the chat by construction. A chat
	// without interaction_start (or after its startup completed) is unchanged.
	sharedConfigMap := map[string]interface{}{}
	if chat.SharedConfig != nil && len(chat.SharedConfig.ConfigData) > 0 {
		_ = json.Unmarshal(chat.SharedConfig.ConfigData, &sharedConfigMap)
	}
	deferForInteractionStart := ShouldDeferMessageForInteractionStart(DB, chat.ID, sharedConfigMap, user.IsAutomated, receiver.IsAutomated)
	if deferForInteractionStart && data.MetaData != nil && chatstate.IsContextExcludedMetadata(data.MetaData) {
		deferForInteractionStart = false
	}

	messageDataType := "text"
	if data.DataType != nil && supportedSendMessageDataTypes[strings.TrimSpace(strings.ToLower(*data.DataType))] {
		messageDataType = strings.TrimSpace(*data.DataType)
	}
	var message database.Message = database.Message{
		ChatId:     chat.ID,
		SenderId:   user.ID,
		ReceiverId: receiverId,
		Text:       &data.Text,
		DataType:   messageDataType,
	}

	var effectiveToolInit map[string]interface{}
	if data.ToolInit != nil {
		effectiveToolInit, err = applyMessageToolInitUpdate(DB, &chat, data.ToolInit)
		if err != nil {
			http.Error(w, fmt.Sprintf("Invalid tool_init update: %v", err), http.StatusBadRequest)
			return
		}
	}

	// Only set Reasoning if it's not nil
	if data.Reasoning != nil {
		message.Reasoning = data.Reasoning
	}

	// Only set MetaData if it's not nil
	if data.MetaData != nil {
		metadataBytes, err := json.Marshal(data.MetaData)
		if err == nil {
			message.MetaData = database.JSONRaw(metadataBytes)
		}
	}

	// Handle file attachments
	if data.Attachments != nil {
		// Validate that all attachments belong to the user, share them with the
		// receiver and enrich them with file details.
		enrichedAttachments, attachErr := EnrichAndShareAttachments(DB, user.ID, receiverId, *data.Attachments)
		if attachErr != nil {
			if errors.Is(attachErr, ErrAttachmentNotOwned) {
				http.Error(w, "Access denied to file attachment", http.StatusForbidden)
			} else {
				http.Error(w, "Invalid file attachment", http.StatusBadRequest)
			}
			return
		}

		// Store enriched attachments in metadata
		attachmentData := map[string]interface{}{
			"attachments": enrichedAttachments,
		}

		// Merge with existing metadata if any
		if message.MetaData != nil {
			var existingMeta map[string]interface{}
			if err := json.Unmarshal(message.MetaData, &existingMeta); err == nil {
				for k, v := range attachmentData {
					existingMeta[k] = v
				}
				attachmentData = existingMeta
			}
		}

		metadataBytes, err := json.Marshal(attachmentData)
		if err == nil {
			message.MetaData = database.JSONRaw(metadataBytes)
		}
	}

	if data.ToolCalls != nil {
		toolCalls := []json.RawMessage{}
		for _, toolCall := range *data.ToolCalls {
			toolCallBytes, err := json.Marshal(toolCall)
			if err == nil {
				toolCalls = append(toolCalls, toolCallBytes)
			}
		}
		message.ToolCalls = &toolCalls
	}

	if data.ToolInit != nil {
		metadata := map[string]interface{}{}
		if message.MetaData != nil {
			_ = json.Unmarshal(message.MetaData, &metadata)
		}
		metadata["tool_init_update"] = redactToolInitPayload(data.ToolInit)
		metadata["tool_init_effective"] = redactToolInitPayload(effectiveToolInit)
		if encoded, marshalErr := json.Marshal(metadata); marshalErr == nil {
			message.MetaData = database.JSONRaw(encoded)
		}
	}
	if deferForInteractionStart {
		if markErr := MarkMessageInteractionStartPending(&message); markErr != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
	}

	// Wrap message creation and chat update in a transaction
	err = DB.Transaction(func(tx *gorm.DB) error {
		// Create the message
		if err := tx.Create(&message).Error; err != nil {
			return err
		}
		if deferForInteractionStart {
			// Hold the message hidden (soft-deleted) until interaction_start has
			// completed; the worker promotes it with a timestamp after the
			// startup rows. The chat preview / latest_message stays unchanged.
			if err := tx.Delete(&message).Error; err != nil {
				return err
			}
			return nil
		}

		// Update only the latest_message_id field
		if err := tx.Model(&chat).Update("latest_message_id", message.ID).Error; err != nil {
			return err
		}

		// Reload the chat with the latest message for the response
		if err := tx.Preload("LatestMessage").First(&chat, chat.ID).Error; err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	isAutomatedReceiver := isAutomatedUserFromDB(DB, receiver)
	if isAutomatedReceiver {
		queueClient, clientErr := util.GetAsynqClient(r)
		if clientErr != nil {
			http.Error(w, "Async queue unavailable", http.StatusInternalServerError)
			return
		}

		queueInspector, inspectorErr := util.GetAsynqInspector(r)
		if inspectorErr != nil {
			http.Error(w, "Async queue unavailable", http.StatusInternalServerError)
			return
		}

		// ci#656: a message sent into a chat with a live bot reply no longer
		// disappears. In the default "queued" mode EnqueueBotReply leaves the
		// live turn running and queues the reply behind it, which keeps the work
		// already done and answers every message. In "interrupt" mode the
		// explicit "Send now" action stops the live turn and starts the new one
		// immediately; the stopped turn's persisted work (files, commits) is
		// preserved and the parked proposals it left behind are voided so the
		// interrupt is authoritative.
		if deliveryMode == workqueue.BotReplyDeliveryInterrupt {
			if cancelled, cancelErr := cancelPendingConfirmableActionsForChat(DB, chat.ID, user.UUID); cancelErr != nil {
				logging.Errorf("interrupt: failed to cancel pending confirmable actions for chat %s: %v", chatUuid, cancelErr)
			} else if cancelled > 0 {
				logging.Debugf("interrupt: cancelled %d pending confirmable action(s) for chat %s", cancelled, chatUuid)
			}
			if stopErr := StopAutoContinueForChat(DB, chat.ID, "interrupted_by_user"); stopErr != nil {
				logging.Errorf("interrupt: failed to stop the auto-continuation loop for chat %s: %v", chatUuid, stopErr)
			}
		}

		// ci#656: the decision is taken before the enqueue so the transcript can
		// be told that this message's reply waits behind the live turn. Without
		// it the message is delivered but invisible as pending, because the
		// server never writes the marker the transcript reads.
		decision := workqueue.DecideBotReplyEnqueue(deliveryMode, workqueue.BotReplyIsActive(queueInspector, chatUuid))

		payload := workqueue.BotReplyPayload{
			ChatUUID:    chatUuid,
			MessageUUID: message.UUID,
			BotUserID:   receiver.ID,
		}
		if deferForInteractionStart {
			// A startup-gated message uses a per-message task ID and does not
			// sweep sibling tasks, so a second message sent before the worker
			// picks up the first cannot orphan the first pending message. An
			// explicit interrupt still cancels live work first.
			if deliveryMode == workqueue.BotReplyDeliveryInterrupt {
				workqueue.CancelBotReplyTask(queueInspector, chatUuid)
			}
			if _, enqueueErr := workqueue.EnqueueBotReplyForPendingStartup(queueClient, queueInspector, payload); enqueueErr != nil {
				http.Error(w, "Failed to schedule bot response", http.StatusInternalServerError)
				return
			}
			// Pending messages are hidden and promoted after startup, so the
			// visible queued-marker drain/stamp below is not applicable.
			ClearQueuedMarkersForChat(DB, chat.ID, chatUuid)
			decision = workqueue.BotReplyDecisionReplace
		} else if _, enqueueErr := workqueue.EnqueueBotReplyWithDelivery(queueClient, queueInspector, payload, deliveryMode); enqueueErr != nil {
			http.Error(w, "Failed to schedule bot response", http.StatusInternalServerError)
			return
		}

		// ci#656: keep the persisted markers in step with the queue. An
		// interrupt or a replace cancels every queued reply of the chat, so the
		// messages those replies belonged to will never be consumed and must
		// stop rendering as pending; only a reply that was actually queued
		// behind the live turn carries the marker.
		if decision == workqueue.BotReplyDecisionQueueBehind {
			// Persist the marker on the message that was just created and carry
			// it into the response metadata, so the sender's optimistic row and
			// a later transcript load agree.
			if marked, markErr := database.SetMessageQueued(DB, &message); markErr != nil {
				logging.Errorf("ci#656: failed to mark message %s as queued for chat %s: %v", message.UUID, chatUuid, markErr)
			} else if marked {
				logging.Debugf("ci#656: message %s queued behind the live turn of chat %s", message.UUID, chatUuid)
			}
		} else {
			// An interrupt or a replace cancels every queued reply of the
			// chat, so the messages those replies belonged to will never be
			// consumed and must stop rendering as pending.
			ClearQueuedMarkersForChat(DB, chat.ID, chatUuid)
		}
	} else {
		// For human receivers, continue to publish websocket updates immediately.
		SendWebsocketMessage(ch, receiver.UUID, chatUuid, *user, data)
	}

	// Emit the interaction-completed notification once an automated agent's
	// final reply is persisted. Best-effort and detached so notification
	// delivery (network I/O) never delays message persistence.
	//
	// The in-product auto-continuation loop (ci#537) runs first: when it
	// schedules the next turn the interaction is not actually complete yet, so
	// the completion notification must not fire. The queue handles are
	// resolved here (not inside the goroutine) so the detached work never
	// touches the request after the handler returned.
	autoContinueClient, _ := util.GetAsynqClient(r)
	autoContinueInspector, _ := util.GetAsynqInspector(r)
	chatsDetachedDBWork.Go(func() {
		// ci#1760: a context-excluded row (an interaction's interaction_start
		// startup tool call/result) is audit-only. It is a persisted bot message,
		// but it is not a finished turn, so it must not drive auto-continue, the
		// post-interaction hook or the completion/failure notifications.
		// A pending startup-gated user message is not delivered yet either.
		if isContextExcludedTurnRow(message) || deferForInteractionStart {
			return
		}
		if maybeAutoContinueInteraction(context.Background(), DB, autoContinueClient, autoContinueInspector, chat, *user, receiver, message) {
			return
		}
		// Post the finished reply back to the tracker for a chat whose native
		// backend has no post-interaction hook of its own (ci#649). Runs only for
		// an automated participant's reply, and only when the interaction is
		// genuinely complete (the auto-continue check above returned false).
		if user.IsAutomated {
			MaybeRunPostInteractionActions(DB, autoContinueClient, autoContinueInspector, chat, data.Text)
			// Auto-consolidation (ci#653: the native coder rolls its own ready
			// PRs up by default). Same reason as above: it runs for a native
			// backend that has no chat-backend hook of its own (opencode runs
			// its own consolidation), and only once the turn is genuinely
			// complete. The executor is a no-op unless the chat's shared config
			// enables it and a GitHub client is configured.
			MaybeRunAutoConsolidation(DB, chat)
		}
		// A terminal error row takes precedence: it is an `interaction_error`
		// (or `provider_credits_exhausted`) notification, never a completion.
		if !maybeDispatchInteractionFailureNotification(context.Background(), DB, chat, *user, receiver, message) {
			maybeDispatchInteractionCompletedNotification(context.Background(), DB, chat, *user, receiver, message)
		}
	})

	w.Header().Set("Content-Type", "application/json")

	// Convert the message to ListedMessage format to include metadata
	messageMetaData := map[string]interface{}{}
	if message.MetaData != nil {
		json.Unmarshal(message.MetaData, &messageMetaData)
	}

	toolCalls := []interface{}{}
	if message.ToolCalls != nil {
		for _, toolCall := range *message.ToolCalls {
			var toolCallData map[string]interface{}
			json.Unmarshal(toolCall, &toolCallData)
			toolCalls = append(toolCalls, toolCallData)
		}
	}

	listedMessage := ListedMessage{
		UUID:       message.UUID,
		SendAt:     message.CreatedAt.String(),
		SenderUUID: user.UUID,
		Text: func() string {
			if message.Text == nil {
				return ""
			}
			return *message.Text
		}(),
		Reasoning: message.Reasoning,
		ToolCalls: &toolCalls,
		MetaData:  &messageMetaData,
	}

	json.NewEncoder(w).Encode(listedMessage)
}

func isAutomatedUserFromDB(DB *gorm.DB, receiver database.User) bool {
	_ = DB
	return receiver.IsAutomated
}

func applyMessageToolInitUpdate(DB *gorm.DB, chat *database.Chat, update map[string]interface{}) (map[string]interface{}, error) {
	if chat == nil {
		return nil, fmt.Errorf("chat is required")
	}

	toolInitManager := database.NewToolInitDataManager(DB)
	effective := map[string]interface{}{}
	if chat.SharedConfig != nil && len(chat.SharedConfig.ConfigData) > 0 {
		config := map[string]interface{}{}
		if err := json.Unmarshal(chat.SharedConfig.ConfigData, &config); err == nil {
			if rawMap, ok := config["tool_init"].(map[string]interface{}); ok {
				for key, val := range rawMap {
					effective[key] = val
				}
			}
		}
	}
	if dbInit, err := toolInitManager.GetAllToolInitData(chat.ID); err == nil {
		for key, val := range dbInit {
			effective[key] = val
		}
	}

	for key, rawValue := range update {
		payload, ok := rawValue.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("tool_init[%q] must be an object", key)
		}
		if existing, exists := effective[key]; exists {
			if preserved, ok := toolinitsecret.PreserveRedactedValues(payload, existing).(map[string]interface{}); ok {
				payload = preserved
			}
			// Also keep the caller's update map in sync so the persisted
			// tool_init_data row does not receive the redacted placeholder.
			update[key] = payload
		}
		effective[key] = payload
	}

	if err := validateToolInitUpdateAgainstConfiguredTools(chat, update); err != nil {
		return nil, err
	}
	// ci#1049: a server-owned pin (bound at interaction creation from the
	// dispatch trigger) wins over this update; a redirect is rejected while an
	// equivalent restatement is merged back to the pinned value.
	pins := database.ToolInitPinsForChat(chat)
	if err := database.ValidatePinnedToolInitUpdate(pins, update); err != nil {
		return nil, err
	}
	for key, rawValue := range update {
		payload, _ := rawValue.(map[string]interface{})
		if pin, pinned := pins[strings.TrimSpace(key)]; pinned {
			payload = database.MergeToolInitPin(payload, pin)
		}
		if err := toolInitManager.StoreToolInitDataForChat(chat, key, payload); err != nil {
			return nil, err
		}
	}

	return effective, nil
}

func extractToolsFromChatConfig(chat *database.Chat) interface{} {
	if chat == nil || chat.SharedConfig == nil || len(chat.SharedConfig.ConfigData) == 0 {
		return nil
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(chat.SharedConfig.ConfigData, &config); err != nil {
		return nil
	}
	return config["tools"]
}

func validateToolInitUpdateAgainstConfiguredTools(chat *database.Chat, update map[string]interface{}) error {
	toolsRaw := extractToolsFromChatConfig(chat)
	if toolsRaw == nil {
		if len(update) > 0 {
			for key := range update {
				return fmt.Errorf("tool_init contains unknown tool key %q", key)
			}
		}
		return nil
	}

	allowed := map[string]struct{}{}
	if list, ok := toolsRaw.([]interface{}); ok {
		for _, raw := range list {
			if name, ok := raw.(string); ok {
				trimmed := strings.TrimSpace(name)
				if trimmed == "" {
					continue
				}
				allowed[trimmed] = struct{}{}
				if strings.Contains(trimmed, ":") {
					parts := strings.SplitN(trimmed, ":", 2)
					if len(parts) == 2 {
						canonical := strings.TrimSpace(parts[1])
						if canonical != "" {
							allowed[canonical] = struct{}{}
						}
					}
				}
			}
		}
	}

	for key := range update {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			return fmt.Errorf("tool_init keys must be non-empty")
		}
		if _, ok := allowed[trimmed]; !ok {
			return fmt.Errorf("tool_init contains unknown tool key %q", key)
		}
	}
	return nil
}

func redactToolInitPayload(value interface{}) interface{} {
	return toolinitsecret.RedactValue(value)
}

func (h *ChatsHandler) SignalSendMessage(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)

	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	ch, err := util.GetWebsocket(r)
	if err != nil {
		http.Error(w, "Unable to get websocket", http.StatusBadRequest)
		return
	}

	chatUuid, err := parseChatUUID(r)
	if err != nil {
		http.Error(w, "Invalid chat UUID", http.StatusBadRequest)
		return
	}

	signal := r.PathValue("signal")
	if signal == "" {
		http.Error(w, "Invalid signal", http.StatusBadRequest)
		return
	}

	var chat database.Chat
	result := DB.Preload("User1").
		Preload("User2").
		Preload("LatestMessage").
		Where("uuid = ? AND (user1_id = ? OR user2_id = ?)", chatUuid, user.ID, user.ID).
		First(&chat)

	if result.Error != nil {
		http.Error(w, "Invalid chat UUID", http.StatusBadRequest)
		return
	}

	var receiver database.User
	if chat.User1.ID == user.ID {
		receiver = chat.User2
	} else {
		receiver = chat.User1
	}

	if signal == "interrupt" {
		if receiver.IsAutomated {
			// External chat backends (eg opencode) run their generations in
			// detached goroutines outside the asynq bot:reply task, so the queue
			// cancellation below never reaches them. Give the chat backend a
			// chance to abort the live generation first.
			handled := false
			if backend, ok := chatBackendName(DB, chat); ok {
				if handler, ok := chatstate.LookupBackendInterruptHandler(backend); ok {
					handled = handler(chatUuid)
				}
			}

			queueInspector, inspectorErr := util.GetAsynqInspector(r)
			if inspectorErr == nil {
				workqueue.CancelBotReplyTask(queueInspector, chatUuid)
				// ci#656: the cancellation also drops the replies that were
				// queued behind the live turn, so the messages those replies
				// belonged to will never be consumed and must stop rendering
				// as pending.
				ClearQueuedMarkersForChat(DB, chat.ID, chatUuid)
			} else if !handled {
				http.Error(w, "Async queue unavailable", http.StatusInternalServerError)
				return
			}

			// A native bot pauses on its first confirmable tool call, which
			// already completed the queue task, so the cancellation above is a
			// no-op. Void any parked proposal as well so stopping the response is
			// authoritative and the action can no longer be executed.
			if cancelled, cancelErr := cancelPendingConfirmableActionsForChat(DB, chat.ID, user.UUID); cancelErr != nil {
				logging.Errorf("interrupt: failed to cancel pending confirmable actions for chat %s: %v", chatUuid, cancelErr)
			} else if cancelled > 0 {
				logging.Debugf("interrupt: cancelled %d pending confirmable action(s) for chat %s", cancelled, chatUuid)
			}

			// An interrupt also ends a self-driving interaction: a scheduled
			// auto-continuation must not resume a chat the user stopped.
			if stopErr := StopAutoContinueForChat(DB, chat.ID, "interrupted_by_user"); stopErr != nil {
				logging.Errorf("interrupt: failed to stop the auto-continuation loop for chat %s: %v", chatUuid, stopErr)
			}
		} else {
			ch.MessageHandler.SendMessage(
				ch,
				receiver.UUID,
				ch.MessageHandler.InterruptSignal(
					chatUuid,
					user.UUID,
				),
			)
		}
	} else {
		http.Error(w, "Invalid signal", http.StatusBadRequest)
		return
	}
}

func SendWebsocketMessage(ch *wsapi.WebSocketHandler, receiverId string, chatUuid string, user database.User, data MessageData) {
	// Convert attachments to websocket format
	var wsAttachments *[]wsapi.FileAttachment
	if data.GetAttachments() != nil {
		attachments := make([]wsapi.FileAttachment, len(*data.GetAttachments()))
		for i, att := range *data.GetAttachments() {
			attachments[i] = wsapi.FileAttachment{
				FileID:      att.FileID,
				DisplayName: att.DisplayName,
				FileName:    att.FileName,
				FileSize:    att.FileSize,
				MimeType:    att.MimeType,
			}
		}
		wsAttachments = &attachments
	}

	ch.MessageHandler.SendMessage(
		ch,
		receiverId,
		ch.MessageHandler.NewMessage(
			chatUuid,
			user.UUID,
			data.GetText(),
			data.GetReasoning(),
			data.GetMetaData(),
			data.GetToolCalls(),
			wsAttachments,
			data.GetDataType(),
		),
	)
}

// isContextExcludedTurnRow reports whether a persisted message is audit-only
// and must not be treated as a turn boundary (ci#1760). An interaction's
// interaction_start startup pipeline persists its tool calls and results as
// ordinary bot messages carrying `{"context": {"exclude": true}}`; they are
// visible in the chat transcript but are neither part of the model context nor
// the end of a turn, so auto-continue, post-interaction actions and the
// completion/failure notifications must ignore them.
func isContextExcludedTurnRow(message database.Message) bool {
	metadata, ok := decodeMessageMetadata(message.MetaData)
	if !ok {
		return false
	}
	return chatstate.IsContextExcludedMetadata(&metadata)
}
