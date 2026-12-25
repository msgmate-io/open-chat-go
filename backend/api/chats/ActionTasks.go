package chats

import (
	"backend/database"
	"backend/logging"
	"backend/server/util"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// actionTasksMaxChats caps how many owned chats are scanned for pending action
// tasks in a single request.
const actionTasksMaxChats = 300

// actionTasksScanBatchSize is how many candidate chats are loaded and scanned
// per batch while walking the user's chats. Batching bounds how many candidate
// chats (and their participant preloads) one poll materializes at once; the full
// walk is still required because pending-ness is derived from message metadata,
// so `total` stays authoritative and only the row payload is windowed (ci#801).
const actionTasksScanBatchSize = 60

// actionTasksMaxPageSize caps the `limit` query parameter so a caller cannot ask
// for an unbounded page.
const actionTasksMaxPageSize = actionTasksMaxChats

// actionTasksDefaultPageSize is the number of rows returned when the client does
// not ask for an explicit page. It intentionally equals the scan cap so that
// omitting the new parameters keeps the exact response payload existing clients
// already get; paginating clients pass an explicit `limit` and read `total` for
// the authoritative count (ci#801).
const actionTasksDefaultPageSize = actionTasksMaxPageSize

// actionTasksPage is the resolved pagination window of one action-tasks request.
type actionTasksPage struct {
	Limit     int
	Offset    int
	CountOnly bool
}

// parseActionTasksPage resolves the action-tasks pagination parameters. limit
// falls back to actionTasksDefaultPageSize and is clamped to
// actionTasksMaxPageSize; offset is clamped to >= 0.
func parseActionTasksPage(values url.Values) actionTasksPage {
	page := actionTasksPage{
		Limit:     actionTasksDefaultPageSize,
		CountOnly: strings.TrimSpace(values.Get("count_only")) == "1",
	}
	if raw := strings.TrimSpace(values.Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			switch {
			case parsed <= 0:
				page.Limit = actionTasksDefaultPageSize
			case parsed > actionTasksMaxPageSize:
				page.Limit = actionTasksMaxPageSize
			default:
				page.Limit = parsed
			}
		}
	}
	if raw := strings.TrimSpace(values.Get("offset")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page.Offset = parsed
		}
	}
	return page
}

// Action task kinds surfaced by pendingActionsForMessage.
const (
	ActionTaskKindConfirmableAction       = "confirmable_action"
	ActionTaskKindOpencodePermission      = "opencode_permission"
	ActionTaskKindOpencodeQuestion        = "opencode_question"
	ActionTaskKindOpencodeNeedsAction     = "opencode_needs_action"
	ActionTaskKindInteractionConfirmation = "interaction_confirmation"
	ActionTaskKindRuntimeSelection        = "runtime_selection"
	ActionTaskKindToolConfirmation        = "tool_confirmation"
)

// ActionTaskActionRerunInteractionConfirmation is the action id advertised for a
// rejected interaction confirmation: the user can void the rejection and
// re-dispatch the interaction (ci#735).
const ActionTaskActionRerunInteractionConfirmation = "rerun_interaction_confirmation"

// ActionTaskAction is a single pending action found on a message that requires
// the user's attention.
type ActionTaskAction struct {
	Kind           string `json:"kind"`
	ActionId       string `json:"action_id,omitempty"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description,omitempty"`
	TargetToolName string `json:"target_tool_name,omitempty"`
	DangerLevel    string `json:"danger_level,omitempty"`
	Reason         string `json:"reason,omitempty"`
	// Input carries the full proposed tool parameters so the action-stack
	// preview renders the same edit text/tool args/context as the inline chat
	// widget. Without it the preview degraded to "No params" (ci#489).
	Input                map[string]interface{} `json:"input,omitempty"`
	ConfirmLabel         string                 `json:"confirm_label,omitempty"`
	ContinueAfterExecute bool                   `json:"continue_after_execute,omitempty"`
	// RequiresAdminPassword/AdminPasswordPrompt carry the confirmation policy's
	// admin step-up requirement into the action-task view so the actions
	// required stack renders the same password prompt as the inline widget.
	RequiresAdminPassword bool   `json:"requires_admin_password,omitempty"`
	AdminPasswordPrompt   string `json:"admin_password_prompt,omitempty"`
	// ci#735: re-run affordance for a rejected interaction confirmation. A
	// rejected gate stays in the stack (instead of being silently dropped) so
	// the user can undo the rejection; Rejected/Rerunnable mark it and
	// RerunOf/RerunCount carry the re-run bookkeeping of an already re-run gate.
	Rejected   bool   `json:"rejected,omitempty"`
	Rerunnable bool   `json:"rerunnable,omitempty"`
	RerunOf    string `json:"rerun_of,omitempty"`
	RerunCount int    `json:"rerun_count,omitempty"`
	// ci#1135: AllowReset carries the selector's reset affordance into the
	// runtime-selection action task so the widget can hide its reset button
	// without an extra fetch. It is a pointer because absent and false mean
	// different things: absent (nil, every other action kind) is "not
	// applicable", false is an explicit "this selector may not be reset".
	AllowReset *bool `json:"allow_reset,omitempty"`
}

