package tools

import (
	"backend/api"
	"backend/api/chats"
	"backend/api/msgmate"
	"backend/database"
	"backend/logging"
	"backend/server/util"
	"backend/suspend"
	"backend/workqueue"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
)

type ConfirmableActionExecuteRequest struct {
	Input                map[string]interface{} `json:"input,omitempty"`
	ContinueAfterExecute *bool                  `json:"continue_after_execute,omitempty"`
	// AdminPassword is the current admin user's account password for a
	// confirmable action whose confirmation policy requires admin-password
	// step-up (action payload has requires_admin_password=true). It is verified
	// server-side and is never passed to the tool, model, message metadata,
	// database rows, logs, error bodies or tool result.
	AdminPassword string `json:"admin_password,omitempty"`
}

// Admin-password step-up failure codes returned in ConfirmableActionExecuteResponse.Status.
const (
	confirmableAdminPasswordStatusRequired    = "admin_password_required"
	confirmableAdminPasswordStatusIncorrect   = "admin_password_incorrect"
	confirmableAdminPasswordStatusForbidden   = "admin_password_forbidden"
	confirmableAdminPasswordStatusUnavailable = "admin_password_unavailable"
	confirmableAdminPasswordStatusCheckFailed = "admin_password_check_failed"
)

// verifyConfirmableActionAdminPassword checks the step-up password against the
// current user's stored password hash. It returns (0, "", "") on success and a
// non-zero HTTP status with a safe message and status code on failure. The
// supplied password is never logged, stored, echoed or included in any error.
func verifyConfirmableActionAdminPassword(DB *gorm.DB, user *database.User, password string) (int, string, string) {
	if user == nil || !user.IsAdmin {
		return http.StatusForbidden, confirmableAdminPasswordStatusForbidden, "Admin privileges required for this action"
	}
	if len(password) == 0 {
		return http.StatusBadRequest, confirmableAdminPasswordStatusRequired, "Admin password is required to execute this action"
	}
	var current database.User
	if err := DB.Select("id, is_admin, password_hash").First(&current, user.ID).Error; err != nil {
		return http.StatusInternalServerError, confirmableAdminPasswordStatusCheckFailed, "Unable to verify admin password"
	}
	if !current.IsAdmin {
		return http.StatusForbidden, confirmableAdminPasswordStatusForbidden, "Admin privileges required for this action"
	}
	if err := database.VerifyUserPassword(&current, password); err != nil {
		if errors.Is(err, database.ErrAccountHasNoPassword) {
			return http.StatusForbidden, confirmableAdminPasswordStatusUnavailable, "Current admin account has no password configured"
		}
		return http.StatusUnauthorized, confirmableAdminPasswordStatusIncorrect, "Admin password is incorrect"
	}
	return 0, "", ""
}

// writeConfirmableActionError writes a JSON error response consistent with the
// execute response shape so clients can render a retryable inline error. It
// carries no secret material.
func writeConfirmableActionError(w http.ResponseWriter, status int, actionID, targetTool, statusCode, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ConfirmableActionExecuteResponse{
		Success:    false,
		Status:     statusCode,
		ActionID:   actionID,
		TargetTool: targetTool,
		Error:      message,
	})
}

// continuation_outcome* label how a card-originated confirmable action continues
// the chat. They are the wording of the single decision line the handler logs
// (ci#1147): before it, "the chat is fine" and "the chat is stalled" looked the
// same in the log.
const (
	continuationOutcomeUnlockRequired = "unlock_required"
	continuationOutcomeResumedTurn    = "resumed_turn"
	continuationOutcomeQueued         = "continuation_queued"
	continuationOutcomeMissing        = "no_continuation"
)

// confirmableContinuationMessageUUID decides which event message a card-originated
// approval keys its follow-up bot turn on.
//
// ci#1147: the continuation is armed for EVERY decision that is not an
// unlock-required hold, not only when the model asked for it with
// continue_after_execute. That flag describes the model's preference; the user
// approving a card still deserves a follow-up turn, and a model-emitted action
// that omitted the flag (or a round with several confirmable calls, where only
// one of them can be parked at a time) otherwise ended with zero bot turns.
// Unlock-required actions keep waiting for the user and get no continuation.
func confirmableContinuationMessageUUID(eventMessageUUID string, unlockRequired bool) string {
	if unlockRequired {
		return ""
	}
	return eventMessageUUID
}

// classifyConfirmableContinuation reports how the approval continues the chat.
// A live parked generation absorbs the decision first (resumed_turn); otherwise
// the approval is queued as a fresh continuation; an unlock-required hold and a
// decision without an arming event (which the handler treats as an error) are
// the remaining two cases.
func classifyConfirmableContinuation(resumedTurn, unlockRequired bool, continuationMessageUUID string) string {
	switch {
	case unlockRequired:
		return continuationOutcomeUnlockRequired
	case resumedTurn:
		return continuationOutcomeResumedTurn
	case continuationMessageUUID == "":
		return continuationOutcomeMissing
	default:
		return continuationOutcomeQueued
	}
}

