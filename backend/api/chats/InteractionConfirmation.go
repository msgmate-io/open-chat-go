package chats

import (
	"backend/database"
	"backend/server/util"
	"backend/workqueue"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

// interactionConfirmationMetaKey is the message meta key that carries the
// interaction confirmation widget state.
const interactionConfirmationMetaKey = "interaction_confirmation"

// InteractionConfirmationStatus values stored in the widget meta.
const (
	InteractionConfirmationPending  = "pending"
	InteractionConfirmationApproved = "approved"
	InteractionConfirmationRejected = "rejected"
	// InteractionConfirmationSuperseded marks a rejected gate that was voided by
	// a re-run (ci#735): the rejection was undone and a fresh pending
	// confirmation for the same source message took its place.
	InteractionConfirmationSuperseded = "superseded"
)

type interactionConfirmationMeta struct {
	Status            string `json:"status"`
	SourceMessageUUID string `json:"source_message_uuid"`
	MessageUUID       string `json:"message_uuid,omitempty"`
	BotUUID           string `json:"bot_uuid,omitempty"`
	Title             string `json:"title,omitempty"`
	Description       string `json:"description,omitempty"`
	ChatUUID          string `json:"chat_uuid,omitempty"`
	DecidedBy         string `json:"decided_by,omitempty"`
	DecidedAt         string `json:"decided_at,omitempty"`
	// ci#735 re-run bookkeeping: a rejected gate can be undone. The voided
	// confirmation records who/when voided it and which fresh confirmation
	// replaced it; the fresh confirmation records the gate it re-runs and how
	// often that gate has been re-run in total.
	SupersededBy string `json:"superseded_by,omitempty"`
	SupersededAt string `json:"superseded_at,omitempty"`
	RerunOf      string `json:"rerun_of,omitempty"`
	RerunCount   int    `json:"rerun_count,omitempty"`
	RerunBy      string `json:"rerun_by,omitempty"`
	RerunAt      string `json:"rerun_at,omitempty"`
	// ci#1796: approving a confirmation starts a NEW separate interaction chat
	// that runs the follow-up interaction; the source chat is never resumed.
	InteractionChatUUID string `json:"interaction_chat_uuid,omitempty"`
}

// approveInteractionConfirmationRequest is the optional body accepted by the
// approve endpoint. It lets the widget apply OpenCode model/interaction
// overrides (and a refreshed tool_init) to the chat's shared config right
// before the deferred bot reply starts.
type approveInteractionConfirmationRequest struct {
	ConfigOverrides map[string]interface{} `json:"config_overrides,omitempty"`
	ToolInit        map[string]interface{} `json:"tool_init,omitempty"`
}

// rejectInteractionConfirmationRequest is the optional body accepted by the
// reject endpoint. "superseded" is used when the user switches the interaction
// to a different bot: the old gate is closed, but the surrounding event should
// read as superseded rather than a plain rejection.
type rejectInteractionConfirmationRequest struct {
	Superseded bool `json:"superseded,omitempty"`
}

// isAllowedInteractionConfirmationOverrideKey reports whether a shared-config
// key may be mutated through the approve endpoint. Only OpenCode interaction
// keys and the direct model/backend selection are allowed; everything else
// (tools, integrations, system_prompt, ...) stays under the bot/creator's
// control.
func isAllowedInteractionConfirmationOverrideKey(key string) bool {
	if strings.HasPrefix(key, "opencode_") {
		return true
	}
	switch key {
	case "model", "backend":
		return true
	default:
		return false
	}
}

func validateInteractionConfirmationOverrides(overrides map[string]interface{}) error {
	for key := range overrides {
		if !isAllowedInteractionConfirmationOverrideKey(key) {
			return fmt.Errorf("config_overrides.%s is not allowed", key)
		}
	}
	return nil
}

// applyInteractionConfirmationOverrides merges the approved overrides into the
// chat's persisted SharedChatConfig so the enqueued bot reply picks them up.
func applyInteractionConfirmationOverrides(DB *gorm.DB, chat database.Chat, req approveInteractionConfirmationRequest) error {
	if len(req.ConfigOverrides) == 0 && req.ToolInit == nil {
		return nil
	}
	if chat.SharedConfigId == nil || *chat.SharedConfigId == 0 {
		return errors.New("chat has no shared config")
	}
	var shared database.SharedChatConfig
	if err := DB.First(&shared, "id = ?", *chat.SharedConfigId).Error; err != nil {
		return err
	}
	config := map[string]interface{}{}
	if len(shared.ConfigData) > 0 {
		if err := json.Unmarshal(shared.ConfigData, &config); err != nil {
			return err
		}
	}
	for key, value := range req.ConfigOverrides {
		config[key] = value
	}
	if req.ToolInit != nil {
		config["tool_init"] = req.ToolInit
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return DB.Model(&database.SharedChatConfig{}).
		Where("id = ?", shared.ID).
		Update("config_data", database.JSONRaw(encoded)).Error
}

// decodeOptionalJSONBody decodes an optional JSON request body. An empty body
// (or EOF) leaves the target untouched and is not an error.
func decodeOptionalJSONBody(r *http.Request, target interface{}) error {
	if r.Body == nil {
		return nil
	}
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}

// BuildInteractionConfirmationMessage creates the bot message that renders the
// confirmation widget inside an interaction chat. The bot reply is enqueued
// only after the user approves the confirmation.
func BuildInteractionConfirmationMessage(
	tx *gorm.DB,
	chat database.Chat,
	botUserID uint,
	userID uint,
	botUUID string,
	sourceMessage database.Message,
	title string,
	description string,
) (database.Message, error) {
	text := title
	if text == "" {
		text = "Start coding interaction?"
	}
	confirmation := database.Message{
		ChatId:     chat.ID,
		SenderId:   botUserID,
		ReceiverId: userID,
		DataType:   "text",
		Text:       &text,
	}
	if err := tx.Create(&confirmation).Error; err != nil {
		return database.Message{}, err
	}

	// Record the confirmation message's own UUID in the widget meta so the
	// frontend can address the approve/reject endpoint without a separate
	// message lookup.
	metaBytes, err := json.Marshal(map[string]interface{}{
		"finished": true,
		interactionConfirmationMetaKey: interactionConfirmationMeta{
			Status:            InteractionConfirmationPending,
			SourceMessageUUID: sourceMessage.UUID,
			MessageUUID:       confirmation.UUID,
			BotUUID:           botUUID,
			Title:             title,
			Description:       description,
			ChatUUID:          chat.UUID,
		},
	})
	if err != nil {
		return database.Message{}, err
	}
	if err := tx.Model(&confirmation).Update("meta_data", database.JSONRaw(metaBytes)).Error; err != nil {
		return database.Message{}, err
	}
	confirmation.MetaData = database.JSONRaw(metaBytes)
	return confirmation, nil
}

// InteractionConfirmationResponse is returned by the approve/reject handlers.
type InteractionConfirmationResponse struct {
	Success bool   `json:"success"`
	Status  string `json:"status"`
	Queued  bool   `json:"queued"`
	State   string `json:"state,omitempty"`
	// ci#735: the re-run response points the client at the fresh confirmation
	// that replaced the voided rejection.
	MessageUUID string `json:"message_uuid,omitempty"`
	RerunOf     string `json:"rerun_of,omitempty"`
	RerunCount  int    `json:"rerun_count,omitempty"`
	// ci#1796: the separate interaction chat created by an approval, so the
	// widget can navigate to the chat that actually runs the interaction.
	InteractionChatUUID string `json:"interaction_chat_uuid,omitempty"`
}

// ApproveInteractionConfirmation approves a pending interaction confirmation
// and enqueues the deferred bot reply.
//
//	@Summary      Approve interaction confirmation
//	@Description  Approve a pending interaction confirmation and start the bot reply.
//	@Tags         messages
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        chat_uuid path string true "Chat UUID"
//	@Param        message_uuid path string true "Confirmation message UUID"
//	@Success      200 {object} chats.InteractionConfirmationResponse
//	@Failure      400 {string} string "Invalid request"
//	@Failure      403 {string} string "Forbidden"
//	@Failure      404 {string} string "Not found"
//	@Failure      409 {string} string "Conflict"
//	@Router       /api/v1/chats/{chat_uuid}/messages/{message_uuid}/interaction-confirmation/approve [post]
func (h *ChatsHandler) ApproveInteractionConfirmation(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}
	queueClient, clientErr := util.GetAsynqClient(r)
	queueInspector, inspectorErr := util.GetAsynqInspector(r)
	if clientErr != nil || inspectorErr != nil {
		http.Error(w, "Async queue unavailable", http.StatusInternalServerError)
		return
	}

	chat, message, meta, ok := loadPendingInteractionConfirmation(w, r, DB, user)
	if !ok {
		return
	}

	botUser, counterpartyOK := resolveChatBotCounterparty(chat, *user)
	if !counterpartyOK || !botUser.IsAutomated {
		http.Error(w, "Confirmation is only available in chats with bots", http.StatusConflict)
		return
	}

	sourceMessageUUID := meta.SourceMessageUUID
	if sourceMessageUUID == "" {
		http.Error(w, "Confirmation has no source message", http.StatusConflict)
		return
	}

	var req approveInteractionConfirmationRequest
	if err := decodeOptionalJSONBody(r, &req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if err := validateInteractionConfirmationOverrides(req.ConfigOverrides); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := applyInteractionConfirmationOverrides(DB, chat, req); err != nil {
		http.Error(w, "Failed to apply interaction overrides", http.StatusInternalServerError)
		return
	}

	var sourceMessage database.Message
	if err := DB.Where("uuid = ? AND chat_id = ?", sourceMessageUUID, chat.ID).First(&sourceMessage).Error; err != nil {
		http.Error(w, "Confirmation has no source message", http.StatusConflict)
		return
	}

	// ci#1796: an approval starts a NEW separate interaction chat that runs the
	// follow-up interaction; the source chat is never resumed.
	var interactionChat database.Chat
	var interactionMessage database.Message
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var createErr error
		interactionChat, interactionMessage, createErr = createApprovedInteractionChat(tx, chat, *user, botUser, sourceMessage)
		return createErr
	}); err != nil {
		http.Error(w, "Failed to create interaction chat", http.StatusInternalServerError)
		return
	}

	meta.Status = InteractionConfirmationApproved
	meta.DecidedBy = user.UUID
	meta.DecidedAt = time.Now().UTC().Format(time.RFC3339)
	meta.InteractionChatUUID = interactionChat.UUID
	if err := persistInteractionConfirmationMeta(DB, message, meta); err != nil {
		http.Error(w, "Failed to update confirmation", http.StatusInternalServerError)
		return
	}

	if _, enqueueErr := workqueue.EnqueueBotReply(queueClient, queueInspector, workqueue.BotReplyPayload{
		ChatUUID:    interactionChat.UUID,
		MessageUUID: interactionMessage.UUID,
		BotUserID:   botUser.ID,
	}); enqueueErr != nil {
		http.Error(w, "Failed to enqueue bot reply", http.StatusInternalServerError)
		return
	}

	// Emit the interaction-confirmed notification once the interaction leaves
	// the pending gate and its deferred reply is enqueued. Best-effort and
	// detached so notification delivery never delays the approval response.
	chatsDetachedDBWork.Go(func() { maybeDispatchInteractionConfirmedNotification(context.Background(), DB, chat, *user) })

	writeInteractionConfirmationResponse(w, InteractionConfirmationResponse{
		Success:             true,
		Status:              InteractionConfirmationApproved,
		Queued:              true,
		State:               "active",
		InteractionChatUUID: interactionChat.UUID,
	})
}