// ActionTaskPartner is the compact partner identity returned with a task.
type ActionTaskPartner struct {
	UUID         string `json:"uuid"`
	Name         string `json:"name"`
	Username     string `json:"username,omitempty"`
	ContactToken string `json:"contact_token,omitempty"`
	IsAutomated  bool   `json:"is_automated"`
}

// ActionTaskRow is one chat/message currently waiting on the user.
type ActionTaskRow struct {
	TaskKey       string                 `json:"task_key"`
	ChatUUID      string                 `json:"chat_uuid"`
	ChatType      string                 `json:"chat_type"`
	Partner       ActionTaskPartner      `json:"partner"`
	MessageUUID   string                 `json:"message_uuid"`
	MessageText   string                 `json:"message_text"`
	MessageSendAt string                 `json:"message_send_at"`
	MessageMeta   map[string]interface{} `json:"message_meta"`
	ToolCalls     []interface{}          `json:"tool_calls"`
	Actions       []ActionTaskAction     `json:"actions"`
	Reason        string                 `json:"reason"`
	// AdminView marks rows returned through the admin-wide scope (the acting
	// admin is not a participant). ChatOwner identifies the user whose
	// interaction needs the action, so an admin can tell them apart.
	AdminView bool               `json:"admin_view,omitempty"`
	ChatOwner *ActionTaskPartner `json:"chat_owner,omitempty"`
}

// ActionTasksResponse is the payload of the action-tasks endpoint.
//
// Count is the authoritative number of pending tasks and stays equal to Total;
// it is kept as the legacy field every existing client already reads. Rows holds
// the requested page only, so a client can show the first page and resolve tasks
// one by one while Count keeps the badge honest (ci#801).
type ActionTasksResponse struct {
	Count   int             `json:"count"`
	Total   int             `json:"total"`
	Limit   int             `json:"limit"`
	Offset  int             `json:"offset"`
	HasMore bool            `json:"has_more"`
	Rows    []ActionTaskRow `json:"rows"`
}