type ConfirmableActionExecuteResponse struct {
	Success              bool   `json:"success"`
	Status               string `json:"status"`
	ActionID             string `json:"action_id"`
	TargetTool           string `json:"target_tool_name"`
	ToolResult           string `json:"tool_result,omitempty"`
	Error                string `json:"error,omitempty"`
	ContinueAfterExecute bool   `json:"continue_after_execute"`
	// ResumedTurn reports that the decision was delivered back into the parked
	// generation (ci#1116): the tool result landed in the same turn instead of a
	// new bot reply being queued.
	ResumedTurn bool `json:"resumed_turn"`
	// ContinuationQueued reports that no live park was found, so the fallback
	// queued a fresh bot reply.
	ContinuationQueued bool `json:"continuation_queued"`
	// ContinuationError reports that no live park was found *and* the fallback
	// continuation could not be queued (ci#1142). The decision was persisted,
	// but nothing will produce the follow-up bot turn: the caller is told out
	// loud instead of the chat silently staying active forever.
	ContinuationError string                 `json:"continuation_error,omitempty"`
	UpdatedAction     map[string]interface{} `json:"updated_action,omitempty"`
}

// ConfirmableActionRejectRequest is the body of a confirm-actions reject call.
// ContinueAfterReject defaults to true: rejecting an action resumes the
// interaction so the model can acknowledge the rejection and propose an
// alternative, instead of leaving the chat hanging with no reply.
type ConfirmableActionRejectRequest struct {
	Reason              string `json:"reason,omitempty"`
	ContinueAfterReject *bool  `json:"continue_after_reject,omitempty"`
}

func getToolInitForChat(DB *gorm.DB, chat database.Chat, toolName string) map[string]interface{} {
	return database.NewToolInitDataManager(DB).ResolveToolInitData(chat, toolName)
}

// toolRuntimeSelfHost returns the base URL an in-process tool execution can
// use to call back into the backend API. The request's Host header points at
// the browser-facing address (eg a loopback port published on the host), which
// is NOT reachable from inside the backend container - so prefer the
// configured self host (HOST/PORT env), the same source the bot runtime uses
// for trustedToolRuntime api_host.
func toolRuntimeSelfHost(r *http.Request) string {
	selfHost := strings.TrimSpace(os.Getenv("HOST"))
	if selfHost != "" {
		selfPort := strings.TrimSpace(os.Getenv("PORT"))
		if selfPort == "" {
			selfPort = "1984"
		}
		return fmt.Sprintf("http://%s:%s", selfHost, selfPort)
	}
	return requestBaseURL(r)
}

func requestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}

	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if commaIdx := strings.Index(host, ","); commaIdx >= 0 {
		host = strings.TrimSpace(host[:commaIdx])
	}
	if host == "" {
		return ""
	}

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}

	return scheme + "://" + host
}

func mergeToolInitWithTrustedRuntime(initData map[string]interface{}, runtime map[string]interface{}) map[string]interface{} {
	merged := map[string]interface{}{}
	for k, v := range initData {
		merged[k] = v
	}
	if apiHost, ok := runtime["api_host"].(string); ok && strings.TrimSpace(apiHost) != "" {
		merged["api_host"] = strings.TrimSpace(apiHost)
	}
	if sessionID, ok := runtime["session_id"].(string); ok && strings.TrimSpace(sessionID) != "" {
		merged["session_id"] = strings.TrimSpace(sessionID)
	}
	merged["_runtime"] = runtime
	return merged
}

func getOrCreateBotSessionToken(DB *gorm.DB, botUserID uint) (string, error) {
	now := time.Now().UTC()
	var existing database.Session
	if err := DB.Where("user_id = ? AND expiry > ?", botUserID, now).
		Order("expiry desc").
		First(&existing).Error; err == nil {
		if strings.TrimSpace(existing.Token) != "" {
			return strings.TrimSpace(existing.Token), nil
		}
	}

	expiry := now.Add(30 * time.Minute)
	token := api.GenerateToken()
	row := database.Session{
		UserId: botUserID,
		Token:  token,
		Data:   []byte{},
		Expiry: expiry,
	}
	if err := DB.Create(&row).Error; err != nil {
		return "", err
	}
	return token, nil
}

func findBotAndReceiver(chat database.Chat, user database.User) (uint, uint) {
	if chat.User1.IsAutomated {
		return chat.User1.ID, chat.User2.ID
	}
	if chat.User2.IsAutomated {
		return chat.User2.ID, chat.User1.ID
	}
	if chat.User1.ID == user.ID {
		return chat.User2.ID, chat.User1.ID
	}
	return chat.User1.ID, chat.User2.ID
}