// createApprovedInteractionChat creates the separate interaction chat that runs
// the follow-up interaction of an approved confirmation (ci#1796). It mirrors
// the bot-interaction chat construction: the chat is paired with the same bot
// user, typed "interaction", inherits the source chat's tags and shared config
// (including the just-approved overrides), and carries a copy of the source
// message as its first user message so the enqueued bot reply has a message to
// answer.
func createApprovedInteractionChat(tx *gorm.DB, sourceChat database.Chat, owner database.User, botUser database.User, sourceMessage database.Message) (database.Chat, database.Message, error) {
	tags := database.NormalizeChatTags([]string(sourceChat.Tags))
	var chat database.Chat
	if owner.ID < botUser.ID {
		chat = database.Chat{User1Id: owner.ID, User2Id: botUser.ID, ChatType: "interaction", Tags: tags}
	} else {
		chat = database.Chat{User1Id: botUser.ID, User2Id: owner.ID, ChatType: "interaction", Tags: tags}
	}
	if err := tx.Create(&chat).Error; err != nil {
		return database.Chat{}, database.Message{}, err
	}

	if sourceChat.SharedConfigId != nil && *sourceChat.SharedConfigId != 0 {
		var sourceShared database.SharedChatConfig
		if err := tx.First(&sourceShared, "id = ?", *sourceChat.SharedConfigId).Error; err != nil {
			return database.Chat{}, database.Message{}, err
		}
		sharedConfig := database.SharedChatConfig{ChatId: chat.ID, ConfigData: sourceShared.ConfigData}
		if err := tx.Create(&sharedConfig).Error; err != nil {
			return database.Chat{}, database.Message{}, err
		}
		if err := tx.Model(&chat).Update("shared_config_id", sharedConfig.ID).Error; err != nil {
			return database.Chat{}, database.Message{}, err
		}
	}

	text := ""
	if sourceMessage.Text != nil {
		text = *sourceMessage.Text
	}
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   owner.ID,
		ReceiverId: botUser.ID,
		DataType:   "text",
		Text:       &text,
	}
	if err := tx.Create(&message).Error; err != nil {
		return database.Chat{}, database.Message{}, err
	}
	if err := tx.Model(&chat).Update("latest_message_id", message.ID).Error; err != nil {
		return database.Chat{}, database.Message{}, err
	}
	return chat, message, nil
}

