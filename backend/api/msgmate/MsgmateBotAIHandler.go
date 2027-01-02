package msgmate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	wsapi "backend/api/websocket"
	"backend/chatstate"
	"backend/providerfallback"
	"backend/providerregistry"
	client "git.msgmate.io/open-chat/open-chat-go-golang-client/goclient"

	"backend/logging"
)

// resolveProviderEndpoint applies the provider-specific endpoint rules: a host
// env override wins over the configured endpoint, an empty endpoint falls back
// to the provider's default base URL and providers that require an explicit
// host (litellm, msgmate_cluster, ...) fail when neither is set. The rules live
// in backend/providerregistry so custom providers registered by the deployment
// (through `<NAME>_API_KEY` env vars or the open-chat.yaml `providers:` block)
// are handled exactly like the built-in ones.
func resolveProviderEndpoint(backend, endpoint string) (string, error) {
	return providerregistry.Default().ResolveEndpoint(backend, endpoint)
}

// resolveChatProviderEndpoint resolves the effective provider endpoint for a
// legacy (non-opencode) chat config. It first applies the provider-specific
// rules (env hosts and the public defaults for openrouter/ionos/anthropic) and
// only then falls back to the in-cluster localai endpoint, so a public provider
// such as openrouter is never silently routed to localai just because the chat
// config omitted an explicit endpoint. The result is normalized without a
// trailing slash because callers append "/chat/completions"; the public
// openrouter/ionos defaults are defined with a trailing slash and would
// otherwise produce a double slash (OpenRouter answers those with HTTP 404).
func resolveChatProviderEndpoint(backend, endpoint string) (string, error) {
	resolved, err := resolveProviderEndpoint(backend, endpoint)
	if err != nil {
		return "", err
	}
	resolved = normalizeOpenAICompatibleBase(resolved)
	resolved = strings.TrimRight(strings.TrimSpace(resolved), "/")
	if resolved == "" {
		resolved = "http://localai:8080"
	}
	return resolved, nil
}

// normalizeOpenAICompatibleBase adds the `/v1` segment to a base URL that is
// just a host (or the canonical `/api` root). This chat path appends
// `/chat/completions` directly, so a deployment that configured e.g.
// `OPENROUTER_API_HOST=https://openrouter.ai/api` (a shape the opencode runtime
// tolerates because it appends the version itself) produced an empty-body HTTP
// 404 for every legacy/attachment chat while opencode kept working. A path that
// already carries a version (or any other custom path) is left untouched.
func normalizeOpenAICompatibleBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return raw
	}
	switch strings.TrimRight(parsed.Path, "/") {
	case "", "/api":
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/v1"
		return parsed.String()
	}
	return raw
}

func buildConfirmableActionFromToolCall(toolCall map[string]interface{}) map[string]interface{} {
	confirmation, ok := toolCall["confirmation"].(map[string]interface{})
	if !ok {
		return nil
	}

	targetToolName, _ := confirmation["target_tool_name"].(string)
	if targetToolName == "" {
		targetToolName, _ = toolCall["name"].(string)
	}

	actionID, _ := toolCall["id"].(string)
	action := map[string]interface{}{
		"action_id":             actionID,
		"source_tool_name":      toolCall["name"],
		"target_tool_name":      targetToolName,
		"status":                "pending",
		"requires_confirmation": true,
		"created_at":            time.Now().UTC().Format(time.RFC3339),
	}

	if suggested, exists := confirmation["suggested_inputs"]; exists {
		action["input"] = suggested
	}
	if toolInput, exists := confirmation["tool_input"]; exists {
		action["input"] = toolInput
	}
	if continueAfterExecute, ok := confirmation["continue_after_execute"].(bool); ok {
		action["continue_after_execute"] = continueAfterExecute
	}
	if title, ok := confirmation["title"].(string); ok && title != "" {
		action["title"] = title
	}
	if description, ok := confirmation["description"].(string); ok && description != "" {
		action["description"] = description
	}
	if confirmLabel, ok := confirmation["confirm_label"].(string); ok && confirmLabel != "" {
		action["confirm_label"] = confirmLabel
	}
	if dangerLevel, ok := confirmation["danger_level"].(string); ok && dangerLevel != "" {
		action["danger_level"] = dangerLevel
	}
	// ci#1688: the paused call folds the unified confirmation contract into the
	// payload. Surface its reason and its separate-message opt-in on the action
	// so the widget can say *why* it asks, and a consumer that renders the
	// approval request as its own message can tell it was asked for. Both keys
	// are absent for a payload written before the contract existed, which keeps
	// the previous action shape byte-identical.
	if contract, ok := confirmation["confirmation_contract"].(map[string]interface{}); ok {
		if reason, ok := contract["reason"].(string); ok && strings.TrimSpace(reason) != "" {
			action["reason"] = strings.TrimSpace(reason)
		}
		if separate, ok := contract["separate_message"].(bool); ok && separate {
			action["separate_message"] = true
		}
	}
	// Admin password step-up requirement: the action payload requires the
	// execution endpoint to verify the current admin's password before the tool
	// runs. It carries only the flag and the optional prompt, never a secret.
	requiresAdminPassword := false
	if contract, ok := confirmation["confirmation_contract"].(map[string]interface{}); ok {
		if required, ok := contract["require_admin_password"].(bool); ok && required {
			requiresAdminPassword = true
		}
	}
	if required, ok := confirmation["requires_admin_password"].(bool); ok && required {
		requiresAdminPassword = true
	}
	if requiresAdminPassword {
		action["requires_admin_password"] = true
		prompt := ""
		if contract, ok := confirmation["confirmation_contract"].(map[string]interface{}); ok {
			if candidate, ok := contract["admin_password_prompt"].(string); ok && strings.TrimSpace(candidate) != "" {
				prompt = strings.TrimSpace(candidate)
			}
		}
		if candidate, ok := confirmation["admin_password_prompt"].(string); ok && strings.TrimSpace(candidate) != "" {
			prompt = strings.TrimSpace(candidate)
		}
		if prompt != "" {
			action["admin_password_prompt"] = prompt
		}
	}

	return action
}

func parseConfirmActionPayload(raw string) (map[string]interface{}, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, false
	}
	typeValue, _ := payload["type"].(string)
	if typeValue != "confirm-action" {
		return nil, false
	}
	return payload, true
}

// askPayloadType is the discriminator a tool result (or a promoted tool-call
// row) carries to be surfaced as an open question with selectable options. The
// related coder tools surface their questions through it; the frontend already
// understands it.
const askPayloadType = "open_question"

// parseAskPayload detects an open_question payload in a tool result. It returns
// false for any other tool result so unrelated tool outputs are left untouched.
func parseAskPayload(raw string) (map[string]interface{}, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, false
	}
	typeValue, _ := payload["type"].(string)
	if typeValue != askPayloadType {
		return nil, false
	}
	return payload, true
}

// toolAskPayload tries to surface an open question that a paused coder ask call
// (eg coder_ask in an interactive session) carries. The tool call pauses with a
// pending confirmation whose result is the generic confirm-action payload, so
// the question text and its selectable options would otherwise be lost: the
// ask tool only stores the question in its persisted tool input, and the
// earlier confirmaction backcompat path drops any options key the model sent
// with it. The answer is keyed by the raw argument name, which is what the ask
// tool re-emits as its resolved input.
//
// The payload carries the raw option values so the interactive frontend renders
// them verbatim as a selectable widget. The options arm below accepts both a
// []interface{} list (the shape tool inputs persist as) and a []string list (a
// caller that built the arguments from a typed struct); a typed []string list
// is converted to []interface{} so downstream JSON round-trips (map re-serialization
// in the interactive confirm path) never turn it into a []float64.
func toolAskPayload(toolCall map[string]interface{}) (map[string]interface{}, bool) {
	name, _ := toolCall["name"].(string)
	if strings.TrimSpace(name) != "coder_ask" {
		return nil, false
	}
	status, _ := toolCall["status"].(string)
	switch status {
	case ToolCallStatusFailed:
		return nil, false
	case ToolCallStatusPendingConfirmation, ToolCallStatusOngoing, ToolCallStatusSucceeded, "pending", "":
		// Promotable statuses: a pending/pending-confirmation call pauses the
		// turn waiting for the answer, an ongoing call is mid-flight, a
		// succeeded call carries the already-resolved arguments (the promoted
		// tool-call row keeps the raw coder_ask input), and a missing status is
		// treated as pending for robustness against varied persistence shapes.
		// Only an explicit failure must never surface an open question.
	default:
		return nil, false
	}

	var args map[string]interface{}
	switch raw := toolCall["arguments"].(type) {
	case string:
		if strings.TrimSpace(raw) == "" {
			return nil, false
		}
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			return nil, false
		}
	case map[string]interface{}:
		args = raw
	case nil:
		return nil, false
	default:
		return nil, false
	}

	// The canonical coder_ask schema (msgmate_coder tools.go coderAskInput)
	// nests the question under `questions[]`; the flat reads below must also
	// see a schema-compliant call, or the promoted widget drops the very
	// options ci#945 fixed carrying (and the sandbox suite's
	// "the coder_ask question did not carry the expected options" assertion
	// fails for compliant models). Lift the first question's fields onto the
	// flat keys; explicit flat keys win when both shapes are present.
	if questions, ok := args["questions"].([]interface{}); ok && len(questions) > 0 {
		if q, ok := questions[0].(map[string]interface{}); ok {
			merged := make(map[string]interface{}, len(args)+len(q))
			for k, v := range q {
				merged[k] = v
			}
			for k, v := range args {
				merged[k] = v
			}
			if question, ok := q["question"].(string); ok && merged["question"] == nil {
				merged["question"] = question
			}
			if header, ok := q["header"].(string); ok && merged["title"] == nil {
				merged["title"] = header
			}
			args = merged
		}
	}

	payload := map[string]interface{}{
		"type":       askPayloadType,
		"status":     "pending",
		"confirmed":  false,
		"prompt":     "",
		"default":    "",
		"options":    []interface{}{},
		"answer_key": "",
	}
	if question, ok := args["question"].(string); ok && strings.TrimSpace(question) != "" {
		payload["prompt"] = strings.TrimSpace(question)
	}
	if title, ok := args["title"].(string); ok && strings.TrimSpace(title) != "" {
		payload["title"] = strings.TrimSpace(title)
	}
	if description, ok := args["description"].(string); ok && strings.TrimSpace(description) != "" {
		payload["description"] = strings.TrimSpace(description)
	}
	if answerKey, ok := args["answer_key"].(string); ok && strings.TrimSpace(answerKey) != "" {
		payload["answer_key"] = strings.TrimSpace(answerKey)
	}
	if defaultAnswer, ok := args["default"].(string); ok && strings.TrimSpace(defaultAnswer) != "" {
		payload["default"] = strings.TrimSpace(defaultAnswer)
	}
	if options, ok := args["options"].([]interface{}); ok && len(options) > 0 {
		payload["options"] = options
	} else if options, ok := args["options"].([]string); ok && len(options) > 0 {
		// Normalize a typed []string list into []interface{} so the JSON
		// round-trip through a map never degrades it to []float64 (#945).
		asInterface := make([]interface{}, len(options))
		for i, option := range options {
			asInterface[i] = option
		}
		payload["options"] = asInterface
	}
	return payload, true
}

// buildAskActionFromToolCall builds the user-facing open_question action from a
// persisted tool-call row. The promote path keeps the raw coder_ask arguments
// on the row (ci#724 promotion), so the title, description and selectable
// options the model sent reach the chat UI unchanged.
func buildAskActionFromToolCall(toolCall map[string]interface{}) (map[string]interface{}, bool) {
	payload, ok := toolAskPayload(toolCall)
	if !ok {
		return nil, false
	}

	actionID, _ := toolCall["id"].(string)
	if actionID == "" {
		return nil, false
	}
	action := map[string]interface{}{
		"action_id":        actionID,
		"source_tool_name": toolCall["name"],
		"target_tool_name": toolCall["name"],
		"status":           "pending",
		"type":             askPayloadType,
		"created_at":       time.Now().UTC().Format(time.RFC3339),
	}
	for _, key := range []string{"title", "description", "prompt", "default", "options", "answer_key"} {
		if value, exists := payload[key]; exists {
			action[key] = value
		}
	}
	return action, true
}

// collectAskActions finds every pending coder ask call in the turn and promotes
// it into a structured open_question that the chat UI renders as a selectable
// options widget (ci#753).
func collectAskActions(toolCalls []interface{}) []interface{} {
	actions := make([]interface{}, 0)
	for _, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]interface{})
		if !ok {
			continue
		}
		action, promoted := buildAskActionFromToolCall(toolCall)
		if promoted {
			actions = append(actions, action)
		}
	}
	return actions
}

func collectConfirmableActions(toolCalls []interface{}) []interface{} {
	actions := make([]interface{}, 0)
	for _, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]interface{})
		if !ok {
			continue
		}
		action := buildConfirmableActionFromToolCall(toolCall)
		if action != nil {
			actions = append(actions, action)
		}
	}
	return actions
}

