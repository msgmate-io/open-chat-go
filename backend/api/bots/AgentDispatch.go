package bots

import (
	"backend/api/chats"
	"backend/apierror"
	"backend/chatstate"
	"backend/database"
	"backend/server/util"
	"backend/workqueue"
	"encoding/json"
	"errors"
	"git.msgmate.io/open-chat/open-chat-go-community-coder-integration/coder"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hibiken/asynq"
	"gorm.io/gorm"

	"backend/logging"
)

// This file implements the trusted "agent dispatch" surface: a stable internal
// API a coding/lead/admin agent (or the hive-mind integration acting for it) uses
// to start and manage other coding agents from inside Open-Chat, without the
// GitHub workflow round-trip.
//
// The five verbs mirror the workflow-equivalent options (task message, repo/issue
// tags, autonomous/trust, approve_confirmations, auto_continue + markers,
// workspace/sandbox) and the coder toolset's continue/stop lifecycle:
//
//	POST /api/v1/agents/dispatch
//	GET  /api/v1/agents/interactions
//	GET  /api/v1/agents/interactions/{chat_uuid}
//	POST /api/v1/agents/interactions/{chat_uuid}/continue
//	POST /api/v1/agents/interactions/{chat_uuid}/stop
//	POST /api/v1/agents/interactions/{chat_uuid}/tags
//
// `autonomous: true` is promoted into the interaction's own
// `coder_interaction: autonomous` mode (ci#506), which is the contract the
// native coder integration reads to lift the per-action confirmation gate: a
// dispatched headless agent therefore runs unattended instead of parking on
// "Waiting for your confirmation to run `coder_bash`". `approve_confirmations`
// is reported in the interaction view as a no-park interaction without changing
// the chat's mode, because there a confirming user stands in for the agent.
//
// The acting user is the session principal, except when the caller is an
// automated bot (a coding/lead agent), in which case its owner is the acting
// user: the dispatched interaction belongs to the human the agent represents and
// appears in their chat list. No arbitrary impersonation is possible because the
// acting user can only ever be the caller or the caller's own owner.
//
// Management is additionally scoped per caller: a human manages its own
// interactions, while an automated caller may only read/continue/stop an
// interaction it participates in or that it dispatched (ci#540). A dispatch
// records the dispatching bot as `agent_dispatch.dispatched_by` so a lead agent
// can steer the agents it started.
//
// A bot may additionally opt into a wider team/repo-tag scope by declaring
// `agent_scope_tags` in its (runtime) shared config, eg
// `"agent_scope_tags": ["repo:open-chat-go"]`. An automated caller whose
// declared scope tags match an interaction's tags may manage that interaction
// even when it neither participates in nor dispatched it. The key is opt-in:
// absent it the gate above is unchanged (least privilege).
//
// `tags` re-tags / re-scopes a managed interaction (ci#540, point 3): the caller
// may replace the tag set or edit it incrementally, behind the same per-caller
// management gate. A caller that reaches the interaction *only* through its
// declared scope tags may itself only touch tags inside that scope, so a scoped
// bot cannot re-scope an interaction out of (or into) another team's tag scope.

// resolveActingUser lives in Bots.go: it is shared by the agent-dispatch surface
// and the canonical bot routes (ci#824).