// updateSourceMessageToolCallResult records the executed tool result in the
// source message's tool_calls and flips the tool call status from
// pending_confirmation to the given terminal status ("succeeded"/"failed"),
// so the interaction no longer reports a pending confirmation.
func updateSourceMessageToolCallResult(tx *gorm.DB, sourceMessage database.Message, actionID, toolResult, status string) error {
	if sourceMessage.ToolCalls == nil || len(*sourceMessage.ToolCalls) == 0 {
		return nil
	}

	updatedToolCalls := make([]json.RawMessage, 0, len(*sourceMessage.ToolCalls))
	updated := false
	for _, rawToolCall := range *sourceMessage.ToolCalls {
		var toolCall map[string]interface{}
		if err := json.Unmarshal(rawToolCall, &toolCall); err != nil {
			updatedToolCalls = append(updatedToolCalls, rawToolCall)
			continue
		}

		toolCallID, _ := toolCall["id"].(string)
		if toolCallID == actionID {
			toolCall["result"] = toolResult
			// The top-level status is what InteractionStatus scans to decide
			// whether the chat is still waiting for a user confirmation; the
			// nested confirmation meta is what the UI renders.
			toolCall["status"] = status
			if confirmationMeta, ok := toolCall["confirmation"].(map[string]interface{}); ok {
				confirmationMeta["status"] = "executed"
				confirmationMeta["executed"] = true
				toolCall["confirmation"] = confirmationMeta
			}
			updated = true
		}

		encoded, err := json.Marshal(toolCall)
		if err != nil {
			updatedToolCalls = append(updatedToolCalls, rawToolCall)
			continue
		}
		updatedToolCalls = append(updatedToolCalls, encoded)
	}

	if !updated {
		return nil
	}

	encodedToolCalls, err := json.Marshal(updatedToolCalls)
	if err != nil {
		return err
	}

	return tx.Model(&database.Message{}).Where("id = ?", sourceMessage.ID).Update("tool_calls", string(encodedToolCalls)).Error
}

// RejectConfirmableAction marks a pending confirmable action as rejected by the
// user without executing the target tool. It records the decision on the source
// message so the model sees the rejection in its tool-call context on the next
// turn, and emits an event message for the chat timeline. It intentionally does
// not enqueue a continuation.
func (h *ToolsHandler) RejectConfirmableAction(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	chatUUID, chatUUIDErr := util.ParsePathUUID(r, "chat_uuid")
	messageUUID := r.PathValue("message_uuid")
	actionID := r.PathValue("action_id")
	if chatUUIDErr != nil || messageUUID == "" || actionID == "" {
		http.Error(w, "Invalid confirmable action path", http.StatusBadRequest)
		return
	}

	reason := ""
	continueAfterReject := true
	if r.Body != nil {
		var req ConfirmableActionRejectRequest
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr == nil {
			reason = strings.TrimSpace(req.Reason)
			if req.ContinueAfterReject != nil {
				continueAfterReject = *req.ContinueAfterReject
			}
		}
	}

	var chat database.Chat
	chatQuery := DB
	if !user.IsAdmin {
		chatQuery = chatQuery.Where("user1_id = ? OR user2_id = ?", user.ID, user.ID)
	}
	if err := chatQuery.Preload("User1").
		Preload("User2").
		Preload("SharedConfig").
		Where("uuid = ?", chatUUID).
		First(&chat).Error; err != nil {
		http.Error(w, "Chat not found or access denied", http.StatusNotFound)
		return
	}

	var sourceMessage database.Message
	if err := DB.Where("uuid = ? AND chat_id = ?", messageUUID, chat.ID).First(&sourceMessage).Error; err != nil {
		http.Error(w, "Message not found", http.StatusNotFound)
		return
	}

	messageMeta := map[string]interface{}{}
	if len(sourceMessage.MetaData) > 0 {
		_ = json.Unmarshal(sourceMessage.MetaData, &messageMeta)
	}
	actionsRaw, ok := messageMeta["confirmable_actions"].([]interface{})
	if !ok || len(actionsRaw) == 0 {
		http.Error(w, "No confirmable actions in message metadata", http.StatusBadRequest)
		return
	}

	actionIndex := -1
	var selectedAction map[string]interface{}
	for i, rawAction := range actionsRaw {
		action, ok := rawAction.(map[string]interface{})
		if !ok {
			continue
		}
		if id, _ := action["action_id"].(string); id == actionID {
			actionIndex = i
			selectedAction = action
			break
		}
	}
	if actionIndex < 0 {
		http.Error(w, "Confirmable action not found", http.StatusNotFound)
		return
	}

	status, _ := selectedAction["status"].(string)
	if status != "" && status != "pending" {
		http.Error(w, "Action already handled", http.StatusConflict)
		return
	}

	targetToolName, _ := selectedAction["target_tool_name"].(string)
	botUserID, humanUserID := findBotAndReceiver(chat, *user)
	if botUserID == 0 {
		http.Error(w, "No bot user available for this chat", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)

	eventText := fmt.Sprintf("Rejected action `%s`.", targetToolName)
	reasonSuffix := ""
	if reason != "" {
		eventText = fmt.Sprintf("Rejected action `%s`: %s", targetToolName, reason)
		reasonSuffix = ": " + reason
	}
	// The tool result the model sees on the continuation turn must steer it away
	// from blindly retrying the rejected action.
	toolResultText := fmt.Sprintf(
		"The user rejected the proposed action `%s`%s. Do not retry it; acknowledge the rejection and ask how to proceed or propose an alternative.",
		targetToolName, reasonSuffix,
	)

	selectedAction["status"] = "rejected"
	selectedAction["rejected_by"] = user.UUID
	selectedAction["rejected_at"] = now
	selectedAction["rejection_reason"] = reason

	actionsRaw[actionIndex] = selectedAction
	messageMeta["confirmable_actions"] = actionsRaw
	updatedMetaBytes, _ := json.Marshal(messageMeta)

	rejectionMessageUUID := ""
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&database.Message{}).Where("id = ?", sourceMessage.ID).Update("meta_data", database.JSONRaw(updatedMetaBytes)).Error; err != nil {
			return err
		}
		if err := markSourceMessageToolCallRejected(tx, sourceMessage, actionID, toolResultText); err != nil {
			return err
		}
		eventMeta := map[string]interface{}{
			"finished":    true,
			"event_type":  "confirmable_action_execute",
			"event_phase": "rejected",
			"confirmable_action_execution": map[string]interface{}{
				"action_id":           actionID,
				"target_tool_name":    targetToolName,
				"rejected_by":         user.UUID,
				"rejected_at":         now,
				"rejection_reason":    reason,
				"source_message_uuid": sourceMessage.UUID,
			},
		}
		eventMetaBytes, _ := json.Marshal(eventMeta)
		eventMessage := database.Message{
			ChatId:     chat.ID,
			SenderId:   humanUserID,
			ReceiverId: botUserID,
			DataType:   "event",
			Text:       &eventText,
			MetaData:   database.JSONRaw(eventMetaBytes),
		}
		if err := tx.Create(&eventMessage).Error; err != nil {
			return err
		}
		if continueAfterReject {
			rejectionMessageUUID = eventMessage.UUID
		}
		return tx.Model(&chat).Update("latest_message_id", eventMessage.ID).Error
	})
	if err != nil {
		http.Error(w, "Failed to persist confirmable action rejection", http.StatusInternalServerError)
		return
	}

	// Resume the interaction so the model observes the rejection (recorded as the
	// tool-call result) and can respond with a clear acknowledgement and
	// alternative, rather than the chat being left with no reply.
	// ci#1116: deliver the rejection back into the parked generation first, so the
	// model observes it as the tool-call result inside the SAME turn. Queueing a
	// fresh bot reply is only the fallback for an expired/unknown suspension.
	// The delivery is attempted unconditionally: the parked generation must never
	// be left to expire on its TTL, but a caller that explicitly asked for no
	// continuation still gets no queued reply.
	resumedTurn, resumeErr := resumeParkedTurn(r.Context(), chatUUID, actionID, suspend.Decision{
		Result:   toolResultText,
		Rejected: true,
		Reason:   reason,
		ActionID: actionID,
	})
	if resumeErr != nil {
		logging.Errorf("failed to resume parked confirmable turn for action %s: %v", actionID, resumeErr)
	}
	resumed := resumedTurn && resumeErr == nil

	continuationQueued := false
	if !resumed && continueAfterReject && rejectionMessageUUID != "" {
		queueClient, clientErr := util.GetAsynqClient(r)
		queueInspector, inspectorErr := util.GetAsynqInspector(r)
		if clientErr == nil && inspectorErr == nil {
			if _, enqueueErr := workqueue.EnqueueBotReply(queueClient, queueInspector, workqueue.BotReplyPayload{
				ChatUUID:    chatUUID,
				MessageUUID: rejectionMessageUUID,
				BotUserID:   botUserID,
			}); enqueueErr == nil {
				continuationQueued = true
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":               true,
		"status":                "rejected",
		"action_id":             actionID,
		"continue_after_reject": continueAfterReject,
		"resumed_turn":          resumed,
		"continuation_queued":   continuationQueued,
	})
}