// collectTaskCompletion finds a successful ci#809 all_tasks_completed call and
// returns its summary/blocked flag. The turn reader promotes it into the
// machine-readable task_completed message metadata the auto-continue loop
// already consumes.
func collectTaskCompletion(toolCalls []interface{}) (completed bool, blocked bool, summary string) {
	for _, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := toolCall["name"].(string)
		if strings.TrimSpace(name) != "all_tasks_completed" {
			continue
		}
		if status, _ := toolCall["status"].(string); status == ToolCallStatusFailed {
			continue
		}
		var payload struct {
			Summary string `json:"summary"`
			Blocked bool   `json:"blocked"`
		}
		switch args := toolCall["arguments"].(type) {
		case string:
			_ = json.Unmarshal([]byte(args), &payload)
		case map[string]interface{}:
			encoded, err := json.Marshal(args)
			if err == nil {
				_ = json.Unmarshal(encoded, &payload)
			}
		}
		completed = true
		blocked = payload.Blocked
		summary = strings.TrimSpace(payload.Summary)
	}
	return completed, blocked, summary
}

// collectHumanRequest finds a successful private-coder needs_human call and
// returns its summary/details. The turn reader promotes it into the
// task_needs_human metadata flag so auto-continue stops with needs_human.
func collectHumanRequest(toolCalls []interface{}) (bool, string) {
	for _, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := toolCall["name"].(string)
		if strings.TrimSpace(name) != "needs_human" {
			continue
		}
		if status, _ := toolCall["status"].(string); status == ToolCallStatusFailed {
			continue
		}
		var payload struct {
			Summary string `json:"summary"`
			Details string `json:"details"`
			Reason  string `json:"reason"`
		}
		switch args := toolCall["arguments"].(type) {
		case string:
			_ = json.Unmarshal([]byte(args), &payload)
		case map[string]interface{}:
			encoded, err := json.Marshal(args)
			if err == nil {
				_ = json.Unmarshal(encoded, &payload)
			}
		}
		summary := strings.TrimSpace(payload.Summary)
		if summary == "" {
			summary = strings.TrimSpace(payload.Reason)
		}
		if details := strings.TrimSpace(payload.Details); details != "" {
			if summary != "" {
				summary += "\n" + details
			} else {
				summary = details
			}
		}
		return true, summary
	}
	return false, ""
}

// confirmableTurnPrompt builds the human-readable fallback text for a turn that
// paused on one or more confirmable actions. It is persisted instead of an
// empty assistant message so the turn does not render as a bare empty bubble
// for consumers that do not resolve the chat UI extension.
func confirmableTurnPrompt(actions []interface{}) string {
	names := make([]string, 0, len(actions))
	seen := map[string]struct{}{}
	for _, rawAction := range actions {
		action, ok := rawAction.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := action["target_tool_name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name, _ = action["source_tool_name"].(string)
			name = strings.TrimSpace(name)
		}
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, "`"+name+"`")
	}
	if len(names) == 0 {
		return "Waiting for your confirmation to continue."
	}
	return fmt.Sprintf("Waiting for your confirmation to run %s.", strings.Join(names, ", "))
}

// runtimeSelectorPayloadType is the discriminator a tool result carries to be
// surfaced as a runtime-selector widget. The git integration's
// git_propose_interaction_runtime tool emits exactly this shape; if another
// integration starts emitting it, the frontend already understands it.
const runtimeSelectorPayloadType = "runtime-selector"

// parseRuntimeSelectorPayload detects a runtime-selector proposal returned as a
// tool result. It returns false for any other payload so unrelated tool results
// are left untouched.
func parseRuntimeSelectorPayload(raw string) (map[string]interface{}, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, false
	}
	typeValue, _ := payload["type"].(string)
	if typeValue != runtimeSelectorPayloadType {
		return nil, false
	}
	if choices, ok := payload["choices"].([]interface{}); !ok || len(choices) == 0 {
		return nil, false
	}
	// Offer (and route to) the native msgmate-coder runtimes by default,
	// mapping any legacy opencode-era agent name onto its native replacement
	// (ci#617, ci#621).
	normalizeRuntimeSelectorPayloadChoices(payload)
	return payload, true
}

// collectRuntimeSelectors gathers the runtime-selector payloads attached to the
// finished tool calls so they can be persisted alongside the message meta. The
// frontend renders them as the runtime choice widget.
func collectRuntimeSelectors(toolCalls []interface{}) []interface{} {
	selectors := make([]interface{}, 0)
	for _, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]interface{})
		if !ok {
			continue
		}
		selector, ok := toolCall["runtime_selector"].(map[string]interface{})
		if !ok {
			continue
		}
		// A message can carry more than one selector; give each a stable id so
		// the frontend can target a specific one. The LLM tool-call id is unique
		// within the message and stable across partial/final deliveries.
		if id, _ := selector["id"].(string); strings.TrimSpace(id) == "" {
			if toolCallID, _ := toolCall["id"].(string); strings.TrimSpace(toolCallID) != "" {
				selector["id"] = toolCallID
			}
		}
		// ci#1135: allow_reset is opt-out. Only an explicit false is written
		// onto the selector; an absent field (and every payload emitted
		// before ci#1135) leaves the key out so the reset affordance stays on.
		if rawAllowReset, ok := selector["allow_reset"]; ok {
			if allowReset, isBool := rawAllowReset.(bool); isBool {
				if !allowReset {
					selector["allow_reset"] = false
				} else {
					delete(selector, "allow_reset")
				}
			} else {
				delete(selector, "allow_reset")
			}
		}
		selectors = append(selectors, selector)
	}
	return selectors
}

// trustedRuntimeSelfHost returns the base URL an in-process tool execution can
// use to call back into the backend API. It mirrors the confirmable-action
// executor's toolRuntimeSelfHost: the bot client normally carries the
// configured backend host, but a tool-backed bot reply must still be able to
// address the API when that host is unset, so fall back to the configured
// self host (HOST/PORT) instead of leaving api_host empty.
func trustedRuntimeSelfHost() string {
	host := strings.TrimSpace(os.Getenv("HOST"))
	if host == "" {
		host = "127.0.0.1"
	}
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "1984"
	}
	return fmt.Sprintf("http://%s:%s", host, port)
}

func trustedToolRuntime(aih *AIHandlerImpl, chatUUID string, senderUUID string) map[string]interface{} {
	runtime := map[string]interface{}{
		"chat_uuid":     strings.TrimSpace(chatUUID),
		"sender_uuid":   strings.TrimSpace(senderUUID),
		"bot_user_id":   aih.botContext.BotUser.ID,
		"bot_user_uuid": strings.TrimSpace(aih.botContext.BotUser.UUID),
	}
	// api_host is always populated so runtime-aware tools (eg the native
	// coder's hive-mind tools) never fail with "missing api_host/session_id in
	// tool init" even when the bot client has no host configured.
	runtime["api_host"] = trustedRuntimeSelfHost()
	if aih.botContext != nil && aih.botContext.Client != nil {
		if host := strings.TrimSpace(aih.botContext.Client.GetHost()); host != "" {
			runtime["api_host"] = host
		}
		runtime["session_id"] = strings.TrimSpace(aih.botContext.Client.GetSessionId())
	}
	return runtime
}

func mergeToolInitWithTrustedRuntime(initData interface{}, runtime map[string]interface{}) map[string]interface{} {
	base := map[string]interface{}{}
	if typed, ok := initData.(map[string]interface{}); ok {
		for k, v := range typed {
			base[k] = v
		}
	}
	if _, has := base["api_host"]; !has {
		if apiHost, ok := runtime["api_host"].(string); ok && strings.TrimSpace(apiHost) != "" {
			base["api_host"] = strings.TrimSpace(apiHost)
		}
	}
	if sessionID, ok := runtime["session_id"].(string); ok && strings.TrimSpace(sessionID) != "" {
		base["session_id"] = sessionID
	}
	base["_runtime"] = runtime
	return base
}

// AIHandlerImpl implements the AIHandler interface
type AIHandlerImpl struct {
	botContext *BotContext
}

// NewAIHandler creates a new AI handler
func NewAIHandler(botContext *BotContext) *AIHandlerImpl {
	return &AIHandlerImpl{
		botContext: botContext,
	}
}