// AgentDispatchRequest is the dispatch body. It carries the task plus the
// workflow-equivalent options so an agent can reproduce what the GitHub
// trigger-open-chat-coding-interaction workflow does.
type AgentDispatchRequest struct {
	Bot                  string   `json:"bot"`
	Message              string   `json:"message"`
	Tags                 []string `json:"tags,omitempty"`
	Autonomous           bool     `json:"autonomous,omitempty"`
	ApproveConfirmations bool     `json:"approve_confirmations,omitempty"`
	AutoContinue         bool     `json:"auto_continue,omitempty"`
	// AutoContinueMax / AutoContinueDelaySeconds attach the in-product
	// auto-continuation loop with an explicit budget and quiet period at dispatch
	// time (ci#537/#540). Zero means "use the loop defaults".
	AutoContinueMax          int    `json:"auto_continue_max,omitempty"`
	AutoContinueDelaySeconds int    `json:"auto_continue_delay_seconds,omitempty"`
	CompletionMarker         string `json:"completion_marker,omitempty"`
	HumanMarker              string `json:"human_marker,omitempty"`
	// DedupeKey is a stable dispatch identity (eg "lead:open-chat-go-ci"). When a
	// live interaction already carries it as a tag, the dispatch does not start a
	// second agent: the existing interaction is returned with
	// `deduplicated: true` so the caller steers that one via `continue`/`stop`
	// instead of burning a second full agent (ci#625).
	DedupeKey string `json:"dedupe_key,omitempty"`
	// Force starts a new interaction even when DedupeKey matches a live one,
	// for the rare case a duplicate is explicitly wanted. It does NOT bypass
	// the durable idempotency guard (IdempotencyKey): dedupe_key guards against
	// a *concurrent* twin, idempotency against a *replayed event*, and a replay
	// stays a replay even when forced (ci#1047).
	Force bool `json:"force,omitempty"`
	// IdempotencyKey is the durable dispatch identity of one trigger event
	// (ci#1047), eg "issue:1047:opened". It is claimed in the event_claims
	// ledger *before* the interaction is created, so a retried or redelivered
	// dispatch of the same event - across restarts, replicas and timeouts -
	// returns the already created interaction with `deduplicated: true`
	// instead of starting a second agent. Composed with TriggerID; an empty
	// IdempotencyKey keeps the pre-ci#1047 behaviour exactly.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// TriggerID scopes IdempotencyKey to the producer trigger that emitted the
	// event (eg the poll_triggers row). The same key under a different trigger
	// is a different event and dispatches normally.
	TriggerID string `json:"trigger_id,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Sandbox   string `json:"sandbox,omitempty"`
	// SandboxUUID binds the interaction to an already provisioned sandbox the
	// agent attaches to instead of creating a fresh one (ci#1060). It is
	// recorded in `agent_dispatch` metadata so a later `continue` keeps working
	// in the very same sandbox instead of restarting from a new one.
	SandboxUUID         string                 `json:"sandbox_uuid,omitempty"`
	ConfigOverrides     map[string]interface{} `json:"config_overrides,omitempty"`
	ToolInit            map[string]interface{} `json:"tool_init,omitempty"`
	RequireConfirmation *bool                  `json:"require_confirmation,omitempty"`
	AutoShare           bool                   `json:"auto_share,omitempty"`
}

// AgentInteractionView is the stable, agent-facing view of a managed interaction.
type AgentInteractionView struct {
	ChatUUID              string     `json:"chat_uuid"`
	ChatType              string     `json:"chat_type"`
	Bot                   string     `json:"bot,omitempty"`
	BotUUID               string     `json:"bot_uuid,omitempty"`
	ActingUserUUID        string     `json:"acting_user_uuid,omitempty"`
	ActingUserUsername    string     `json:"acting_user_username,omitempty"`
	Tags                  []string   `json:"tags,omitempty"`
	State                 string     `json:"state"`
	IsActive              bool       `json:"is_active"`
	LatestMessageUUID     string     `json:"latest_message_uuid,omitempty"`
	LatestMessageFinished *bool      `json:"latest_message_finished,omitempty"`
	LatestMessageAt       *time.Time `json:"latest_message_at,omitempty"`
	AutoContinue          bool       `json:"auto_continue,omitempty"`
	// AutoContinueTurns / AutoContinueMax / AutoContinueStopReason report the
	// in-product auto-continuation loop's progress (ci#537): how many turns it
	// already scheduled, its budget and why it stopped (when it did).
	AutoContinueTurns      int    `json:"auto_continue_turns,omitempty"`
	AutoContinueMax        int    `json:"auto_continue_max,omitempty"`
	AutoContinueStopReason string `json:"auto_continue_stop_reason,omitempty"`
	// Structured task lifecycle outcome from the latest agent reply's metadata.
	// These are set by the private coder's all_tasks_completed / needs_human
	// tools, letting code_factory classify an interaction without parsing text.
	TaskCompleted         bool   `json:"task_completed,omitempty"`
	TaskBlocked           bool   `json:"task_blocked,omitempty"`
	TaskNeedsHuman        bool   `json:"task_needs_human,omitempty"`
	TaskCompletionSummary string `json:"task_completion_summary,omitempty"`
	// Autonomous / AutonomousSource report the resolved no-confirm policy
	// (ci#506): whether the interaction runs without parking on a per-action
	// confirmation, and which config key decided it (`coder_interaction`,
	// `agent_dispatch.autonomous`, `agent_dispatch.approve_confirmations`). A
	// watching lead agent can therefore tell that a managed agent cannot stall
	// on a confirmation nobody would approve.
	Autonomous       bool   `json:"autonomous,omitempty"`
	AutonomousSource string `json:"autonomous_source,omitempty"`
	// LastAgentText is a short snippet of the agent's most recent reply, so a
	// listing shows what each agent produced (plan/PR/status) at a glance.
	LastAgentText string `json:"last_agent_text,omitempty"`
	// Stalled reports that the interaction never started - nothing is queued or
	// running for the chat and its newest message is still an unanswered prompt
	// (ci#609) - so a managing agent sees "frozen" as an explicit state with a
	// reason (and the interaction URL) instead of an ambiguous idle.
	Stalled               bool   `json:"stalled,omitempty"`
	StallReason           string `json:"stall_reason,omitempty"`
	StallAgeSeconds       int    `json:"stall_age_seconds,omitempty"`
	StallThresholdSeconds int    `json:"stall_threshold_seconds,omitempty"`
}

// AgentTranscriptMessage is one entry in a managed interaction's recent
// transcript, so a lead agent can read what another agent produced.
type AgentTranscriptMessage struct {
	UUID      string `json:"uuid"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	DataType  string `json:"data_type,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	Finished  bool   `json:"finished,omitempty"`
	Error     bool   `json:"error,omitempty"`
}

// agentTranscriptSnippetLimit is how much of the latest agent reply is included
// in the list view.
const agentTranscriptSnippetLimit = 500

// AgentDispatch starts an interaction with a named bot as the acting user,
// carrying the workflow-equivalent options. The options are recorded on the
// chat's shared config under `agent_dispatch` so a watcher (or the hive-mind
// dispatcher) can attach the auto-continuation loop at dispatch time.
func (h *BotsHandler) AgentDispatch(w http.ResponseWriter, r *http.Request) {
	DB, sessionUser, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}
	queueClient, clientErr := util.GetAsynqClient(r)
	queueInspector, inspectorErr := util.GetAsynqInspector(r)
	if clientErr != nil || inspectorErr != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "async_queue_unavailable", "Unable to access async queue")
		return
	}
	actingUser, err := resolveActingUser(DB, sessionUser)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	var req AgentDispatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	if strings.TrimSpace(req.Bot) == "" {
		writeBotAPIError(w, http.StatusBadRequest, "bot_is_required", "bot is required")
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		writeBotAPIError(w, http.StatusBadRequest, "message_is_required", "message is required")
		return
	}

	runtime, err := resolveReadableBot(DB, actingUser, strings.TrimSpace(req.Bot))
	if err != nil {
		if errors.Is(err, errAmbiguousIdentifier) {
			writeBotAPIError(w, http.StatusConflict, "ambiguous_bot_identifier", "ambiguous bot identifier")
			return
		}
		writeBotAPIError(w, http.StatusNotFound, "bot_not_found", "Bot not found")
		return
	}

	// ci#1976: an automated (integration/bot) session dispatches on behalf of the
	// runtime owner. resolveActingUser only maps a session that owns a
	// `bot_runtime_configs` row (bot_user_id = its id); an integration bot user
	// (eg code_factory) owns no runtime row, so it fell back to the automated
	// principal and the interaction chat was created bot-to-bot. With no human
	// participant the started interaction event carries an empty HumanUserIDs and
	// the internal-automations `interaction_label` automation never fires. Re-home
	// the dispatch on the target runtime's owner so the interaction always has a
	// human participant.
	actingUser = actingUserForDispatch(DB, actingUser, runtime)

	// ci#625: a deduped dispatch (eg the development lead is dispatched under the
	// stable tag `lead:open-chat-go-ci`) never starts a second agent while one is
	// still live. Ad-hoc lead dispatches used to run concurrently and duplicate
	// work/consolidation, burning a full agent each.
	dispatchTags := database.NormalizeChatTags(req.Tags)
	// The dedupe key is either the explicit one or the (ticket, lane) owner key
	// derived from the tags (ci#747 RC7/QW4): one lane of one ticket has exactly
	// one live owner. The key is also stamped on the interaction so the reconcile
	// step reads back the very key the dispatch enforced.
	dedupeKey, enforceDedupe := ownerKeyForDispatch(req.Tags, req.DedupeKey)
	if dedupeKey != "" {
		dispatchTags = database.NormalizeChatTags(append([]string(dispatchTags), dedupeKey))
	}
	if dedupeKey != "" && enforceDedupe && !req.Force {
		if existing, ok := liveInteractionForDedupeKey(DB, queueInspector, sessionUser, actingUser, dedupeKey); ok {
			view := agentInteractionView(DB, queueInspector, actingUser, existing)
			respondAgentJSON(w, http.StatusOK, map[string]interface{}{
				"success":                true,
				"deduplicated":           true,
				"dedupe_key":             dedupeKey,
				"chat_uuid":              view.ChatUUID,
				"bot":                    view.Bot,
				"bot_uuid":               view.BotUUID,
				"acting_user_uuid":       view.ActingUserUUID,
				"acting_user_username":   view.ActingUserUsername,
				"tags":                   view.Tags,
				"state":                  view.State,
				"is_active":              view.IsActive,
				"auto_continue":          view.AutoContinue,
				"shared_interaction_url": "",
			})
			return
		}
	}

	overrides := req.ConfigOverrides
	if overrides == nil {
		overrides = map[string]interface{}{}
	}
	meta := agentDispatchMeta(req)
	if sessionUser.IsAutomated {
		// Record which bot dispatched the interaction so a later
		// continue/stop/get only succeeds for the dispatcher (or the owner) and
		// not for an unrelated bot acting for the same owner (ci#540 scope).
		meta["dispatched_by"] = sessionUser.UUID
	}
	if len(meta) > 0 {
		overrides["agent_dispatch"] = meta
	}

	createReq := CreateBotInteractionRequest{
		Message:         req.Message,
		Tags:            dispatchTags,
		ConfigOverrides: overrides,
		ToolInit:        req.ToolInit,
		AutoShare:       req.AutoShare,
	}
	if req.RequireConfirmation != nil {
		createReq.RequireConfirmation = *req.RequireConfirmation
	}

	// ci#1047: claim the trigger event durably *before* the side effect, so a
	// replayed delivery (webhook redelivery, repeated cron poll, caller retry
	// after a timeout, or the same request landing on another replica after a
	// restart) can never start a second agent. The claim is committed to the
	// database, so it outlives this process - unlike the live-interaction
	// dedupe above, which only sees interactions that still exist.
	idempotencyKey := strings.TrimSpace(req.IdempotencyKey)
	triggerID := strings.TrimSpace(req.TriggerID)
	if idempotencyKey != "" {
		claim, claimed, claimErr := database.ClaimEvent(DB, database.EventClaimScopeAgentDispatch, triggerID, idempotencyKey)
		if claimErr != nil {
			writeBotAPIError(w, http.StatusInternalServerError, "idempotency_claim_failed", "Unable to claim the dispatch event")
			return
		}
		if !claimed {
			// The event was already claimed by an earlier (or concurrent)
			// dispatch: return that interaction instead of starting a second
			// agent. force=true deliberately does not bypass this - a replay is
			// a replay. An empty chat_uuid means the winning dispatch is still
			// in flight; the caller retries and gets the chat then.
			respondAgentJSON(w, http.StatusOK, map[string]interface{}{
				"success":              true,
				"deduplicated":         true,
				"idempotency_key":      idempotencyKey,
				"trigger_id":           triggerID,
				"event_claim_state":    claim.State,
				"dedupe_key":           dedupeKey,
				"chat_uuid":            claim.ChatUUID,
				"bot":                  botDisplayName(runtime),
				"bot_uuid":             runtime.UUID,
				"acting_user_uuid":     actingUser.UUID,
				"acting_user_username": actingUser.Username,
				"tags":                 database.NormalizeChatTags(dispatchTags),
			})
			return
		}
	}

	response, err := createBotInteraction(DB, queueClient, queueInspector, actingUser, runtime, createReq, requestBaseURL(r))
	if err != nil {
		if idempotencyKey != "" {
			// The dispatch did not happen, so the event stays retryable instead
			// of being lost behind a claim for a chat that never existed.
			if releaseErr := database.ReleaseEventClaim(DB, database.EventClaimScopeAgentDispatch, triggerID, idempotencyKey); releaseErr != nil {
				logging.Errorf("failed to release idempotency claim for event %q: %v", idempotencyKey, releaseErr)
			}
		}
		writeCreateInteractionError(w, err)
		return
	}
	if idempotencyKey != "" {
		if markErr := database.MarkEventClaimFired(DB, database.EventClaimScopeAgentDispatch, triggerID, idempotencyKey, response.ChatUUID); markErr != nil {
			// The interaction exists: never fail the dispatch over bookkeeping,
			// the claim simply stays "claimed" and still deduplicates replays.
			logging.Errorf("failed to mark idempotency claim fired for event %q: %v", idempotencyKey, markErr)
		}
	}

	view := AgentInteractionView{
		ChatUUID:           response.ChatUUID,
		ChatType:           "interaction",
		Bot:                botDisplayName(runtime),
		BotUUID:            runtime.UUID,
		ActingUserUUID:     actingUser.UUID,
		ActingUserUsername: actingUser.Username,
		Tags:               database.NormalizeChatTags(dispatchTags),
		AutoContinue:       req.AutoContinue,
	}
	if loaded, loadErr := findManageableInteraction(DB, sessionUser, actingUser, response.ChatUUID); loadErr == nil {
		view = agentInteractionView(DB, queueInspector, actingUser, loaded)
	}

	respondAgentJSON(w, http.StatusOK, map[string]interface{}{
		"success":                true,
		"deduplicated":           false,
		"dedupe_key":             dedupeKey,
		"requires_confirmation":  response.RequiresConfirmation,
		"chat_uuid":              response.ChatUUID,
		"bot":                    view.Bot,
		"bot_uuid":               view.BotUUID,
		"acting_user_uuid":       view.ActingUserUUID,
		"acting_user_username":   view.ActingUserUsername,
		"tags":                   view.Tags,
		"auto_continue":          req.AutoContinue,
		"shared_interaction_url": response.SharedInteractionURL,
	})
}

// AgentList lists the acting user's interaction chats (all agents it may manage),
// optionally filtered by tags and state.
func (h *BotsHandler) AgentList(w http.ResponseWriter, r *http.Request) {
	DB, sessionUser, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}
	actingUser, err := resolveActingUser(DB, sessionUser)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}
	inspector, _ := util.GetAsynqInspector(r)

	page, limit := 1, 40
	if value, convErr := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page"))); convErr == nil && value > 0 {
		page = value
	}
	if value, convErr := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit"))); convErr == nil && value > 0 && value <= 200 {
		limit = value
	}

	query := DB.Where("(user1_id = ? OR user2_id = ?)", actingUser.ID, actingUser.ID).
		Where("chat_type = ? OR chat_type LIKE ?", "interaction", "interaction:%")
	if tagsParam := strings.TrimSpace(r.URL.Query().Get("tags")); tagsParam != "" {
		for _, tag := range strings.Split(tagsParam, ",") {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				continue
			}
			query = query.Where("CAST(tags AS TEXT) LIKE ?", "%\""+tag+"\"%")
		}
	}

	var rows []database.Chat
	if err := query.Preload("User1").Preload("User2").Preload("LatestMessage").
		Order("updated_at desc").
		Offset((page - 1) * limit).Limit(limit).
		Find(&rows).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_list_interactions", "Failed to list interactions")
		return
	}

	stateFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("state")))
	// ci#850: resolve the live state for the whole page with ONE queue snapshot;
	// the previous per-chat inspector round-trips dominated this listing at
	// ~40ms per interaction.
	statuses := chats.ResolveInteractionStatusesWithSnapshot(DB, workqueue.SnapshotBotReplyActivity(inspector), rows)
	views := make([]AgentInteractionView, 0, len(rows))
	for i, chat := range rows {
		if !callerMayManageInteraction(DB, sessionUser, actingUser, chat) {
			continue
		}
		view := agentInteractionViewWithStatus(DB, actingUser, chat, statuses[i])
		if stateFilter != "" && strings.ToLower(view.State) != stateFilter {
			continue
		}
		views = append(views, view)
	}

	respondAgentJSON(w, http.StatusOK, map[string]interface{}{
		"page":  page,
		"limit": limit,
		"total": len(views),
		"rows":  views,
	})
}

// AgentGet returns one managed interaction the acting user owns.
func (h *BotsHandler) AgentGet(w http.ResponseWriter, r *http.Request) {
	DB, sessionUser, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}
	actingUser, err := resolveActingUser(DB, sessionUser)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}
	inspector, _ := util.GetAsynqInspector(r)

	chatUUID, err := util.ParsePathUUID(r, "chat_uuid")
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}
	chat, err := findManageableInteraction(DB, sessionUser, actingUser, chatUUID)
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}
	limit := 20
	if value, convErr := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("messages"))); convErr == nil && value > 0 && value <= 100 {
		limit = value
	}
	respondAgentJSON(w, http.StatusOK, map[string]interface{}{
		"row":      agentInteractionView(DB, inspector, actingUser, chat),
		"messages": recentInteractionMessages(DB, chat, actingUser.ID, limit),
	})
}

// AgentContinue sends a nudge/steering message to a managed interaction as the
// acting user and enqueues the bot reply, resuming a stalled agent.
func (h *BotsHandler) AgentContinue(w http.ResponseWriter, r *http.Request) {
	DB, sessionUser, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}
	queueClient, clientErr := util.GetAsynqClient(r)
	queueInspector, inspectorErr := util.GetAsynqInspector(r)
	if clientErr != nil || inspectorErr != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "async_queue_unavailable", "Unable to access async queue")
		return
	}
	actingUser, err := resolveActingUser(DB, sessionUser)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	var req struct {
		Message string `json:"message"`
		// ResumeAutoContinue clears a terminal auto-continuation stop (e.g.
		// needs_human / budget_exhausted) so the nudged agent self-drives again.
		ResumeAutoContinue bool `json:"resume_auto_continue,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		writeBotAPIError(w, http.StatusBadRequest, "message_is_required", "message is required")
		return
	}

	chatUUID, err := util.ParsePathUUID(r, "chat_uuid")
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}
	chat, err := findManageableInteraction(DB, sessionUser, actingUser, chatUUID)
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}
	bot := automatedParticipant(chat)
	if bot == nil {
		writeBotAPIError(w, http.StatusConflict, "no_automated_participant", "Interaction has no automated participant")
		return
	}

	// Resume the self-driving loop before sending the nudge so the resumed turn
	// (and the turns after it) are not immediately latched off.
	autoContinueResumed := false
	if req.ResumeAutoContinue {
		if resumeErr := chats.ResumeAutoContinueForChat(DB, chat.ID); resumeErr != nil {
			writeBotAPIError(w, http.StatusInternalServerError, "failed_to_resume_auto_continue", "Failed to resume auto-continue")
			return
		}
		autoContinueResumed = true
	}

	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   actingUser.ID,
		ReceiverId: bot.ID,
		Text:       &req.Message,
		DataType:   "text",
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&message).Error; err != nil {
			return err
		}
		return tx.Model(&database.Chat{}).Where("id = ?", chat.ID).Update("latest_message_id", message.ID).Error
	}); err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_send_message", "Failed to send message")
		return
	}

	if _, enqueueErr := workqueue.EnqueueBotReply(queueClient, queueInspector, workqueue.BotReplyPayload{
		ChatUUID:    chat.UUID,
		MessageUUID: message.UUID,
		BotUserID:   bot.ID,
	}); enqueueErr != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_enqueue_bot_reply", "Failed to enqueue bot reply")
		return
	}

	respondAgentJSON(w, http.StatusOK, map[string]interface{}{
		"success":               true,
		"chat_uuid":             chat.UUID,
		"message_uuid":          message.UUID,
		"auto_continue_resumed": autoContinueResumed,
	})
}