// markSourceMessageToolCallRejected flips a pending tool call to the rejected
// terminal state and records the rejection text as its result.
func markSourceMessageToolCallRejected(tx *gorm.DB, sourceMessage database.Message, actionID, rejectionText string) error {
	if sourceMessage.ToolCalls == nil || len(*sourceMessage.ToolCalls) == 0 {
		return nil
	}
	updatedToolCalls := make([]json.RawMessage, 0, len(*sourceMessage.ToolCalls))
	updated := false
	for _, rawToolCall := range *sourceMessage.ToolCalls {
		var toolCall map[string]interface{}
		if err := json.Unmarshal(rawToolCall, &toolCall); err != nil {
			updatedToolCalls = append(updatedToolCalls, rawToolCall)
			continue
		}
		toolCallID, _ := toolCall["id"].(string)
		if toolCallID == actionID {
			toolCall["result"] = rejectionText
			toolCall["status"] = "rejected"
			if confirmationMeta, ok := toolCall["confirmation"].(map[string]interface{}); ok {
				confirmationMeta["status"] = "rejected"
				confirmationMeta["rejected"] = true
				toolCall["confirmation"] = confirmationMeta
			}
			updated = true
		}
		encoded, err := json.Marshal(toolCall)
		if err != nil {
			updatedToolCalls = append(updatedToolCalls, rawToolCall)
			continue
		}
		updatedToolCalls = append(updatedToolCalls, encoded)
	}
	if !updated {
		return nil
	}
	encodedToolCalls, err := json.Marshal(updatedToolCalls)
	if err != nil {
		return err
	}
	return tx.Model(&database.Message{}).Where("id = ?", sourceMessage.ID).Update("tool_calls", string(encodedToolCalls)).Error
}