// GenerateResponse generates an AI response for a message
func (aih *AIHandlerImpl) GenerateResponse(ctx context.Context, message wsapi.NewMessage) error {
	startTime := time.Now()
	var thinkingTime time.Duration
	var thinkingStart time.Time

	// 1 - first check if its a command or a plain text message
	if strings.HasPrefix(message.Content.Text, "/") {
		command := strings.Replace(message.Content.Text, "/", "", 1)
		return aih.ProcessCommand(ctx, command, message)
	}

	// Make the generation cancellable independently of the asynq task: the
	// chat interrupt endpoint can then abort an in-flight provider request and
	// tool loop through the chat-scoped registry (a stop must not depend on the
	// queue cancellation, which the parked-confirmation path already completed).
	generationCtx, cancelGeneration := context.WithCancel(ctx)
	defer cancelGeneration()
	releaseGeneration := TrackActiveChatGeneration(message.Content.ChatUUID, cancelGeneration)
	defer releaseGeneration()
	// A supersession marker that this turn did not consume (it completed
	// normally) must not linger and suppress a genuinely later user stop.
	defer chatstate.ClearChatSuperseded(message.Content.ChatUUID)
	ctx = generationCtx

	// Load the chat and its current configuration
	err, chat := aih.botContext.Client.GetChat(message.Content.ChatUUID)
	if err != nil {
		return err
	}

	// Extract configuration
	configMap := make(map[string]interface{})
	if chat.Config != nil {
		if m, ok := chat.Config.(map[string]interface{}); ok {
			configMap = m
		}
	}

	endpoint := mapGetOrDefault[string](configMap, "endpoint", "")
	backend := mapGetOrDefault[string](configMap, "backend", "deepinfra")
	model := mapGetOrDefault[string](configMap, "model", "meta-llama-3.1-8b-instruct")
	reasoning := mapGetOrDefault[bool](configMap, "reasoning", false)
	context := mapInt64OrDefault(configMap, "context", 10)
	toolCallMaxTotal := mapInt64OrDefault(configMap, "tool_call_max_total", int64(DefaultToolCallMaxTotal))
	toolCallMaxFailed := mapInt64OrDefault(configMap, "tool_call_max_failed", int64(DefaultToolCallMaxFailed))
	tools := mapGetOrDefault[[]string](configMap, "tools", []string{})
	toolInit := mapGetOrDefault[map[string]interface{}](configMap, "tool_init", map[string]interface{}{})
	dynamicTools := mapGetOrDefault[map[string]interface{}](configMap, "dynamic_tools", map[string]interface{}{})
	mcpTools := mapGetOrDefault[map[string]interface{}](configMap, "mcp_tools", map[string]interface{}{})
	systemPrompt := mapGetOrDefault[string](configMap, "system_prompt", "You are a helpful assistant.")
	// An integration-owned agent turn (HostVersion 5 Agent runtime) supplies its
	// own system prompt and tool set; the core keeps ownership of the loop.
	agentSpec, hasAgentSpec := agentTurnSpecFromContext(ctx)
	if hasAgentSpec && strings.TrimSpace(agentSpec.SystemPrompt) != "" {
		// The integration owns the coder system prompt (workspace-root and
		// typed-first guidance) and supplies it through the Agent spec.
		systemPrompt = agentSpec.SystemPrompt
	}
	// Enforce the typed-first / minimal-shell / no-secret policy on every agent
	// turn, even when a bot config or integration prompt omits it (ci#1953).
	systemPrompt = AppendTypedFirstShellPolicy(systemPrompt)
	if hasAgentSpec && len(agentSpec.Tools) > 0 {
		tools = append([]string(nil), agentSpec.Tools...)
	}
	// context_summary is a compacted summary of earlier turns persisted by the
	// native coder agent (msgmate_coder/coder_compact, ci#394). It is injected
	// as a leading system message so the dropped history survives in context.
	contextSummary := mapGetOrDefault[string](configMap, "context_summary", "")
	tags := mapGetOrDefault[[]string](configMap, "tags", []string{})
	if hasAgentSpec {
		toolInit = mergeAgentToolInit(ctx, toolInit, agentSpec, tags, configMap)
	}
	samplingParams := samplingParamsFromConfig(configMap)
	providerRetryOptions := providerRetryOptionsFromConfig(configMap)
	trackUsage := mapGetOrDefault[bool](configMap, "track_usage", false)
	if providerRetryOptions.Enabled {
		providerRetryOptions.OnRetryAttempt = aih.makeProviderRetryReporter(message.Content.ChatUUID)
	}

	if toolCallMaxTotal < 1 {
		toolCallMaxTotal = int64(DefaultToolCallMaxTotal)
	}
	if toolCallMaxFailed < 1 {
		toolCallMaxFailed = int64(DefaultToolCallMaxFailed)
	}

	// ci#709: resolve the per-chat tool-call budget (the chat snapshot, the
	// chat's own config, the bot runtime's *current* config and the default) so
	// raising the caps on a bot takes effect on chats that already exist, and
	// hand it to the tool loop together with an outcome recorder that reports
	// how the turn ended and the consumed/remaining counters as structured
	// state.
	turnBudget := ResolveTurnToolCallBudget(aih.botContext.BotUser.ID, configMap)
	toolCallMaxTotal = int64(turnBudget.MaxTotal)
	toolCallMaxFailed = int64(turnBudget.MaxFailed)
	turnOutcome := &TurnOutcome{Reason: TurnEndedCompleted, Budget: turnBudget}

	// ci#680: the context budget of this turn (the character budget of the
	// outgoing conversation plus the per-tool output budgets), resolved from the
	// chat config and the deployment env. It is what keeps a turn with several
	// large tool outputs under the provider window instead of failing with
	// "exceeded maximum context".
	contextBudget := ResolveContextBudget(configMap)
	// ci#1065: how many turns of this interaction already ended without a final
	// summary in a row. The tool loop uses it to stop nudging a model that keeps
	// going empty, and reports the updated value back through the turn outcome.
	emptyFinalStreak := int(mapInt64OrDefault(configMap, emptyFinalStreakConfigKey, 0))

	// ci#1760: run the config-declared interaction_start pipeline once per chat,
	// before the model is invoked, so an agent starts with a prepared sandbox
	// and a checked-out repository. Its tool calls/results are persisted as
	// context-excluded audit rows and never reach the provider transcript.
	if err := aih.runConfiguredInteractionStart(ctx, message, configMap, toolInit, hasAgentSpec); err != nil {
		return err
	}

	endpoint, err = resolveChatProviderEndpoint(backend, endpoint)
	if err != nil {
		return err
	}

	// Provider admission (ci#620). The effective cap is resolved from the
	// deployment env, the agent's shared config and the pooled sandbox bound, and
	// logged with its source so the value that actually took effect is visible.
	// It used to be pinned at the literal default of 3 because the shared-config
	// default merge wrote that default into every agent config and the env lever
	// was only read when the key was absent.
	providerAPIKey := aih.botContext.Client.GetApiKey(backend)
	// ci#1288: when the deployment's primary provider key has exhausted its
	// spend limit (OpenRouter 403 `key_limit`), a `key_limit` failure has marked
	// it out of budget and a documented fallback provider key is configured
	// (`OPENROUTER_FALLBACK_API_KEY` -> provider `openrouter_fallback`), the turn
	// is routed to that fallback instead of failing on the same exhausted key.
	// The primary backend name is kept for wire-format decisions, because the
	// fallback is normally a second key for the same provider host.
	providerRoute := providerfallback.Default().Select(
		backend, endpoint, providerAPIKey, aih.botContext.Client.GetApiKey,
	)
	if providerRoute.Switched {
		logging.Infof("[provider_fallback] chat=%s primary=%s out of budget since %s, routing turn to fallback provider=%s (ci#1288)",
			message.Content.ChatUUID, backend,
			providerRoute.Since.UTC().Format(time.RFC3339), providerRoute.Backend)
		endpoint = providerRoute.Endpoint
		providerAPIKey = providerRoute.APIKey
	}
	providerAdmission := ResolveProviderAdmissionConfig(configMap)
	providerAdmissionKey := ProviderAdmissionKeyFor(backend, endpoint, providerAPIKey)
	logging.Debugf("[provider_admission] chat=%s resolved %s for key=%s (ci#620)",
		message.Content.ChatUUID, providerAdmission, providerAdmissionKey)

	// Check for skip-core tag
	if aih.hasSkipCoreTag(tags) {
		logging.Debugf("Chat %s has skip-core tag, executing tools only", message.Content.ChatUUID)
		return aih.executeToolsOnly(ctx, message, tools, toolInit, dynamicTools, mcpTools)
	}

	// Load the past messages
	paginatedMessages, err := aih.loadContextMessages(message.Content.ChatUUID, context)
	if err != nil {
		return err
	}

	// Build OpenAI messages
	openAiMessages := aih.buildOpenAIMessages(paginatedMessages, message, systemPrompt, backend)
	openAiMessages = injectContextSummary(openAiMessages, contextSummary)

	// Setup tools
	toolsData, toolMap, interactionStartTools, interactionCompleteTools := aih.setupTools(message, tools, toolInit, dynamicTools, mcpTools)

	// Add run_callback_function to tools
	tools = append(tools, "run_callback_function")

	// Log the extracted interaction tools for debugging
	if len(interactionStartTools) > 0 {
		logging.Infof("Found interaction_start tools: %v", interactionStartTools)
	}
	if len(interactionCompleteTools) > 0 {
		logging.Debugf("Found interaction_complete tools: %v", interactionCompleteTools)
	}

	// A turn triggered by a confirmable-action execution is a "post-confirmation
	// continuation". The triggering message is an event row carrying
	// event_type=confirmable_action_execute.
	postConfirmationContinuation := false
	if message.Content.MetaData != nil {
		if eventType, ok := (*message.Content.MetaData)["event_type"].(string); ok && eventType == "confirmable_action_execute" {
			postConfirmationContinuation = true
		}
	}

	// ci#703: resolve the infrastructure-retry policy of this turn (attempts and
	// both backoff curves) from the deployment env and this agent's config and
	// carry it on the generation context, so the tool loop of the turn retries
	// with the agent's own policy instead of a process-wide default.
	ctx = withToolFailureRetryOptions(ctx, toolFailureRetryOptionsFromConfig(configMap))

	// Stream chat completion
	chunks, usage, toolCalls, errs := streamChatCompletion(
		ctx,
		endpoint,
		model,
		backend,
		int(toolCallMaxTotal),
		int(toolCallMaxFailed),
		openAiMessages,
		toolsData,
		toolMap,
		providerAPIKey,
		interactionStartTools,
		interactionCompleteTools,
		GetGlobalMsgmateHandler(),
		samplingParams,
		providerRetryOptions,
		providerRequestMeta{
			ChatUUID:                     message.Content.ChatUUID,
			TrackUsage:                   trackUsage,
			PostConfirmationContinuation: postConfirmationContinuation,
			ProviderAdmission:            providerAdmission,
			ProviderAdmissionKey:         providerAdmissionKey,
			Budget:                       &turnBudget,
			Outcome:                      turnOutcome,
			Context:                      contextBudget,
			EmptyFinalStreak:             emptyFinalStreak,
		},
	)

	// Process the streaming response
	return aih.processStreamingResponse(ctx, message, chunks, usage, toolCalls, errs, startTime, thinkingTime, thinkingStart, reasoning, model, backend, providerRoute, turnOutcome)
}

// ProcessCommand processes bot commands (like /pong, /loop)
func (aih *AIHandlerImpl) ProcessCommand(ctx context.Context, command string, message wsapi.NewMessage) error {
	if strings.HasPrefix(command, "pong") {
		aih.botContext.Client.SendChatMessage(message.Content.ChatUUID, client.SendMessage{
			Text: fmt.Sprintf("PONG '%s' ", command),
		})
		return nil
	} else if strings.HasPrefix(command, "loop") {
		var timeSlept float32 = 0.0
		for {
			aih.botContext.Client.SendChatMessage(message.Content.ChatUUID, client.SendMessage{
				Text: fmt.Sprintf("LOOP '%f' ", timeSlept),
			})
			time.Sleep(1 * time.Second)
			timeSlept += 1
			if timeSlept > 10 {
				break
			}
		}
		return nil
	}
	return fmt.Errorf("unknown command '%s'", command)
}

// isNonConversationalMessage reports whether a chat row is bookkeeping that
// buildOpenAIMessages drops before sending history to the model (eg the event
// rows a confirmable-action approval creates). Such rows must not count against
// the context window.
func isNonConversationalMessage(msg client.ListedMessage) bool {
	if isContextExcludedMessage(msg) {
		// ci#1760: interaction_start startup rows are shown in the chat UI but
		// are not part of the model context.
		return true
	}
	if msg.DataType == "event" {
		return true
	}
	if msg.MetaData != nil {
		if eventType, ok := (*msg.MetaData)["event_type"].(string); ok && eventType == "confirmable_action_execute" {
			return true
		}
	}
	return false
}

// confirmationPauseMetadataKey marks a chat message that exists only because the
// turn paused on a tool confirmation (ci#1116). Its text is a synthesized
// "Waiting for your confirmation to run `x`." prompt written for consumers that
// do not render the confirm widget - the model never generated it, so it must
// never be replayed into the model context as an assistant turn.
const confirmationPauseMetadataKey = "confirmation_pause"

// confirmationPausePromptMetadataKey carries the human-readable "waiting for
// your confirmation" prompt as display-only metadata (ci#1116). It used to be
// written into the assistant message body, which made the model's own next
// context say that it was waiting and split the transcript at the
// confirmation boundary.
const confirmationPausePromptMetadataKey = "confirmation_pause_prompt"

// confirmationSeparateMessageMetadataKey marks a pause row whose tool opted into
// rendering the approval request as its own message (ci#1688). The uniform
// default is the opposite: the request travels inside the confirm-action payload
// and the confirm widget renders it. This flag is a signal for consumers, not a
// second chat message written by the core - the confirm/reject lifecycle rows
// exist either way, and the chat UI's `inlineConfirmableActions` extension
// capability decides whether they are drawn.
const confirmationSeparateMessageMetadataKey = "confirmation_separate_message"

// confirmableActionsRequestSeparateMessage reports whether any pending action
// asked for its approval request to be rendered as its own message (ci#1688).
func confirmableActionsRequestSeparateMessage(actions []interface{}) bool {
	for _, rawAction := range actions {
		action, ok := rawAction.(map[string]interface{})
		if !ok {
			continue
		}
		if separate, ok := action["separate_message"].(bool); ok && separate {
			return true
		}
	}
	return false
}

// isConfirmationPauseMessage reports whether a stored message row is a
// confirmation pause marker. Such a row still carries the paused tool calls and
// their results (they are the model's own trajectory and must be replayed), but
// its display text is not model output and is dropped from the context.
func isConfirmationPauseMessage(meta *map[string]interface{}) bool {
	if meta == nil || *meta == nil {
		return false
	}
	paused, _ := (*meta)[confirmationPauseMetadataKey].(bool)
	return paused
}

// appendStoredAssistantText appends a bot row's own text as an assistant turn,
// except for a confirmation pause marker (ci#1116). Keeping that synthesized
// prompt out of the context keeps the prompt prefix stable across the
// confirmation round-trip, so the provider's prompt cache still hits after the
// user approves and the tool result is filled in.
func appendStoredAssistantText(openAiMessages []map[string]interface{}, row client.ListedMessage) []map[string]interface{} {
	if strings.TrimSpace(row.Text) == "" {
		return openAiMessages
	}
	if isConfirmationPauseMessage(row.MetaData) {
		return openAiMessages
	}
	return append(openAiMessages, map[string]interface{}{"role": "assistant", "content": row.Text})
}

// countConversationalMessages returns how many rows are real conversation turns.
func countConversationalMessages(rows []client.ListedMessage) int {
	count := 0
	for _, row := range rows {
		if !isNonConversationalMessage(row) {
			count++
		}
	}
	return count
}

// trimMessagesToContextWindow keeps the newest rows up to and including the
// `limit`-th conversational (non-event) message so event rows never consume the
// context budget. `rows` must be newest-first, matching the paginated message
// API ordering.
func trimMessagesToContextWindow(rows []client.ListedMessage, limit int) []client.ListedMessage {
	if limit < 1 {
		limit = 1
	}
	seen := 0
	for i, row := range rows {
		if isNonConversationalMessage(row) {
			continue
		}
		seen++
		if seen >= limit {
			return rows[:i+1]
		}
	}
	return rows
}

// loadContextMessages fetches the recent history fed to the model. The message
// API paginates raw rows, so a chat with many event messages (eg a multi-step
// confirmable-action flow) can exhaust a plain `limit` window with
// non-conversational rows and push the user's original task out of context,
// leaving the model to answer without it. We page backwards until we have
// `context` conversational messages (or the chat is exhausted), then trim to the
// same budget.
func (aih *AIHandlerImpl) loadContextMessages(chatUUID string, context int64) (*client.PaginatedMessages, error) {
	if context < 1 {
		context = 1
	}
	const maxContextPages = 8

	var (
		rows    []client.ListedMessage
		last    client.PaginatedMessages
		fetched bool
	)
	for page := int64(1); page <= maxContextPages; page++ {
		err, pageData := aih.getContextMessages(chatUUID, page, context)
		if err != nil {
			if !fetched {
				return nil, err
			}
			break
		}
		fetched = true
		last = pageData
		rows = append(rows, pageData.Rows...)

		if len(pageData.Rows) == 0 ||
			int(page) >= pageData.TotalPages ||
			countConversationalMessages(rows) >= int(context) {
			break
		}
	}

	last.Rows = trimMessagesToContextWindow(rows, int(context))
	return &last, nil
}