// RejectInteractionConfirmation rejects a pending interaction confirmation and
// immediately fails the interaction.
//
//	@Summary      Reject interaction confirmation
//	@Description  Reject a pending interaction confirmation; the interaction fails immediately.
//	@Tags         messages
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        chat_uuid path string true "Chat UUID"
//	@Param        message_uuid path string true "Confirmation message UUID"
//	@Success      200 {object} chats.InteractionConfirmationResponse
//	@Failure      400 {string} string "Invalid request"
//	@Failure      403 {string} string "Forbidden"
//	@Failure      404 {string} string "Not found"
//	@Failure      409 {string} string "Conflict"
//	@Router       /api/v1/chats/{chat_uuid}/messages/{message_uuid}/interaction-confirmation/reject [post]
func (h *ChatsHandler) RejectInteractionConfirmation(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	chat, message, meta, ok := loadPendingInteractionConfirmation(w, r, DB, user)
	if !ok {
		return
	}

	var req rejectInteractionConfirmationRequest
	if err := decodeOptionalJSONBody(r, &req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	meta.Status = InteractionConfirmationRejected
	meta.DecidedBy = user.UUID
	meta.DecidedAt = time.Now().UTC().Format(time.RFC3339)

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := persistInteractionConfirmationMeta(tx, message, meta); err != nil {
			return err
		}
		eventMeta, marshalErr := json.Marshal(map[string]interface{}{
			"finished":                        true,
			"error":                           true,
			"event_type":                      "interaction_confirmation",
			"event_phase":                     InteractionConfirmationRejected,
			"interaction_confirmation_status": InteractionConfirmationRejected,
		})
		if marshalErr != nil {
			return marshalErr
		}
		eventText := "The interaction was rejected by the user."
		if req.Superseded {
			eventText = "The interaction was superseded by a new interaction."
		}
		event := database.Message{
			ChatId:     chat.ID,
			SenderId:   message.SenderId,
			ReceiverId: message.ReceiverId,
			DataType:   "event",
			Text:       &eventText,
			MetaData:   database.JSONRaw(eventMeta),
		}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		return tx.Model(&chat).Update("latest_message_id", event.ID).Error
	})
	if err != nil {
		http.Error(w, "Failed to reject confirmation", http.StatusInternalServerError)
		return
	}

	writeInteractionConfirmationResponse(w, InteractionConfirmationResponse{
		Success: true,
		Status:  InteractionConfirmationRejected,
		Queued:  false,
		State:   "failed",
	})
}