// GetActionTasks returns the chats that currently wait on a user action.
//
//	@Summary      Get pending action tasks
//	@Description  List owned chats/interactions that currently require a user action. Admins may pass scope=all to inspect pending actions across all users. Paged with limit/offset; `count`/`total` stay the authoritative number of pending tasks regardless of the requested page.
//	@Tags         chats
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        count_only query int false "Only return the count (1/0)" default(0)
//	@Param        scope query string false "Admin only: 'all' to list every user's pending actions" default()
//	@Param        limit query int false "Maximum number of rows to return" default(300)
//	@Param        offset query int false "Number of rows to skip" default(0)
//	@Success      200 {object} chats.ActionTasksResponse "Pending action tasks"
//	@Failure      400 {string} string "Unable to get database or user"
//	@Failure      500 {string} string "Unable to resolve action tasks"
//	@Router       /api/v1/chats/action-tasks [get]
func (h *ChatsHandler) GetActionTasks(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	page := parseActionTasksPage(r.URL.Query())
	// The admin-wide scope is opt-in and hard-gated on the admin flag; regular
	// users always stay scoped to their own chats.
	adminScope := user.IsAdmin && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("scope")), "all")

	tasks, err := collectPendingActionTasksDeduped(DB, user, adminScope, database.IsBrowserToken(r.Context()))
	if err != nil {
		http.Error(w, "Unable to resolve action tasks", http.StatusInternalServerError)
		return
	}

	// The scan walks at most actionTasksMaxChats chats, so `total` is the pending
	// count inside that window (the pre-existing cap) and is independent of the
	// requested page. Windowed rows skip the per-row partner/tool-call
	// serialization for off-page tasks (ci#801).
	total := len(tasks)
	response := ActionTasksResponse{
		Count:  total,
		Total:  total,
		Limit:  page.Limit,
		Offset: page.Offset,
		Rows:   []ActionTaskRow{},
	}
	if !page.CountOnly && page.Offset < total {
		end := page.Offset + page.Limit
		if end > total {
			end = total
		}
		pageTasks := tasks[page.Offset:end]
		// The scan skipped `text`, so the preview body of the rows on this page
		// is hydrated with one indexed read (ci#1270).
		pageMessages := make([]database.Message, 0, len(pageTasks))
		for _, task := range pageTasks {
			pageMessages = append(pageMessages, task.Message)
		}
		texts := actionTaskMessageTexts(DB, pageMessages)
		for _, task := range pageTasks {
			message := task.Message
			if text, ok := texts[message.ID]; ok {
				message.Text = text
			}
			response.Rows = append(response.Rows, buildActionTaskRow(user, task.Chat, message, task.Actions, adminScope))
		}
		response.HasMore = len(response.Rows) > 0 && page.Offset+len(response.Rows) < total
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

// DismissAllActionTasks acknowledges every pending action task currently
// surfaced in the admin-wide scope for the acting admin.
//
//	@Summary      Dismiss all pending action tasks
//	@Description  Admin-only: ignore every pending action task surfaced across all users so the admin-wide view stops showing them. Records per-admin dismissals only; interaction state and the owning users' own action stacks are left untouched.
//	@Tags         chats
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Success      200 {object} map[string]interface{} "Dismissed count"
//	@Failure      400 {string} string "Unable to get database or user"
//	@Failure      403 {string} string "Admin privileges required"
//	@Failure      500 {string} string "Unable to dismiss tasks"
//	@Router       /api/v1/chats/action-tasks/dismiss-all [post]
func (h *ChatsHandler) DismissAllActionTasks(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}
	if !user.IsAdmin {
		http.Error(w, "Admin privileges required", http.StatusForbidden)
		return
	}

	tasks, err := collectPendingActionTasksDeduped(DB, user, true, database.IsBrowserToken(r.Context()))
	if err != nil {
		http.Error(w, "Unable to resolve action tasks", http.StatusInternalServerError)
		return
	}

	dismissed := 0
	for _, task := range tasks {
		taskKey := actionTaskKey(task.Chat.UUID, task.Message.UUID)
		if err := database.EnsureActionTaskDismissal(DB, user.ID, task.Chat.ID, taskKey); err != nil {
			http.Error(w, "Unable to dismiss tasks", http.StatusInternalServerError)
			return
		}
		dismissed++
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "dismissed": dismissed})
}

// pendingActionTask couples the chat and message that carry a pending action so
// callers can both build rows and record dismissals without rescanning.
type pendingActionTask struct {
	Chat    database.Chat
	Message database.Message
	Actions []ActionTaskAction
}