// getContextMessages loads one page of chat history for the model transcript
// with the full tool-call arguments/results hydrated. The regular transcript
// list returns compact tool-call summaries (arguments/results live in
// message_tool_call_details, ci#1283); replaying a summary as an assistant
// tool_call sends `arguments: "null"` and providers reject the request with
// HTTP 400. Falls back to the generated client if a raw request cannot be
// issued (for example in tests without a session).
func (aih *AIHandlerImpl) getContextMessages(chatUUID string, page, limit int64) (error, client.PaginatedMessages) {
	if aih != nil && aih.botContext != nil && aih.botContext.Client != nil {
		host := strings.TrimSpace(aih.botContext.Client.GetHost())
		sessionID := strings.TrimSpace(aih.botContext.Client.GetSessionId())
		if host != "" && sessionID != "" {
			endpoint := strings.TrimRight(host, "/") + "/api/v1/chats/" + url.PathEscape(chatUUID) +
				"/messages/list?hydrate_tool_calls=true&page=" + strconv.FormatInt(page, 10) +
				"&limit=" + strconv.FormatInt(limit, 10)
			req, err := http.NewRequest(http.MethodGet, endpoint, nil)
			if err == nil {
				req.Header.Set("Origin", host)
				req.Header.Set("Cookie", "session_id="+sessionID)
				resp, reqErr := (&http.Client{Timeout: 60 * time.Second}).Do(req)
				if reqErr == nil {
					defer resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						var out client.PaginatedMessages
						if decodeErr := json.NewDecoder(resp.Body).Decode(&out); decodeErr == nil {
							return nil, out
						}
					}
				}
			}
		}
		return aih.botContext.Client.GetMessages(chatUUID, page, limit)
	}
	return fmt.Errorf("bot context client unavailable"), client.PaginatedMessages{}
}

// toolCallTranscriptArguments returns a valid JSON-object arguments string for
// a provider-bound assistant tool_call. Stored transcript rows can be compact
// tool-call summaries without arguments (ci#1283), and malformed values may be
// null/array/scalar; forwarding any of those makes OpenRouter-compatible
// providers reject the whole request (HTTP 400: function.arguments must be a
// valid JSON object string).
func toolCallTranscriptArguments(raw interface{}) string {
	if raw == nil {
		return "{}"
	}
	encoded := ""
	switch typed := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return "{}"
		}
		if trimmed[0] == '{' && json.Valid([]byte(trimmed)) {
			return trimmed
		}
		encoded = typed
	default:
		bytes, err := json.Marshal(typed)
		if err == nil {
			trimmed := strings.TrimSpace(string(bytes))
			if trimmed != "" && trimmed[0] == '{' && json.Valid([]byte(trimmed)) {
				return trimmed
			}
			encoded = string(bytes)
		}
	}
	wrapped, err := json.Marshal(map[string]interface{}{"_malformed_arguments": encoded})
	if err != nil {
		return "{}"
	}
	return string(wrapped)
}

// buildOpenAIMessages builds the OpenAI messages array from chat history
func (aih *AIHandlerImpl) buildOpenAIMessages(paginatedMessages *client.PaginatedMessages, message wsapi.NewMessage, systemPrompt, backend string) []map[string]interface{} {
	openAiMessages := []map[string]interface{}{}
	currentMessageIncluded := false

	// A non-conversational lifecycle event (for example a confirmable-action
	// execution) is not a user turn. Its display text must not be injected as a
	// synthetic user message after the tool result, otherwise a mock/replay
	// provider that looks for the tool result before the next user turn re-issues
	// the confirmed tool call and loops. Detect it here so the current-message
	// append below can be skipped.
	triggerNonConversational := false
	if message.Content.DataType == "event" {
		triggerNonConversational = true
	}
	if message.Content.MetaData != nil {
		if eventType, ok := (*message.Content.MetaData)["event_type"].(string); ok &&
			eventType == "confirmable_action_execute" {
			triggerNonConversational = true
		}
	}

	// Add system prompt
	openAiMessages = append(openAiMessages, map[string]interface{}{"role": "system", "content": systemPrompt})

	// Process historical messages
	for i := len(paginatedMessages.Rows) - 1; i >= 0; i-- {
		msg := paginatedMessages.Rows[i]

		// ci#1760: a context-excluded row (the interaction_start startup tool
		// calls and their results) never reaches the model transcript.
		if isContextExcludedMessage(msg) {
			continue
		}

		if msg.DataType == "event" {
			continue
		}
		if msg.MetaData != nil {
			if eventType, ok := (*msg.MetaData)["event_type"].(string); ok && eventType == "confirmable_action_execute" {
				continue
			}
		}

		// Check if message has attachments
		var attachments []interface{}
		if msg.MetaData != nil {
			if attData, ok := (*msg.MetaData)["attachments"]; ok {
				if attList, ok := attData.([]interface{}); ok {
					attachments = attList
				}
			}
		}

		if msg.SenderUUID == aih.botContext.Client.User.UUID {
			if msg.ToolCalls != nil && len(*msg.ToolCalls) > 0 {
				toolCallsPayload := make([]map[string]interface{}, 0, len(*msg.ToolCalls))
				for _, rawToolCall := range *msg.ToolCalls {
					toolCallMap, ok := rawToolCall.(map[string]interface{})
					if !ok {
						continue
					}
					toolCallID, _ := toolCallMap["id"].(string)
					toolName, _ := toolCallMap["name"].(string)
					if toolCallID == "" || toolName == "" {
						continue
					}

					argumentsText := toolCallTranscriptArguments(toolCallMap["arguments"])

					toolCallsPayload = append(toolCallsPayload, map[string]interface{}{
						"type": "function",
						"id":   toolCallID,
						"function": map[string]interface{}{
							"name":      toolName,
							"arguments": argumentsText,
						},
					})
				}

				if len(toolCallsPayload) > 0 {
					openAiMessages = append(openAiMessages, map[string]interface{}{
						"role":       "assistant",
						"content":    "",
						"tool_calls": toolCallsPayload,
					})

					for _, rawToolCall := range *msg.ToolCalls {
						toolCallMap, ok := rawToolCall.(map[string]interface{})
						if !ok {
							continue
						}
						toolCallID, _ := toolCallMap["id"].(string)
						if toolCallID == "" {
							continue
						}
						toolCallName, _ := toolCallMap["name"].(string)
						if toolCallName == "" {
							toolCallName, _ = toolCallMap["tool_name"].(string)
						}

						resultText := ""
						switch typedResult := toolCallMap["result"].(type) {
						case string:
							resultText = typedResult
						default:
							if encodedResult, err := json.Marshal(typedResult); err == nil {
								resultText = string(encodedResult)
							}
						}

						if strings.TrimSpace(resultText) == "" {
							continue
						}

						// ci#1116: a call that is still waiting for the user's
						// confirmation stores the confirm-action payload as its
						// result. Replay the pending-confirmation guidance
						// instead, so a later turn knows a human is in the loop
						// instead of re-issuing the same call (which paused
						// again and queued yet another continuation).
						resultText = confirmationResultForModel(toolCallName, resultText)

						// Replay an inline-image tool result as multimodal
						// content parts (short summary + image_url) so the
						// model sees the image instead of a truncated data URL.
						var modelContent interface{}
						if _, hasImage := ExtractToolResultImage(resultText); hasImage {
							modelContent, _ = InlineImageToolResultContent(resultText, ResolveToolResultImageMaxBytes(nil))
						} else {
							// ci#630: cap a stored result on the way back into the
							// context. Rows written before the persistence cap existed
							// (or by an older backend) can still carry megabytes, and
							// every follow-up turn used to replay them verbatim.
							resultText = truncatePersistedToolResult(resultText)
							modelContent = resultText
						}

						openAiMessages = append(openAiMessages, map[string]interface{}{
							"role":         "tool",
							"tool_call_id": toolCallID,
							"content":      modelContent,
						})
					}
				}
			}

			// ci#1116: a confirmation pause row keeps its tool calls/results
			// (replayed above) but its synthesized "Waiting for your
			// confirmation ..." text is not model output and must not be
			// replayed as an assistant turn.
			openAiMessages = appendStoredAssistantText(openAiMessages, msg)
		} else {
			// Handle user messages with potential attachments
			contentArray := aih.processMessageAttachments(msg.Text, attachments, backend)
			openAiMessages = append(openAiMessages, map[string]interface{}{
				"role":    "user",
				"content": contentArray,
			})
		}
		if msg.Text == message.Content.Text {
			currentMessageIncluded = true
		}
	}

	// Add current message if not already included
	if !currentMessageIncluded && !triggerNonConversational {
		var attachments []interface{}
		if message.Content.Attachments != nil {
			// Convert FileAttachment slice to interface{} slice
			for _, att := range *message.Content.Attachments {
				attachments = append(attachments, map[string]interface{}{
					"file_id":   att.FileID,
					"mime_type": att.MimeType,
				})
			}
		}
		if strings.TrimSpace(message.Content.Text) != "" || len(attachments) > 0 {
			contentArray := aih.processCurrentMessageAttachments(message.Content.Text, attachments, backend)
			openAiMessages = append(openAiMessages, map[string]interface{}{
				"role":    "user",
				"content": contentArray,
			})
		}
	}

	// ci#1510: keep the acceptance requirements of the original task in front of
	// the model even after that turn has aged out of the window or been replaced
	// by a compaction summary.
	return appendTaskDirectiveReminder(openAiMessages)
}

// injectContextSummary inserts a compacted session summary as a leading system
// message, immediately after the primary system prompt, so earlier turns that
// have aged out of the context window survive in the model context. It is a
// no-op when summary is empty.
func injectContextSummary(messages []map[string]interface{}, summary string) []map[string]interface{} {
	// ci#793: a persisted compaction summary must not reach the model as a
	// durable "the reads were evicted, re-read them" directive - that is what
	// turned each turn into the same git show/git grep re-fetch loop. The
	// summary is stabilized (findings kept verbatim, volatile directives
	// stripped, an explicit no-re-fetch rule appended) before injection.
	summary, _ = SanitizeCompactionSummary(summary)
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return messages
	}
	entry := map[string]interface{}{
		"role":    "system",
		"content": "Session summary (compacted context from earlier turns):\n" + summary,
	}
	if len(messages) == 0 {
		return []map[string]interface{}{entry}
	}
	if role, _ := messages[0]["role"].(string); role == "system" {
		out := make([]map[string]interface{}, 0, len(messages)+1)
		out = append(out, messages[0], entry)
		out = append(out, messages[1:]...)
		return out
	}
	return append([]map[string]interface{}{entry}, messages...)
}

// processMessageAttachments processes attachments for historical messages
func (aih *AIHandlerImpl) processMessageAttachments(text string, attachments []interface{}, backend string) interface{} {
	if len(attachments) > 0 {
		// Create content array with text and file references
		contentArray := []map[string]interface{}{}

		// Add text content if it exists
		if text != "" {
			contentArray = append(contentArray, map[string]interface{}{
				"type": "text",
				"text": text,
			})
		}

		// Process file attachments
		fileHandler := NewFileHandler(aih.botContext)
		processedAttachments, err := fileHandler.ProcessAttachments(attachments, backend)
		if err != nil {
			logging.Errorf("Error processing attachments: %v", err)
		} else {
			contentArray = append(contentArray, processedAttachments...)
		}

		return contentArray
	} else {
		return text
	}
}

// processCurrentMessageAttachments processes attachments for the current message
func (aih *AIHandlerImpl) processCurrentMessageAttachments(text string, attachments []interface{}, backend string) interface{} {
	if len(attachments) > 0 {
		// Create content array with text and file references
		contentArray := []map[string]interface{}{}

		// Add text content if it exists
		if text != "" {
			contentArray = append(contentArray, map[string]interface{}{
				"type": "text",
				"text": text,
			})
		}

		// Process file attachments
		fileHandler := NewFileHandler(aih.botContext)
		processedAttachments, err := fileHandler.ProcessAttachments(attachments, backend)
		if err != nil {
			logging.Errorf("Error processing attachments: %v", err)
		} else {
			contentArray = append(contentArray, processedAttachments...)
		}

		return contentArray
	} else {
		return text
	}
}