// AgentStop stops a managed interaction authoritatively: it aborts any in-flight
// external backend generation, cancels the queued bot reply and voids any parked
// confirmation.
func (h *BotsHandler) AgentStop(w http.ResponseWriter, r *http.Request) {
	DB, sessionUser, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}
	actingUser, err := resolveActingUser(DB, sessionUser)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	chatUUID, err := util.ParsePathUUID(r, "chat_uuid")
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}
	chat, err := findManageableInteraction(DB, sessionUser, actingUser, chatUUID)
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}

	cancelled := 0
	if automatedParticipant(chat) != nil {
		if backend := chatBackendForChat(DB, chat); backend != "" {
			if handler, ok := chatstate.LookupBackendInterruptHandler(backend); ok {
				handler(chat.UUID)
			}
		}
		if inspector, inspectorErr := util.GetAsynqInspector(r); inspectorErr == nil {
			workqueue.CancelBotReplyTask(inspector, chat.UUID)
			// ci#656: stopping the interaction drops every queued reply of the
			// chat, including the ones queued behind the live turn. The messages
			// those replies belonged to will never be consumed and must stop
			// rendering as pending.
			chats.ClearQueuedMarkersForChat(DB, chat.ID, chat.UUID)
		}
		if count, cancelErr := chats.CancelPendingConfirmableActionsForChat(DB, chat.ID, actingUser.UUID); cancelErr == nil {
			cancelled = count
		}
		// Stopping a managed interaction also ends its self-driving loop, so a
		// scheduled auto-continuation cannot resume the agent afterwards.
		if stopErr := chats.StopAutoContinueForChat(DB, chat.ID, "stopped_by_agent_manager"); stopErr != nil {
			logging.Errorf("agent stop: failed to stop the auto-continuation loop for chat %s: %v", chat.UUID, stopErr)
		}
	}

	respondAgentJSON(w, http.StatusOK, map[string]interface{}{
		"success":                 true,
		"chat_uuid":               chat.UUID,
		"cancelled_confirmations": cancelled,
	})
}