// collectPendingActionTasks returns the chats currently waiting on an action,
// honoring the acting user's dismissals. When adminScope is set every chat is
// scanned; otherwise only chats the user participates in. Browser tokens are
// restricted to interaction chats regardless of scope.
//
// The chat scan is batched: candidate chats are loaded actionTasksScanBatchSize
// at a time (and capped at actionTasksMaxChats) so a poll never materializes the
// whole candidate set with its participant preloads at once (ci#801). The full
// scan is still required because pending-ness is derived from message metadata in
// Go, so the returned task list is what makes `count`/`total` authoritative.
func collectPendingActionTasks(DB *gorm.DB, user *database.User, adminScope bool, browserToken bool) ([]pendingActionTask, error) {
	// Dismissals are per-user. Loading the acting admin's own dismissals means
	// the admin-wide scope stops surfacing tasks the admin has acknowledged,
	// while other users keep seeing their own pending state.
	//
	// This stays a live read on every poll (one indexed lookup by user) so a
	// dismissal is honoured immediately no matter which process or code path
	// recorded it; only the expensive per-chat transcript scan is cached
	// (ci#1270).
	dismissed, err := loadDismissedActionTaskKeys(DB, user.ID)
	if err != nil {
		return nil, err
	}

	tasks := make([]pendingActionTask, 0, actionTasksScanBatchSize)
	scannedChats := 0
	for scannedChats < actionTasksMaxChats {
		batchSize := actionTasksScanBatchSize
		if remaining := actionTasksMaxChats - scannedChats; remaining < batchSize {
			batchSize = remaining
		}

		query := DB.Model(&database.Chat{})
		if !adminScope {
			query = query.Where("user1_id = ? OR user2_id = ?", user.ID, user.ID)
		}
		if browserToken {
			query = query.Where("chat_type = ? OR chat_type LIKE ?", "interaction", "interaction:%")
		}

		var chats []database.Chat
		if err := query.Preload("User1").Preload("User2").
			// `id DESC` breaks `updated_at` ties so the batched offset walk
			// cannot skip or duplicate a chat between batches.
			Order("updated_at DESC").Order("id DESC").
			Offset(scannedChats).
			Limit(batchSize).
			Find(&chats).Error; err != nil {
			return nil, err
		}
		if len(chats) == 0 {
			break
		}
		scannedChats += len(chats)

		// One batched message read per chat batch instead of one query per chat
		// (ci#801), and only for the chats whose newest message actually
		// changed since the last poll (ci#1270): a quiet chat's verdict is
		// served from the poll cache, so the heavy metadata/tool-call columns
		// are read for the handful of chats that moved instead of all 300.
		verdicts, err := cachedChatVerdicts(DB, chats)
		if err != nil {
			return nil, err
		}
		for _, chat := range chats {
			verdict, ok := verdicts[chat.ID]
			if !ok || !verdict.Found {
				continue
			}
			message := verdict.Message
			taskKey := actionTaskKey(chat.UUID, message.UUID)
			if _, skip := dismissed[taskKey]; skip {
				continue
			}
			tasks = append(tasks, pendingActionTask{Chat: chat, Message: message, Actions: verdict.Actions})
		}

		// A short batch means the candidate set is exhausted.
		if len(chats) < batchSize {
			break
		}
	}
	return tasks, nil
}