// setupTools sets up the tools for the AI response
func (aih *AIHandlerImpl) setupTools(message wsapi.NewMessage, tools []string, toolInit map[string]interface{}, dynamicTools map[string]interface{}, mcpTools map[string]interface{}) ([]interface{}, map[string]Tool, []string, []string) {
	var toolsData []interface{}
	toolMap := map[string]Tool{}
	var interactionStartTools []string
	var interactionCompleteTools []string

	EnsureExternalToolsRegistered()

	if len(tools) > 0 {
		trustedRuntime := trustedToolRuntime(aih, message.Content.ChatUUID, message.Content.SenderUUID)
		// Debug: Print all available tools in AllTools
		logging.Debugf("=== DEBUG: Available tools in AllTools ===")
		for i, tool := range AllTools {
			logging.Debugf("AllTools[%d]: %s (RequiresInit: %v)", i, tool.GetToolName(), tool.GetRequiresInit())
		}
		logging.Debugf("=== END DEBUG ===")

		for _, toolName := range tools {
			trustedRuntime = trustedToolRuntime(aih, message.Content.ChatUUID, message.Content.SenderUUID)
			actualToolName := toolName
			if strings.HasPrefix(toolName, "interaction_start:") {
				interactionStartTools = append(interactionStartTools, toolName)
				parts := strings.SplitN(toolName, ":", 2)
				if len(parts) == 2 {
					actualToolName = parts[1]
				}
			} else if strings.HasPrefix(toolName, "interaction_complete:") {
				interactionCompleteTools = append(interactionCompleteTools, toolName)
				parts := strings.SplitN(toolName, ":", 2)
				if len(parts) == 2 {
					actualToolName = parts[1]
				}
			}
			logging.Debugf("====> Processing tool registration for %s, with actual tool name %s", toolName, actualToolName)

			// Always instantiate a fresh tool per interaction. Mutating entries from AllTools
			// would share tool_init (e.g. task_pk) across concurrent interactions.
			tool, toolFound := NewToolByName(actualToolName)
			if actualToolName == "run_callback_function" {
				tool = NewRunCallbackFunctionTool()
				toolFound = true
			}
			if !toolFound || tool == nil {
				dynamicTool, dynamicFound, dynamicErr := NewDynamicRESTToolFromSnapshot(actualToolName, dynamicTools)
				if dynamicErr != nil {
					logging.Errorf("====> WARNING: Dynamic tool %s failed to load: %v", actualToolName, dynamicErr)
					continue
				}
				if dynamicFound && dynamicTool != nil {
					tool = dynamicTool
				} else {
					mcpTool, mcpFound, mcpErr := NewMCPToolFromSnapshot(actualToolName, mcpTools)
					if mcpErr != nil {
						logging.Errorf("====> WARNING: MCP tool %s failed to load: %v", actualToolName, mcpErr)
						continue
					}
					if !mcpFound || mcpTool == nil {
						logging.Errorf("====> WARNING: Tool %s NOT FOUND!", actualToolName)
						continue
					}
					tool = mcpTool
				}
			}
			logging.Debugf("====> Registered tool instance %s (RequiresInit: %v)", actualToolName, tool.GetRequiresInit())
			toolsData = append(toolsData, tool.ConstructTool())
			toolMap[toolName] = tool
			toolMap[tool.GetToolFunctionName()] = tool
			// Inject the trusted runtime into every tool the loop runs, not
			// only those that declare RequiresInit. Tool-backed bots (eg the
			// native coder) expose integration tools such as the hive-mind
			// lookup/observe/state/influence tools that forward their call to
			// the backend API and read api_host/session_id from init, but may
			// not ship an init schema. An explicit tool_init entry still wins
			// for api_host; the trusted session_id and _runtime are always
			// attached so runtime-aware tools never start with an empty scope.
			initData, ok := toolInit[toolName]
			if !ok {
				initData, ok = toolInit[actualToolName]
			}
			if ok {
				logging.Debugf("Setting init data for tool %s (toolName: %s)", tool.GetToolName(), toolName)
				tool.SetInitData(mergeToolInitWithTrustedRuntime(initData, trustedRuntime))
			} else {
				tool.SetInitData(mergeToolInitWithTrustedRuntime(map[string]interface{}{}, trustedRuntime))
			}
		}
	}

	return toolsData, toolMap, interactionStartTools, interactionCompleteTools
}