// AgentRetag replaces or edits the tags of a managed interaction, re-scoping it
// in the tag-scope model (ci#540, point 3: "re-tag/re-scope"). The body is
// either `{"tags": [...]}` (full replacement) or `{"add": [...], "remove":
// [...]}` (incremental edit); mixing the two forms is rejected.
//
// Write permission follows the same per-caller gate as read/continue/stop: a
// human manages its own interactions, an automated caller only those it
// participates in or dispatched, plus those its declared `agent_scope_tags`
// cover. A caller that reaches the interaction *only* through its declared
// scope tags may additionally only add/remove tags inside that scope (403
// otherwise), so a scoped bot cannot pull an interaction into another team's
// scope nor strip tags outside the scope it was granted through.
func (h *BotsHandler) AgentRetag(w http.ResponseWriter, r *http.Request) {
	DB, sessionUser, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}
	actingUser, err := resolveActingUser(DB, sessionUser)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	var req struct {
		Tags   *[]string `json:"tags,omitempty"`
		Add    []string  `json:"add,omitempty"`
		Remove []string  `json:"remove,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	if req.Tags != nil && (len(req.Add) > 0 || len(req.Remove) > 0) {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_tag_request", "use either tags or add/remove")
		return
	}
	if req.Tags == nil && len(req.Add) == 0 && len(req.Remove) == 0 {
		writeBotAPIError(w, http.StatusBadRequest, "no_tag_change_requested", "no tag change requested")
		return
	}

	chatUUID, err := util.ParsePathUUID(r, "chat_uuid")
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}
	chat, err := findManageableInteraction(DB, sessionUser, actingUser, chatUUID)
	if err != nil {
		writeBotAPIError(w, http.StatusNotFound, "interaction_not_found", "Interaction not found")
		return
	}

	add := []string(database.NormalizeChatTags(req.Add))
	remove := []string(database.NormalizeChatTags(req.Remove))
	if req.Tags != nil {
		add, remove = nil, nil
	}

	// A caller that only reaches this interaction through its declared scope
	// tags may not write tags outside that scope.
	var scopeTags []string
	if sessionUser != nil && sessionUser.IsAutomated {
		participant := automatedParticipant(chat)
		if (participant == nil || participant.ID != sessionUser.ID) && !chatDispatchedBy(DB, chat, sessionUser.UUID) {
			declared := callerDeclaredScopeTags(DB, sessionUser)
			if scopeTagsMatchInteraction(declared, chat.Tags) {
				scopeTags = declared
			}
		}
	}

	previous := []string(database.NormalizeChatTags([]string(chat.Tags)))
	base := previous
	requested := append(append([]string{}, add...), remove...)
	if req.Tags != nil {
		base = []string(database.NormalizeChatTags(*req.Tags))
		requested = base
	}
	for _, tag := range requested {
		if scopeTags != nil && !scopeTagsMatchInteraction(scopeTags, database.StringSliceJSON([]string{tag})) {
			writeBotAPIError(w, http.StatusForbidden, "tag_outside_caller_scope", "tag outside caller scope")
			return
		}
	}

	next := applyTagEdits(base, add, remove)
	if err := DB.Model(&chat).Update("tags", next).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_update_interaction_tags", "Failed to update interaction tags")
		return
	}
	chat.Tags = next

	inspector, _ := util.GetAsynqInspector(r)
	respondAgentJSON(w, http.StatusOK, map[string]interface{}{
		"success":       true,
		"chat_uuid":     chat.UUID,
		"tags":          []string(next),
		"previous_tags": previous,
		"row":           agentInteractionView(DB, inspector, actingUser, chat),
	})
}

// applyTagEdits returns base with the remove tags dropped and the add tags
// appended, normalized and deduplicated while preserving the given order.
func applyTagEdits(base, add, remove []string) database.StringSliceJSON {
	dropped := map[string]struct{}{}
	for _, tag := range remove {
		dropped[tag] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(add))
	seen := map[string]struct{}{}
	for _, tag := range base {
		if _, ok := dropped[tag]; ok {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	for _, tag := range add {
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return database.NormalizeChatTags(out)
}

// agentInteractionView renders the stable agent-facing view of a chat.
func agentInteractionView(DB *gorm.DB, inspector *asynq.Inspector, actingUser *database.User, chat database.Chat) AgentInteractionView {
	status, err := chats.ResolveInteractionStatus(DB, inspector, chat)
	if err != nil {
		status = chats.InteractionStatusResponse{State: "idle"}
	}
	return agentInteractionViewWithStatus(DB, actingUser, chat, status)
}

// agentInteractionViewWithStatus builds one interaction view from an
// already-resolved status, so a listing can resolve the live state for all its
// chats with one queue snapshot instead of one inspector round-trip per chat
// (ci#850).
func agentInteractionViewWithStatus(DB *gorm.DB, actingUser *database.User, chat database.Chat, status chats.InteractionStatusResponse) AgentInteractionView {
	view := AgentInteractionView{
		ChatUUID:           chat.UUID,
		ChatType:           chat.ChatType,
		ActingUserUUID:     actingUser.UUID,
		ActingUserUsername: actingUser.Username,
		Tags:               []string(chat.Tags),
	}
	if bot := automatedParticipant(chat); bot != nil {
		view.Bot = userDisplayName(*bot)
		view.BotUUID = bot.UUID
		view.LastAgentText = latestAgentText(DB, chat.ID, bot.ID)
		view.TaskCompleted, view.TaskBlocked, view.TaskNeedsHuman, view.TaskCompletionSummary = latestAgentTaskOutcome(DB, chat.ID, bot.ID)
	}
	if chat.LatestMessage != nil {
		t := chat.LatestMessage.CreatedAt
		view.LatestMessageAt = &t
	} else if !chat.UpdatedAt.IsZero() {
		t := chat.UpdatedAt
		view.LatestMessageAt = &t
	}
	view.State = status.State
	view.IsActive = status.IsActive
	view.LatestMessageUUID = status.LatestMessageUUID
	view.LatestMessageFinished = status.LatestMessageFinished
	// ci#609: surface a stalled (never-started) interaction explicitly, so a
	// watching/lead agent can tell a silent freeze from healthy idle work and
	// see the reason instead of guessing.
	view.Stalled = status.Stalled
	view.StallReason = status.StallReason
	view.StallAgeSeconds = status.StallAgeSeconds
	view.StallThresholdSeconds = status.StallThresholdSeconds
	if view.State == "" {
		view.State = "idle"
	}
	if config := sharedConfigForChat(DB, chat); config != nil {
		if dispatch, ok := config["agent_dispatch"].(map[string]interface{}); ok {
			view.AutoContinue, _ = dispatch["auto_continue"].(bool)
		}
		if policy := coder.ResolveAutonomousPolicy(config); policy.Enabled {
			view.Autonomous = true
			view.AutonomousSource = policy.Source
		}
	}
	if status := chats.AutoContinueStatusForChat(DB, chat); status.Enabled {
		view.AutoContinue = true
		view.AutoContinueTurns = status.Turns
		view.AutoContinueMax = status.Max
		view.AutoContinueStopReason = status.StopReason
	}
	return view
}

// latestAgentText returns a short snippet of the agent's most recent reply so a
// listing shows what each agent produced.
func latestAgentText(DB *gorm.DB, chatID, botUserID uint) string {
	var message database.Message
	err := DB.Where("chat_id = ? AND sender_id = ? AND (data_type = ? OR data_type = ?)", chatID, botUserID, "text", "").
		Order("created_at desc").First(&message).Error
	if err != nil || message.Text == nil {
		return ""
	}
	text := strings.TrimSpace(*message.Text)
	if len(text) > agentTranscriptSnippetLimit {
		text = text[:agentTranscriptSnippetLimit] + "…"
	}
	return text
}

// latestAgentTaskOutcome reads the structured lifecycle flags from the most
// recent agent reply metadata.
func latestAgentTaskOutcome(DB *gorm.DB, chatID, botUserID uint) (completed, blocked, needsHuman bool, summary string) {
	var message database.Message
	err := DB.Select("meta_data").
		Where("chat_id = ? AND sender_id = ? AND (data_type = ? OR data_type = ?)", chatID, botUserID, "text", "").
		Order("created_at desc").First(&message).Error
	if err != nil || len(message.MetaData) == 0 {
		return false, false, false, ""
	}
	meta := map[string]interface{}{}
	if json.Unmarshal(message.MetaData, &meta) != nil {
		return false, false, false, ""
	}
	completed, _ = meta["task_completed"].(bool)
	blocked, _ = meta["task_blocked"].(bool)
	needsHuman, _ = meta["task_needs_human"].(bool)
	summary, _ = meta["task_completion_summary"].(string)
	return completed, blocked, needsHuman, strings.TrimSpace(summary)
}

// recentInteractionMessages returns the most recent messages of an interaction
// (oldest first) as a compact transcript for a watching lead agent.
func recentInteractionMessages(DB *gorm.DB, chat database.Chat, actingUserID uint, limit int) []AgentTranscriptMessage {
	if limit <= 0 {
		limit = 20
	}
	var rows []database.Message
	if err := DB.Where("chat_id = ? AND deleted_at IS NULL", chat.ID).
		Order("created_at desc").Limit(limit).Find(&rows).Error; err != nil {
		return []AgentTranscriptMessage{}
	}
	out := make([]AgentTranscriptMessage, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		message := rows[i]
		entry := AgentTranscriptMessage{
			UUID:      message.UUID,
			Role:      "agent",
			DataType:  message.DataType,
			CreatedAt: message.CreatedAt.UTC().Format(time.RFC3339),
		}
		if message.SenderId == actingUserID {
			entry.Role = "user"
		}
		if message.Text != nil {
			entry.Text = *message.Text
		}
		if meta := decodeMessageMeta(message.MetaData); meta != nil {
			entry.Finished, _ = meta["finished"].(bool)
			entry.Error, _ = meta["error"].(bool)
		}
		out = append(out, entry)
	}
	return out
}

func decodeMessageMeta(raw database.JSONRaw) map[string]interface{} {
	if len(raw) == 0 {
		return nil
	}
	meta := map[string]interface{}{}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil
	}
	return meta
}

// findManageableInteraction loads an interaction chat the acting user
// participates in and that the session caller is allowed to manage. A human
// session manages any of its own interactions; an automated caller only the
// interactions it participates in or dispatched (ci#540 scope).
func findManageableInteraction(DB *gorm.DB, caller, actingUser *database.User, chatUUID string) (database.Chat, error) {
	chat := database.Chat{}
	if strings.TrimSpace(chatUUID) == "" {
		return chat, gorm.ErrRecordNotFound
	}
	err := DB.Preload("User1").Preload("User2").Preload("LatestMessage").
		Where("uuid = ? AND (user1_id = ? OR user2_id = ?)", chatUUID, actingUser.ID, actingUser.ID).
		Where("chat_type = ? OR chat_type LIKE ?", "interaction", "interaction:%").
		First(&chat).Error
	if err != nil {
		return chat, err
	}
	if !callerMayManageInteraction(DB, caller, actingUser, chat) {
		return database.Chat{}, gorm.ErrRecordNotFound
	}
	return chat, nil
}

// dedupeKeyTag normalizes a dispatch dedupe key into the chat tag it is stored
// as. The `lead:` prefix keeps lead identities stable and greppable in lists,
// and an empty key means "no dedupe" (the plain dispatch behaviour).
func dedupeKeyTag(key string) string {
	value := strings.ToLower(strings.TrimSpace(key))
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "lead:") {
		return value
	}
	return "lead:" + strings.ReplaceAll(value, " ", "-")
}

// liveInteractionForDedupeKey returns the caller's existing live interaction
// carrying the dedupe tag, if any. "Live" means the same state the agent views
// report as active (queued/running work or an in-product auto-continue loop);
// idle/finished/failed interactions are ignored so a new turn may start.
func liveInteractionForDedupeKey(
	DB *gorm.DB,
	inspector *asynq.Inspector,
	caller *database.User,
	actingUser *database.User,
	dedupeKey string,
) (database.Chat, bool) {
	if dedupeKey == "" {
		return database.Chat{}, false
	}
	var rows []database.Chat
	if err := DB.Preload("User1").Preload("User2").Preload("LatestMessage").
		Where("(user1_id = ? OR user2_id = ?)", actingUser.ID, actingUser.ID).
		Where("chat_type = ? OR chat_type LIKE ?", "interaction", "interaction:%").
		Where("CAST(tags AS TEXT) LIKE ?", "%\""+dedupeKey+"\"%").
		Order("updated_at desc").
		Find(&rows).Error; err != nil {
		return database.Chat{}, false
	}
	for _, chat := range rows {
		if !callerMayManageInteraction(DB, caller, actingUser, chat) {
			continue
		}
		view := agentInteractionView(DB, inspector, actingUser, chat)
		if view.IsActive || view.State == string(chatstate.StateNeedsConfirmation) || workqueue.BotReplyHasWork(inspector, chat.UUID) {
			return chat, true
		}
	}
	return database.Chat{}, false
}

// callerMayManageInteraction reports whether the session caller may read or
// steer a managed interaction. The acting user (the caller, or the caller's
// owner for an automated caller) scope already restricts the visible chats to
// its own; this is the tighter per-caller gate:
//
//   - a human acts on its own interactions without further restriction;
//   - an automated caller may only manage an interaction it is the automated
//     participant of, or that it dispatched (recorded as
//     `agent_dispatch.dispatched_by`), so one owner's unrelated bot cannot
//     enumerate or stop another agent's chat;
//   - an automated caller that declared `agent_scope_tags` in its shared
//     config may additionally manage an interaction whose tags match one of the
//     declared scope tags (the opt-in team/repo-tag scope, ci#540 follow-up).
func callerMayManageInteraction(DB *gorm.DB, caller, actingUser *database.User, chat database.Chat) bool {
	if caller == nil {
		return false
	}
	if !caller.IsAutomated {
		return true
	}
	if bot := automatedParticipant(chat); bot != nil && bot.ID == caller.ID {
		return true
	}
	if chatDispatchedBy(DB, chat, caller.UUID) {
		return true
	}
	return scopeTagsMatchInteraction(callerDeclaredScopeTags(DB, caller), chat.Tags)
}

// agentScopeTagsConfigKey is the shared-config key an automated caller uses to
// opt into the wider team/repo-tag management scope (ci#540 follow-up). It holds
// a list of tags, eg `["repo:open-chat-go"]`.
const agentScopeTagsConfigKey = "agent_scope_tags"

// callerDeclaredScopeTags returns the scope tags an automated caller declared in
// its bot runtime's shared config. Humans have no declared scope (they manage
// their own interactions through the acting-user scope) and a bot without the
// key returns nil, so the least-privilege participant-or-dispatcher gate stays
// unchanged unless a bot explicitly opts in.
func callerDeclaredScopeTags(DB *gorm.DB, caller *database.User) []string {
	if caller == nil || !caller.IsAutomated {
		return nil
	}
	var runtime database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ?", caller.ID).First(&runtime).Error; err != nil {
		return nil
	}
	if len(runtime.DefaultSharedConfig) == 0 {
		return nil
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(runtime.DefaultSharedConfig, &config); err != nil {
		return nil
	}
	return normalizeScopeTags(config[agentScopeTagsConfigKey])
}

// normalizeScopeTags turns the raw shared-config value of `agent_scope_tags`
// into a normalized tag list. The value may be a JSON array of strings or a
// single string; anything else (or an empty list) yields nil.
func normalizeScopeTags(raw interface{}) []string {
	var tags []string
	switch value := raw.(type) {
	case []interface{}:
		for _, item := range value {
			if s, ok := item.(string); ok {
				tags = append(tags, s)
			}
		}
	case []string:
		tags = value
	case string:
		tags = []string{value}
	}
	if len(tags) == 0 {
		return nil
	}
	return []string(database.NormalizeChatTags(tags))
}

// scopeTagsMatchInteraction reports whether any of the given scope tags matches
// one of the interaction's tags. Tags are compared after the same normalization
// used when they are written (lowercased, trimmed), so matching is exact and
// predictable.
func scopeTagsMatchInteraction(scopeTags []string, chatTags database.StringSliceJSON) bool {
	if len(scopeTags) == 0 {
		return false
	}
	declared := map[string]struct{}{}
	for _, tag := range database.NormalizeChatTags(scopeTags) {
		declared[tag] = struct{}{}
	}
	for _, tag := range database.NormalizeChatTags([]string(chatTags)) {
		if _, ok := declared[tag]; ok {
			return true
		}
	}
	return false
}

// chatDispatchedBy reports whether the interaction's agent_dispatch metadata
// records the given bot user UUID as the dispatcher.
func chatDispatchedBy(DB *gorm.DB, chat database.Chat, botUUID string) bool {
	botUUID = strings.TrimSpace(botUUID)
	if botUUID == "" {
		return false
	}
	config := sharedConfigForChat(DB, chat)
	dispatch, ok := config["agent_dispatch"].(map[string]interface{})
	if !ok {
		return false
	}
	dispatchedBy, _ := dispatch["dispatched_by"].(string)
	return strings.TrimSpace(dispatchedBy) == botUUID
}

// automatedParticipant returns the bot participant of a chat, if any.
func automatedParticipant(chat database.Chat) *database.User {
	if chat.User1.IsAutomated {
		return &chat.User1
	}
	if chat.User2.IsAutomated {
		return &chat.User2
	}
	return nil
}

// chatBackendForChat resolves the external chat backend name from a chat's shared
// config, if one is set.
func chatBackendForChat(DB *gorm.DB, chat database.Chat) string {
	config := sharedConfigForChat(DB, chat)
	if config == nil {
		return ""
	}
	return chatstate.ChatBackendNameFromConfig(config)
}

// sharedConfigForChat decodes a chat's persisted shared config.
func sharedConfigForChat(DB *gorm.DB, chat database.Chat) map[string]interface{} {
	var data []byte
	if chat.SharedConfig != nil && len(chat.SharedConfig.ConfigData) > 0 {
		data = chat.SharedConfig.ConfigData
	} else if chat.SharedConfigId != nil && *chat.SharedConfigId != 0 {
		var shared database.SharedChatConfig
		if err := DB.First(&shared, *chat.SharedConfigId).Error; err != nil || len(shared.ConfigData) == 0 {
			return nil
		}
		data = shared.ConfigData
	}
	if len(data) == 0 {
		return nil
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil
	}
	return config
}

// agentDispatchMeta captures the workflow-equivalent dispatch options so they are
// recorded on the chat and can be attached by a dispatcher/watcher.
func agentDispatchMeta(req AgentDispatchRequest) map[string]interface{} {
	meta := map[string]interface{}{}
	if req.Autonomous {
		meta["autonomous"] = true
	}
	if req.ApproveConfirmations {
		meta["approve_confirmations"] = true
	}
	if req.AutoContinue {
		meta["auto_continue"] = true
	}
	if req.AutoContinueMax > 0 {
		meta["auto_continue_max"] = req.AutoContinueMax
	}
	if req.AutoContinueDelaySeconds > 0 {
		meta["auto_continue_delay_seconds"] = req.AutoContinueDelaySeconds
	}
	if value := strings.TrimSpace(req.CompletionMarker); value != "" {
		meta["completion_marker"] = value
	}
	if value := strings.TrimSpace(req.HumanMarker); value != "" {
		meta["human_marker"] = value
	}
	if value := strings.TrimSpace(req.Workspace); value != "" {
		meta["workspace"] = value
	}
	if value := strings.TrimSpace(req.Sandbox); value != "" {
		meta["sandbox"] = value
	}
	if value := strings.TrimSpace(req.SandboxUUID); value != "" {
		meta["sandbox_uuid"] = value
	}
	return meta
}

func botDisplayName(runtime database.BotRuntimeConfig) string {
	if name := strings.TrimSpace(runtime.Name); name != "" {
		return name
	}
	return strings.TrimSpace(runtime.BotUser.Username)
}

func userDisplayName(user database.User) string {
	if name := strings.TrimSpace(user.Name); name != "" {
		return name
	}
	return strings.TrimSpace(user.Username)
}

// actingUserForDispatch resolves the human on whose behalf a dispatch acts.
//
// ci#1976: an automated session (an integration device/app user such as
// code_factory) is not a human and owns no bot runtime row of its own, so
// resolveActingUser hands it back unchanged. Dispatching with that principal
// created a bot-to-bot interaction chat, the started interaction event then
// carried an empty HumanUserIDs, and the internal-automations
// `interaction_label` automation (which needs a human participant to resolve
// the automation owner and the label config) never ran. Re-home the dispatch on
// the target runtime's owner so the interaction always has a human participant.
func actingUserForDispatch(DB *gorm.DB, actingUser *database.User, runtime database.BotRuntimeConfig) *database.User {
	if actingUser == nil || !actingUser.IsAutomated {
		return actingUser
	}
	owner := runtime.OwnerUser
	if owner.ID == 0 && runtime.OwnerUserId != 0 {
		var loaded database.User
		if err := DB.First(&loaded, runtime.OwnerUserId).Error; err != nil {
			return actingUser
		}
		owner = loaded
	}
	if owner.ID == 0 || owner.IsAutomated || owner.ID == actingUser.ID {
		return actingUser
	}
	return &owner
}

func respondAgentJSON(w http.ResponseWriter, status int, payload interface{}) {
	_ = apierror.WriteJSON(w, status, payload)
}