func loadPendingInteractionConfirmation(w http.ResponseWriter, r *http.Request, DB *gorm.DB, user *database.User) (database.Chat, database.Message, *interactionConfirmationMeta, bool) {
	chat, message, meta, ok := loadInteractionConfirmation(w, r, DB, user, InteractionConfirmationPending)
	if !ok {
		return chat, message, meta, false
	}
	if meta.Status != InteractionConfirmationPending {
		http.Error(w, "Confirmation has already been resolved", http.StatusConflict)
		return database.Chat{}, database.Message{}, nil, false
	}
	return chat, message, meta, true
}

// RerunInteractionConfirmation voids a rejected interaction confirmation so the
// interaction can be re-dispatched cleanly (ci#735). A rejection is recorded as
// an error event and settles the gate, which made an accidental rejection
// unrecoverable: the source interaction could never be approved again.
//
// The endpoint is the "undo rejection" affordance of the confirmation widget. It
//   - flips the rejected gate to "superseded" (kept as the audit record, with
//     superseded_by/superseded_at),
//   - creates a fresh pending confirmation for the same source message,
//     chained to the voided gate via rerun_of and carrying the re-run count, and
//   - writes a "re-run" event message so the undo is logged in the chat and the
//     interaction state/API surface the re-run.
//
// Only a user with access to the chat (scopedChatQuery) may re-run, and only the
// chat's rejected gate may be re-run; an already pending or approved gate stays
// untouched.
//
//	@Summary      Re-run rejected interaction confirmation
//	@Description  Void a rejected interaction confirmation and re-open the interaction gate for a new decision.
//	@Tags         messages
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        chat_uuid path string true "Chat UUID"
//	@Param        message_uuid path string true "Rejected confirmation message UUID"
//	@Success      200 {object} chats.InteractionConfirmationResponse
//	@Failure      400 {string} string "Invalid request"
//	@Failure      403 {string} string "Forbidden"
//	@Failure      404 {string} string "Not found"
//	@Failure      409 {string} string "Conflict"
//	@Router       /api/v1/chats/{chat_uuid}/messages/{message_uuid}/interaction-confirmation/rerun [post]
func (h *ChatsHandler) RerunInteractionConfirmation(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	chat, message, meta, ok := loadInteractionConfirmation(w, r, DB, user, InteractionConfirmationRejected)
	if !ok {
		return
	}
	if meta.Status != InteractionConfirmationRejected {
		http.Error(w, "Only a rejected confirmation can be re-run", http.StatusConflict)
		return
	}

	botUser, counterpartyOK := resolveChatBotCounterparty(chat, *user)
	if !counterpartyOK || !botUser.IsAutomated {
		http.Error(w, "Confirmation is only available in chats with bots", http.StatusConflict)
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	rerunCount := meta.RerunCount + 1

	var rerunConfirmation database.Message
	var event database.Message
	err = DB.Transaction(func(tx *gorm.DB) error {
		// Void the rejected gate, keeping it as the audit record of the undo.
		voided := *meta
		voided.Status = InteractionConfirmationSuperseded
		voided.SupersededBy = user.UUID
		voided.SupersededAt = now
		if err := persistInteractionConfirmationMeta(tx, message, &voided); err != nil {
			return err
		}

		// Re-open the gate with a fresh pending confirmation for the same source
		// message so the interaction can be decided again.
		title := actionTaskFirstNonEmpty(meta.Title, "Start coding interaction?")
		fresh := interactionConfirmationMeta{
			Status:            InteractionConfirmationPending,
			SourceMessageUUID: meta.SourceMessageUUID,
			BotUUID:           meta.BotUUID,
			Title:             title,
			Description:       meta.Description,
			ChatUUID:          meta.ChatUUID,
			RerunOf:           message.UUID,
			RerunCount:        rerunCount,
			RerunBy:           user.UUID,
			RerunAt:           now,
		}
		text := title
		rerunConfirmation = database.Message{
			ChatId:     chat.ID,
			SenderId:   message.SenderId,
			ReceiverId: message.ReceiverId,
			DataType:   "text",
			Text:       &text,
		}
		if err := tx.Create(&rerunConfirmation).Error; err != nil {
			return err
		}
		fresh.MessageUUID = rerunConfirmation.UUID
		freshMeta, marshalErr := json.Marshal(map[string]interface{}{
			"finished":                     true,
			interactionConfirmationMetaKey: fresh,
		})
		if marshalErr != nil {
			return marshalErr
		}
		if err := tx.Model(&rerunConfirmation).Update("meta_data", database.JSONRaw(freshMeta)).Error; err != nil {
			return err
		}
		rerunConfirmation.MetaData = database.JSONRaw(freshMeta)

		// Log the re-run as an event so it is visible in the chat transcript and
		// never looks like an unexplained new confirmation.
		eventMeta, marshalErr := json.Marshal(map[string]interface{}{
			"finished":                        true,
			"event_type":                      "interaction_confirmation",
			"event_phase":                     "rerun",
			"interaction_confirmation_status": InteractionConfirmationSuperseded,
			"rerun_of":                        message.UUID,
			"rerun_message_uuid":              rerunConfirmation.UUID,
			"rerun_count":                     rerunCount,
		})
		if marshalErr != nil {
			return marshalErr
		}
		eventText := "The rejected interaction was re-run by the user."
		event = database.Message{
			ChatId:     chat.ID,
			SenderId:   message.SenderId,
			ReceiverId: message.ReceiverId,
			DataType:   "event",
			Text:       &eventText,
			MetaData:   database.JSONRaw(eventMeta),
		}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		return tx.Model(&chat).Update("latest_message_id", event.ID).Error
	})
	if err != nil {
		http.Error(w, "Failed to re-run confirmation", http.StatusInternalServerError)
		return
	}

	writeInteractionConfirmationResponse(w, InteractionConfirmationResponse{
		Success:     true,
		Status:      InteractionConfirmationPending,
		Queued:      false,
		State:       "needs_confirmation",
		MessageUUID: rerunConfirmation.UUID,
		RerunOf:     message.UUID,
		RerunCount:  rerunCount,
	})
}

// loadInteractionConfirmation loads a chat-scoped interaction confirmation
// message and its widget meta. expectedStatus, when non-empty, restricts the
// call to that gate status so the approve/reject/rerun handlers can only act on
// the state they are meant to resolve.
func loadInteractionConfirmation(w http.ResponseWriter, r *http.Request, DB *gorm.DB, user *database.User, expectedStatus string) (database.Chat, database.Message, *interactionConfirmationMeta, bool) {
	chatUUID, chatUUIDErr := parseChatUUID(r)
	messageUUID := r.PathValue("message_uuid")
	if chatUUIDErr != nil || messageUUID == "" {
		http.Error(w, "Invalid chat/message UUID", http.StatusBadRequest)
		return database.Chat{}, database.Message{}, nil, false
	}

	var chat database.Chat
	if err := scopedChatQuery(DB, user).
		Preload("User1").
		Preload("User2").
		Where("uuid = ?", chatUUID).
		First(&chat).Error; err != nil {
		http.Error(w, "Chat not found", http.StatusNotFound)
		return database.Chat{}, database.Message{}, nil, false
	}

	var message database.Message
	if err := DB.Where("uuid = ? AND chat_id = ?", messageUUID, chat.ID).First(&message).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Message not found", http.StatusNotFound)
			return database.Chat{}, database.Message{}, nil, false
		}
		http.Error(w, "Failed to load message", http.StatusInternalServerError)
		return database.Chat{}, database.Message{}, nil, false
	}

	meta, err := parseInteractionConfirmationMeta(message)
	if err != nil {
		http.Error(w, "Message is not an interaction confirmation", http.StatusConflict)
		return database.Chat{}, database.Message{}, nil, false
	}
	if expectedStatus != "" && meta.Status != expectedStatus {
		if expectedStatus == InteractionConfirmationRejected {
			http.Error(w, "Only a rejected confirmation can be re-run", http.StatusConflict)
			return database.Chat{}, database.Message{}, nil, false
		}
		http.Error(w, "Confirmation has already been resolved", http.StatusConflict)
		return database.Chat{}, database.Message{}, nil, false
	}
	return chat, message, meta, true
}