// processStreamingResponse processes the streaming response from the AI
func (aih *AIHandlerImpl) processStreamingResponse(ctx context.Context, message wsapi.NewMessage, chunks <-chan string, usage <-chan *TokenUsage, toolCalls <-chan ToolCall, errs <-chan error, startTime time.Time, thinkingTime time.Duration, thinkingStart time.Time, reasoning bool, model, backend string, fallbackRouting providerfallback.Selection, turnOutcome *TurnOutcome) error {
	var allToolCalls []interface{}
	var fullText, thoughtBuffer, currentThoughtStep strings.Builder
	var reasoningEntries []string
	var thinkingSteps []map[string]string
	var isThinking bool
	// providerReasoningOpen records that the currently-open thought block was
	// opened by a provider reasoning delta rather than by an inline ` thinking`
	// tag, so it can be finalized when visible content or a tool call follows
	// (ci#852).
	var providerReasoningOpen bool
	const thinkStartTag = " thinking"
	const thinkEndTag = "</think>"
	var currentBuffer strings.Builder
	// The turn timeline (ci#569) records the assistant's reasoning blocks in
	// order together with how many of them had already been emitted when each
	// tool call was dispatched, so the chat UI can render the thoughts between
	// the tool calls instead of showing only opaque call rows.
	timeline := newTurnTimeline()
	// thoughtDurations maps a reasoning block to the time the model spent
	// producing it, so a block extracted from the assistant text can still be
	// reported with its duration.
	thoughtDurations := map[string]int64{}
	partialSessionID := fmt.Sprintf("%s-%d", message.Content.ChatUUID, time.Now().UnixNano())
	var partialSeq int64
	nextPartialSeq := func() int64 {
		partialSeq++
		return partialSeq
	}
	// ci#1104: the fine grained non-text channel. It is purely additive - the
	// legacy partial frames below are still emitted unchanged, and the fine
	// frames only reach subscribers that negotiated `?stream=fine`.
	fineStream := newFineStreamEmitter(
		aih.botContext.WSHandler,
		message.Content.ChatUUID,
		message.Content.SenderUUID,
		partialSessionID,
		nextPartialSeq,
	)
	streamSnapshot := newPartialMessagePersister(
		message.Content.ChatUUID,
		partialSessionID,
		aih.botContext.BotUser.ID,
	)
	persistStreamSnapshot := func() {
		entries := reasoningEntries
		if inProgress := strings.TrimSpace(currentThoughtStep.String()); inProgress != "" {
			entries = make([]string, len(reasoningEntries)+1)
			copy(entries, reasoningEntries)
			entries[len(reasoningEntries)] = inProgress
		}
		text := fullText.String() + currentBuffer.String()
		// ci#1104: the 1s persistence throttle doubles as the reconcile floor
		// for the fine channel, so no second timer is introduced.
		if streamSnapshot.snapshot(partialSeq, text, entries, allToolCalls) {
			fineStream.snapshot(text, entries, allToolCalls)
		}
	}
	flushStreamSnapshot := func() {
		entries := reasoningEntries
		if inProgress := strings.TrimSpace(currentThoughtStep.String()); inProgress != "" {
			entries = make([]string, len(reasoningEntries)+1)
			copy(entries, reasoningEntries)
			entries[len(reasoningEntries)] = inProgress
		}
		streamSnapshot.flushNow(partialSeq, fullText.String()+currentBuffer.String(), entries, allToolCalls)
	}
	disposeStreamSnapshot := func() {
		streamSnapshot.dispose()
	}
	thinkTagPattern := regexp.MustCompile(`(?is)<think>(.*?)</think>`)
	var tokenUsage *TokenUsage

	aih.botContext.WSHandler.MessageHandler.SendMessage(
		aih.botContext.WSHandler,
		message.Content.SenderUUID,
		aih.botContext.WSHandler.MessageHandler.StartPartialMessage(
			message.Content.ChatUUID,
			message.Content.SenderUUID,
			partialSessionID,
		),
	)

	finalizePartial := func() {
		aih.botContext.WSHandler.MessageHandler.SendMessage(
			aih.botContext.WSHandler,
			message.Content.SenderUUID,
			aih.botContext.WSHandler.MessageHandler.EndPartialMessage(
				message.Content.ChatUUID,
				message.Content.SenderUUID,
				partialSessionID,
			),
		)
	}

	appendThoughtEntries := func(entries []string) {
		for _, entry := range entries {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			alreadyExists := false
			for _, existing := range reasoningEntries {
				if existing == trimmed {
					alreadyExists = true
					break
				}
			}
			if !alreadyExists {
				reasoningEntries = append(reasoningEntries, trimmed)
			}
		}
	}

	// recordExtractedThoughts mirrors final thoughts into thinking_steps when
	// the inline streaming parser did not open a thinking block for them (for
	// example when the reasoning config is unset but the model still emitted
	// inline  thinking tags). The final extractThinkSections pass recovers the
	// reasoning entries; without this the same response advertises reasoning
	// but no structured thinking_steps (ci#852 regression coverage).
	recordExtractedThoughts := func(entries []string) {
		for _, entry := range entries {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			alreadyExists := false
			for _, step := range thinkingSteps {
				if step["text"] == trimmed {
					alreadyExists = true
					break
				}
			}
			if !alreadyExists {
				thinkingSteps = append(thinkingSteps, map[string]string{
					"text":     trimmed,
					"duration": "0s",
				})
			}
		}
	}

	finalizeThinkingStep := func(duration time.Duration) {
		stepText := strings.TrimSpace(currentThoughtStep.String())
		if stepText == "" {
			currentThoughtStep.Reset()
			return
		}
		durationMs := duration.Milliseconds()
		if durationMs < 0 {
			durationMs = 0
		}
		thoughtDurations[stepText] = durationMs
		timeline.addThought(stepText, durationMs)
		appendThoughtEntries([]string{stepText})
		thinkingSteps = append(thinkingSteps, map[string]string{
			"text":     stepText,
			"duration": duration.Round(time.Millisecond).String(),
		})
		currentThoughtStep.Reset()
	}

	// finalizePendingTimelineThought records a reasoning block that is still
	// open (no closing think tag yet) before a tool call is registered, so the
	// thought that led to the call is not lost or rendered after it.
	finalizePendingTimelineThought := func() {
		stepText := strings.TrimSpace(currentThoughtStep.String())
		if stepText == "" {
			return
		}
		timeline.addThought(stepText, thoughtDurations[stepText])
		appendThoughtEntries([]string{stepText})
		currentThoughtStep.Reset()
	}

	// partialTimeline attaches the ordered reasoning timeline to a partial
	// message's meta data, including the block that is still streaming so the
	// UI can render it while it arrives (ci#569).
	partialTimeline := func(meta map[string]interface{}) map[string]interface{} {
		if meta == nil {
			meta = map[string]interface{}{}
		}
		if snapshot := timeline.snapshotWithStreaming(strings.TrimSpace(currentThoughtStep.String())); len(snapshot) > 0 {
			meta["timeline"] = snapshot
		}
		return meta
	}

	extractThinkSections := func(raw string) (string, []string) {
		if strings.TrimSpace(raw) == "" {
			return "", nil
		}

		matches := thinkTagPattern.FindAllStringSubmatchIndex(raw, -1)
		if len(matches) == 0 {
			if strings.Contains(raw, thinkEndTag) {
				parts := strings.Split(raw, thinkEndTag)
				if len(parts) > 1 {
					orphanThought := strings.ReplaceAll(parts[0], thinkStartTag, "")
					cleanTail := strings.Join(parts[1:], thinkEndTag)
					cleanTail = strings.ReplaceAll(cleanTail, thinkStartTag, "")
					cleanTail = strings.ReplaceAll(cleanTail, thinkEndTag, "")
					for strings.Contains(cleanTail, "\n\n\n") {
						cleanTail = strings.ReplaceAll(cleanTail, "\n\n\n", "\n\n")
					}
					return strings.TrimSpace(cleanTail), []string{orphanThought}
				}
			}
			clean := raw
			clean = strings.ReplaceAll(clean, thinkStartTag, "")
			clean = strings.ReplaceAll(clean, thinkEndTag, "")
			for strings.Contains(clean, "\n\n\n") {
				clean = strings.ReplaceAll(clean, "\n\n\n", "\n\n")
			}
			return strings.TrimSpace(clean), nil
		}

		thoughts := make([]string, 0, len(matches))
		var cleanBuilder strings.Builder
		lastIdx := 0
		for _, match := range matches {
			startIdx, endIdx := match[0], match[1]
			contentStart, contentEnd := match[2], match[3]
			if startIdx > lastIdx {
				cleanBuilder.WriteString(raw[lastIdx:startIdx])
			}
			thoughts = append(thoughts, raw[contentStart:contentEnd])
			lastIdx = endIdx
		}
		if lastIdx < len(raw) {
			cleanBuilder.WriteString(raw[lastIdx:])
		}

		clean := cleanBuilder.String()
		for strings.Contains(clean, "\n\n\n") {
			clean = strings.ReplaceAll(clean, "\n\n\n", "\n\n")
		}
		return strings.TrimSpace(clean), thoughts
	}

	// Helper function to send final message and cleanup
	sendFinalMessage := func(isCancelled bool, streamErr error, outcome *TurnOutcome) {
		// If we're still thinking when finishing, add the final thinking time
		totalTime := time.Since(startTime)

		// ci#709: a user stop that lands between tool rounds may win the race
		// against the tool loop's own outcome recording, so record the terminal
		// reason here too. The turn then still reports why it ended instead of
		// looking like a clean completion.
		if isCancelled && outcome != nil && (outcome.Reason == "" || outcome.Reason == TurnEndedCompleted) {
			outcome.Reason = TurnEndedCancelled
		}

		finalizePartial()
		flushStreamSnapshot()
		disposeStreamSnapshot()

		text, extractedThoughts := extractThinkSections(fullText.String())
		appendThoughtEntries(extractedThoughts)
		recordExtractedThoughts(extractedThoughts)
		if isCancelled {
			text += "\nI paused this response. Send another message when you want me to continue."
			if reasoning {
				reasoningEntries = append(reasoningEntries, "Response paused.")
			}
		}
		var streamFailure GenerationFailureClassification
		if streamErr != nil {
			text = strings.TrimSpace(text)
			streamFailure = ClassifyGenerationFailure(streamErr)
			// ci#1288: a `key_limit` stop means the deployment's provider key is
			// out of budget, which no per-request retry can fix. Mark the primary
			// out of budget so the *next* turn is routed to the documented
			// fallback provider key instead of failing on the same exhausted key
			// again.
			if streamFailure.Reason == FailureReasonProviderBudgetExhausted {
				providerfallback.Default().NoteKeyLimit(backend)
			}
			reasoningEntry := ""
			switch streamFailure.Reason {
			case FailureReasonContextWindow:
				guidance := "The response exceeded the model's maximum context window. Try a shorter prompt, reduce large pasted content, or run commands that produce less output."
				reasoningEntry = "Response stopped because the model context window was exceeded."
				if text == "" {
					text = "I ran into an error while generating a reply. " + guidance + " Please try again in a moment."
				} else {
					text += "\n\nI ran into an error while finishing this reply. " + guidance
				}
			case FailureReasonProviderError:
				summary := streamFailure.ProviderSummary
				attempts := streamFailure.ProviderAttempts
				var guidance string
				if attempts > 1 {
					guidance = fmt.Sprintf(
						"The AI provider failed on all %d attempts (last error: %s). This error is coming from the AI provider itself, not from OpenChat - it may be rate limiting, an outage, or exhausted tokens/credits. You can retry in a moment or switch to a different model or provider.",
						attempts, summary)
					reasoningEntry = fmt.Sprintf("Response stopped by the AI provider: %s (attempts: %d).", summary, attempts)
				} else {
					guidance = fmt.Sprintf(
						"The AI provider returned an error (%s). This error is coming from the AI provider itself, not from OpenChat - it may be rate limiting, an outage, or exhausted tokens/credits.",
						summary,
					)
					reasoningEntry = fmt.Sprintf("Response stopped by the AI provider: %s.", summary)
				}
				if text == "" {
					text = fmt.Sprintf("I could not generate a reply: my AI provider request failed. %s Please try again in a moment or switch to another model.", guidance)
				} else {
					text += "\n\n" + guidance
				}
			case FailureReasonTransientNetwork:
				guidance := "This looks like a temporary network problem reaching the AI provider."
				reasoningEntry = "Response stopped due to a transient network error reaching the AI provider."
				if text == "" {
					text = "I can't reach my AI provider right now. " + guidance + " Please try again in a moment."
				} else {
					text += "\n\nI ran into a problem finishing this reply. " + guidance
				}
			case FailureReasonTimeout:
				// The turn ran longer than the queue allows. This is NOT a user
				// stop, so it must never render as "I paused this response"; the
				// work already done is kept and the user can continue (ci#642).
				guidance := "This turn ran longer than the server's time limit for a single reply and was stopped. The work already done (tool calls, files, commits) is kept - send another message to continue from here."
				reasoningEntry = "Response stopped because the turn exceeded the server's time limit."
				if text == "" {
					text = guidance
				} else {
					text += "\n\n" + guidance
				}
			case FailureReasonLeakedCompaction:
				// The model volunteered its own conversation-compaction
				// bookkeeping (<analysis>/<summary>) instead of an answer, twice
				// in a row; the transcript itself is never stored or shown
				// (ci#562). Everything the turn already did is kept.
				guidance := "The model lost track of the task and returned its internal work notes instead of an answer, so this reply was stopped. The work already done (tool calls, files, commits) is kept - send another message to continue from here."
				reasoningEntry = "Response stopped because the model returned its internal work notes instead of an answer."
				if text == "" {
					text = guidance
				} else {
					text += "\n\n" + guidance
				}
			case FailureReasonProviderBackpressure:
				// ci#909: the per-key provider admission slot cap was
				// exhausted and no slot freed up within the queue timeout, so
				// the request never reached the provider. This is OpenChat's
				// own concurrency back-pressure - never a provider fault, so
				// the reply must not suggest switching model/provider or blame
				// credits/outage (the provider_error metadata will not be
				// populated either, because there is no provider status).
				guidance := "Too many AI requests are queued for this provider key right now, so this reply was stopped before reaching the AI provider. Please lower the number of concurrent requests (or wait a moment) and try again. The work already done is kept."
				reasoningEntry = "Response stopped due to provider admission back-pressure: the per-key slot cap was exhausted and no slot freed up within the queue timeout."
				if text == "" {
					text = guidance
				} else {
					text += "\n\n" + guidance
				}
			case FailureReasonProviderBudgetExhausted:
				// ci#1288: the deployment's provider key reached its spend
				// limit. No retry fixes it and the user cannot act on it from
				// the chat, so say exactly that - and say whether the next turn
				// will use the documented fallback provider key.
				guidance := terminalTextGuidance(streamErr, outcome)
				reasoningEntry = "Response stopped because the provider key reached its spend limit (provider budget exhausted)."
				if fallbackRouting.Switched {
					guidance = fmt.Sprintf(
						"This turn ran on the fallback provider key (%s) because the primary provider key is out of budget, and that fallback key is out of budget too. An administrator has to raise or rotate a provider key before new turns can run. The work already done is kept.",
						fallbackRouting.Backend,
					)
				}
				if text == "" {
					text = guidance
				} else {
					text += "\n\n" + guidance
				}
			case FailureReasonToolCallBudget:
				// ci#1160: a reached tool-call budget is a capacity stop, not
				// a fault. The server ended the turn exactly as designed, so
				// the reply must not claim an internal error; the existing cap
				// guidance (shared with the terminal-text resolution) explains
				// the stop and how to continue.
				guidance := terminalTextGuidance(streamErr, outcome)
				reasoningEntry = "Response stopped because this chat's tool-call budget was exhausted."
				if text == "" {
					text = guidance
				} else {
					text += "\n\n" + guidance
				}
			default:
				detail := TruncateFailureDetail(streamErr.Error())
				reasoningEntry = fmt.Sprintf("Response stopped due to an internal error: %s.", detail)
				if text == "" {
					text = fmt.Sprintf("I hit an internal error while generating this reply: %s", detail)
				} else {
					text += fmt.Sprintf("\n\nI hit an internal error while finishing this reply: %s", detail)
				}
			}
			if reasoning {
				reasoningEntries = append(reasoningEntries, reasoningEntry)
			}
		}

		// ci#709: a turn must never persist a bot message with tool calls but no
		// text. Every terminal path (cap reached, provider error, cancel, loop
		// guard) resolves a non-empty, human-readable final message further down
		// (after the confirmable-action prompt), so the work a long turn did is
		// never silently lost behind an empty bubble.

		metadata := map[string]interface{}{
			"total_time": totalTime.Round(time.Millisecond).String(),
			"cancelled":  isCancelled,
			"finished":   true,
		}
		if model != "" {
			metadata["model"] = model
		}
		if backend != "" {
			metadata["backend"] = backend
		}
		// ci#1288: record the provider routing decision (never the key), so a
		// turn that ran on the documented fallback provider is inspectable and
		// the pipeline can tell a primary budget stop from a fallback one.
		if fallbackRouting.Switched {
			metadata["provider_fallback"] = fallbackRouting.Metadata()
		}

		// ci#747 RC2/RC3 + ci#1179: the automatic continuation is decided and
		// dispatched *before* the terminal failure metadata is written. A turn
		// that stopped on the tool-call cap or on provider admission
		// back-pressure is resumable, so the interaction must carry the
		// scheduled continuation instead of only a failure; every lane is
		// bounded (one cap continuation, one back-pressure continuation), and
		// only a turn whose lane already spent its attempt falls through to
		// applyTerminalFailureMetadata below. ci#1179 extends the guard with the
		// back-pressure decision: it is recoverable even when no transient tool
		// failure was counted, because the request never reached the provider.
		continuationAttempts := ContinuationAttempts{}
		if outcome != nil {
			if message.Content.MetaData != nil {
				continuationAttempts.Cap = ContinuationAttemptsFromMetadata(*message.Content.MetaData)
				continuationAttempts.ProviderBackpressure = ProviderBackpressureContinuationsFromMetadata(*message.Content.MetaData)
			}
			transientInfra := outcome.TransientFailures > 0 || outcome.SandboxCapacityFailures > 0 ||
				streamFailure.Reason == FailureReasonProviderBackpressure
			dispatch, dispatchErr := DispatchCapContinuation(
				coderScheduleRunner{}, message.Content.ChatUUID, outcome, streamFailure, transientInfra,
				continuationAttempts, message.Content.ChatUUID, 0,
			)
			if dispatchErr != nil {
				metadata["continuation_error"] = dispatchErr.Error()
			} else if continuationMetadata := CapContinuationVisibleMetadata(dispatch, message.Content.ChatUUID); len(continuationMetadata) > 0 {
				for key, value := range continuationMetadata {
					metadata[key] = value
				}
				if dispatch.Reason == ContinuationReasonProviderBackpressure {
					// ci#1179: the back-pressure lane is tracked on its own
					// counter, so it never consumes (or is consumed by) the
					// cap lane.
					metadata[ProviderBackpressureContinuationsMetadataKey] = 1
				} else {
					metadata["ci747_continuation_attempts"] = 1
				}
			}
		}

		if streamErr != nil {
			// ci#1160: a reached tool-call budget is a capacity stop, so
			// applyTerminalFailureMetadata records it without flagging the
			// turn as errored.
			applyTerminalFailureMetadata(metadata, streamErr, streamFailure, outcome)
			if streamFailure.ProviderSummary != "" {
				metadata["provider_error"] = streamFailure.ProviderSummary
			}
			// ci#909: provider admission saturation is back-pressure (the
			// request never reached the provider), so it must never populate
			// the provider-oriented error_code / provider_error metadata the
			// way a real provider HTTP status does.
			if code, body, attempts, isProviderErr := providerErrorInfo(streamErr); isProviderErr {
				metadata["error_code"] = code
				if summary, providerName := extractProviderErrorDetail(code, body); summary != "" {
					if _, exists := metadata["provider_error"]; !exists {
						metadata["provider_error"] = summary
					}
					if providerName != "" {
						metadata["provider_name"] = providerName
					}
				}
				if attempts > 1 {
					metadata["provider_retry_attempts"] = attempts
				}
			} else if streamFailure.ProviderAttempts > 1 {
				metadata["provider_retry_attempts"] = streamFailure.ProviderAttempts
			}
			// ci#909: surface the back-pressure decision itself as structured
			// metadata (the per-key cap and the time spent waiting for a free
			// admission slot), so the pipeline can lower concurrency without
			// parsing an error string.
			var saturationErr *ProviderSaturationError
			if errors.As(streamErr, &saturationErr) {
				metadata["provider_backpressure"] = map[string]interface{}{
					"key":             saturationErr.Key,
					"max_concurrency": saturationErr.MaxConcurrency,
					"in_flight":       saturationErr.InFlight,
					"queue_waiting":   saturationErr.QueueWaiting,
					"waited":          saturationErr.Waited.Round(time.Millisecond).String(),
				}
				metadata["provider_retry_attempts"] = streamFailure.ProviderAttempts
			}
		}
		confirmableActions := collectConfirmableActions(allToolCalls)
		if len(confirmableActions) > 0 {
			metadata["confirmable_actions"] = confirmableActions
			// ci#1116: a turn that pauses on a confirmable action has no
			// assistant text of its own. The synthesized prompt is display-only
			// metadata now instead of the message body: the model never
			// generated it, so writing it into the text both told the agent it
			// was waiting on the next turn and split the transcript at the
			// confirmation boundary. The row is marked as a pause marker so the
			// context builder never replays any terminal text it may still
			// carry, and the confirm widget keeps rendering from
			// metadata["confirmable_actions"].
			if strings.TrimSpace(text) == "" {
				metadata[confirmationPauseMetadataKey] = true
				metadata[confirmationPausePromptMetadataKey] = confirmableTurnPrompt(confirmableActions)
			}
			// ci#1688: the separate-message opt-in is a presentation policy the
			// paused tool declared. Record it on the pause row so a consumer that
			// cannot render the confirm widget knows the approval request was
			// meant to appear as its own message. It never changes which rows the
			// core writes: the confirm/reject lifecycle events are unaffected.
			if confirmableActionsRequestSeparateMessage(confirmableActions) {
				metadata[confirmationSeparateMessageMetadataKey] = true
			}
		}
		// ci#753: a pending coder ask call is promoted into an open_question the
		// chat UI renders as a selectable options widget. The call already
		// paused with a confirmable action, so this rides alongside rather than
		// replacing that flow (and it is what carries the model-provided options
		// that were previously dropped).
		if askActions := collectAskActions(allToolCalls); len(askActions) > 0 {
			metadata["ask_actions"] = askActions
		}
		if runtimeSelectors := collectRuntimeSelectors(allToolCalls); len(runtimeSelectors) > 0 {
			metadata["runtime_selectors"] = runtimeSelectors
		}
		if tokenUsage != nil {
			metadata["token_usage"] = tokenUsage
		}
		// Provider reasoning (ci#852) can populate thinking_steps even when the
		// `reasoning` config is unset, so the block is emitted whenever there is
		// anything to report, not only for the legacy inline-tag path.
		if reasoning || len(thinkingSteps) > 0 {
			metadata["thinking_time"] = thinkingTime.Round(time.Millisecond).String()
			if len(thinkingSteps) > 0 {
				metadata["thinking_steps"] = thinkingSteps
			}
		}
		// The ordered reasoning timeline is what the chat UI renders between the
		// tool calls (ci#569). A block that was still open when the turn ended is
		// recorded as a finished block (with an unknown duration).
		if pending := strings.TrimSpace(currentThoughtStep.String()); pending != "" {
			timeline.addThought(pending, thoughtDurations[pending])
			currentThoughtStep.Reset()
		}
		if snapshot := timeline.snapshot(); len(snapshot) > 0 {
			metadata["timeline"] = snapshot
		}

		// ci#709: the per-chat tool-call budget and this turn's
		// consumed/remaining counters are surfaced as structured state, so the
		// caps are inspectable without parsing an error string.
		if outcome != nil {
			metadata["turn_ended"] = outcome.reason()
			metadata["tool_call_budget"] = outcome.Budget.Metadata()
			metadata["tool_call_usage"] = outcome.usage().Metadata()
			// ci#680: the context/token usage of the turn's last request, so an
			// agent (and the chat) can see how close the conversation came to the
			// window instead of only learning it from a failed turn.
			if outcome.Context.BudgetChars > 0 {
				metadata["context_budget"] = outcome.Context.Metadata()
			}
			// ci#1065: how many turns of the interaction ended without a final
			// summary in a row, so AutoContinue can retry the first occurrence
			// and report a streak instead of retrying it.
			if outcome.EmptyFinalStreak > 0 {
				metadata[emptyFinalStreakMetadata] = outcome.EmptyFinalStreak
			}
		}

		// Task lifecycle tools are registered by the private coder integration:
		// all_tasks_completed marks the task finished (blocked is the legacy
		// needs-human variant), while needs_human explicitly requests a human.
		// The auto-continue loop and code_factory read these metadata flags.
		if requested, summary := collectHumanRequest(allToolCalls); requested {
			metadata["task_needs_human"] = true
			metadata["task_blocked"] = true
			if summary != "" {
				metadata["task_completion_summary"] = summary
				if strings.TrimSpace(text) == "" {
					text = summary
				}
			}
		} else if completed, blocked, summary := collectTaskCompletion(allToolCalls); completed {
			metadata["task_completed"] = true
			if blocked {
				metadata["task_blocked"] = true
			}
			if summary != "" {
				metadata["task_completion_summary"] = summary
				if strings.TrimSpace(text) == "" {
					text = summary
				}
			}
		}

		// ci#709: a turn that ran tools must never finish on an empty message.
		// The resolution runs last (after the confirmable-action prompt) so it
		// only ever fills a genuinely blank message.
		text = ResolveTerminalAssistantText(text, len(allToolCalls), isCancelled, streamErr, outcome)

		// ci#1510: the per-run acceptance marker minted by the sandbox suite is a
		// handshake, not proof of work - the file assertions prove the work. Echo it
		// deterministically so a reply that skipped the ceremony still satisfies the
		// verifier instead of failing the run on a formatting detail.
		text = EnsureAcceptanceMarkers(text, message.Content.Text)

		if len(reasoningEntries) > 0 {
			aih.botContext.Client.SendChatMessage(message.Content.ChatUUID, client.SendMessage{
				Text:      text,
				Reasoning: reasoningEntries,
				MetaData:  &metadata,
				ToolCalls: &allToolCalls,
			})
		} else {
			aih.botContext.Client.SendChatMessage(message.Content.ChatUUID, client.SendMessage{
				Text:      text,
				MetaData:  &metadata,
				ToolCalls: &allToolCalls,
			})
		}
	}

	currentThinkingDuration := func() time.Duration {
		if !isThinking {
			return thinkingTime
		}
		return thinkingTime + time.Since(thinkingStart)
	}

	sendRespondingChunk := func(chunk string) {
		if chunk == "" {
			return
		}
		fullText.WriteString(chunk)
		// ci#1104: the phase transition is its own frame for fine clients; the
		// text delta itself is already fine grained and stays untouched.
		fineStream.status("responding")
		totalTime := time.Since(startTime)
		if reasoning {
			thinkingElapsed := currentThinkingDuration()
			seq := nextPartialSeq()
			meta := partialTimeline(map[string]interface{}{
				"thinking_time": thinkingElapsed.Round(time.Millisecond).String(),
				"total_time":    totalTime.Round(time.Millisecond).String(),
				"partial_phase": "responding",
			})
			aih.botContext.WSHandler.MessageHandler.SendMessage(
				aih.botContext.WSHandler,
				message.Content.SenderUUID,
				aih.botContext.WSHandler.MessageHandler.NewPartialMessage(
					message.Content.ChatUUID,
					message.Content.SenderUUID,
					partialSessionID,
					seq,
					chunk,
					[]string{""},
					&meta,
					nil,
					nil,
				),
			)
			persistStreamSnapshot()
			return
		}

		seq := nextPartialSeq()
		meta := partialTimeline(map[string]interface{}{
			"total_time":    totalTime.Round(time.Millisecond).String(),
			"partial_phase": "responding",
		})
		aih.botContext.WSHandler.MessageHandler.SendMessage(
			aih.botContext.WSHandler,
			message.Content.SenderUUID,
			aih.botContext.WSHandler.MessageHandler.NewPartialMessage(
				message.Content.ChatUUID,
				message.Content.SenderUUID,
				partialSessionID,
				seq,
				chunk,
				[]string{},
				&meta,
				nil,
				nil,
			),
		)
		persistStreamSnapshot()
	}

	sendThinkingChunk := func(chunk string) {
		if chunk == "" {
			return
		}
		thoughtBuffer.WriteString(chunk)
		currentThoughtStep.WriteString(chunk)
		// ci#1104: fine clients get the reasoning increment plus the phase
		// transition instead of re-parsing the whole reasoning slice.
		fineStream.status("thinking")
		fineStream.reasoning(chunk)
		totalTime := time.Since(startTime)
		thinkingElapsed := currentThinkingDuration()
		seq := nextPartialSeq()
		meta := partialTimeline(map[string]interface{}{
			"thinking_time": thinkingElapsed.Round(time.Millisecond).String(),
			"total_time":    totalTime.Round(time.Millisecond).String(),
			"partial_phase": "thinking",
		})
		aih.botContext.WSHandler.MessageHandler.SendMessage(
			aih.botContext.WSHandler,
			message.Content.SenderUUID,
			aih.botContext.WSHandler.MessageHandler.NewPartialMessage(
				message.Content.ChatUUID,
				message.Content.SenderUUID,
				partialSessionID,
				seq,
				"",
				[]string{chunk},
				&meta,
				nil,
				nil,
			),
		)
		persistStreamSnapshot()
	}

	// processProviderReasoningChunk renders a provider reasoning delta (ci#852)
	// as the currently-open thought block. Unlike inline model ` thinking` tags
	// this is deliberately not gated on the `reasoning` config: a provider that
	// streams a dedicated reasoning field is explicitly returning context the
	// user should be able to watch, and it can never be mistaken for visible
	// text because it arrives only on the sentinel-tagged path.
	processProviderReasoningChunk := func(chunk string) {
		if chunk == "" {
			return
		}
		if !isThinking {
			isThinking = true
			providerReasoningOpen = true
			thinkingStart = time.Now()
		}
		sendThinkingChunk(chunk)
	}

	// closeProviderReasoning finalizes a thought block opened by provider
	// reasoning deltas, so the block is recorded on the timeline (and in
	// thinking_steps) before whatever visible content or tool call follows it.
	closeProviderReasoning := func() {
		if !providerReasoningOpen {
			return
		}
		providerReasoningOpen = false
		isThinking = false
		stepDuration := time.Since(thinkingStart)
		if stepDuration < 0 {
			stepDuration = 0
		}
		thinkingTime += stepDuration
		finalizeThinkingStep(stepDuration)
		thinkingStart = time.Time{}
	}

	processChunk := func(chunk string) {
		if strings.HasPrefix(chunk, reasoningChunkPrefix) {
			processProviderReasoningChunk(strings.TrimPrefix(chunk, reasoningChunkPrefix))
			return
		}
		// Any visible content closes a provider-reasoning block that was still
		// open, so the following chunk is never mis-parsed as thinking.
		closeProviderReasoning()
		if !reasoning {
			sendRespondingChunk(chunk)
			return
		}

		currentBuffer.WriteString(chunk)
		bufferStr := currentBuffer.String()

		for {
			if !isThinking {
				startIdx := strings.Index(bufferStr, thinkStartTag)
				if startIdx == -1 {
					keepSuffix := len(thinkStartTag) - 1
					if len(bufferStr) <= keepSuffix {
						break
					}
					sendRespondingChunk(bufferStr[:len(bufferStr)-keepSuffix])
					bufferStr = bufferStr[len(bufferStr)-keepSuffix:]
					break
				}

				if startIdx > 0 {
					sendRespondingChunk(bufferStr[:startIdx])
				}
				isThinking = true
				thinkingStart = time.Now()
				bufferStr = bufferStr[startIdx+len(thinkStartTag):]
				continue
			}

			endIdx := strings.Index(bufferStr, thinkEndTag)
			if endIdx == -1 {
				keepSuffix := len(thinkEndTag) - 1
				if len(bufferStr) <= keepSuffix {
					break
				}
				sendThinkingChunk(bufferStr[:len(bufferStr)-keepSuffix])
				bufferStr = bufferStr[len(bufferStr)-keepSuffix:]
				break
			}

			if endIdx > 0 {
				sendThinkingChunk(bufferStr[:endIdx])
			}
			isThinking = false
			stepDuration := time.Since(thinkingStart)
			thinkingTime += stepDuration
			finalizeThinkingStep(stepDuration)
			thinkingStart = time.Time{}
			bufferStr = bufferStr[endIdx+len(thinkEndTag):]
		}

		currentBuffer.Reset()
		currentBuffer.WriteString(bufferStr)
	}

	for {
		select {
		case <-ctx.Done():
			// Distinguish a genuine stop from the queue task's own deadline. A
			// user interrupt / a newer message cancels the generation context
			// (context.Canceled) and must still surface the pause marker, but a
			// task that simply exceeded its deadline (context.DeadlineExceeded)
			// is a timeout, not a user pause: a native coder turn routinely runs
			// long and used to be marked cancelled here even though it did real
			// work (ci#642).
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				logging.Debugf("Generation deadline exceeded. Stopping response for chat %s\n", message.Content.ChatUUID)
				sendFinalMessage(false, ctx.Err(), turnOutcome)
				return fmt.Errorf("%w: %v", ErrResponseAlreadySent, ctx.Err())
			}
			// A newer message into a chat with a live turn supersedes it. That
			// turn must NOT render as a user pause - the newer message carries
			// the conversation forward, and persisting "I paused this response"
			// here both misleads the user and feeds the auto-continue loop
			// (ci#642).
			if chatstate.ConsumeChatSuperseded(message.Content.ChatUUID) {
				logging.Debugf("Generation superseded by a newer message for chat %s\n", message.Content.ChatUUID)
				sendFinalMessage(false, nil, turnOutcome)
				return nil
			}
			logging.Debugf("Cancellation received. Stopping response for chat %s\n", message.Content.ChatUUID)
			sendFinalMessage(true, nil, turnOutcome)
			return ctx.Err()
		case chunk, ok := <-chunks:
			if !ok {
				chunks = nil
			} else {
				processChunk(chunk)
			}
		case usageInfo, ok := <-usage:
			if !ok {
				usage = nil
			} else {
				tokenUsage = usageInfo
			}
		case toolCall, ok := <-toolCalls:
			if !ok {
				toolCalls = nil
			} else {
				// A provider-reasoning thought that is still open belongs before
				// this call in the timeline (ci#852).
				closeProviderReasoning()
				// Every call captures the narration the model emitted before it.
				// The message body keeps only the text that came after the
				// *final* call, so a turn that ran several tools would otherwise
				// render as a bare stack of call rows with no hint of what the
				// agent was doing or why (ci#569).
				capturedText, extractedThoughts := extractThinkSections(fullText.String())
				for _, thought := range extractedThoughts {
					trimmed := strings.TrimSpace(thought)
					if trimmed == "" {
						continue
					}
					timeline.addThought(trimmed, thoughtDurations[trimmed])
				}
				appendThoughtEntries(extractedThoughts)
				recordExtractedThoughts(extractedThoughts)
				if narration := strings.TrimSpace(capturedText); narration != "" {
					timeline.addText(narration)
				}
				fullText.Reset()
				currentBuffer.Reset()
				logging.Debugf("toolCall %s %s", toolCall.ToolName, toolCall.ToolInput)

				// A reasoning block that is still streaming when the call is
				// dispatched belongs *before* it in the timeline.
				finalizePendingTimelineThought()

				toolStatus := strings.TrimSpace(toolCall.Status)
				if toolStatus == "" {
					if strings.Contains(strings.ToLower(toolCall.Result), " failed with error:") {
						toolStatus = ToolCallStatusFailed
					} else if strings.TrimSpace(toolCall.Result) != "" {
						toolStatus = ToolCallStatusSucceeded
					} else {
						toolStatus = ToolCallStatusOngoing
					}
				}

				// ci#630: the result written onto the call row (and echoed to the
				// UI) is capped. A whole-file read or a command dump used to be
				// stored verbatim, so a single message could reach megabytes and
				// every later turn replayed that bulk from storage. The live
				// per-tool context budget (ci#680) only covered one turn.
				persistedResult := truncatePersistedToolResult(toolCall.Result)

				toolCallRepr := map[string]interface{}{
					"id":        toolCall.Id,
					"name":      toolCall.ToolName,
					"arguments": toolCall.ToolInput,
					"result":    persistedResult,
					"status":    toolStatus,
					// timeline_index is the number of reasoning blocks emitted
					// before this call was dispatched, so the chat UI can render
					// the thought the agent produced right before it (ci#569).
					"timeline_index": timeline.index(),
				}
				// ci#630: tell the UI (and the next turn) that this payload is
				// not the full tool output, so a visibly short result is not read
				// as the tool having returned that little.
				if persistedResult != toolCall.Result {
					toolCallRepr["result_truncated"] = true
				}
				// ci#723: carry the model's optional reason for the call on
				// the call row itself, so the chat shows *why* the agent ran
				// a tool instead of only that it did.
				if callReason := ExtractToolCallReason(toolCall.ToolInput); callReason != "" {
					toolCallRepr["call_reason"] = callReason
				}
				if strings.TrimSpace(toolCall.Error) != "" {
					toolCallRepr["error"] = toolCall.Error
				}
				// ci#688: a call that failed for an environmental reason is
				// budget-exempt and reports how many retries it needed, so a
				// saturated sandbox pool is visible in the transcript instead
				// of only in the backend log.
				if toolCall.Retries > 0 {
					toolCallRepr["retries"] = toolCall.Retries
				}
				if toolCall.BudgetExempt {
					toolCallRepr["budget_exempt"] = true
				}
				// ci#691: a call whose sandbox the scheduler could not place
				// for node capacity is marked on its own, so the chat shows a
				// cluster-capacity condition instead of a generic failure.
				if toolCall.SandboxCapacity {
					toolCallRepr["sandbox_capacity"] = true
				}
				// Per-call timing (ci#569): started_at lets the UI run a live
				// timer while the call is ongoing, duration_ms renders the final
				// elapsed time once it completed. A completed call reports its
				// duration even when it was zero (a cached call is instant), so
				// the widget shows "0ms" instead of a fabricated elapsed time.
				for key, value := range toolCallTimingFields(toolStatus, toolCall.StartedAtUnixMs, toolCall.DurationMs) {
					toolCallRepr[key] = value
				}

				if tool, found := NewToolByName(toolCall.ToolName); found {
					// Only report a static confirmation requirement for a call
					// that actually paused. A code-defined resolver may have
					// auto-resolved the call (eg coder_ask in an autonomous
					// session), in which case its result is a normal succeeded
					// tool output and must not render as a pending confirmation.
					if toolStatus == ToolCallStatusPendingConfirmation && tool.GetRequiresConfirmation() {
						toolCallRepr["requires_confirmation"] = true
					}
					if confirmationMeta, ok := parseConfirmActionPayload(toolCall.Result); ok {
						toolCallRepr["requires_confirmation"] = true
						toolCallRepr["confirmation"] = confirmationMeta
					}
				}

				// Runtime-selector proposals are emitted by integration tools
				// (eg the git integration's git_propose_interaction_runtime).
				// They are surfaced to the frontend as a choice widget; unlike a
				// confirmable action they do not gate the current tool call.
				if selectorMeta, ok := parseRuntimeSelectorPayload(toolCall.Result); ok {
					toolCallRepr["runtime_selector"] = selectorMeta
				}

				updated := false
				for i, registeredToolCall := range allToolCalls {
					existing, ok := registeredToolCall.(map[string]interface{})
					if !ok {
						continue
					}
					if existing["id"] == toolCall.Id {
						for key, value := range toolCallRepr {
							// Keep the position the call was first dispatched at.
							if key == "timeline_index" {
								continue
							}
							existing[key] = value
						}
						allToolCalls[i] = existing
						updated = true
						break
					}
				}
				if !updated {
					allToolCalls = append(allToolCalls, toolCallRepr)
				}

				totalTime := time.Since(startTime)
				progressMeta := map[string]interface{}{
					"total_time":        totalTime.Round(time.Millisecond).String(),
					"tool_call":         toolCall.ToolName,
					"tool_call_status":  toolStatus,
					"tool_calls_so_far": len(allToolCalls),
					"partial_phase":     "tool_call",
				}
				// ci#723: the live progress frame repeats the call's reason so
				// the streaming view is as narrated as the finished turn.
				if callReason := ExtractToolCallReason(toolCall.ToolInput); callReason != "" {
					progressMeta["tool_call_reason"] = callReason
				}
				partialMeta := partialTimeline(progressMeta)
				if strings.TrimSpace(toolCall.Error) != "" {
					partialMeta["tool_call_error"] = toolCall.Error
				}
				confirmableActions := collectConfirmableActions(allToolCalls)
				if len(confirmableActions) > 0 {
					partialMeta["confirmable_actions"] = confirmableActions
				}
				// ci#753: the streaming frame mirrors the finished-turn
				// open_question promotion, so a pending coder ask call carries
				// its selectable options even before the turn completes.
				if askActions := collectAskActions(allToolCalls); len(askActions) > 0 {
					partialMeta["ask_actions"] = askActions
				}
				if runtimeSelectors := collectRuntimeSelectors(allToolCalls); len(runtimeSelectors) > 0 {
					partialMeta["runtime_selectors"] = runtimeSelectors
				}
				seq := nextPartialSeq()
				aih.botContext.WSHandler.MessageHandler.SendMessage(
					aih.botContext.WSHandler,
					message.Content.SenderUUID,
					aih.botContext.WSHandler.MessageHandler.NewPartialMessage(
						message.Content.ChatUUID,
						message.Content.SenderUUID,
						partialSessionID,
						seq,
						"",
						[]string{""},
						&partialMeta,
						&allToolCalls,
						nil,
					),
				)
				// ci#1104: split the coarse tool-call frame into a
				// start/update/end lifecycle frame for fine subscribers.
				fineStream.status("tool_call")
				fineStream.toolCall(toolCall.Id, toolCall.ToolName, toolStatus, !updated, map[string]interface{}{
					"tool_calls_so_far": len(allToolCalls),
					"tool_call_error":   toolCall.Error,
					"tool_call_reason":  progressMeta["tool_call_reason"],
				})
				persistStreamSnapshot()
			}
		case err, ok := <-errs:
			if ok && err != nil {
				logging.Errorf("streamChatCompletion error: %v", err)
				sendFinalMessage(false, err, turnOutcome)
				// ci#1169: the terminal error keeps travelling typed through the
				// "response already sent" marker, so the queue task classifies a
				// tool-call budget stop as the capacity stop it is instead of
				// re-rendering it as "internal error".
				return wrapTerminalResponseAlreadySent(err)
			}
			errs = nil
		}

		if chunks == nil && usage == nil && toolCalls == nil && errs == nil {
			break
		}
	}

	// Flush a provider-reasoning block that was still streaming when the model
	// stopped, so its thought reaches the timeline/turn metadata (ci#852).
	closeProviderReasoning()

	if reasoning {
		remaining := currentBuffer.String()
		if remaining != "" {
			if isThinking {
				sendThinkingChunk(remaining)
			} else {
				sendRespondingChunk(remaining)
			}
			currentBuffer.Reset()
		}
		if isThinking {
			stepDuration := time.Since(thinkingStart)
			thinkingTime += stepDuration
			finalizeThinkingStep(stepDuration)
			isThinking = false
			thinkingStart = time.Time{}
		}
	}

	sendFinalMessage(false, nil, turnOutcome)
	return nil
}