// ExecuteConfirmableAction executes an approved confirmable action after the
// user confirms it. When the action's stored confirmation policy carries
// requires_admin_password=true, the caller must be an authenticated admin and
// supply that admin account's current password in the request body; the
// password is verified server-side and is never forwarded to the tool, model,
// metadata, logs or error response.
//
//	@Summary      Execute confirmable action
//	@Description  Execute an approved confirmable action. Admin-password actions require `admin_password` for the current admin user: missing -> 400, incorrect -> 401, non-admin or account without password -> 403. Failed step-up checks keep the action pending and retryable.
//	@Tags         tools
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        chat_uuid path string true "Chat UUID"
//	@Param        message_uuid path string true "Source message UUID"
//	@Param        action_id path string true "Confirmable action ID"
//	@Param        request body ConfirmableActionExecuteRequest true "Execution payload (admin_password is required when the action requires admin-password step-up)"
//	@Success      200 {object} ConfirmableActionExecuteResponse
//	@Failure      400 {object} ConfirmableActionExecuteResponse "Invalid request or missing admin_password"
//	@Failure      401 {object} ConfirmableActionExecuteResponse "Incorrect admin_password"
//	@Failure      403 {object} ConfirmableActionExecuteResponse "Admin privileges required or admin account has no password"
//	@Failure      404 {string} string "Not found"
//	@Failure      409 {string} string "Action already handled"
//	@Router       /api/v1/chats/{chat_uuid}/messages/{message_uuid}/confirm-actions/{action_id}/execute [post]
func (h *ToolsHandler) ExecuteConfirmableAction(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	chatUUID, chatUUIDErr := util.ParsePathUUID(r, "chat_uuid")
	messageUUID := r.PathValue("message_uuid")
	actionID := r.PathValue("action_id")
	if chatUUIDErr != nil || messageUUID == "" || actionID == "" {
		http.Error(w, "Invalid confirmable action path", http.StatusBadRequest)
		return
	}

	var req ConfirmableActionExecuteRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	var chat database.Chat
	chatQuery := DB
	if !user.IsAdmin {
		chatQuery = chatQuery.Where("user1_id = ? OR user2_id = ?", user.ID, user.ID)
	}
	if err := chatQuery.Preload("User1").
		Preload("User2").
		Preload("SharedConfig").
		Where("uuid = ?", chatUUID).
		First(&chat).Error; err != nil {
		http.Error(w, "Chat not found or access denied", http.StatusNotFound)
		return
	}

	var sourceMessage database.Message
	if err := DB.Where("uuid = ? AND chat_id = ?", messageUUID, chat.ID).First(&sourceMessage).Error; err != nil {
		http.Error(w, "Message not found", http.StatusNotFound)
		return
	}

	messageMeta := map[string]interface{}{}
	if len(sourceMessage.MetaData) > 0 {
		_ = json.Unmarshal(sourceMessage.MetaData, &messageMeta)
	}
	actionsRaw, ok := messageMeta["confirmable_actions"].([]interface{})
	if !ok || len(actionsRaw) == 0 {
		http.Error(w, "No confirmable actions in message metadata", http.StatusBadRequest)
		return
	}

	actionIndex := -1
	var selectedAction map[string]interface{}
	for i, rawAction := range actionsRaw {
		action, ok := rawAction.(map[string]interface{})
		if !ok {
			continue
		}
		if id, _ := action["action_id"].(string); id == actionID {
			actionIndex = i
			selectedAction = action
			break
		}
	}
	if actionIndex < 0 {
		http.Error(w, "Confirmable action not found", http.StatusNotFound)
		return
	}

	status, _ := selectedAction["status"].(string)
	if status != "" && status != "pending" {
		http.Error(w, "Action already handled", http.StatusConflict)
		return
	}

	targetToolName, _ := selectedAction["target_tool_name"].(string)
	if targetToolName == "" {
		http.Error(w, "Missing target tool name", http.StatusBadRequest)
		return
	}

	// Admin-password step-up gate. Check the stored action flag first so a
	// non-admin or wrong password is rejected before any tool lookup, bot
	// session creation or action mutation; the target tool's own policy is also
	// consulted below so a suggestion/older payload cannot bypass it.
	requiresAdminPassword, _ := selectedAction["requires_admin_password"].(bool)
	adminPasswordVerified := false
	if requiresAdminPassword {
		statusCode, statusLabel, message := verifyConfirmableActionAdminPassword(DB, user, req.AdminPassword)
		if statusCode != 0 {
			writeConfirmableActionError(w, statusCode, actionID, targetToolName, statusLabel, message)
			return
		}
		adminPasswordVerified = true
	}

	inputParams := map[string]interface{}{}
	if suggested, ok := selectedAction["input"].(map[string]interface{}); ok {
		inputParams = suggested
	}
	if req.Input != nil {
		inputParams = req.Input
	}

	continueAfterExecute := false
	if configuredContinue, ok := selectedAction["continue_after_execute"].(bool); ok {
		continueAfterExecute = configuredContinue
	}
	if req.ContinueAfterExecute != nil {
		continueAfterExecute = *req.ContinueAfterExecute
	}

	rawToolInitData := getToolInitForChat(DB, chat, targetToolName)
	dynamicTools := map[string]interface{}{}
	mcpTools := map[string]interface{}{}
	if chat.SharedConfig != nil && len(chat.SharedConfig.ConfigData) > 0 {
		configData := map[string]interface{}{}
		if err := json.Unmarshal(chat.SharedConfig.ConfigData, &configData); err == nil {
			if raw, ok := configData["dynamic_tools"].(map[string]interface{}); ok {
				dynamicTools = raw
			}
			if raw, ok := configData["mcp_tools"].(map[string]interface{}); ok {
				mcpTools = raw
			}
		}
	}
	toolInstance, dynamicErr := msgmate.GetNewToolInstanceByNameOrSnapshot(targetToolName, rawToolInitData, dynamicTools, mcpTools)
	if dynamicErr != nil {
		http.Error(w, fmt.Sprintf("Invalid dynamic tool: %v", dynamicErr), http.StatusBadRequest)
		return
	}
	if toolInstance == nil {
		http.Error(w, fmt.Sprintf("Tool '%s' not found", targetToolName), http.StatusNotFound)
		return
	}

	// The tool's own ConfirmationPolicy is authoritative: even if the stored
	// action payload omitted requires_admin_password (for example a
	// create_confirmable_action_suggestion payload), an admin-password tool
	// must still verify the current admin's password before it can run.
	if toolRequiresAdmin, prompt := toolAdminPasswordStepUp(toolInstance); toolRequiresAdmin {
		if !requiresAdminPassword {
			requiresAdminPassword = true
			selectedAction["requires_admin_password"] = true
			if strings.TrimSpace(prompt) != "" {
				selectedAction["admin_password_prompt"] = prompt
			}
		}
		if !adminPasswordVerified {
			statusCode, statusLabel, message := verifyConfirmableActionAdminPassword(DB, user, req.AdminPassword)
			if statusCode != 0 {
				writeConfirmableActionError(w, statusCode, actionID, targetToolName, statusLabel, message)
				return
			}
			adminPasswordVerified = true
		}
	}

	botUserID, _ := findBotAndReceiver(chat, *user)
	if botUserID == 0 {
		http.Error(w, "No bot user available for this chat", http.StatusBadRequest)
		return
	}

	var botUser database.User
	if err := DB.Where("id = ?", botUserID).First(&botUser).Error; err != nil {
		http.Error(w, "Unable to resolve chat bot user", http.StatusInternalServerError)
		return
	}

	botSessionToken, err := getOrCreateBotSessionToken(DB, botUserID)
	if err != nil {
		http.Error(w, "Unable to establish bot session for tool execution", http.StatusInternalServerError)
		return
	}

	runtime := map[string]interface{}{
		"chat_uuid":     strings.TrimSpace(chatUUID),
		"sender_uuid":   strings.TrimSpace(user.UUID),
		"bot_user_id":   botUser.ID,
		"bot_user_uuid": strings.TrimSpace(botUser.UUID),
		"api_host":      toolRuntimeSelfHost(r),
		"session_id":    botSessionToken,
	}
	toolInitData := mergeToolInitWithTrustedRuntime(rawToolInitData, runtime)
	if toolInstance.GetRequiresInit() {
		toolInstance.SetInitData(toolInitData)
	}

	inputBytes, _ := json.Marshal(inputParams)
	toolInput, err := toolInstance.ParseArguments(string(inputBytes))
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid action input: %v", err), http.StatusBadRequest)
		return
	}

	toolResult, execErr := toolInstance.RunTool(toolInput)
	unlockRequired := false
	if execErr != nil {
		errLower := strings.ToLower(execErr.Error())
		unlockRequired = strings.Contains(errLower, "ssh_key_unlock_required") || (strings.Contains(errLower, "passphrase") && strings.Contains(errLower, "unlock"))
	}
	now := time.Now().UTC().Format(time.RFC3339)
	selectedAction["approved_by"] = user.UUID
	selectedAction["approved_at"] = now
	selectedAction["input"] = inputParams
	selectedAction["continue_after_execute"] = continueAfterExecute

	response := ConfirmableActionExecuteResponse{
		Success:              execErr == nil,
		ActionID:             actionID,
		TargetTool:           targetToolName,
		ContinueAfterExecute: continueAfterExecute,
	}

	if execErr != nil {
		if unlockRequired {
			selectedAction["status"] = "pending"
			selectedAction["unlock_required"] = true
		} else {
			selectedAction["status"] = "failed"
		}
		selectedAction["execution_error"] = execErr.Error()
		if unlockRequired {
			response.Status = "pending_unlock"
		} else {
			response.Status = "failed"
		}
		response.Error = execErr.Error()
	} else {
		selectedAction["status"] = "executed"
		selectedAction["executed_at"] = now
		selectedAction["result"] = toolResult
		response.Status = "executed"
		response.ToolResult = toolResult
	}

	actionsRaw[actionIndex] = selectedAction
	messageMeta["confirmable_actions"] = actionsRaw
	updatedMetaBytes, _ := json.Marshal(messageMeta)

	botUserID, humanUserID := findBotAndReceiver(chat, *user)
	continuationMessageUUID := ""

	// ci#850: the confirm write can hit SQLITE_BUSY while a bot-reply write
	// burst holds the single SQLite write lock. Retry it with backoff instead
	// of returning a 500 that leaves the user unable to confirm an action.
	err = database.RetryOnBusy(r.Context(), "confirmable-action-persist", func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&database.Message{}).Where("id = ?", sourceMessage.ID).Update("meta_data", database.JSONRaw(updatedMetaBytes)).Error; err != nil {
				return err
			}
			toolCallStatus := "failed"
			toolCallResult := toolResult
			if execErr == nil {
				toolCallStatus = "succeeded"
			} else {
				// Surface the execution error as the tool result so the model can
				// observe the failure and recover on the continuation turn.
				toolCallResult = execErr.Error()
			}
			if err := updateSourceMessageToolCallResult(tx, sourceMessage, actionID, toolCallResult, toolCallStatus); err != nil {
				return err
			}

			eventRequestedMeta := map[string]interface{}{
				"finished":    true,
				"event_type":  "confirmable_action_execute",
				"event_phase": "requested",
				"confirmable_action_execution": map[string]interface{}{
					"action_id":              actionID,
					"target_tool_name":       targetToolName,
					"approved_by":            user.UUID,
					"approved_at":            now,
					"source_message_uuid":    sourceMessage.UUID,
					"continue_after_execute": continueAfterExecute,
				},
			}
			eventRequestedMetaBytes, _ := json.Marshal(eventRequestedMeta)
			// Persist a short human-readable text instead of an empty string: a
			// consumer that does not render the confirmable-action lifecycle inline
			// would otherwise show this row as a bare empty bubble.
			eventRequestedText := fmt.Sprintf("Approved `%s`; running it now.", targetToolName)
			eventRequestedMessage := database.Message{
				ChatId:     chat.ID,
				SenderId:   humanUserID,
				ReceiverId: botUserID,
				DataType:   "event",
				Text:       &eventRequestedText,
				MetaData:   database.JSONRaw(eventRequestedMetaBytes),
			}
			if err := tx.Create(&eventRequestedMessage).Error; err != nil {
				return err
			}
			// Continue the interaction after the action was handled, including when
			// it failed: otherwise the bot is left hanging with no final reply (the
			// failure event becomes the latest message and the model never sees the
			// error). Unlock-required actions still wait for the user.
			//
			// ci#1147: the continuation is armed for EVERY card-originated
			// approval that is a real decision, not only when
			// continue_after_execute is truthy. That flag is what the *model*
			// asked for; the user approving a card still deserves a follow-up
			// turn, and a model-emitted action that omitted the flag (or a round
			// with several confirmable calls) otherwise ended with zero bot
			// turns. A live parked generation still absorbs the decision first;
			// the queued continuation is the fallback when there is none.
			continuationMessageUUID = confirmableContinuationMessageUUID(eventRequestedMessage.UUID, unlockRequired)

			if unlockRequired {
				return nil
			}

			if execErr != nil {
				eventFailedMeta := map[string]interface{}{
					"finished":    true,
					"event_type":  "confirmable_action_execute",
					"event_phase": "failed",
					"confirmable_action_execution": map[string]interface{}{
						"action_id":              actionID,
						"target_tool_name":       targetToolName,
						"approved_by":            user.UUID,
						"approved_at":            now,
						"source_message_uuid":    sourceMessage.UUID,
						"continue_after_execute": continueAfterExecute,
						"error":                  execErr.Error(),
					},
				}
				eventFailedMetaBytes, _ := json.Marshal(eventFailedMeta)
				eventFailedText := confirmableFailureText(targetToolName, execErr)
				eventFailedMessage := database.Message{
					ChatId:     chat.ID,
					SenderId:   botUserID,
					ReceiverId: humanUserID,
					DataType:   "event",
					Text:       &eventFailedText,
					MetaData:   database.JSONRaw(eventFailedMetaBytes),
				}
				if err := tx.Create(&eventFailedMessage).Error; err != nil {
					return err
				}
				if err := tx.Model(&chat).Update("latest_message_id", eventFailedMessage.ID).Error; err != nil {
					return err
				}
				return nil
			}

			messageText := fmt.Sprintf("Confirmed action `%s` executed.", targetToolName)
			if toolResult != "" {
				messageText = fmt.Sprintf("Confirmed action `%s` executed.\n\n%s", targetToolName, toolResult)
			}

			execMeta := map[string]interface{}{
				"finished":    true,
				"event_type":  "confirmable_action_execute",
				"event_phase": "completed",
				"confirmable_action_execution": map[string]interface{}{
					"action_id":              actionID,
					"target_tool_name":       targetToolName,
					"approved_by":            user.UUID,
					"approved_at":            now,
					"source_message_uuid":    sourceMessage.UUID,
					"continue_after_execute": continueAfterExecute,
				},
			}
			execMetaBytes, _ := json.Marshal(execMeta)

			msg := database.Message{
				ChatId:     chat.ID,
				SenderId:   botUserID,
				ReceiverId: humanUserID,
				DataType:   "event",
				Text:       &messageText,
				MetaData:   database.JSONRaw(execMetaBytes),
			}

			if err := tx.Create(&msg).Error; err != nil {
				return err
			}
			if err := tx.Model(&chat).Update("latest_message_id", msg.ID).Error; err != nil {
				return err
			}
			return nil
		})
	})
	if err != nil {
		http.Error(w, "Failed to persist confirmable action state", http.StatusInternalServerError)
		return
	}

	// ci#1116: deliver the executed tool result back into the parked generation
	// so it lands in the SAME turn and the generation continues with its existing
	// currentMessages prefix. The delivery is keyed on the parked tool call, not
	// on continue_after_execute: a caller may pass continue_after_execute=false
	// while a generation is still parked on this call, and that generation must
	// never be left to expire on its TTL. Only when no park is registered
	// (expired, restarted process, or a bare continue_after_execute run without a
	// park) do we fall back to queueing a fresh bot reply.
	resumeResult := toolResult
	resumeReason := ""
	if execErr != nil {
		// Surface the execution error as the tool result so the parked generation
		// observes the failure and recovers on the continuation turn.
		resumeResult = execErr.Error()
		resumeReason = execErr.Error()
	}
	// An SSH-key-unlock-required approval is NOT a decision: the action stays
	// pending, so leave the parked generation parked and let the retried approval
	// resume it, instead of ending the turn on a transient error.
	if !unlockRequired {
		resumedTurn, resumeErr := resumeParkedTurn(r.Context(), chatUUID, actionID, suspend.Decision{
			Result:   resumeResult,
			Approved: execErr == nil,
			Rejected: execErr != nil,
			Reason:   resumeReason,
			ActionID: actionID,
		})
		if resumeErr != nil {
			logging.Errorf("failed to resume parked confirmable turn for action %s: %v", actionID, resumeErr)
		}
		response.ResumedTurn = resumedTurn && resumeErr == nil
	}
	// ci#1132: every path that ends the request without a bot turn is reported.
	// Before this, an approval that found no live park (the parked generation's
	// wait is TTL-bounded, the process restarted, or the park was registered on
	// another backend instance) finished with the executed/failed event as the
	// newest message of the chat, no continuation queued and nothing in the log
	// distinguishing "the chat is fine" from "the chat is stalled" - exactly the
	// shape of the coder sandbox stalls.
	//
	// ci#1147: the decision is logged in ONE line on every path, so "resumed",
	// "continuation queued" and "left without a turn" can be told apart from the
	// log alone.
	switch classifyConfirmableContinuation(response.ResumedTurn, unlockRequired, continuationMessageUUID) {
	case continuationOutcomeUnlockRequired:
		logging.Infof(
			"confirmable action %s in chat %s: continuation=unlock_required (the action stays pending and is retried after the unlock)",
			actionID, chatUUID,
		)
	case continuationOutcomeResumedTurn:
		logging.Infof(
			"confirmable action %s in chat %s: continuation=resumed_turn (the parked generation continues, nothing queued)",
			actionID, chatUUID,
		)
	case continuationOutcomeMissing:
		// Unreachable for a decision now that the continuation is armed
		// unconditionally above; kept so a future change cannot silently
		// reintroduce a chat that is left without a bot turn.
		logging.Errorf(
			"confirmable action %s in chat %s: resumed_turn=false and no continuation was armed; the chat is left without a bot turn",
			actionID, chatUUID,
		)
	default:
		queueClient, clientErr := util.GetAsynqClient(r)
		queueInspector, inspectorErr := util.GetAsynqInspector(r)
		if clientErr != nil || inspectorErr != nil {
			// Swallowing this hid the ci#1132 stall completely: no bot turn was
			// queued and nothing in the log said the interaction was left hanging.
			logging.Errorf(
				"confirmable action %s: no parked turn to resume and the queue handles are unavailable (client=%v inspector=%v); the chat is left without a bot turn",
				actionID, clientErr, inspectorErr,
			)
			response.ContinuationError = fmt.Sprintf("queue handles unavailable (client=%v inspector=%v)", clientErr, inspectorErr)
		} else if _, enqueueErr := workqueue.EnqueueBotReplyContinuation(queueClient, queueInspector, workqueue.BotReplyPayload{
			ChatUUID:    chatUUID,
			MessageUUID: continuationMessageUUID,
			BotUserID:   botUserID,
		}); enqueueErr == nil {
			response.ContinuationQueued = true
			logging.Infof(
				"confirmable action %s in chat %s: continuation=continuation_queued (event %s)",
				actionID, chatUUID, continuationMessageUUID,
			)
		} else {
			logging.Errorf(
				"confirmable action %s: no parked turn to resume and queueing the continuation failed: %v; the chat is left without a bot turn",
				actionID, enqueueErr,
			)
			response.ContinuationError = enqueueErr.Error()
		}
	}

	// Announce that a confirmable action was taken. Actions still waiting for an
	// SSH-key unlock stay pending and are not announced; executed and failed
	// actions are terminal. Best-effort and detached so delivery never delays
	// the response.
	if !unlockRequired {
		actionStatus, _ := selectedAction["status"].(string)
		chats.GoDetachedDBWork(func() {
			chats.MaybeDispatchInteractionActionTakenNotification(context.Background(), DB, chat, *user, targetToolName, actionStatus)
		})
	}

	response.UpdatedAction = selectedAction
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// confirmableFailureText builds the user-visible text for a failed confirmable
// action. It includes the underlying tool error so the chat explains *why* the
// action failed instead of showing a bare "failed" bubble; the untruncated error
// is still recorded in the message metadata.
func confirmableFailureText(toolName string, execErr error) string {
	text := fmt.Sprintf("Confirmed action `%s` failed.", toolName)
	if execErr == nil {
		return text
	}
	reason := strings.TrimSpace(execErr.Error())
	if reason == "" {
		return text
	}
	return fmt.Sprintf("Confirmed action `%s` failed.\n\n%s", toolName, clipConfirmableError(reason))
}

// clipConfirmableError bounds the failure reason embedded in the chat text so a
// pathological tool error cannot bloat the message. The metadata keeps the full
// error.
func clipConfirmableError(reason string) string {
	const maxConfirmableErrorRunes = 4000
	runes := []rune(reason)
	if len(runes) <= maxConfirmableErrorRunes {
		return reason
	}
	return string(runes[:maxConfirmableErrorRunes]) + "\n… (truncated)"
}