func parseInteractionConfirmationMeta(message database.Message) (*interactionConfirmationMeta, error) {
	if len(message.MetaData) == 0 {
		return nil, errors.New("no meta")
	}
	raw := map[string]interface{}{}
	if err := json.Unmarshal(message.MetaData, &raw); err != nil {
		return nil, err
	}
	entry, ok := raw[interactionConfirmationMetaKey].(map[string]interface{})
	if !ok {
		return nil, errors.New("no interaction confirmation")
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	var meta interactionConfirmationMeta
	if err := json.Unmarshal(encoded, &meta); err != nil {
		return nil, err
	}
	if meta.Status == "" {
		meta.Status = InteractionConfirmationPending
	}
	return &meta, nil
}

func persistInteractionConfirmationMeta(DB *gorm.DB, message database.Message, meta *interactionConfirmationMeta) error {
	raw := map[string]interface{}{}
	if len(message.MetaData) > 0 {
		_ = json.Unmarshal(message.MetaData, &raw)
	}
	raw[interactionConfirmationMetaKey] = meta
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return DB.Model(&database.Message{}).Where("id = ?", message.ID).Update("meta_data", database.JSONRaw(encoded)).Error
}

func writeInteractionConfirmationResponse(w http.ResponseWriter, response InteractionConfirmationResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}