// hasSkipCoreTag checks if the tags contain "skip-core"
func (aih *AIHandlerImpl) hasSkipCoreTag(tags []string) bool {
	for _, tag := range tags {
		if tag == "skip-core" {
			return true
		}
	}
	return false
}

// executeToolsOnly executes only the before and after tools without AI completion
func (aih *AIHandlerImpl) executeToolsOnly(ctx context.Context, message wsapi.NewMessage, tools []string, toolInit map[string]interface{}, dynamicTools map[string]interface{}, mcpTools map[string]interface{}) error {
	startTime := time.Now()
	partialSessionID := fmt.Sprintf("%s-skip-core-%d", message.Content.ChatUUID, time.Now().UnixNano())

	// Setup tools
	_, toolMap, interactionStartTools, interactionCompleteTools := aih.setupTools(message, tools, toolInit, dynamicTools, mcpTools)

	// Add run_callback_function to tools
	tools = append(tools, "run_callback_function")

	// Log the extracted interaction tools for debugging
	if len(interactionStartTools) > 0 {
		logging.Infof("Found interaction_start tools: %v", interactionStartTools)
	}
	if len(interactionCompleteTools) > 0 {
		logging.Debugf("Found interaction_complete tools: %v", interactionCompleteTools)
	}

	// Send start message
	aih.botContext.WSHandler.MessageHandler.SendMessage(
		aih.botContext.WSHandler,
		message.Content.SenderUUID,
		aih.botContext.WSHandler.MessageHandler.StartPartialMessage(
			message.Content.ChatUUID,
			message.Content.SenderUUID,
			partialSessionID,
		),
	)

	// Execute interaction_start tools
	for _, toolName := range interactionStartTools {
		if err := aih.executeTool(ctx, toolName, toolMap, message, partialSessionID); err != nil {
			logging.Errorf("Error executing interaction_start tool %s: %v", toolName, err)
		}
	}

	// Execute interaction_complete tools
	for _, toolName := range interactionCompleteTools {
		if err := aih.executeTool(ctx, toolName, toolMap, message, partialSessionID); err != nil {
			logging.Errorf("Error executing interaction_complete tool %s: %v", toolName, err)
		}
	}

	// Send end message
	aih.botContext.WSHandler.MessageHandler.SendMessage(
		aih.botContext.WSHandler,
		message.Content.SenderUUID,
		aih.botContext.WSHandler.MessageHandler.EndPartialMessage(
			message.Content.ChatUUID,
			message.Content.SenderUUID,
			partialSessionID,
		),
	)

	// Send a simple acknowledgment message
	totalTime := time.Since(startTime)
	metadata := map[string]interface{}{
		"total_time": totalTime.Round(time.Millisecond).String(),
		"cancelled":  false,
		"finished":   true,
		"skip_core":  true,
	}

	aih.botContext.Client.SendChatMessage(message.Content.ChatUUID, client.SendMessage{
		Text:     "Tools executed (AI completion skipped due to skip-core tag)",
		MetaData: &metadata,
	})

	return nil
}