// DismissActionTask hides a pending action task for the current user.
//
//	@Summary      Dismiss an action task
//	@Description  Ignore / mark a pending action task as completed so it no longer surfaces.
//	@Tags         chats
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        chat_uuid path string true "Chat UUID"
//	@Param        payload body object true "Dismissal payload" SchemaExample({"message_uuid":"..."})
//	@Success      200 {object} map[string]interface{} "Dismissed"
//	@Failure      400 {string} string "Invalid request"
//	@Failure      404 {string} string "Chat or message not found"
//	@Failure      500 {string} string "Unable to dismiss task"
//	@Router       /api/v1/chats/{chat_uuid}/action-tasks/dismiss [post]
func (h *ChatsHandler) DismissActionTask(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	chatUUID, chatUUIDErr := parseChatUUID(r)
	if chatUUIDErr != nil {
		http.Error(w, "Invalid chat UUID", http.StatusBadRequest)
		return
	}

	var payload struct {
		MessageUUID string `json:"message_uuid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	messageUUID := strings.TrimSpace(payload.MessageUUID)
	if messageUUID == "" {
		http.Error(w, "message_uuid is required", http.StatusBadRequest)
		return
	}

	chat, err := findAccessibleChat(DB, user, chatUUID)
	if err != nil {
		http.Error(w, "Chat not found", http.StatusNotFound)
		return
	}
	if !enforceBrowserTokenInteractionChat(w, r, chat.ChatType) {
		return
	}

	var message database.Message
	if err := DB.Where("uuid = ? AND chat_id = ?", messageUUID, chat.ID).First(&message).Error; err != nil {
		http.Error(w, "Message not found", http.StatusNotFound)
		return
	}

	taskKey := actionTaskKey(chat.UUID, message.UUID)
	if err := database.EnsureActionTaskDismissal(DB, user.ID, chat.ID, taskKey); err != nil {
		http.Error(w, "Unable to dismiss task", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "task_key": taskKey})
}

func actionTaskKey(chatUUID string, messageUUID string) string {
	return strings.ToLower(strings.TrimSpace(chatUUID)) + ":" + strings.ToLower(strings.TrimSpace(messageUUID))
}

func loadDismissedActionTaskKeys(DB *gorm.DB, userID uint) (map[string]struct{}, error) {
	var dismissals []database.ActionTaskDismissal
	if err := DB.Where("user_id = ?", userID).Find(&dismissals).Error; err != nil {
		return nil, err
	}
	keys := make(map[string]struct{}, len(dismissals))
	for _, dismissal := range dismissals {
		keys[dismissal.TaskKey] = struct{}{}
	}
	return keys, nil
}

func latestPendingActionMessage(DB *gorm.DB, chatID uint) (database.Message, []ActionTaskAction, bool) {
	var messages []database.Message
	err := DB.Select(messageTailColumns).
		Where("chat_id = ?", chatID).
		Where("deleted_at IS NULL").
		Order("created_at DESC").
		Limit(confirmationScanLimit).
		Find(&messages).Error
	if err != nil {
		return database.Message{}, nil, false
	}
	for _, message := range messages {
		actions := pendingActionsForMessage(message)
		if len(actions) > 0 {
			return message, actions, true
		}
	}
	return database.Message{}, nil, false
}

// recentMessagesByChat loads the newest confirmationScanLimit messages of every
// chat in one query, so the action-tasks scan does not issue one message query
// per candidate chat (ci#801). A window function keeps it a single round-trip and
// works on both SQLite (>= 3.25) and PostgreSQL; the result is grouped into
// per-chat slices, newest first, matching latestPendingActionMessage's window.
//
// The projection is the scan projection, not the full tail: the poll classifies
// a transcript from `meta_data`/`tool_calls` only, so `text`/`content`/`reasoning`
// never leave the database for the 300 x 5 rows of a poll (ci#1270).
func recentMessagesByChat(DB *gorm.DB, chatIDs []uint) (map[uint][]database.Message, error) {
	return messagesByChatWithColumns(DB, chatIDs, confirmationScanLimit, actionTaskScanColumnList)
}

// messageTailColumns is the projection every transcript-tail reader uses. The
// full row is deliberately NOT selected: `content` (bytea) and `reasoning`
// (jsonb, the second largest column on ci.msgmate.io) are stored in TOAST and
// are not read by the state/action resolvers, so selecting them made every
// list request detoast megabytes it never looked at.
// The columns are unprefixed on purpose: the same constant feeds the raw window
// query (FROM messages m) and the GORM single-chat read, which has no alias -
// a prefixed list silently broke the latter with
// `missing FROM-clause entry for table "m"`, and the swallowed error made the
// resolver skip the pending-confirmation check (PR CI shard 2/4).
const messageTailColumnList = "id, uuid, created_at, updated_at, read_at, " +
	"sender_id, receiver_id, data_type, chat_id, text, tool_calls, meta_data"

// messageTailColumns is the unaliased form for the GORM single-chat read (that
// query has no table alias).
const messageTailColumns = messageTailColumnList

// messageListColumns is the projection of the transcript list endpoints. It is
// messageTailColumnList plus `reasoning` (the list response returns it) but
// still without `content`: that bytea column is legacy payload storage and is
// never read by the list, so selecting it detoasted it for nothing (ci#1284).
const messageListColumns = messageTailColumnList + ", reasoning"

// actionTaskScanColumnList is the projection the action-tasks scan itself uses.
//
// The poll only classifies a message from its metadata (and the tool-call status
// that lives inside `tool_calls`), so `text` - a TOASTed column that can hold a
// whole assistant answer - must not travel with the 300 x 5 tail rows a poll
// reads (ci#1270 acceptance: "no content/text/reasoning selected by the scan").
// The body of the one message that ends up on an action-task row is hydrated
// afterwards for the rows of the requested page only (see
// hydrateActionTaskMessages).
const actionTaskScanColumnList = "id, uuid, created_at, updated_at, read_at, " +
	"sender_id, receiver_id, data_type, chat_id, tool_calls, meta_data"

// messageTailScanQuery is the transcript-tail batch query with the scan
// projection instead of the full tail projection. It keeps the same
// rank-then-fetch shape so it can be EXPLAINed and asserted like the shared
// builder.
func messageTailScanQuery(chatIDs []uint, limit int) (string, []interface{}) {
	return messageTailBatchQuery(chatIDs, limit, actionTaskScanColumnList)
}

// hydrateActionTaskMessages fetches the display body of the messages that are
// about to be turned into action-task rows. The scan projection skips `text`
// (see actionTaskScanColumnList), so one indexed read restores it for the rows
// of the requested page instead of for every scanned chat.
func actionTaskMessageTexts(DB *gorm.DB, messages []database.Message) map[uint]*string {
	texts := make(map[uint]*string, len(messages))
	ids := make([]uint, 0, len(messages))
	for _, message := range messages {
		if message.ID != 0 {
			ids = append(ids, message.ID)
		}
	}
	if len(ids) == 0 {
		return texts
	}
	var rows []database.Message
	if err := DB.Select("id, text").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		// The rows still render; they merely fall back to the empty preview.
		logging.Errorf("Failed to hydrate %d action-task messages: %v", len(ids), err)
		return texts
	}
	for _, row := range rows {
		texts[row.ID] = row.Text
	}
	return texts
}

// tailColumnsFor prefixes a column list with a table alias. The batch query
// joins the ranking subquery with `messages m`, where an unprefixed `id` is
// ambiguous (SQLite: "ambiguous column name: id").
func tailColumnsFor(alias string, columnList string) string {
	columns := strings.Split(columnList, ", ")
	for i, column := range columns {
		columns[i] = alias + "." + column
	}
	return strings.Join(columns, ", ")
}

// messageTailBatchQuery builds the single batched transcript-tail query used by
// the sidebar list and the /api/v1/chats/states poll (ci#801, ci#1190).
//
// Rank first, fetch second: the window reads only id/chat_id/created_at and the
// heavy projection (tool_calls, meta_data - the two largest messages columns,
// 437 MB on ci.msgmate.io) is detoasted only for the surviving rows.
//
// The ranking filter `rn <= limit` deliberately lives INSIDE the derived table:
// an outer `WHERE ranked.rn <= ?` cannot be pushed into a window subquery, so
// with the predicate above the join Postgres still joined every message of every
// chat in the batch and the rank-then-fetch split bought nothing. Filtering
// before the join limits it to `limit` rows per chat.
//
// It is a separate builder so the runner and the EXPLAIN test assert the same
// SQL instead of two drifting copies.
func messageTailBatchQuery(chatIDs []uint, limit int, columns string) (string, []interface{}) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chatIDs)), ",")
	args := make([]interface{}, 0, len(chatIDs)+1)
	for _, id := range chatIDs {
		args = append(args, id)
	}
	args = append(args, limit)
	query := fmt.Sprintf(`SELECT %s
	FROM (
		SELECT w.id
		FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY chat_id ORDER BY created_at DESC, id DESC) AS rn
			FROM messages
			WHERE deleted_at IS NULL AND chat_id IN (%s)
		) w
		WHERE w.rn <= ?
	) ranked
	JOIN messages m ON m.id = ranked.id
	ORDER BY m.chat_id, m.created_at DESC, m.id DESC`, tailColumnsFor("m", columns), placeholders)
	return query, args
}

// recentMessagesByChatLimit loads the newest `limit` messages of every chat in
// one query (ci#801 / the batch form of recentMessagesForChat).
func recentMessagesByChatLimit(DB *gorm.DB, chatIDs []uint, limit int) (map[uint][]database.Message, error) {
	return messagesByChatWithColumns(DB, chatIDs, limit, messageTailColumnList)
}

// messagesByChatWithColumns runs the batched transcript-tail query with an
// explicit projection and groups the rows per chat, newest first.
func messagesByChatWithColumns(DB *gorm.DB, chatIDs []uint, limit int, columns string) (map[uint][]database.Message, error) {
	out := make(map[uint][]database.Message, len(chatIDs))
	if len(chatIDs) == 0 {
		return out, nil
	}
	query, args := messageTailBatchQuery(chatIDs, limit, columns)
	var messages []database.Message
	if err := DB.Raw(query, args...).Scan(&messages).Error; err != nil {
		return nil, err
	}
	for _, message := range messages {
		out[message.ChatId] = append(out[message.ChatId], message)
	}
	return out, nil
}

// latestPendingActionFrom scans a chat's recent messages (newest first) for the
// newest one that still carries a pending action.
func latestPendingActionFrom(messages []database.Message) (database.Message, []ActionTaskAction, bool) {
	for _, message := range messages {
		actions := pendingActionsForMessage(message)
		if len(actions) > 0 {
			return message, actions, true
		}
	}
	return database.Message{}, nil, false
}

func buildActionTaskRow(user *database.User, chat database.Chat, message database.Message, actions []ActionTaskAction, adminScope bool) ActionTaskRow {
	partner := chat.User1
	if chat.User1Id == user.ID {
		partner = chat.User2
	}

	text := ""
	if message.Text != nil {
		text = *message.Text
	}

	meta := map[string]interface{}{}
	if len(message.MetaData) > 0 {
		_ = json.Unmarshal(message.MetaData, &meta)
	}

	toolCalls := []interface{}{}
	if message.ToolCalls != nil {
		for _, rawToolCall := range *message.ToolCalls {
			toolCall := map[string]interface{}{}
			if json.Unmarshal(rawToolCall, &toolCall) == nil {
				toolCalls = append(toolCalls, toolCall)
			}
		}
	}

	reason := ""
	if len(actions) > 0 {
		reason = actions[0].Reason
	}
	if reason == "" {
		reason = actions[0].Kind
	}

	row := ActionTaskRow{
		TaskKey:  actionTaskKey(chat.UUID, message.UUID),
		ChatUUID: chat.UUID,
		ChatType: chat.ChatType,
		Partner: ActionTaskPartner{
			UUID:         partner.UUID,
			Name:         partner.Name,
			Username:     partner.Username,
			ContactToken: partner.ContactToken,
			IsAutomated:  partner.IsAutomated,
		},
		MessageUUID:   message.UUID,
		MessageText:   text,
		MessageSendAt: message.CreatedAt.UTC().Format(time.RFC3339),
		MessageMeta:   meta,
		ToolCalls:     toolCalls,
		Actions:       actions,
		Reason:        reason,
	}

	if adminScope {
		if owner, ok := actionTaskHumanOwner(user, chat); ok {
			row.AdminView = true
			row.ChatOwner = &ActionTaskPartner{
				UUID:         owner.UUID,
				Name:         owner.Name,
				Username:     owner.Username,
				ContactToken: owner.ContactToken,
				IsAutomated:  owner.IsAutomated,
			}
		}
	}

	return row
}

// actionTaskHumanOwner picks the non-automated participant of a chat that the
// admin does not participate in, so the admin view can attribute a pending
// action to the user who owns the interaction.
func actionTaskHumanOwner(admin *database.User, chat database.Chat) (database.User, bool) {
	participants := []database.User{chat.User1, chat.User2}
	for _, participant := range participants {
		if participant.ID == admin.ID || participant.IsAutomated {
			continue
		}
		return participant, true
	}
	for _, participant := range participants {
		if participant.ID != admin.ID {
			return participant, true
		}
	}
	return database.User{}, false
}

func actionTaskStringField(source map[string]interface{}, key string) string {
	if source == nil {
		return ""
	}
	if value, ok := source[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func actionTaskFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// actionTaskIntField reads an integer meta field that may have been decoded as a
// float64 (encoding/json) or as a json.Number/int by another decoder.
func actionTaskIntField(source map[string]interface{}, key string) int {
	if source == nil {
		return 0
	}
	switch value := source[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0
		}
		return int(parsed)
	default:
		return 0
	}
}