// executeTool executes a single tool
func (aih *AIHandlerImpl) executeTool(ctx context.Context, toolName string, toolMap map[string]Tool, message wsapi.NewMessage, partialSessionID string) error {
	// Find the tool in the tool map
	tool, exists := toolMap[toolName]
	if !exists {
		return fmt.Errorf("tool %s not found", toolName)
	}

	// Create a simple tool call structure
	toolCall := ToolCall{
		Id:        fmt.Sprintf("skip-core-%d", time.Now().UnixNano()),
		ToolName:  toolName,
		ToolInput: map[string]interface{}{},
		Result:    "",
	}

	// Execute the tool
	var (
		result string
		err    error
	)
	if contextTool, ok := tool.(ContextTool); ok {
		result, err = contextTool.RunToolContext(ctx, toolCall.ToolInput)
	} else {
		result, err = tool.RunTool(toolCall.ToolInput)
	}
	if err != nil {
		return fmt.Errorf("error executing tool %s: %w", toolName, err)
	}

	// Update the tool call with the result
	toolCall.Result = result

	// Send tool execution message
	totalTime := time.Since(time.Now())
	aih.botContext.WSHandler.MessageHandler.SendMessage(
		aih.botContext.WSHandler,
		message.Content.SenderUUID,
		aih.botContext.WSHandler.MessageHandler.NewPartialMessage(
			message.Content.ChatUUID,
			message.Content.SenderUUID,
			partialSessionID,
			0,
			"",
			[]string{""},
			&map[string]interface{}{
				"total_time":    totalTime.Round(time.Millisecond).String(),
				"tool_call":     toolName,
				"skip_core":     true,
				"partial_phase": "tool_call",
			},
			&[]interface{}{map[string]interface{}{
				"id":        toolCall.Id,
				"name":      toolCall.ToolName,
				"arguments": toolCall.ToolInput,
				// ci#630: same cap as the normal call path, so a skip-core
				// tool cannot smuggle an uncapped dump into the chat UI.
				"result": truncatePersistedToolResult(toolCall.Result),
			}},
			nil,
		),
	)

	return nil
}

// AIHandlerFactory creates an AI handler with the given context
func AIHandlerFactory(botContext *BotContext) AIHandler {
	return NewAIHandler(botContext)
}
