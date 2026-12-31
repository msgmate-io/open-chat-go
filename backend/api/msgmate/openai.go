package msgmate

import (
	tooldefs "backend/api/msgmate/tools"
	"backend/logging"
	"backend/providerregistry"
	"backend/suspend"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// TokenUsage describes the token accounting returned by a provider for a
// single completion request.
type TokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// PromptTokensDetails carries the provider's prompt-cache accounting.
	// DeepSeek (directly, or via OpenRouter) reports how many prompt tokens
	// were served from its context cache here. Cache reads are billed at a
	// fraction of the normal prompt price, so this is the dominant cost lever
	// for the long, tool-call-heavy msgmate-coder interactions: a consecutive
	// turn that re-sends the whole (growing) context should hit the cache for
	// the stable prefix, not pay full price for all ~15k prompt tokens again.
	PromptTokensDetails PromptTokensDetails `json:"prompt_tokens_details"`
	// CompletionTokensDetails carries the reasoning split some providers report
	// (ci#1358): reasoning models bill reasoning tokens as completion tokens, so
	// without this split we cannot see how much of a turn's output was actually
	// thinking rather than answer.
	CompletionTokensDetails CompletionTokensDetails `json:"completion_tokens_details"`
	// ReasoningTokens is the flat reasoning count some providers return instead
	// of (or in addition to) `completion_tokens_details`.
	ReasoningTokens int `json:"reasoning_tokens"`
}

// PromptTokensDetails mirrors the OpenAI-compatible `prompt_tokens_details`
// object. Providers that do not report caching leave CachedTokens at 0.
type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

// CompletionTokensDetails mirrors the OpenAI-compatible
// `completion_tokens_details` object. Providers that do not report reasoning
// leave ReasoningTokens at 0.
type CompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// ResolvedReasoningTokens is the reasoning-token count of this usage, accepting
// both the nested `completion_tokens_details.reasoning_tokens` shape and the
// flat `reasoning_tokens` one (ci#1358).
func (u TokenUsage) ResolvedReasoningTokens() int {
	if u.CompletionTokensDetails.ReasoningTokens > 0 {
		return u.CompletionTokensDetails.ReasoningTokens
	}
	if u.ReasoningTokens > 0 {
		return u.ReasoningTokens
	}
	return 0
}

// CachedTokens is the number of prompt tokens served from the provider's
// context cache (0 when the provider does not report caching).
func (u TokenUsage) CachedTokens() int {
	return u.PromptTokensDetails.CachedTokens
}

// CacheHitRatio is the fraction of prompt tokens that were cache reads for this
// request, in [0,1]. It is 0 when the prompt is empty or nothing was cached.
func (u TokenUsage) CacheHitRatio() float64 {
	if u.PromptTokens <= 0 {
		return 0
	}
	cached := u.CachedTokens()
	if cached < 0 {
		cached = 0
	}
	if cached > u.PromptTokens {
		cached = u.PromptTokens
	}
	return float64(cached) / float64(u.PromptTokens)
}

type ToolCall struct {
	ToolName  string
	ToolInput interface{}
	Id        string
	Result    string
	Status    string
	Error     string
	// StartedAtUnixMs is when execution of the call began (unix milliseconds),
	// and DurationMs is how long it took. They let the chat UI show a live timer
	// while a call runs and its duration once it completes (ci#569).
	StartedAtUnixMs int64
	DurationMs      int64
	// Retries is how many extra attempts the call needed after a transient
	// environmental failure, and BudgetExempt marks a failed call that was
	// exempted from the agent's failed-tool budget (ci#688). Both are surfaced
	// in the message metadata so a bursty sandbox/host condition is visible in
	// the transcript instead of only in the backend log.
	Retries      int
	BudgetExempt bool
	// SandboxCapacity marks a failed provisioning call whose sandbox the
	// scheduler could not place because the node ran out of capacity (ci#691).
	// Such a call is budget-exempt like any transient failure, and it is
	// reported separately so a saturated node is visible in the transcript.
	SandboxCapacity bool
	// Reason is the optional human-readable "why this call" text the model
	// attached to the call (ci#723). It is surfaced on the call row so a
	// multi-tool coder turn reads as a narrated session instead of a bare
	// stack of call rows.
	Reason string
}

// IsTerminalToolCallStatus reports whether a tool-call status means the call
// will not produce any further timing. Only a terminal call reports a recorded
// duration, so an ongoing call keeps ticking instead of freezing at 0ms.
func IsTerminalToolCallStatus(status string) bool {
	switch status {
	case ToolCallStatusSucceeded, ToolCallStatusFailed, ToolCallStatusPendingConfirmation:
		return true
	default:
		return false
	}
}

// toolCallTimingFields builds the per-call timing fields the chat UI renders
// (ci#569): `started_at` lets the widget tick while the call runs, and
// `duration_ms` is the recorded execution time once the call finished.
//
// A completed call reports its duration even when it was zero — a cached
// (already executed) call finishes instantly — because the widget must show
// "0ms" rather than inventing an elapsed time from the start stamp. An ongoing
// call never reports a duration: its duration field is still zero and would
// freeze the live timer.
func toolCallTimingFields(status string, startedAtUnixMs, durationMs int64) map[string]interface{} {
	fields := map[string]interface{}{}
	if startedAtUnixMs > 0 {
		fields["started_at"] = startedAtUnixMs
	}
	if durationMs > 0 || (IsTerminalToolCallStatus(status) && startedAtUnixMs > 0) {
		fields["duration_ms"] = durationMs
	}
	return fields
}

const (
	ToolCallStatusOngoing             = "ongoing"
	ToolCallStatusSucceeded           = "succeeded"
	ToolCallStatusFailed              = "failed"
	ToolCallStatusPendingConfirmation = "pending_confirmation"
	// Fleet-wide floor for the per-turn tool-call budget. The effective cap is
	// the maximum of the chat snapshot, the chat/bot config and this default, so
	// a higher floor raises chats that were created with the old 100-call cap
	// without losing an explicitly declared larger budget (ci#709).
	DefaultToolCallMaxTotal           = 500
	DefaultToolCallMaxFailed          = 20
	DefaultContextRetryTailMessages   = 14
	DefaultToolResultMaxCharsForModel = 12000

	// Context-window retry (ci#394 gap 7). When a provider rejects a request for
	// exceeding the context window the tool loop trims the history and retries.
	// A single cut is often not enough for a long session and a cut that lands
	// inside a tool-call/tool-result pair yields a request the provider rejects
	// outright, so the retry shrinks in rounds down to a floor, repairing the
	// tool pairing after every cut and finally falling back to truncating
	// oversized message contents when the message count cannot be reduced
	// further.
	contextRetryShrinkRounds      = 4
	contextRetryTailFloorMessages = 4
	contextRetryMaxMessageChars   = 4000
)

// emptyFinalNudgeStreakLimit is the number of consecutive empty-final turns of
// an interaction after which the tool loop stops asking for a summary and
// settles the turn as TurnEndedEmptyFinalText instead (ci#1065). The first
// empty final is nudged once; from the second consecutive one the turn is
// reported and AutoContinue stops retrying it.
const emptyFinalNudgeStreakLimit = 2

// emptyFinalStreakConfigKey is the chat-config key the auto-continue loop
// persists the consecutive empty-final streak under (see
// backend/api/chats/AutoContinue.go). The literal is duplicated there because
// of the import direction between the two packages.
const emptyFinalStreakConfigKey = "auto_continue_empty_final_streak"

// emptyFinalStreakMetadata is the message-metadata key the finished turn stamps
// its empty-final streak under, so the loop can decide to report a streak
// instead of retrying it (ci#1065). Mirrored in backend/api/chats.
const emptyFinalStreakMetadata = "empty_final_streak"

// emptyFinalNotice is the single synthetic user message the tool loop appends
// when a turn would settle without any final assistant text (ci#1065). It is
// deliberately short and asks for prose only, because the failure it repairs is
// a model that kept calling tools and then stopped before reporting.
const emptyFinalNotice = "You stopped without a final answer. Reply with a one-paragraph summary of what you did in this turn, in plain text, and do not call any tools."

// emptyFinalGuard is the per-turn state of the ci#1065 empty-final repair: it
// decides whether the loop may still ask the model for a summary, how an empty
// final round has to be reported, and it tracks how many turns of the
// interaction ended empty in a row.
type emptyFinalGuard struct {
	// nudged records that the single synthetic summary request of this turn was
	// already sent.
	nudged bool
	// streak is the number of consecutive turns of the interaction that ended
	// without a final summary, including this one once it does.
	streak int
}

// isEmptyFinalRound reports whether a round that is about to settle the turn is
// an empty final: the turn ran at least one tool call but the round carries no
// user-visible assistant text. `reasoning_content` never reaches aiResponse
// (provider reasoning is framed on the separate in-band channel), so a
// reasoning-only round is empty here by construction.
func isEmptyFinalRound(totalToolCalls int, aiResponse string) bool {
	return totalToolCalls > 0 && strings.TrimSpace(aiResponse) == ""
}

// nudge reports whether the loop may still ask for a summary, and consumes the
// nudge if it may. The request is hard-capped at one per turn, and it is
// suppressed once the interaction already ended empty
// emptyFinalNudgeStreakLimit times in a row: a model that keeps ending empty
// must be reported instead of nudged forever.
func (g *emptyFinalGuard) nudge() bool {
	if g == nil || g.nudged || g.streak >= emptyFinalNudgeStreakLimit {
		return false
	}
	g.nudged = true
	g.streak++
	return true
}

// settleReason is the terminal reason of an empty final round: once the single
// nudge was spent (or refused by the streak limit) the turn is reported as
// TurnEndedEmptyFinalText instead of TurnEndedCompleted, so the reader can
// explain the missing summary rather than finishing on an empty message.
func (g *emptyFinalGuard) settleReason() string {
	if g == nil {
		return TurnEndedCompleted
	}
	if g.nudged || g.streak >= emptyFinalNudgeStreakLimit {
		return TurnEndedEmptyFinalText
	}
	return TurnEndedCompleted
}

// reported records a turn that settled with real assistant text: the
// interaction is reporting its work again, so the empty-final streak is over.
func (g *emptyFinalGuard) reported() {
	if g != nil {
		g.streak = 0
	}
}

// reasoningChunkPrefix marks an in-band chunk on the single string chunk
// channel that carries provider reasoning (OpenRouter `delta.reasoning`, or the
// common `reasoning_content` alias) rather than user-visible assistant content.
// Framing it in-band lets the reasoning ride the one existing channel into the
// thinking/timeline pipeline without changing the streaming signatures that many
// callers and tests depend on (ci#852). The NUL-delimited sentinel cannot occur
// in model content, and the consumer strips it before anything is rendered or
// persisted.
const reasoningChunkPrefix = "\x00\x01reasoning\x01\x00"

type ToolCallsResult struct {
	ToolCalls []ToolCall
}

// printToolDefinition dumps one tool definition at debug level. It used to
// write to stdout, which bypassed LOG_LEVEL entirely and made every chat
// interaction print the full registry regardless of the configured level.
func printToolDefinition(tool Tool) {
	logging.Debugf("=== TOOL DEFINITION ===")
	logging.Debugf("Name: %s", tool.GetToolName())
	logging.Debugf("Type: %s", tool.GetToolType())
	logging.Debugf("Description: %s", tool.GetToolDescription())
	logging.Debugf("Requires Init: %v", tool.GetRequiresInit())
	logging.Debugf("Requires Confirmation: %v", tool.GetRequiresConfirmation())

	// Parameters.
	logging.Debugf("Parameters:")
	params := tool.GetToolParameters()
	paramsJson, _ := json.MarshalIndent(params, "  ", "  ")
	logging.Debugf("  %s", string(paramsJson))

	// The constructed tool definition.
	toolDef, _ := json.MarshalIndent(tool.ConstructTool(), "  ", "  ")
	logging.Debugf("Full Tool Definition:")
	logging.Debugf("  %s", string(toolDef))
	logging.Debugf("=====================")
}

func buildConfirmationSuggestion(toolName string, toolInput interface{}, continueAfterExecute bool) string {
	return buildConfirmationSuggestionWithContract(
		toolName,
		toolInput,
		tooldefs.NewConfirmationContract(true, false, "", continueAfterExecute),
		"",
	)
}

// buildConfirmationSuggestionWithContract builds the stored tool result of a
// call that paused for user confirmation (ci#1116, ci#1688).
//
// It carries both halves of the pause in one payload:
//
//   - the legacy confirm-action keys (type/tool_name/tool_input/status/...), so
//     existing clients and the confirm/reject API keep working unchanged;
//   - the unified confirmation contract under `confirmation_contract`, so a
//     consumer can render *why* the call is paused and whether the approval
//     request belongs in its own message;
//   - the model-facing pause result under `pause_result`, which is the same
//     text the model is handed for the interrupted call. Keeping it on the row
//     means the replay path (confirmationResultForModel) can return exactly what
//     the model already saw instead of re-deriving it, so the replayed prompt
//     prefix stays byte-identical and the provider prompt cache still hits.
func buildConfirmationSuggestionWithContract(toolName string, toolInput interface{}, contract tooldefs.ConfirmationContract, pauseModelResult string) string {
	payload := map[string]interface{}{
		"type":                  "confirm-action",
		"requires_confirmation": true,
		"tool_name":             toolName,
		"target_tool_name":      toolName,
		"tool_input":            toolInput,
		"status":                "pending_confirmation",
	}
	if contract.RequireAdminPassword {
		payload["requires_admin_password"] = true
		if prompt := strings.TrimSpace(contract.AdminPasswordPrompt); prompt != "" {
			payload["admin_password_prompt"] = prompt
		}
	}
	if contract.ContinueAfterExecute {
		payload["continue_after_execute"] = true
	}
	if encoded, err := json.Marshal(contract); err == nil {
		var contractPayload map[string]interface{}
		if err := json.Unmarshal(encoded, &contractPayload); err == nil && len(contractPayload) > 0 {
			payload["confirmation_contract"] = contractPayload
		}
	}
	if trimmed := strings.TrimSpace(pauseModelResult); trimmed != "" {
		payload["pause_result"] = trimmed
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		if contract.ContinueAfterExecute {
			return "{\"type\":\"confirm-action\",\"requires_confirmation\":true,\"status\":\"pending_confirmation\",\"continue_after_execute\":true}"
		}
		return "{\"type\":\"confirm-action\",\"requires_confirmation\":true,\"status\":\"pending_confirmation\"}"
	}
	return string(encoded)
}

// buildConfirmationPauseModelResult builds the tool result the model sees for a
// call that was paused for user confirmation (ci#1116).
//
// The stored result of such a call is the machine-readable confirm-action
// payload (see buildConfirmationSuggestion), which only states
// `"status":"pending_confirmation"`. A model that is handed that payload as its
// tool result does not reliably understand that a human is now in the loop: it
// re-emits the same call, which pauses again, persists another
// "Waiting for your confirmation to run `x`." row and queues another
// continuation - the duplicated prompts and task churn the ticket reports.
//
// A tool can supply its own wording (ConfirmationBlockMessage, eg coder_ask);
// otherwise the shared guidance below is used so every tool gets an explicit
// "this is pending, do not retry, do not fabricate" instruction.
func buildConfirmationPauseModelResult(toolName, blockMessage string) string {
	if trimmed := strings.TrimSpace(blockMessage); trimmed != "" {
		return trimmed
	}
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = "the requested tool"
	} else {
		name = "`" + name + "`"
	}
	return fmt.Sprintf(
		"Confirmation pending: %s was NOT executed. The user has been shown a confirmation prompt for this call and no result exists yet. "+
			"Do not retry or re-issue this call, and do not assume, fabricate or guess its output. "+
			"Stop calling tools, briefly tell the user the call is waiting for their approval, and end your turn - the call runs automatically as soon as they confirm.",
		name,
	)
}

// confirmationResultForModel maps a stored tool result back into the text the
// model should see. A paused call keeps the confirm-action payload on the row
// until the user decides (or forever, if they never do), so replaying it
// verbatim would hide the pending confirmation from later turns; it is
// replaced by the same stable guidance the model got when the turn paused.
// The substitution is deterministic, so the replayed prompt prefix stays
// byte-identical between turns and the provider prompt cache still hits.
func confirmationResultForModel(toolName, stored string) string {
	if !isConfirmActionPayload(stored) {
		return stored
	}
	// ci#1688: the pause result is folded into the payload, so the replay hands
	// the model the exact text it saw when the call paused. That is what keeps
	// the replayed prefix byte-identical when the tool supplied its own block
	// message (the pre-contract path re-derived the generic guidance instead).
	if pause, ok := confirmationPauseResultFromPayload(stored); ok {
		return pause
	}
	return buildConfirmationPauseModelResult(toolName, "")
}

// confirmationPauseResultFromPayload reads the model-facing pause result stored
// inside a confirm-action payload (ci#1688). It returns false for any other
// payload shape, so a payload written before the contract existed still falls
// back to the derived guidance.
func confirmationPauseResultFromPayload(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", false
	}
	if typeValue, _ := payload["type"].(string); typeValue != "confirm-action" {
		return "", false
	}
	pause, _ := payload["pause_result"].(string)
	pause = strings.TrimSpace(pause)
	if pause == "" {
		return "", false
	}
	return pause, true
}

// confirmationContractFromPayload reads the unified contract a paused call
// folded into its confirm-action payload (ci#1688). A payload written before the
// contract existed yields the zero contract, which parses as not_required.
func confirmationContractFromPayload(raw string) tooldefs.ConfirmationContract {
	if strings.TrimSpace(raw) == "" {
		return tooldefs.ConfirmationContract{Outcome: tooldefs.ConfirmationNotRequired}
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return tooldefs.ConfirmationContract{Outcome: tooldefs.ConfirmationNotRequired}
	}
	if typeValue, _ := payload["type"].(string); typeValue != "confirm-action" {
		return tooldefs.ConfirmationContract{Outcome: tooldefs.ConfirmationNotRequired}
	}
	contractValue, ok := payload["confirmation_contract"]
	if !ok {
		return tooldefs.ConfirmationContract{Outcome: tooldefs.ConfirmationNotRequired}
	}
	encoded, err := json.Marshal(contractValue)
	if err != nil {
		return tooldefs.ConfirmationContract{Outcome: tooldefs.ConfirmationNotRequired}
	}
	return tooldefs.ParseConfirmationContract(string(encoded))
}

func buildToolErrorPlaceholder(toolName string, runErr error) string {
	if runErr == nil {
		return fmt.Sprintf("Tool %s failed. Please continue without tool output.", toolName)
	}
	return fmt.Sprintf(
		"Tool %s failed with error: %s. Please continue and provide the best possible response without this tool result.",
		toolName,
		runErr.Error(),
	)
}

// buildTransientToolErrorPlaceholder builds the model-facing result of a call
// that failed for an *environmental* reason and already exhausted its retries
// (ci#688). It tells the model three things it cannot infer from the bare
// error: the failure was infrastructure rather than its own arguments, it did
// not consume the failed-tool budget, and retrying after a short wait (or
// moving on) is the right response instead of abandoning the task.
func buildTransientToolErrorPlaceholder(toolName string, runErr error, attempts int) string {
	reason := "unknown error"
	if runErr != nil {
		reason = runErr.Error()
	}
	return fmt.Sprintf(
		"Tool %s failed with an environment/infrastructure error after %d attempt(s): %s. "+
			"This is not caused by your arguments and it does NOT count against your failed-tool budget. "+
			"Retry the call after a short wait (the underlying sandbox/host condition is usually transient) or continue with another step.",
		toolName,
		attempts,
		reason,
	)
}

func isConfirmActionPayload(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return false
	}
	typeValue, _ := payload["type"].(string)
	return typeValue == "confirm-action"
}

func toolRequest(host string, model string, backend string, messages []map[string]string, tools []interface{}, apiKey string) (<-chan ToolCallsResult, <-chan *TokenUsage, <-chan error) {
	// Channel for tool calls result
	toolCallsChan := make(chan ToolCallsResult)
	// Channel for usage info
	usageChan := make(chan *TokenUsage)
	// Channel for errors
	errChan := make(chan error, 1)

	go func() {
		defer close(toolCallsChan)
		defer close(usageChan)
		defer close(errChan)

		requestBody := map[string]interface{}{
			"model":    model,
			"messages": messages,
			"tools":    tools,
		}

		// Convert the request body to JSON
		jsonData, err := json.Marshal(requestBody)
		if err != nil {
			errChan <- fmt.Errorf("failed to marshal request body: %w", err)
			return
		}

		// Create the HTTP request
		req, err := http.NewRequest(
			"POST",
			fmt.Sprintf("%s/chat/completions", host),
			bytes.NewBuffer(jsonData),
		)
		if err != nil {
			errChan <- fmt.Errorf("failed to create request: %w", err)
			return
		}

		// Set headers
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", apiKey))
		// Identify the harness to the provider: User-Agent on every request,
		// plus OpenRouter app attribution when the endpoint is OpenRouter.
		providerregistry.ApplyAttributionForEndpoint(req, backend, host)

		// Construct an HTTP client with a timeout
		client := &http.Client{Timeout: 30 * time.Second}

		// Perform the request
		resp, err := client.Do(req)
		if err != nil {
			errChan <- fmt.Errorf("request failed: %w", err)
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			bodyBytes, _ := io.ReadAll(resp.Body)
			errChan <- fmt.Errorf("non-200 response: %d %s",
				resp.StatusCode, string(bodyBytes))
			return
		}

		// Pretty print response body for debugging.
		bodyBytes, _ := io.ReadAll(resp.Body)
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, bodyBytes, "", "    "); err == nil {
			logging.Debugf("Response body:\n%s", prettyJSON.String())
		}

		// Create new reader from the body bytes for further processing
		resp.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))

		// Read and parse the response
		var response struct {
			Choices []struct {
				Message struct {
					ToolCalls []struct {
						Function struct {
							Name      string          `json:"name"`
							Arguments json.RawMessage `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Usage *TokenUsage `json:"usage"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			errChan <- fmt.Errorf("failed to decode response: %w", err)
			return
		}

		// Send usage information if present
		if response.Usage != nil {
			logging.Debugf("Token usage - Prompt: %d, Completion: %d, Total: %d",
				response.Usage.PromptTokens,
				response.Usage.CompletionTokens,
				response.Usage.TotalTokens)
			usageChan <- response.Usage
		}

		// Extract tool calls from the response
		var result ToolCallsResult
		if len(response.Choices) > 0 && len(response.Choices[0].Message.ToolCalls) > 0 {
			for _, toolCall := range response.Choices[0].Message.ToolCalls {
				var toolInput interface{}
				if err := json.Unmarshal(toolCall.Function.Arguments, &toolInput); err != nil {
					errChan <- fmt.Errorf("failed to parse tool arguments: %w", err)
					return
				}

				result.ToolCalls = append(result.ToolCalls, ToolCall{
					ToolName:  toolCall.Function.Name,
					ToolInput: toolInput,
				})
			}
		}

		toolCallsChan <- result
	}()

	return toolCallsChan, usageChan, errChan
}

// streamChatCompletion demonstrates how to make a streaming request to OpenAI's
// chat/completions endpoint. It returns two channels:
//  1. chunks: a channel of text chunks that arrive from the stream
//  2. usage: a channel for usage information (if any occur)
//  3. errs: a channel for errors (if any occur)
func streamChatCompletion(
	ctx context.Context,
	host string,
	model string,
	backend string,
	toolCallMaxTotal int,
	toolCallMaxFailed int,
	messages []map[string]interface{},
	tools []interface{},
	toolMap map[string]Tool,
	apiKey string,
	interactionStartTools []string,
	interactionCompleteTools []string,
	handler *MsgmateHandler,
	samplingParams SamplingParams,
	retryOpts ProviderRetryOptions,
	meta providerRequestMeta,
) (<-chan string, <-chan *TokenUsage, <-chan ToolCall, <-chan error) {
	chunkChan := make(chan string)
	usageChan := make(chan *TokenUsage)
	toolChan := make(chan ToolCall)
	errChan := make(chan error, 1)

	go func() {
		defer close(chunkChan)
		defer close(usageChan)
		defer close(toolChan)
		defer close(errChan)

		// Execute interaction_start tools at the beginning
		if len(interactionStartTools) > 0 {
			logging.Debugf("Executing %d interaction_start tools", len(interactionStartTools))
			for _, toolName := range interactionStartTools {
				// Extract the actual tool name after the prefix
				actualToolName := strings.TrimPrefix(toolName, "interaction_start:")
				logging.Debugf("Executing interaction_start tool: %s %s", toolName, actualToolName)

				// Execute the function using the handler if available
				if handler != nil {
					tool, exists := toolMap[toolName]
					if !exists {
						logging.Warnf("Warning: Tool '%s' not found in toolMap", actualToolName)
						continue
					}

					toolResult, err := tool.RunTool(map[string]interface{}{})
					if err != nil {
						logging.Errorf("Error executing interaction_start tool %s: %v", actualToolName, err)
						continue
					}
					logging.Debugf("Successfully executed interaction_start tool %s with result: %v", actualToolName, toolResult)
				} else {
					logging.Debugf("No handler available, would execute interaction_start tool: %s", actualToolName)
				}
			}
		}

		// Add verbose logging of all tools
		logging.Debugf("=== REGISTERED TOOLS ===")
		for toolName, tool := range toolMap {
			logging.Debugf("Tool registered: %s", toolName)
			printToolDefinition(tool)
		}
		logging.Debugf("=======================")

		if toolCallMaxTotal < 1 {
			toolCallMaxTotal = DefaultToolCallMaxTotal
		}
		if toolCallMaxFailed < 1 {
			toolCallMaxFailed = DefaultToolCallMaxFailed
		}
		// ci#709: the caller resolves the per-chat tool-call budget (snapshot,
		// chat config, the bot's *current* config, default) and hands it over, so
		// raising the caps on a bot reaches chats that already exist. A direct
		// caller without a budget keeps its explicit arguments.
		if meta.Budget != nil {
			if meta.Budget.MaxTotal > 0 {
				toolCallMaxTotal = meta.Budget.MaxTotal
			}
			if meta.Budget.MaxFailed > 0 {
				toolCallMaxFailed = meta.Budget.MaxFailed
			}
		}

		currentMessages := messages
		totalToolCalls := 0
		failedToolCalls := 0
		// transientToolFailures counts the calls that failed for an
		// environmental reason and were therefore exempted from the
		// failed-tool budget (ci#688). They are reported separately so a
		// saturated sandbox pool is visible without aborting the turn.
		transientToolFailures := 0
		// sandboxCapacityFailures counts the subset of the above that the
		// scheduler rejected for node capacity (ci#691), so a saturated node
		// is visible in the completion payload on its own.
		sandboxCapacityFailures := 0
		// ci#724: budgetExemptToolCalls counts the calls of this turn that
		// were bookkeeping rather than work (`coder_schedule`) and therefore
		// did not consume the total tool-call budget. They are reported
		// separately so a turn that re-armed its own next pulse is readable
		// from the outcome.
		budgetExemptToolCalls := 0
		// ci#680: the context budget of this turn (the caller resolves it from
		// the chat config and the deployment env) and the running count of tool
		// results this turn's per-tool output budget cut.
		contextBudget := meta.Context.WithDefaults()
		// ci#1362: per-chat de-duplication of repeated tool results (an
		// already-read file is answered with a change digest instead of the
		// full body).
		toolResultDedupe := toolResultDedupeForChat(meta.ChatUUID)
		truncatedToolResults := 0
		lastContextReport := ContextUsageReport{}
		processedToolIds := make(map[string]bool)            // Track processed tool IDs
		toolCallDetails := make([]map[string]interface{}, 0) // Track detailed tool call information
		executedToolResults := make(map[string]string)
		aiResponseComplete := false
		emptyContinuationRetried := false
		malformedInlineToolCallRetried := false
		inlineImageFallbackRetried := false
		// ci#1065: a turn must never settle on an empty final message. A round
		// that would settle the turn while the turn already ran tool calls and
		// its assistant content is empty (provider reasoning does not count as
		// content, it never reaches aiResponse) gets exactly one synthetic
		// short user message asking for a one-paragraph summary with no
		// further tool calls. The nudge is capped at one per turn, and it is
		// suppressed once the interaction already ended empty
		// emptyFinalNudgeStreakLimit times in a row, because a model that
		// keeps ending empty must be reported instead of nudged forever.
		emptyFinal := &emptyFinalGuard{streak: meta.EmptyFinalStreak}

		// ci#1949: per-turn loop/budget steering: a nudge before the tool-call
		// cap and one final summary round at the cap. Configured from the
		// environment; see loop_steering.go.
		loopSteer := LoopSteeringFromEnv()
		nudgeEmptyFinal := func() bool {
			if !emptyFinal.nudge() {
				return false
			}
			currentMessages = append(currentMessages, map[string]interface{}{
				"role":    "user",
				"content": emptyFinalNotice,
			})
			logging.Debugf(
				"Turn would settle on empty final text after %d tool call(s); asking once for a summary (empty-final streak %d)",
				totalToolCalls, emptyFinal.streak,
			)
			return true
		}
		emptyFinalReason := emptyFinal.settleReason

		var toolCallResult *toolCallResult
		var err error

		// ci#709: the tool-call budget of this turn, plus a recorder for how the
		// turn ended. The reader reports the reason and the consumed/remaining
		// counters as structured state, so a turn that stops after many tool
		// calls never has to be explained by an error string alone.
		budget := turnBudgetFromMeta(meta, toolCallMaxTotal, toolCallMaxFailed)
		recordOutcome := func(reason string) {
			if meta.Outcome == nil {
				return
			}
			meta.Outcome.Reason = reason
			meta.Outcome.ToolCalls = totalToolCalls
			meta.Outcome.FailedToolCalls = failedToolCalls
			meta.Outcome.TransientFailures = transientToolFailures
			meta.Outcome.SandboxCapacityFailures = sandboxCapacityFailures
			// ci#724: calls of a bookkeeping tool (`coder_schedule`) are
			// deliberately not charged to the total tool-call budget.
			meta.Outcome.BudgetExemptCalls = budgetExemptToolCalls
			meta.Outcome.Budget = budget
			// ci#680: the context/token usage of the last request the turn sent
			// travels with the outcome, so the chat metadata and the
			// `coder_context` tool report the real numbers.
			meta.Outcome.Context = lastContextReport
		}

		for {
			// A stop signal aborts the whole tool loop: once the context is
			// cancelled neither the provider request nor any further tool body
			// may run, so the already-dispatched turn cannot keep emitting
			// results after the user pressed stop.
			if ctxErr := ctx.Err(); ctxErr != nil {
				recordOutcome(TurnEndedCancelled)
				errChan <- ctxErr
				return
			}
			// ci#1949: loop/budget steering (see loop_steering.go). Close to the
			// cap the agent is nudged to stop calling tools and write its summary
			// while it still has budget, instead of discovering the wall at
			// maxTotal/maxTotal.
			if loopSteer.Check(totalToolCalls, toolCallMaxTotal) == LoopSteerNudge {
				if loopSteer.ApplyNudge(&currentMessages) {
					logging.Debugf(
						"Loop steering: turn at %d/%d tool call(s); asked the agent to wrap up (nudge %d)",
						totalToolCalls, toolCallMaxTotal, loopSteer.Nudges(),
					)
				}
			}
			// The cap stays a hard stop: the budget is never exceeded and the
			// terminal text is resolved to a non-empty summary (ci#709).
			if totalToolCalls >= toolCallMaxTotal {
				recordOutcome(TurnEndedToolCallCap)
				errChan <- newToolCallCapError(toolCallCapErrorKindTotal, toolCallMaxTotal, totalToolCalls, failedToolCalls)
				return
			}
			if failedToolCalls >= toolCallMaxFailed {
				recordOutcome(TurnEndedFailedToolCallCap)
				errChan <- newToolCallCapError(toolCallCapErrorKindFailed, toolCallMaxFailed, totalToolCalls, failedToolCalls)
				return
			}

			// ci#1086: the whole budget guard (notice reserve -> compaction ->
			// notice injection -> belt-and-braces re-compaction -> usage record)
			// lives in CompactAndReportContext, so a client that bypasses this
			// loop can run exactly the same step instead of silently skipping it.
			// ci#1362: one de-duplication turn per provider round, so a digest
			// can say when the content was delivered.
			toolResultDedupe.beginTurn()
			currentMessages, lastContextReport = CompactAndReportContext(currentMessages, meta.ChatUUID, contextBudget, truncatedToolResults)

			// Make initial request (with provider retries when enabled).
			logging.Debugf("\n=== STARTING NEW REQUEST ROUND ===")
			logging.Debugf("Current tool-call counts: total=%d/%d failed=%d/%d", totalToolCalls, toolCallMaxTotal, failedToolCalls, toolCallMaxFailed)
			logging.Debugf("Context budget: %d/%d chars (~%d tokens, %d%%)", lastContextReport.UsedChars, lastContextReport.BudgetChars, lastContextReport.EstimatedTokens, lastContextReport.UsedPercent)
			maxAttempts := effectiveProviderRetryAttempts(retryOpts)
			attempts := 0
			for {
				attempts++
				toolCallResult, err = processStreamingRequest(
					ctx, host, model, backend, currentMessages, tools, toolMap, apiKey,
					executedToolResults,
					chunkChan, usageChan, toolChan, errChan,
					samplingParams,
					providerRequestMeta{
						ChatUUID:             meta.ChatUUID,
						TrackUsage:           meta.TrackUsage,
						Attempt:              attempts,
						ProviderAdmission:    meta.ProviderAdmission,
						ProviderAdmissionKey: meta.ProviderAdmissionKey,
					},
				)
				if err == nil {
					break
				}
				// A cancelled context is terminal: never retry (which would
				// re-run the generation after a stop).
				if ctx.Err() != nil {
					break
				}
				// A provider/model that rejects multimodal image tool content
				// must not fail the whole turn: retry once with the images
				// stripped back to their text summaries plus an explicit note.
				if !inlineImageFallbackRetried && isInlineImageRejectedError(err) {
					if stripped, changed := stripInlineImagesForProviderRetry(currentMessages, err.Error()); changed {
						inlineImageFallbackRetried = true
						currentMessages = stripped
						logging.Warnf("Provider rejected inline image tool content; retrying once with text summaries: %v", err)
						continue
					}
				}
				// Never retry mid-stream failures (they may have already
				// emitted partial output) or context-window errors (they have
				// their own trim-and-retry handling below).
				if isContextWindowExceededError(err) || !isPreStreamProviderFailure(err) || !isRetryableProviderRequestError(err) {
					break
				}
				if attempts >= maxAttempts {
					break
				}
				delay := providerRetryBackoffDelay(attempts, retryOpts.BaseBackoff, retryOpts.MaxBackoff)
				if isProviderKeyLimitError(err) && delay < providerKeyLimitBackoffFloor {
					// ci#1288: a per-key spend limit only clears when the key's
					// budget is raised or rotated, so the retry must not burn the
					// remaining attempts in seconds; back off on the slow scale
					// of the operator action.
					delay = providerKeyLimitBackoffFloor
				}
				retryAt := time.Now().Add(delay)
				logging.Debugf(
					"Provider request failed (attempt %d/%d): %v; retrying in %s",
					attempts, maxAttempts, err, delay,
				)
				if retryOpts.OnRetryAttempt != nil {
					retryOpts.OnRetryAttempt(attempts, maxAttempts, err, retryAt)
				}
				// Wait for the backoff, but abandon it immediately if the user
				// stops the response.
				select {
				case <-ctx.Done():
				case <-time.After(delay):
				}
				if ctx.Err() != nil {
					err = ctx.Err()
					break
				}
			}
			// Record how many attempts were made so the final error message
			// can describe the retries.
			if preErr, ok := err.(*ProviderRequestError); ok {
				preErr.Attempts = attempts
			}
			if err != nil && ctx.Err() == nil && isContextWindowExceededError(err) {
				// Progressive shrink (ci#394 gap 7). Each round cuts a larger
				// tail (never the leading system messages, so an injected
				// compaction summary survives) and repairs the tool-call /
				// tool-result pairing so the retried request stays valid; when
				// the message count can no longer be reduced, oversized message
				// contents are truncated instead.
				//
				// ci#680: the proactive budget guard below should already have
				// kept the request under the budget, so reaching this path means
				// the provider window is smaller than the character budget
				// assumes (or a single message alone exceeds it). The rounds
				// still run, so a deployment with a tiny window keeps working
				// without a config change.
				for round := 0; round <= contextRetryShrinkRounds; round++ {
					shrunkMessages, shrunk := shrinkMessagesForContextRetry(currentMessages, round)
					if !shrunk {
						shrunkMessages, shrunk = shrinkOversizedContextMessages(currentMessages, contextRetryMaxMessageChars)
					}
					if !shrunk {
						break
					}
					logging.Debugf(
						"Context window exceeded; retrying with trimmed history (%d -> %d messages, round %d)",
						len(currentMessages),
						len(shrunkMessages),
						round,
					)
					currentMessages = shrunkMessages
					toolCallResult, err = processStreamingRequest(
						ctx, host, model, backend, currentMessages, tools, toolMap, apiKey,
						executedToolResults,
						chunkChan, usageChan, toolChan, errChan,
						samplingParams,
						providerRequestMeta{
							ChatUUID:             meta.ChatUUID,
							TrackUsage:           meta.TrackUsage,
							Attempt:              attempts + 1,
							ProviderAdmission:    meta.ProviderAdmission,
							ProviderAdmissionKey: meta.ProviderAdmissionKey,
						},
					)
					if err == nil || ctx.Err() != nil || !isContextWindowExceededError(err) {
						break
					}
				}
			}
			// An inline tool-call block from which no call could be recovered is
			// intermittent provider corruption; retry the round once so the
			// model can re-emit a well-formed call instead of abandoning the
			// task (ci#428).
			if err != nil && ctx.Err() == nil && errors.Is(err, errMalformedInlineToolCall) && !malformedInlineToolCallRetried {
				malformedInlineToolCallRetried = true
				logging.Debugf("Model emitted an unrecoverable inline tool-call block; retrying once")
				continue
			}
			if err != nil {
				recordOutcome(TurnEndedProviderError)
				errChan <- err
				return
			}

			// If no tool was used, the AI has finished its response
			if !toolCallResult.usedTool {
				aiResponseComplete = true
			}

			// If we encountered an error, we're done
			if toolCallResult.err != nil {
				logging.Errorf("Error: %v", toolCallResult.err)
				recordOutcome(TurnEndedNoUsableCall)
				return
			}

			// A post-confirmation continuation that produces neither text nor a
			// tool call is useless and is often a truncated provider emission;
			// retry it once before giving up so an intermittent blip does not
			// silently abandon the remaining task steps (ci#428). A round whose
			// only output was a leaked context-compaction transcript is in the
			// same class: the transcript was stripped (ci#562), so the turn has
			// no usable answer either and is worth exactly one retry.
			if aiResponseComplete && !emptyContinuationRetried &&
				strings.TrimSpace(toolCallResult.aiResponse) == "" &&
				(meta.PostConfirmationContinuation || toolCallResult.compactionOnly) {
				emptyContinuationRetried = true
				aiResponseComplete = false
				logging.Debugf(
					"Assistant round produced no usable text (post-confirmation continuation: %t, leaked compaction transcript: %t); retrying once",
					meta.PostConfirmationContinuation,
					toolCallResult.compactionOnly,
				)
				continue
			}

			// The retry after a leaked transcript produced another transcript:
			// the round has no answer and nothing left to retry. Report it as a
			// generation failure so the turn ends with a clear, human-readable
			// error (the work already done is kept) instead of finishing on an
			// empty message (ci#562).
			if aiResponseComplete && toolCallResult.compactionOnly &&
				strings.TrimSpace(toolCallResult.aiResponse) == "" && emptyContinuationRetried {
				recordOutcome(TurnEndedProviderError)
				errChan <- errLeakedCompactionTranscript
				return
			}

			// If AI response is complete and no more tools are being called, execute completion tools
			if aiResponseComplete {
				// Execute interaction_complete tools before finishing
				if len(interactionCompleteTools) > 0 {
					logging.Debugf("Executing %d interaction_complete tools", len(interactionCompleteTools))
					for _, toolName := range interactionCompleteTools {
						// Extract the actual tool name after the prefix
						actualToolName := strings.TrimPrefix(toolName, "interaction_complete:")
						logging.Debugf("Executing interaction_complete tool: %s", actualToolName)

						// Execute the function using the handler if available
						if handler != nil {
							tool, exists := toolMap[toolName]
							if !exists {
								logging.Warnf("Warning: Tool '%s' not found in toolMap", actualToolName)
								continue
							}

							// Prepare detailed completion data
							completionData := map[string]interface{}{
								"completed": true,
								"timestamp": time.Now().Format(time.RFC3339),
							}

							// Add information about tools that were called
							if len(processedToolIds) > 0 {
								toolsCalled := make([]string, 0, len(processedToolIds))
								for toolId := range processedToolIds {
									toolsCalled = append(toolsCalled, toolId)
								}
								completionData["tools_called"] = toolsCalled
								completionData["tools_count"] = len(toolsCalled)
							}

							// Add detailed tool call information
							if len(toolCallDetails) > 0 {
								completionData["tool_call_details"] = toolCallDetails
							}

							// Add the actual AI response content from the toolCallResult
							if toolCallResult.aiResponse != "" {
								completionData["last_ai_message"] = toolCallResult.aiResponse
								completionData["last_message_role"] = "assistant"
							} else {
								// Fallback to last message in conversation if no AI response captured
								if len(currentMessages) > 0 {
									lastMessage := currentMessages[len(currentMessages)-1]
									if content, ok := lastMessage["content"].(string); ok && content != "" {
										completionData["last_ai_message"] = content
									}
									if role, ok := lastMessage["role"].(string); ok {
										completionData["last_message_role"] = role
									}
								}
							}

							completionData["tool_call_total_count"] = totalToolCalls
							completionData["tool_call_failed_count"] = failedToolCalls
							completionData["tool_call_max_total"] = toolCallMaxTotal
							completionData["tool_call_max_failed"] = toolCallMaxFailed
							// ci#688: transient/environmental failures are
							// budget-exempt, so report them separately.
							completionData["tool_call_transient_failed_count"] = transientToolFailures
							// ci#691: of those, the ones the scheduler rejected
							// for node capacity, so a saturated node is visible.
							completionData["tool_call_sandbox_capacity_failed_count"] = sandboxCapacityFailures
							// ci#724: calls that were bookkeeping rather than
							// work (`coder_schedule`) do not consume the
							// total tool-call budget; report them separately
							// so a self-re-arming turn is readable.
							completionData["tool_call_budget_exempt_count"] = budgetExemptToolCalls

							// ci#1362: how much tool output the tool-result
							// de-duplication kept out of the transcript (the
							// measured effect of the digest/delta path).
							if dedupeStats, ok := ToolResultDedupeStatsForChat(meta.ChatUUID); ok && dedupeStats.Deduped > 0 {
								completionData["tool_result_dedupe"] = dedupeStats.Metadata()
							}

							toolResult, err := tool.RunTool(completionData)
							if err != nil {
								logging.Errorf("Error executing interaction_complete tool %s: %v", actualToolName, err)
								continue
							}
							logging.Debugf("Successfully executed interaction_complete tool %s with result: %v", actualToolName, toolResult)
						} else {
							logging.Debugf("No handler available, would execute interaction_complete tool: %s", actualToolName)
						}
					}
				}
				// ci#1065: the turn would settle here. If it already ran tool
				// calls and produced no final assistant text (reasoning-only
				// output is empty by construction: provider reasoning never
				// enters aiResponse), ask once for a one-paragraph summary
				// without tool calls instead of finishing on an empty message.
				// A round that is still empty after that - or one that is not
				// nudged because the interaction already ended empty in a row -
				// settles as TurnEndedEmptyFinalText.
				if isEmptyFinalRound(totalToolCalls, toolCallResult.aiResponse) {
					if nudgeEmptyFinal() {
						aiResponseComplete = false
						continue
					}
					if meta.Outcome != nil {
						meta.Outcome.EmptyFinalStreak = emptyFinal.streak
					}
					recordOutcome(emptyFinalReason())
					return
				}
				if meta.Outcome != nil {
					// A settle with real assistant text clears the streak: the
					// interaction is reporting its work again.
					emptyFinal.reported()
					meta.Outcome.EmptyFinalStreak = emptyFinal.streak
				}
				recordOutcome(TurnEndedCompleted)
				return
			}

			// A round can surface a batch of tool calls. Feed every call of the
			// round back to the model, in emission order and attributed by its
			// call id, so the transcript the model sees is deterministic and
			// matches the calls it made — instead of only the last call of a
			// batch, which left the model guessing which results existed and in
			// what order (ci#655).
			appended, updatedMessages, roundTruncatedResults := appendExecutedToolCalls(ctx, currentMessages, toolCallResult.calls, processedToolIds, contextBudget.Limits, toolResultDedupe)
			currentMessages = updatedMessages
			truncatedToolResults += roundTruncatedResults
			for _, call := range appended {
				details := map[string]interface{}{
					"id":        call.id,
					"name":      call.name,
					"arguments": call.arguments,
					"result":    call.result,
					"status":    call.status,
					"error":     call.error,
					"timestamp": time.Now().Format(time.RFC3339),
				}
				// ci#723: carry the model's optional reason for the call into
				// the turn's completion payload.
				if call.reason != "" {
					details["call_reason"] = call.reason
				}
				if call.retries > 0 {
					details["retries"] = call.retries
				}
				if call.budgetExempt {
					details["budget_exempt"] = true
				}
				// ci#724: a bookkeeping call (`coder_schedule`) is
				// reported but not charged to the total tool-call
				// budget, so the transcript shows why the turn survived
				// past the cap it would otherwise have reached.
				if call.turnBudgetExempt {
					details["turn_budget_exempt"] = true
				}
				// ci#691: a call that could not be scheduled because the node
				// ran out of capacity is reported separately, so the chat
				// shows "the node is out of CPU/memory" instead of a generic
				// tool failure.
				if call.sandboxCapacity {
					details["sandbox_capacity"] = true
				}
				toolCallDetails = append(toolCallDetails, details)
				logging.Debugf("Called tool: %s with result: %v", call.name, call.result)
			}
			// ci#724: charge only the calls that actually did work; a
			// bookkeeping call (see above) never shortens the turn that
			// scheduled it. The exemption is capped per turn so that it
			// can never make the turn unbounded.
			roundCounted, roundBudgetExempt := toolCallBudgetAccounting(appended, budgetExemptToolCalls)
			totalToolCalls += roundCounted
			budgetExemptToolCalls += roundBudgetExempt
			// ci#688: only failures the model can act on consume the
			// failed-tool budget; a transient environmental failure that
			// survived its retries is counted separately, so one bursty
			// sandbox provision cannot abort the interaction.
			roundFailed, roundTransient := toolCallFailureAccounting(appended)
			failedToolCalls += roundFailed
			transientToolFailures += roundTransient
			// ci#691: of those, the ones the scheduler rejected for capacity
			// are surfaced on their own, so a saturated node is visible in the
			// transcript and in the interaction_complete payload.
			sandboxCapacityFailures += sandboxCapacityFailureCount(appended)

			// A round whose every call was already processed (or that surfaced no
			// usable call) would otherwise spin without adding anything to the
			// transcript: finish instead of re-requesting forever.
			if len(appended) == 0 {
				// The loop guard: this round added nothing to the transcript, so
				// the turn must end - record why so the reader can explain it.
				recordOutcome(TurnEndedNoUsableCall)
				return
			}

			// ci#1116: a round that surfaced a confirmable tool call parks this
			// generation instead of finishing it, so the approve/reject decision
			// is delivered back into the *same* turn - the placeholder tool
			// result is replaced in currentMessages and the loop continues -
			// instead of ending here and letting the handler queue a fresh bot
			// reply. The pending signal is the placeholder result's own status,
			// so no extra flag has to be threaded through the loop.
			//
			// ci#1147: a round may surface SEVERAL confirmable calls. Every one
			// of them has to be decided before the turn can continue, so they
			// are parked and awaited one after another (one live park per
			// suspension key, no registry change): parking only the first left
			// the sibling calls on their pending placeholder forever, and the
			// round then fell through to the terminal pause with no follow-up
			// assistant message at all.
			var roundDecided bool
			appended, currentMessages, roundDecided = parkAndAwaitConfirmationRound(
				ctx, suspend.Default(), meta.ChatUUID, appended, toolCallDetails, currentMessages, contextBudget.Limits,
			)
			if roundDecided {
				logging.Debugf("Confirmable tool round fully decided; continuing the same turn")
				continue
			}

			if toolCallResult.stopAfterTool {
				logging.Debugf("Stopping response after confirmable tool call: %s", toolCallResult.toolName)
				recordOutcome(TurnEndedConfirmablePause)
				return
			}

			currentMessagesIndented, _ := json.MarshalIndent(currentMessages, "", "    ")
			logging.Debugf("Current messages: %s", string(currentMessagesIndented))

			// Instead, we'll continue the loop but with logging
			logging.Debugf("Tool processing complete for this round. Continuing conversation...")
			continue
		}
	}()

	return chunkChan, usageChan, toolChan, errChan
}

// executedToolCall is one fully-resolved tool call of a single streaming round.
// A round may surface a batch of calls; they are kept in emission order so the
// caller can feed every result back to the model deterministically (ci#655).
type executedToolCall struct {
	id        string
	name      string
	arguments string
	result    string
	status    string
	error     string
	// reason is the model's optional "why this call" text (ci#723).
	reason string
	// budgetExempt marks a failed call that must not consume the agent's
	// failed-tool budget: a transient environmental failure (sandbox
	// provisioning under load, host resource exhaustion, a connection blip
	// towards the integration host) that survived the retries of ci#688. It is
	// still reported to the model as a failed call, and the total tool-call cap
	// keeps the turn bounded.
	budgetExempt bool
	// turnBudgetExempt marks a call that must not consume the turn's *total*
	// tool-call budget either (ci#724): `coder_schedule` only re-arms a later
	// turn, it does no work, so scheduling the next pulse must not shorten the
	// turn the agent is currently running. The failed-tool budget is not
	// affected — a schedule that cannot be enqueued is a real failure.
	turnBudgetExempt bool
	// retries is how many extra attempts the call needed after a transient
	// failure (0 for the common case).
	retries int
	// sandboxCapacity marks a failed provisioning call whose sandbox the
	// scheduler could not place because the node ran out of capacity (ci#691).
	// It is budget-exempt (a transient environmental failure) and reported
	// separately so a saturated node is visible in the transcript.
	sandboxCapacity bool
}

type toolCallResult struct {
	usedTool          bool
	stopAfterTool     bool
	duplicateToolCall bool
	id                string
	toolName          string
	toolCallMessage   map[string]string
	result            string
	arguments         string
	status            string
	error             string
	err               error
	aiResponse        string
	// compactionOnly records that the round's only output was a leaked
	// context-compaction transcript, which was stripped and must never be
	// persisted as the answer; the loop retries such a round once (ci#562).
	compactionOnly bool
	// repetitionLoop records that the round collapsed into an unbounded
	// repetition loop: the stream was cut off early and the persisted text
	// carries the "stopped: repeated output detected" note instead of the junk
	// (ci#670).
	repetitionLoop bool
	// backpressure records that the round was stopped because provider
	// admission saturation was detected (ci#909): the repeated "error" was a
	// queue timeout. It is the semantic inverse of repetitionLoop — the loop
	// is dropped without the note and the response carries
	// failure_reason=provider_backpressure so the caller reports the
	// saturation itself.
	backpressure bool
	usage        *TokenUsage
	// calls holds every tool call of the round, in the order the model
	// emitted them (ci#655). The singular id/toolName/result/... fields above
	// mirror the last call for backwards compatibility.
	calls []executedToolCall
}

// appendExecutedToolCalls appends, for every executed call that has not already
// been processed, an assistant message carrying exactly that one tool call
// followed by its matching tool-result message — in the order the calls were
// made. That is the transcript the model reads back on the next round, so it
// must be complete, ordered and attributed by call id (ci#655). It returns the
// updated message list and the calls it actually appended, and marks each
// appended id in processed so a repeated id is never fed back twice.
//
// Keeping this in one place makes the "every call of the batch reaches the
// model, in order" contract unit-testable without a live provider.
//
// Every result is hard-truncated at its per-tool output budget (ci#680) before
// it enters the transcript: a `coder_list` of the monorepo or a `coder_bash`
// dump is tens of KB, and a few of them used to blow the provider window and
// kill the turn with "exceeded maximum context". The returned count reports how
// many results were cut, so the turn's usage report can say so.
func appendExecutedToolCalls(
	ctx context.Context,
	currentMessages []map[string]interface{},
	calls []executedToolCall,
	processed map[string]bool,
	limits ToolResultLimits,
	dedupe *toolResultDedupe,
) ([]executedToolCall, []map[string]interface{}, int) {
	messages := currentMessages
	appended := make([]executedToolCall, 0, len(calls))
	truncatedResults := 0
	for _, call := range calls {
		if call.id != "" && processed[call.id] {
			logging.Warnf("Warning: Tool ID %s has already been processed, skipping to avoid duplicate calls", call.id)
			continue
		}
		if call.id != "" {
			processed[call.id] = true
		}

		messages = append(messages, map[string]interface{}{
			"role":         "assistant",
			"tool_call_id": call.id,
			"content":      "",
			"tool_calls": []map[string]interface{}{
				{
					"type": "function",
					"id":   call.id,
					"function": map[string]interface{}{
						"arguments": call.arguments,
						"name":      call.name,
					},
				},
			},
		})

		// ci#1362: an already-delivered result is replaced by a digest (or,
		// for a changed file, by the delta) before it enters the transcript,
		// so a repeat read costs a handful of tokens instead of the whole
		// body. The rewrite never hides content the chat has not seen: the
		// first delivery is always verbatim and `full=true` bypasses it.
		if rewritten, replaced := dedupe.Rewrite(call); replaced {
			call.result = rewritten
		}

		// An inline-image tool result becomes a multimodal `tool` message
		// (text summary + image_url part) and is governed by the separate
		// inline-image budget, never by the text per-tool cap. A plain result
		// keeps the existing string + truncation path unchanged.
		modelContent, imageAttached := InlineImageToolResultContent(call.result, inlineImageBudgetForLimits(limits))
		cut := false
		if imageAttached {
			if call.status == ToolCallStatusFailed {
				if parts, ok := modelContent.([]map[string]interface{}); ok && len(parts) > 0 {
					if summary, ok := parts[0]["text"].(string); ok {
						if framed, ok := agentToolFailureGuidance(ctx, call.name, summary); ok {
							parts[0]["text"] = framed
						}
					}
				}
			}
		} else {
			modelToolResult, wasCut := modelContent.(string)
			if !wasCut {
				modelToolResult = call.result
			}
			modelToolResult, cut = truncateToolResultForTool(modelToolResult, call.name, limits)
			// ci#739: a failed `coder_*` call whose output shows the sandbox
			// toolchain was not on PATH or the private integration modules were
			// never materialized is a workspace-provisioning problem, not a code
			// defect. Append the readiness guidance *after* truncation so the
			// budget can never cut it off, and only for failed calls so a
			// successful run whose output happens to mention a module is untouched.
			if call.status == ToolCallStatusFailed {
				// The readiness guidance is owned by the integration-owned agent
				// turn (HostVersion 5) via its ToolFailureGuidance hook.
				if framed, ok := agentToolFailureGuidance(ctx, call.name, modelToolResult); ok {
					modelToolResult = framed
				}
			}
			modelContent = modelToolResult
		}
		if cut {
			truncatedResults++
			logging.Debugf(
				"Truncated tool result for model context (%d -> %d chars): %s (ci#680 per-tool output budget)",
				len(call.result),
				len(modelContent.(string)),
				call.name,
			)
		}
		messages = append(messages, map[string]interface{}{
			"role":         "tool",
			"tool_call_id": call.id,
			"content":      modelContent,
		})
		appended = append(appended, call)
	}
	return appended, messages, truncatedResults
}

// pendingConfirmationCalls reports the calls of a round that parked the turn on
// a user decision, in emission order. The signal is the placeholder result's own
// status (ToolCallStatusPendingConfirmation), so the tool loop needs no extra
// flag threaded through it to know that a round paused instead of finishing.
//
// ci#1147: a round can surface more than one confirmable call. All of them are
// returned so the caller parks each one; returning only the first left the
// siblings pending forever and made the whole round end without a follow-up.
func pendingConfirmationCalls(calls []executedToolCall) []executedToolCall {
	var pending []executedToolCall
	for _, call := range calls {
		if call.status == ToolCallStatusPendingConfirmation {
			pending = append(pending, call)
		}
	}
	return pending
}

// inTurnParkDisabledLine renders the one line that explains why a confirmable
// round ended the turn instead of parking it.
//
// ci#1174: the private-sandbox relay could not attribute a stalled confirmable
// interaction - "interaction timed out, state=active" with no failed test name
// - because this line was emitted at Debug while deployments run at Info. The
// line is the only positive evidence that the turn took the pre-ci#1116
// terminal pause (no live park, so the approval starts a fresh follow-up turn)
// rather than blocking inside a live park (bounded since the ci#1175/ci#1177
// consolidation by suspend.ParkWaitBudget, ~20s, instead of the whole
// suspension TTL). It
// fires at most once per confirmable round, so promoting it costs nothing.
func inTurnParkDisabledLine(chatUUID string, pendingCalls int) string {
	return fmt.Sprintf(
		"In-turn confirmation park disabled (%s): ending the turn on %d pending confirmable call(s) of chat %s",
		suspend.InTurnParkEnvKey, pendingCalls, chatUUID,
	)
}

// parkAndAwaitConfirmationRound parks every confirmable call of the round, one
// after another, and reports whether the turn can continue.
//
// ci#1147: a single model round may surface several confirmable calls. Parking
// only the first one left the sibling calls on their pending placeholder
// forever and let the round fall through to the terminal pause, so the turn
// ended with no follow-up assistant message even after the user approved the
// calls. Each call is parked under its own suspension key (one live park at a
// time), and every resumed call is patched back into the appended call rows and
// the tool_call_details the reader already received.
//
// It returns as soon as one call is not decided (expiry, stop, shutdown) or
// nothing could be parked, so an undecided user still ends the turn the way it
// did before ci#1116 instead of blocking once per call.
//
// ci#1178: the in-turn park is gated behind suspend.InTurnParkEnabled()
// (OCI_CONFIRMABLE_IN_TURN_PARK, default off). Parking here blocks the
// generation on a decision that can only be produced from the pending
// confirmable_actions row the handler persists once this generation has
// RETURNED, so a decider that reads durable state can never approve while the
// park is live: every confirmable round then waits out the park and, before
// ci#1177/ci#1175 bounded it (suspend.ParkWaitBudget, ~20s by default, always
// below Registry.TTL()), burned the whole suspension TTL
// (suspend.DefaultTTL, 10m); the expiry drops the park at
// registry.Forget, and the later approval falls back to
// continuation=continuation_queued - which parks again on its own next
// confirmable call and never finishes inside the interaction window. With the
// flag off a confirmable round ends the turn the way it did before ci#1116
// (TurnEndedConfirmablePause) and the approval starts an ordinary follow-up
// turn.
//
// ci#1174: even with the flag ON the wait is bounded by the single in-turn park
// lever suspend.ParkWaitBudget (OCI_CONFIRMABLE_PARK_WAIT, default 20s, always
// capped strictly below the registry TTL) and the bound covers the whole round,
// so several pending calls cannot multiply it. That keeps the enabled park a
// short, logged wait instead of a full-TTL stall that silently consumed the
// private sandbox window on main. ci#1174 shipped this bound behind its own
// OCI_CONFIRMABLE_IN_TURN_PARK_BUDGET key; the consolidation folded it into
// this one lever and kept that spelling as the documented alias.
func parkAndAwaitConfirmationRound(
	ctx context.Context,
	registry *suspend.Registry,
	chatUUID string,
	appended []executedToolCall,
	toolCallDetails []map[string]interface{},
	currentMessages []map[string]interface{},
	limits ToolResultLimits,
) ([]executedToolCall, []map[string]interface{}, bool) {
	if registry == nil {
		registry = suspend.Default()
	}
	if !suspend.InTurnParkEnabled() {
		// ci#1178: no in-turn park - the caller keeps the pre-ci#1116
		// terminal pause and the confirmation handler queues the
		// continuation after the (now returned) generation persisted the
		// pending confirmable action.
		if pending := pendingConfirmationCalls(appended); len(pending) > 0 {
			logging.Infof("%s", inTurnParkDisabledLine(chatUUID, len(pending)))
		}
		return appended, currentMessages, false
	}
	pending := pendingConfirmationCalls(appended)
	if len(pending) == 0 {
		return appended, currentMessages, false
	}
	// ci#1174: bound the whole parked round with the in-turn park budget, so a
	// round with several pending calls cannot multiply the wait per call and even
	// an explicitly enabled park cannot block the generation for the full
	// suspension TTL.
	roundCtx, cancelRound := context.WithTimeout(ctx, suspend.ParkWaitBudget(registry.TTL()))
	defer cancelRound()
	for _, pausedCall := range pending {
		resumedCall, resumedMessages, resumed := parkAndAwaitConfirmation(
			roundCtx, registry, chatUUID, pausedCall, currentMessages, limits,
		)
		if !resumed {
			// Not decided (expiry, stop, shutdown) or nothing could be parked:
			// stop here, so the caller ends the turn the way it did before
			// ci#1116 instead of blocking once per call on an undecided user.
			// The round is NOT decided - a still pending sibling must not be
			// re-parked by the next loop iteration.
			return appended, currentMessages, false
		}
		currentMessages = resumedMessages
		// Report the decision on the call row the reader already received, so
		// the chat UI shows the executed/rejected result of each parked call
		// rather than "waiting".
		for i := range appended {
			if appended[i].id == resumedCall.id {
				appended[i] = resumedCall
			}
		}
		for _, details := range toolCallDetails {
			if id, _ := details["id"].(string); id == resumedCall.id {
				details["status"] = resumedCall.status
				details["result"] = resumedCall.result
			}
		}
		logging.Debugf(
			"Confirmable tool call %s resumed (status %s)",
			resumedCall.id, resumedCall.status,
		)
	}
	// Every confirmable call of the round is decided, so the same generation can
	// continue with the real tool results instead of ending the turn and leaving
	// the placeholders in the transcript.
	return appended, currentMessages, true
}

// parkAndAwaitConfirmation parks the enclosing generation for the confirmable
// call (ci#1116) and blocks until the user's decision is delivered through the
// suspension registry or the turn's context ends.
//
// On a decision the placeholder tool result of that call is replaced in the
// transcript by the executed/rejected result, so the caller can continue the
// SAME generation instead of finishing the turn and letting the confirmation
// handler queue a fresh bot reply. It reports false when nothing could be parked
// or the decision never arrived (expiry, stop, shutdown); the caller then keeps
// the previous terminal behaviour.
func parkAndAwaitConfirmation(
	ctx context.Context,
	registry *suspend.Registry,
	chatUUID string,
	paused executedToolCall,
	currentMessages []map[string]interface{},
	limits ToolResultLimits,
) (executedToolCall, []map[string]interface{}, bool) {
	if registry == nil {
		registry = suspend.Default()
	}
	waiter, parked := suspend.ParkWaiter(registry, chatUUID, paused.id, "", "", paused.id)
	if !parked {
		return paused, currentMessages, false
	}
	// ci#1174/ci#1175/ci#1177: ONE lever bounds the in-turn park well below the
	// suspension TTL. A decision the handler can only persist AFTER this
	// generation returned can never arrive during the wait, so awaiting the whole
	// TTL only stalls the turn (10m03s per confirmable round on main, i.e. the
	// entire private sandbox window) and the park expires exactly when the
	// approval lands. suspend.ParkWaitBudget is the single resolver: one default,
	// one floor, always capped strictly below Registry.TTL(). ci#1174's separate
	// in-turn budget resolver was folded into it during consolidation.
	parkBudget := suspend.ParkWaitBudget(registry.TTL())
	awaitCtx, cancel := context.WithTimeout(ctx, parkBudget)
	defer cancel()

	decision, decided := waiter.Await(awaitCtx)
	if !decided {
		// Expired or cancelled: drop the suspension so a late click cannot
		// deliver into a generation that already finished, and let the caller
		// end the turn the way it did before ci#1116.
		registry.Forget(chatUUID, paused.id)
		// ci#1178: this used to be Debug, so a park that consumed its whole
		// TTL was invisible at the deployment log level - the single most
		// expensive silent wait in a confirmable turn.
		logging.Infof(
			"Confirmable tool call %s in chat %s was not decided within %s (%s, suspension TTL %s); dropping the park and keeping the pause behaviour",
			paused.id, chatUUID, parkBudget, suspend.ParkWaitEnvKey, registry.TTL(),
		)
		return paused, currentMessages, false
	}

	resumed := paused
	resumed.result = decision.Result
	resumed.status = ToolCallStatusSucceeded
	resumed.error = ""
	if decision.Rejected {
		resumed.status = ToolCallStatusFailed
		resumed.error = "rejected by user"
	}

	modelResult, _ := truncateToolResultForTool(resumed.result, resumed.name, limits)
	messages := make([]map[string]interface{}, len(currentMessages))
	copy(messages, currentMessages)
	for i, message := range messages {
		if role, _ := message["role"].(string); role != "tool" {
			continue
		}
		if id, _ := message["tool_call_id"].(string); id != paused.id {
			continue
		}
		replaced := make(map[string]interface{}, len(message))
		for key, value := range message {
			replaced[key] = value
		}
		replaced["content"] = modelResult
		messages[i] = replaced
	}
	return resumed, messages, true
}

// buildStreamingRequestBody assembles the OpenAI-compatible streaming request
// body. It is separated from processStreamingRequest so the cache-relevant
// shape can be pinned by tests: the messages prefix and the tools list must be
// byte-stable across the consecutive tool-call turns of one interaction (that
// stability is what lets the provider serve the growing prompt from its context
// cache), and the final usage chunk — which carries the prompt-cache accounting
// — must be requested.
func buildStreamingRequestBody(backend, model string, normalizedMessages []map[string]interface{}, tools []interface{}, samplingParams SamplingParams) map[string]interface{} {
	requestBody := map[string]interface{}{
		"model":    model,
		"messages": normalizedMessages,
		"stream":   true,
	}
	if len(tools) > 0 {
		requestBody["tools"] = tools
	}
	// include_usage makes the provider emit a final stream chunk carrying the
	// token accounting (incl. prompt-cache reads). OpenRouter is OpenAI
	// compatible and supports it, and without it the cache-hit accounting this
	// cost optimization depends on is not returned.
	if backend == "openai" || backend == "openrouter" {
		requestBody["stream_options"] = map[string]interface{}{"include_usage": true}
	}
	applySamplingParamsToRequestBody(requestBody, samplingParams, backend, model)
	return requestBody
}

func processStreamingRequest(
	ctx context.Context,
	host, model, backend string,
	messages []map[string]interface{},
	tools []interface{},
	toolMap map[string]Tool,
	apiKey string,
	executedToolResults map[string]string,
	chunkChan chan<- string,
	usageChan chan<- *TokenUsage,
	toolChan chan<- ToolCall,
	errChan chan<- error,
	samplingParams SamplingParams,
	meta providerRequestMeta,
) (*toolCallResult, error) {
	if backend == "testbackend" {
		reader, err := buildTestBackendStreamingReader(messages, toolMap)
		if err != nil {
			return nil, err
		}
		return processStreamingResponseReader(ctx, reader, toolMap, executedToolResults, chunkChan, usageChan, toolChan)
	}

	normalizedMessages := normalizeMessagesForBackend(messages, backend)

	// ci#1359: pin the cache-relevant request layout
	// [stable system prompt][stable tool schema][dynamic transcript]. The
	// per-turn paragraphs of the leading system prompt are lifted behind the
	// transcript and the tool schema is canonicalized, so the prefix bytes stay
	// identical between the consecutive turns of an interaction and the
	// provider serves them from its context cache instead of re-billing them.
	laidOutMessages, laidOutTools := applyPromptCacheLayout(normalizedMessages, tools)
	prefixDigest := logPromptPrefixStability(normalizedMessages, laidOutMessages, laidOutTools)
	normalizedMessages = laidOutMessages
	tools = laidOutTools

	requestBody := buildStreamingRequestBody(backend, model, normalizedMessages, tools, samplingParams)

	middlewareCtx := &ProviderRequestContext{
		ChatUUID:    meta.ChatUUID,
		Endpoint:    host,
		Backend:     backend,
		Model:       model,
		TrackUsage:  meta.TrackUsage,
		RequestBody: requestBody,
	}
	runProviderRequestMiddleware(middlewareCtx)

	// Provider admission (ci#620): wait for a per-key in-flight slot instead of
	// firing the request into the provider's 402/429 in-flight cap. The release
	// runs when this attempt is done (streamed out or failed), and the effective
	// cap plus the current in-flight count are logged so the admission decision
	// is observable.
	admissionRelease, admissionErr := admitProviderRequest(ctx, meta.ProviderAdmissionKey, meta.ProviderAdmission, providerAdmissionSlotMeta{
		RequestID: providerAdmissionRequestID(meta.ChatUUID, meta.Attempt),
		ChatID:    meta.ChatUUID,
		Attempt:   meta.Attempt,
	})
	if admissionErr != nil {
		reportProviderRequestResult(middlewareCtx, meta.Attempt, 0, admissionErr, 0, nil, nil)
		return nil, admissionErr
	}
	defer admissionRelease()

	requestStart := time.Now()
	reportOutcome := func(statusCode int, requestErr error, usage *TokenUsage, response map[string]interface{}) {
		reportProviderRequestResult(
			middlewareCtx,
			meta.Attempt,
			statusCode,
			requestErr,
			time.Since(requestStart),
			usage,
			response,
		)
	}

	// Setup request
	jsonData, err := json.Marshal(requestBody)
	if err != nil {
		reportOutcome(0, fmt.Errorf("failed to marshal request body: %w", err), nil, nil)
		return nil, fmt.Errorf("failed to marshal request body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/chat/completions", host), bytes.NewBuffer(jsonData))
	if err != nil {
		reportOutcome(0, fmt.Errorf("failed to create request: %w", err), nil, nil)
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", apiKey))
	// Identify the harness to the provider: User-Agent on every request, plus
	// OpenRouter app attribution when the endpoint is OpenRouter.
	providerregistry.ApplyAttributionForEndpoint(req, backend, host)

	client := &http.Client{Timeout: 300 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		reportOutcome(0, fmt.Errorf("request failed: %w", err), nil, nil)
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		reportOutcome(resp.StatusCode, &ProviderRequestError{
			StatusCode: resp.StatusCode,
			Body:       string(bodyBytes),
			Attempts:   1,
		}, nil, nil)
		return nil, &ProviderRequestError{
			StatusCode: resp.StatusCode,
			Body:       string(bodyBytes),
			Attempts:   1,
		}
	}

	reader := bufio.NewReader(resp.Body)
	result, streamErr := processStreamingResponseReader(ctx, reader, toolMap, executedToolResults, chunkChan, usageChan, toolChan)

	var usage *TokenUsage
	var response map[string]interface{}
	if result != nil {
		usage = result.usage
		response = map[string]interface{}{
			"used_tool":       result.usedTool,
			"stop_after_tool": result.stopAfterTool,
		}
		if result.aiResponse != "" {
			response["content"] = result.aiResponse
		}
		// Surface the degeneracy on the response record so usage tracking and
		// metrics see it without parsing the assistant text (ci#670).
		if result.repetitionLoop {
			response["failure_reason"] = FailureReasonRepetitionLoop
		} else if result.backpressure {
			response["failure_reason"] = FailureReasonProviderBackpressure
		}
		if result.toolName != "" {
			toolCallRepr := map[string]interface{}{
				"id":        result.id,
				"name":      result.toolName,
				"arguments": result.arguments,
				"result":    result.result,
				"status":    result.status,
			}
			if strings.TrimSpace(result.error) != "" {
				toolCallRepr["error"] = result.error
			}
			response["tool_call"] = toolCallRepr
		}
	}
	// ci#1359: pair the provider's cache accounting with the digest of the
	// prefix that produced it, so a stable prefix that still misses the cache
	// (or a prefix that drifted) is visible in one log line.
	logPromptCacheAccounting(prefixDigest, usage)
	reportOutcome(0, streamErr, usage, response)

	return result, streamErr
}

func normalizeMessagesForBackend(messages []map[string]interface{}, backend string) []map[string]interface{} {
	if backend != "anthropic" {
		return messages
	}

	if len(messages) == 0 {
		return messages
	}

	normalized := make([]map[string]interface{}, len(messages))
	copy(normalized, messages)

	for len(normalized) > 0 {
		last := normalized[len(normalized)-1]
		lastRole, _ := last["role"].(string)
		if lastRole != "assistant" {
			break
		}
		normalized = normalized[:len(normalized)-1]
	}

	if len(normalized) == 0 {
		return messages
	}

	return normalized
}

func isContextWindowExceededError(err error) bool {
	if err == nil {
		return false
	}
	errLower := strings.ToLower(err.Error())
	return strings.Contains(errLower, "contextwindowexceeded") ||
		strings.Contains(errLower, "maximum context length") ||
		strings.Contains(errLower, "context length")
}

// trimMessagesForContextRetry trims the oldest turns once the provider has
// rejected a request for exceeding the context window. It preserves every
// leading system message (so an injected compaction summary survives) and
// returns false when the history cannot be reduced further.
func trimMessagesForContextRetry(messages []map[string]interface{}) ([]map[string]interface{}, bool) {
	return shrinkMessagesForContextRetry(messages, 0)
}

// contextRetryTailForRound halves the retained tail on every successive shrink
// round, down to a floor that still leaves the model enough recent turns to
// continue the work.
func contextRetryTailForRound(round int) int {
	tail := DefaultContextRetryTailMessages
	for i := 0; i < round; i++ {
		tail /= 2
		if tail <= contextRetryTailFloorMessages {
			return contextRetryTailFloorMessages
		}
	}
	return tail
}

// shrinkMessagesForContextRetry cuts the history back to round's tail size,
// keeping the leading system messages, and repairs the tool-call/tool-result
// pairing of the result. It reports false when the message count cannot be
// reduced (round 0), or when the cut would leave the history shorter than the
// caller can retry with.
func shrinkMessagesForContextRetry(messages []map[string]interface{}, round int) ([]map[string]interface{}, bool) {
	if round < 0 {
		round = 0
	}
	tail := contextRetryTailForRound(round)
	if len(messages) <= tail {
		return messages, false
	}

	leadingSystem := leadingSystemMessageCount(messages)
	tailStart := len(messages) - tail
	if tailStart < leadingSystem {
		tailStart = leadingSystem
	}
	if tailStart <= 0 {
		return messages, false
	}

	trimmed := make([]map[string]interface{}, 0, leadingSystem+tail)
	trimmed = append(trimmed, messages[:leadingSystem]...)
	trimmed = append(trimmed, messages[tailStart:]...)

	// A cut can land inside an assistant tool_calls message and its tool
	// results; the provider rejects such a history outright, so repair the
	// pairing before retrying with it.
	repaired, _ := repairToolCallPairing(trimmed)

	if len(repaired) >= len(messages) {
		return messages, false
	}
	if !hasConversationalTurn(repaired) {
		return messages, false
	}
	return repaired, true
}

// leadingSystemMessageCount counts the leading system messages of a request.
func leadingSystemMessageCount(messages []map[string]interface{}) int {
	count := 0
	for count < len(messages) {
		role, _ := messages[count]["role"].(string)
		if role != "system" {
			break
		}
		count++
	}
	return count
}

// hasConversationalTurn reports whether a message list still carries at least
// one non-system turn to answer.
func hasConversationalTurn(messages []map[string]interface{}) bool {
	for _, message := range messages {
		if role, _ := message["role"].(string); role != "system" {
			return true
		}
	}
	return false
}

// toolCallIDsOf returns the tool-call ids declared by an assistant message,
// tolerating both the []map[string]interface{} shape the loop builds and the
// []interface{} shape a decoded request carries.
func toolCallIDsOf(message map[string]interface{}) []string {
	raw, ok := message["tool_calls"]
	if !ok {
		return nil
	}
	ids := make([]string, 0, 2)
	appendCall := func(call map[string]interface{}) {
		id, _ := call["id"].(string)
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	switch calls := raw.(type) {
	case []map[string]interface{}:
		for _, call := range calls {
			appendCall(call)
		}
	case []interface{}:
		for _, entry := range calls {
			if call, ok := entry.(map[string]interface{}); ok {
				appendCall(call)
			}
		}
	}
	return ids
}

// toolCallIDOf returns the tool_call_id a tool-result message answers.
func toolCallIDOf(message map[string]interface{}) string {
	id, _ := message["tool_call_id"].(string)
	return strings.TrimSpace(id)
}

// repairToolCallPairing makes a message list acceptable to an OpenAI-compatible
// provider after an arbitrary cut:
//
//   - a declared tool call with no tool result anywhere in the list is removed
//     from its assistant message (an unanswered call is a hard provider error),
//   - an assistant message left with neither tool calls nor content is dropped,
//   - a tool result whose id was never declared *before* it (an orphaned result
//     from a mid-pair cut) is dropped.
//
// It returns the repaired list and whether anything changed. When nothing
// changed the original slice is returned unchanged.
func repairToolCallPairing(messages []map[string]interface{}) ([]map[string]interface{}, bool) {
	answered := map[string]bool{}
	for _, message := range messages {
		role, _ := message["role"].(string)
		if role != "tool" {
			continue
		}
		if id := toolCallIDOf(message); id != "" {
			answered[id] = true
		}
	}

	changed := false
	declared := map[string]bool{}
	out := make([]map[string]interface{}, 0, len(messages))

	for _, message := range messages {
		role, _ := message["role"].(string)
		switch role {
		case "assistant":
			ids := toolCallIDsOf(message)
			if len(ids) == 0 {
				out = append(out, message)
				continue
			}
			unanswered := false
			for _, id := range ids {
				if !answered[id] {
					unanswered = true
					break
				}
			}
			if !unanswered {
				for _, id := range ids {
					declared[id] = true
				}
				out = append(out, message)
				continue
			}
			// At least one declared call is unanswered: keep the answered ones.
			changed = true
			kept := keepAnsweredToolCalls(message["tool_calls"], answered)
			if len(kept) == 0 {
				if !messageHasContent(message) {
					continue // drop the empty assistant tool-call shell
				}
				stripped := make(map[string]interface{}, len(message))
				for key, value := range message {
					if key == "tool_calls" {
						continue
					}
					stripped[key] = value
				}
				out = append(out, stripped)
				continue
			}
			clone := make(map[string]interface{}, len(message))
			for key, value := range message {
				clone[key] = value
			}
			clone["tool_calls"] = kept
			for _, call := range kept {
				if id, _ := call["id"].(string); strings.TrimSpace(id) != "" {
					declared[strings.TrimSpace(id)] = true
				}
			}
			out = append(out, clone)
		case "tool":
			id := toolCallIDOf(message)
			if id == "" || !declared[id] {
				changed = true
				continue
			}
			out = append(out, message)
		default:
			out = append(out, message)
		}
	}

	if !changed {
		return messages, false
	}
	return out, true
}

// keepAnsweredToolCalls filters a message's tool_calls to the ones that have a
// matching tool result, preserving the original ordering and value shape.
func keepAnsweredToolCalls(raw interface{}, answered map[string]bool) []map[string]interface{} {
	kept := make([]map[string]interface{}, 0, 2)
	appendCall := func(call map[string]interface{}) {
		id, _ := call["id"].(string)
		if answered[strings.TrimSpace(id)] {
			kept = append(kept, call)
		}
	}
	switch calls := raw.(type) {
	case []map[string]interface{}:
		for _, call := range calls {
			appendCall(call)
		}
	case []interface{}:
		for _, entry := range calls {
			if call, ok := entry.(map[string]interface{}); ok {
				appendCall(call)
			}
		}
	}
	return kept
}

// messageHasContent reports whether a message carries non-empty content.
func messageHasContent(message map[string]interface{}) bool {
	switch content := message["content"].(type) {
	case string:
		return strings.TrimSpace(content) != ""
	case []map[string]interface{}:
		return len(content) > 0
	case []interface{}:
		return len(content) > 0
	}
	return false
}

// shrinkOversizedContextMessages is the last-resort context fallback: when the
// message count can no longer be reduced (for example a very long session whose
// history is already only a few huge tool results), truncate the oversized
// string contents instead. Leading system messages are never touched, so an
// injected compaction summary survives intact.
func shrinkOversizedContextMessages(messages []map[string]interface{}, maxChars int) ([]map[string]interface{}, bool) {
	if maxChars <= 0 {
		return messages, false
	}
	changed := false
	out := make([]map[string]interface{}, len(messages))
	copy(out, messages)
	for i, message := range out {
		if role, _ := message["role"].(string); role == "system" {
			continue
		}
		content, ok := message["content"].(string)
		if !ok || len(content) <= maxChars {
			continue
		}
		notice := fmt.Sprintf("\n\n[context retry: content truncated from %d to %d chars to fit the model context]", len(content), maxChars)
		clone := make(map[string]interface{}, len(message))
		for key, value := range message {
			clone[key] = value
		}
		// headOfString keeps this last-resort cut on a UTF-8 rune boundary: the
		// content that reaches here is usually an oversized tool result, i.e.
		// source files, diffs or sandbox logs where non-ASCII is normal, and a
		// torn rune would make the retry request itself unparseable - the very
		// failure this fallback exists to survive (ci#680).
		clone["content"] = headOfString(content, maxChars) + notice
		out[i] = clone
		changed = true
	}
	if !changed {
		return messages, false
	}
	// A cut can also leave an orphaned tool result behind, so keep the retry
	// request valid.
	repaired, _ := repairToolCallPairing(out)
	if !hasConversationalTurn(repaired) {
		return messages, false
	}
	return repaired, true
}

// truncateToolResultForModel keeps the historical, tool-agnostic truncation
// helper available to callers that have no resolved per-tool limits: it applies
// the compiled-in default budget. The tool loop itself uses
// truncateToolResultForTool with the chat's resolved limits (ci#680).
func truncateToolResultForModel(result string) string {
	truncated, _ := truncateToolResultForTool(result, "", ResolveToolResultLimits(nil))
	return truncated
}

// processParsedToolCall executes or surfaces a single fully parsed tool call,
// whether it came from a structured streaming delta or was recovered from a
// DeepSeek DSML block in the assistant content. It mirrors the structured
// path's confirmation/caching semantics and records the outcome on result. The
// caller is responsible for stopping the enclosing batch once result.stopAfterTool
// is set.
func processParsedToolCall(
	ctx context.Context,
	id string,
	name string,
	arguments string,
	toolMap map[string]Tool,
	executedToolResults map[string]string,
	result *toolCallResult,
	toolChan chan<- ToolCall,
) {
	if name == "" || arguments == "" {
		recordMalformedToolCall(result, id, name, arguments, "the tool call was truncated: the tool name or arguments are missing", toolChan)
		return
	}

	// A provider can emit a *complete* but non-object argument payload as the
	// JSON string `null` (or `[]`, `"x"`, `123`). `ParseArguments` unmarshals
	// `null` into a nil input without an error, so such a call used to be
	// dispatched with nil arguments and answered with a null/empty result; the
	// model then lost track of its tool batch and reported "my earlier calls
	// returned null args". Reject the shape here - centrally, so the streaming,
	// inline-DSML and non-streaming entry points are all covered - and hand the
	// model a correction instead of executing a tool with nothing.
	if reason := nonObjectToolArgumentsReason(arguments); reason != "" {
		recordMalformedToolCall(result, id, name, arguments, reason, toolChan)
		return
	}

	// The stop button cancels the generation context; never dispatch a tool
	// body after that, even if the provider stream still delivered the call.
	if ctxErr := ctx.Err(); ctxErr != nil {
		logging.Debugf("Skipping tool %s: generation cancelled", name)
		return
	}

	tool, exists := toolMap[name]
	if !exists {
		recordMalformedToolCall(result, id, name, arguments, fmt.Sprintf("the tool %q is not available", name), toolChan)
		return
	}

	// ci#819 part A (tolerance half): drop a redundant leading `cd <workspace
	// root>` from a `coder_bash` command before it is parsed, dispatched and
	// cached, so an older `cd $(git rev-parse --show-toplevel) && ...` habit costs
	// no call and the duplicate-call signature matches the unprefixed spelling.
	//
	// The rewrite is owned by the integration-owned agent turn (HostVersion 5)
	// via its NormalizeToolCall hook; a build without the integration leaves the
	// arguments untouched.
	if normalized, ok := agentNormalizeToolCall(ctx, name, arguments); ok {
		arguments = normalized
	}

	toolInput, parseErr := tool.ParseArguments(arguments)
	if parseErr != nil {
		recordMalformedToolCall(result, id, name, arguments, fmt.Sprintf("the tool arguments were not valid JSON (%v)", parseErr), toolChan)
		return
	}

	// ci#723: the model may attach a short human-readable reason to the call;
	// carry it through on every emission of this call.
	callReason := ExtractToolCallReason(toolInput)

	logging.Debugf("\n=== EXECUTING TOOL: %s ===", name)
	logging.Debugf("Tool ID: %s", id)
	logging.Debugf("Arguments: %s", arguments)

	// Observation/input tools (computer_use_screenshot, computer_use_key, ...)
	// declare Repeatable: every call must run, because its result reflects new
	// state or its side effect (a repeated Enter press) must happen again.
	repeatable := tool.GetRepeatable()
	contentSignature := fmt.Sprintf("%s:%s", name, strings.TrimSpace(arguments))
	if cachedResult, alreadyExecuted := executedToolResults[contentSignature]; alreadyExecuted && !repeatable {
		// Only successful calls are cached, so a cache hit is a repeat of a call
		// that already succeeded. Failures are deliberately not cached: the state
		// may change between two identical calls (e.g. a coding workspace becomes
		// selected after the first read failed), and replaying a stale error would
		// trap the model in a failure loop instead of letting it recover.
		logging.Warnf("Warning: Duplicate tool call detected with content signature: %s, reusing prior successful result", contentSignature)

		// ci#728: a replayed result must be visibly a replay. Returning the
		// cached payload verbatim let the model believe the call had just run
		// again, so it re-issued the identical call until the turn was killed
		// (ci#569: 110 tool calls, 18 identical `coder_read`). The transcript
		// version carries an explicit duplicate-call frame; the replayed
		// payload itself is preserved verbatim inside it.
		framedResult := FrameDuplicateToolCallResult(name, cachedResult)

		result.usedTool = true
		// Mark the round as a replay so later stages (and the pending
		// no-progress guard, ci#728 item 4) can tell a cached repeat from a
		// fresh execution without re-deriving it from the frame text.
		result.duplicateToolCall = true
		result.id = id
		result.toolName = name
		result.arguments = arguments
		result.result = framedResult
		result.status = ToolCallStatusSucceeded
		result.error = ""
		result.calls = append(result.calls, executedToolCall{
			id:        id,
			name:      name,
			arguments: arguments,
			result:    framedResult,
			status:    ToolCallStatusSucceeded,
			reason:    callReason,
			// ci#724: a cached duplicate of a bookkeeping call
			// (`coder_schedule`) stays budget-exempt, otherwise the
			// duplicate-call cache would silently reintroduce the charge
			// the exemption exists to avoid.
			turnBudgetExempt: agentToolBudgetExempt(ctx, name),
		})

		toolChan <- ToolCall{
			ToolName:  name,
			ToolInput: toolInput,
			Id:        id,
			// The UI row keeps the plain cached payload: the duplicate-call
			// frame is a model instruction, not user-facing output.
			Result: cachedResult,
			Status: ToolCallStatusSucceeded,
			Error:  "",
			Reason: callReason,
			// A cache hit is also a completed call: report a zero-length
			// duration so the UI can render its timing row (ci#569).
			StartedAtUnixMs: time.Now().UnixMilli(),
		}
		return
	}

	result.usedTool = true
	result.id = id
	result.toolName = name
	result.arguments = arguments

	startedAtUnixMs := time.Now().UnixMilli()
	toolChan <- ToolCall{
		ToolName:        name,
		ToolInput:       toolInput,
		Id:              id,
		Result:          "",
		Status:          ToolCallStatusOngoing,
		StartedAtUnixMs: startedAtUnixMs,
		Reason:          callReason,
	}

	var toolResult string
	status := ToolCallStatusSucceeded
	toolErr := ""
	// ci#688: how many extra attempts the call needed after a transient
	// environmental failure, and whether the (still) failed call is exempt
	// from the agent's failed-tool budget.
	toolRetries := 0
	toolBudgetExempt := false
	// ci#691: whether the call failed because the scheduler could not place
	// the sandbox (node capacity), which is reported to the model with its own
	// guidance and starts the process-wide provisioning cooldown.
	toolSandboxCapacity := false
	// ci#1688: resolve the confirmation state through the shared contract so
	// core tools and integration-provided tools are handled uniformly.
	confirmation, resolvedResult := ResolveToolConfirmation(tool, toolInput)
	requiresConfirmation := confirmation.BlocksExecution()
	switch {
	case requiresConfirmation:
		// ci#1116: the model-facing result is the shared pending-confirmation
		// guidance (or the tool's own block message), not the bare
		// confirm-action payload, so the agent knows a human is in the loop
		// instead of re-issuing the call.
		pauseModelResult := buildConfirmationPauseModelResult(tool.GetToolName(), tool.GetConfirmationBlockMessage())
		// ci#1688: the stored row carries the unified contract and the pause
		// result alongside the legacy confirm-action keys, so the pause is one
		// payload for every consumer instead of three parallel representations.
		toolResult = buildConfirmationSuggestionWithContract(tool.GetToolName(), toolInput, confirmation, pauseModelResult)
		status = ToolCallStatusPendingConfirmation
		result.result = pauseModelResult
		if tool.GetStopOnFirstConfirmableToolCall() {
			result.stopAfterTool = true
		}
	case resolvedResult != "":
		// A code-defined resolver (eg coder_ask in an autonomous session)
		// decided the call must not be confirmed and supplied the answer
		// itself; use it as the tool result and continue instead of pausing
		// for the user.
		toolResult = resolvedResult
		result.result = resolvedResult
		status = ToolCallStatusSucceeded
	default:
		// ci#688: a tool body can fail for purely environmental reasons (a
		// per-chat sandbox that could not be provisioned under high
		// parallelism, host resource exhaustion, a connection blip towards the
		// integration host). Such a failure is retried with an exponential
		// backoff — bounded by the generation context, so a user stop is never
		// resurrected — and, when it survives the retries, it is reported to
		// the model as a failed call that does *not* consume the failed-tool
		// budget. Only failures the model can actually fix count against it.
		//
		// ci#691: a sandbox that the scheduler could not *place* ("0/1 nodes
		// are available: 1 Insufficient cpu") is the same class of failure but
		// a different timescale. The retry policy gives it a slower, bounded
		// backoff, and while the node is known to be saturated the other
		// provisioning calls of the fleet are held back too, so the agents do
		// not stampede the scheduler and re-create the burst.
		awaitSandboxCapacityCooldown(ctx, name)
		run := func() (string, error) {
			if contextTool, ok := tool.(ContextTool); ok {
				return contextTool.RunToolContext(ctx, toolInput)
			}
			return tool.RunTool(toolInput)
		}
		executedResult, runErr, retries := runToolWithTransientRetry(ctx, name, run)
		toolRetries = retries
		if runErr != nil {
			logging.Errorf("Error executing tool %s (after %d attempt(s)): %v", name, retries+1, runErr)
			toolBudgetExempt = isTransientToolFailure(runErr)
			toolSandboxCapacity = isSandboxCapacityFailure(runErr)
			// ci#1234: the provisioned sandbox's host name never resolved
			// (`lookup dev-sandbox-...: no such host`), i.e. its Kubernetes
			// Service/DNS record does not exist. Deterministic and a
			// provisioner fault, not a model error: excluded from
			// isTransientToolFailure so the retry loop no longer swallows it,
			// exempt from the failed-tool budget so it cannot degrade into an
			// unattributed "paused after N tool calls", and surfaced verbatim
			// through its own placeholder.
			if isSandboxEndpointUnresolvable(runErr) {
				noteSandboxProvisioningFailure(name, runErr)
				toolBudgetExempt = true
				toolResult = buildSandboxEndpointUnresolvableToolErrorPlaceholder(name, runErr)
			} else if toolSandboxCapacity {
				// Start the process-wide cooldown so the next provisioning
				// call of any agent waits for capacity instead of racing the
				// scheduler again (ci#691).
				noteSandboxCapacityFailure(sandboxCapacityBackoffDelay(retries + 1))
				toolResult = buildSandboxCapacityToolErrorPlaceholder(name, runErr, retries+1)
			} else if path, missing := isSandboxWorkspaceMissing(runErr); missing {
				// ci#1120: the sandbox workspace root was never materialised.
				// Deterministic like the ci#739 conflict above (excluded from
				// isTransientToolFailure), and equally useless to retry: the
				// path the chat derives is stable, so re-issuing the identical
				// call re-enters the same absent directory. Count and log it as
				// a provisioning failure of that path, and tell the model to
				// re-select a workspace instead of replaying the call.
				noteSandboxProvisioningFailure(name, runErr)
				// Record the dead pin on the chat's stored workspace selector so
				// the next turn stops replaying it (ci#1168). Best effort: never
				// masks the tool failure reported below.
				_ = noteSandboxWorkspaceMissingRoot(ctx, path)
				toolResult = buildSandboxWorkspaceMissingToolErrorPlaceholder(name, path, runErr)
			} else if isSandboxRegistryConflict(runErr) {
				// ci#739: deterministic, so never retried (isTransientToolFailure
				// excludes it), but the bare error reads like a blip and invites
				// the one response that cannot work: repeating the identical
				// call, whose chat-derived sandbox name collides byte-for-byte
				// every time. Name the class and the remedies instead.
				toolResult = buildSandboxRegistryConflictToolErrorPlaceholder(name, runErr)
			} else if toolBudgetExempt {
				toolResult = buildTransientToolErrorPlaceholder(name, runErr, retries+1)
			} else {
				toolResult = buildToolErrorPlaceholder(name, runErr)
			}
			result.result = toolResult
			status = ToolCallStatusFailed
			toolErr = runErr.Error()
		} else {
			toolResult = executedResult
			result.result = executedResult
			status = ToolCallStatusSucceeded
		}
	}

	toolChan <- ToolCall{
		ToolName:        name,
		ToolInput:       toolInput,
		Id:              id,
		Result:          toolResult,
		Status:          status,
		Error:           toolErr,
		StartedAtUnixMs: startedAtUnixMs,
		DurationMs:      time.Since(time.UnixMilli(startedAtUnixMs)).Milliseconds(),
		Retries:         toolRetries,
		BudgetExempt:    toolBudgetExempt,
		SandboxCapacity: toolSandboxCapacity,
		Reason:          callReason,
	}
	result.status = status
	result.error = toolErr
	result.calls = append(result.calls, executedToolCall{
		id:               id,
		name:             name,
		arguments:        arguments,
		result:           toolResult,
		status:           status,
		error:            toolErr,
		budgetExempt:     toolBudgetExempt,
		turnBudgetExempt: agentToolBudgetExempt(ctx, name),
		retries:          toolRetries,
		sandboxCapacity:  toolSandboxCapacity,
		reason:           callReason,
	})
	// Cache only successful results. Caching failures would make an identical
	// retry (after the underlying state changed) replay the stale error instead
	// of re-executing the tool. Repeatable tools are never cached: their next
	// identical call must execute again.
	if status == ToolCallStatusSucceeded && !repeatable {
		executedToolResults[contentSignature] = toolResult
	}
}

// nonObjectToolArgumentsReason reports why a provider-supplied tool-call
// argument string cannot be a tool call payload, or returns "" when it is a
// JSON object.
//
// Tool arguments are always a JSON object on this API: every registered tool
// declares a top-level `"type": "object"` parameters schema
// (BaseTool.GetToolInputSchema -> normalizeToolInputSchema coerces any
// non-string/missing type to "object"), so an array, string, number, boolean or
// the literal `null` is never a legitimate call - it is a provider emission
// that `json.Unmarshal` happens to accept. Executing a tool with such a payload
// silently passes nil input, which is how a coder round answered `coder_read`
// with "null" and lost its tool batch.
func nonObjectToolArgumentsReason(arguments string) string {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return "the tool arguments were empty"
	}
	if trimmed[0] == '{' {
		// The opening brace is enough to classify the payload as an object
		// attempt; anything else wrong with it is ParseArguments' JSON error.
		return ""
	}
	return fmt.Sprintf("the tool arguments were not a JSON object (got %q)", headOfString(trimmed, 80))
}

// recordMalformedToolCall keeps a truncated or invalid tool call in the turn
// instead of silently dropping it (ci#1098). Before this, a provider emission
// whose arguments were cut off mid-JSON produced an empty executed-call batch,
// which the loop interpreted as "no usable tool call" and ended the turn; the
// agent then appeared to stop at random and needed a manual continuation.
//
// The failed call is fed back to the model with a concrete correction
// instruction, so the next round can re-issue a complete call. The transcript
// arguments are made valid JSON (the raw truncated text is preserved under
// `_malformed_arguments`) so the next provider request is never rejected for a
// malformed assistant tool_call.
func recordMalformedToolCall(
	result *toolCallResult,
	id string,
	name string,
	arguments string,
	reason string,
	toolChan chan<- ToolCall,
) {
	if name == "" {
		name = "unknown_tool"
	}
	transcriptArguments := arguments
	if transcriptArguments == "" {
		transcriptArguments = "{}"
	} else if !json.Valid([]byte(transcriptArguments)) || nonObjectToolArgumentsReason(transcriptArguments) != "" {
		// `null`, `[]` and scalars are valid JSON but not a tool-call payload,
		// so a persisted assistant tool_call carrying one leaves the provider
		// (and the model) with arguments it cannot act on. Keep the raw text
		// under `_malformed_arguments` and send a real object instead.
		transcriptArguments = fmt.Sprintf("{\"_malformed_arguments\":%q}", arguments)
	}
	message := fmt.Sprintf(
		"This tool call was not executed: %s. Re-issue it with complete, valid JSON arguments. Do not repeat tool calls that already succeeded.",
		reason,
	)
	result.usedTool = true
	result.id = id
	result.toolName = name
	result.arguments = transcriptArguments
	result.result = message
	result.status = ToolCallStatusFailed
	result.error = reason
	result.calls = append(result.calls, executedToolCall{
		id:        id,
		name:      name,
		arguments: transcriptArguments,
		result:    message,
		status:    ToolCallStatusFailed,
		error:     reason,
	})
	if toolChan != nil {
		toolChan <- ToolCall{
			ToolName:        name,
			ToolInput:       nil,
			Id:              id,
			Result:          message,
			Status:          ToolCallStatusFailed,
			Error:           reason,
			StartedAtUnixMs: time.Now().UnixMilli(),
		}
	}
}

func processStreamingResponseReader(
	ctx context.Context,
	reader *bufio.Reader,
	toolMap map[string]Tool,
	executedToolResults map[string]string,
	chunkChan chan<- string,
	usageChan chan<- *TokenUsage,
	toolChan chan<- ToolCall,
) (*toolCallResult, error) {
	result := &toolCallResult{}

	// A single assistant round can stream several tool calls and the provider
	// interleaves their deltas: the `index` field identifies which call a delta
	// belongs to, one call's arguments arrive across several deltas, and deltas
	// for different calls can alternate. Reassemble each call by index (falling
	// back to its id) and only execute it once the stream ends, in emission
	// order, so every result is delivered exactly once, attributed to its call
	// id and in call order instead of being run as partial deltas arrive
	// (ci#655).
	type streamedCall struct {
		id        string
		name      string
		arguments string
	}
	var streamedKeys []string
	streamed := map[string]*streamedCall{}
	lastKey := ""
	streamedToolCallsSeen := false
	var aiResponseBuilder strings.Builder
	// inlineToolCallDetected records that the model emitted an inline tool-call
	// block (DeepSeek DSML or Anthropic/XML) in the content. Such content is
	// never user-facing: it is withheld from the client stream and recovered
	// (or reported) at the end.
	inlineToolCallDetected := false
	// repetitionLoopDetected records that the round collapsed into an unbounded
	// repetition loop and was cut off early (ci#670). Reading stops, and the
	// truncated text plus a clear note is returned as the round's answer.
	repetitionLoopDetected := false

	for {
		// A stop aborts the reader immediately: don't keep consuming the
		// provider stream (or dispatch its tool calls) after cancellation.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		line, err := reader.ReadString('\n')
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed reading response: %w", err)
		}

		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		if data == "[DONE]" {
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string        `json:"content"`
					ToolCalls []interface{} `json:"tool_calls"`
					// Provider reasoning deltas (ci#852): OpenRouter and the
					// OpenAI-compatible reasoning models stream the chain of
					// thought on a separate `reasoning` field (with the common
					// `reasoning_content` alias) instead of embedding it in
					// `content`. Dropping it left the timeline empty and made
					// the coder look like it never reasoned between tool calls.
					Reasoning        string `json:"reasoning"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *TokenUsage `json:"usage"`
		}

		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return nil, fmt.Errorf("failed to unmarshal chunk: %w", err)
		}

		if chunk.Usage != nil {
			result.usage = chunk.Usage
			usageChan <- chunk.Usage
		}

		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta

		// Provider reasoning deltas (ci#852) are forwarded in-band, tagged with
		// the reasoning sentinel, so the thinking pipeline can render them as
		// the timeline's thought blocks. They are never written into
		// aiResponseBuilder, so they never become the persisted assistant text.
		if reasoningText := delta.Reasoning; reasoningText != "" {
			chunkChan <- reasoningChunkPrefix + reasoningText
		} else if reasoningText := delta.ReasoningContent; reasoningText != "" {
			chunkChan <- reasoningChunkPrefix + reasoningText
		}

		if delta.Content != "" {
			aiResponseBuilder.WriteString(delta.Content)
			accumulated := aiResponseBuilder.String()
			// Detect against the *accumulated* content: an inline call marker
			// (DeepSeek DSML, Anthropic/XML or the bracket placeholder some
			// models emit) can be split across deltas, and a marker recognised
			// only once it is complete would already have leaked its prefix to
			// the client and — worse — been stored as the assistant text
			// (ci#428, ci#562).
			if !inlineToolCallDetected && containsInlineToolCall(accumulated, toolMap) {
				inlineToolCallDetected = true
			}
			// A leaked context-compaction transcript must not reach the client
			// either: hold back content from the delta that opens a block (and
			// any still-ambiguous opening prefix of one, which releases again
			// as soon as the answer diverges). Prose forwarded before the block
			// started is genuine and stays.
			compactionSuspect := compactionBlockRe.MatchString(accumulated) || compactionOutputSuspected(accumulated)
			if !inlineToolCallDetected && !compactionSuspect {
				chunkChan <- delta.Content
			}
			// A stream that has collapsed into a repetition loop is cut off
			// here instead of being persisted verbatim: it used to write
			// 150–255 KB of the same line into the chat before the turn was
			// cancelled, polluting the next turn's context and burning the
			// completion budget on nothing (ci#670). detectDegenerateTail
			// covers both degeneracy shapes — a byte-identical unit repeated
			// back to back and a single line shape looped with a mutated
			// detail — so the runaway tail is stopped as soon as it forms.
			// The one-line note is streamed so the persisted message (built
			// from the streamed text) ends with a clear statement of why it
			// stops. A provider admission saturation (ci#909) can also be the
			// "error" the tail detects (a queue timeout rendered into the
			// stream's accumulated text); that case must be reported, not
			// silently flattened into the repetition note, and the caller
			// converts the classification back into a ProviderSaturationError
			// so downstream back-pressure handling stays type-driven.
			if _, looping := detectDegenerateTail(accumulated); looping {
				if sat := ClassifyGenerationFailure(fmt.Errorf("%s", accumulated)); sat.Reason == FailureReasonProviderBackpressure {
					repetitionLoopDetected = true
					break
				}
				repetitionLoopDetected = true
				chunkChan <- repetitionLoopNote
				break
			}
		}

		if len(delta.ToolCalls) == 0 {
			continue
		}

		streamedToolCallsSeen = true
		for _, tc := range delta.ToolCalls {
			toolCall, ok := tc.(map[string]interface{})
			if !ok {
				continue
			}

			id, _ := toolCall["id"].(string)
			key := ""
			if index, hasIndex := toolCallIndexValue(toolCall); hasIndex {
				key = fmt.Sprintf("index:%d", index)
			} else if id != "" {
				key = "id:" + id
			} else {
				// A continuation delta without an index or id belongs to the
				// call that was opened last.
				key = lastKey
			}
			if key == "" {
				continue
			}
			call := streamed[key]
			if call == nil {
				call = &streamedCall{}
				streamed[key] = call
				streamedKeys = append(streamedKeys, key)
			}
			lastKey = key
			if id != "" {
				call.id = id
			}
			if function, ok := toolCall["function"].(map[string]interface{}); ok {
				if name, ok := function["name"].(string); ok && name != "" {
					call.name = name
				}
				if args, ok := function["arguments"].(string); ok {
					call.arguments += args
				}
			}
		}
	}

	result.aiResponse = aiResponseBuilder.String()

	// Cut the detected repetition run off the accumulated assistant text and
	// replace it with a clear one-line note, so the persisted message states
	// why it ends instead of carrying the junk (ci#670). The mid-stream check
	// and this one run on the same accumulated text, so a mid-stream trip
	// always truncates here too; the flag is set from either signal. A
	// provider admission saturation (ci#909) detected as the repeated "error"
	// must never be flattened into the repetition note: if the repeated unit
	// classifies as provider back-pressure, the loop is dropped without the
	// note, the round is flagged as backpressure, and the caller reports the
	// saturation itself.
	if sat := ClassifyGenerationFailure(fmt.Errorf("%s", result.aiResponse)); sat.Reason == FailureReasonProviderBackpressure {
		result.repetitionLoop = false
		result.backpressure = true
	} else {
		truncatedResponse, responseTruncated := applyRepetitionLoopGuard(result.aiResponse)
		if responseTruncated {
			result.aiResponse = truncatedResponse
		}
		result.repetitionLoop = repetitionLoopDetected || responseTruncated
	}

	// A leaked context-compaction transcript is model bookkeeping, never a
	// user-facing answer: strip it so it can never be stored as (or posted as)
	// the turn's reply, and flag the round when the transcript was its only
	// output so the tool loop retries once instead of finishing on it (ci#562).
	if sanitized, onlyBlob := sanitizeCompactionOutput(result.aiResponse); onlyBlob {
		result.aiResponse = sanitized
		result.compactionOnly = true
	}

	// Recover an inline tool-call block (DeepSeek DSML or Anthropic/XML) that
	// the provider did not map onto the structured tool_calls field. Without
	// this the raw fragment was stored as the assistant text and the tool loop
	// finished silently, abandoning the rest of a multi-step task (ci#428).
	if !streamedToolCallsSeen && inlineToolCallDetected {
		recovered := parseInlineToolCalls(result.aiResponse, toolMap)
		if len(recovered) == 0 {
			return result, errMalformedInlineToolCall
		}
		for i, call := range recovered {
			processParsedToolCall(
				ctx,
				fmt.Sprintf("inline-call-%d", i+1),
				call.ToolName,
				call.Arguments,
				toolMap,
				executedToolResults,
				result,
				toolChan,
			)
			if result.stopAfterTool {
				break
			}
		}
		// The raw inline fragment is not user-facing assistant text.
		result.aiResponse = ""
		return result, nil
	}

	// Execute the reassembled calls in emission order, each once. Only the
	// first stop-on-confirmable call is surfaced; the rest of the batch is
	// dropped so approving it does not re-apply already-applied mutations.
	for _, key := range streamedKeys {
		call := streamed[key]
		if call == nil || call.name == "" || call.arguments == "" {
			continue
		}
		result.usedTool = true
		processParsedToolCall(
			ctx,
			call.id,
			call.name,
			call.arguments,
			toolMap,
			executedToolResults,
			result,
			toolChan,
		)
		if result.stopAfterTool {
			logging.Debugf("Stopping stream parsing after first confirmable tool call: %s", result.toolName)
			break
		}
	}

	return result, nil
}

// toolCallIndexValue reads the OpenAI streaming `index` that identifies which
// tool call of a batched assistant turn a delta belongs to. Providers that do
// not emit it fall back to id-based attribution.
func toolCallIndexValue(toolCall map[string]interface{}) (int, bool) {
	switch v := toolCall["index"].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func buildTestBackendStreamingReader(
	messages []map[string]interface{},
	toolMap map[string]Tool,
) (*bufio.Reader, error) {
	toolID := fmt.Sprintf("testbackend-tool-%d", time.Now().UnixNano())

	hasToolResult := false
	for i := len(messages) - 1; i >= 0; i-- {
		role, _ := messages[i]["role"].(string)
		if role == "tool" {
			hasToolResult = true
			break
		}
		if role == "user" {
			break
		}
	}

	chunkPayloads := make([]map[string]interface{}, 0)
	if hasToolResult {
		chunkPayloads = append(chunkPayloads,
			map[string]interface{}{
				"choices": []map[string]interface{}{{
					"index": 0,
					"delta": map[string]interface{}{"content": "<think>I should inspect the tool output before replying.</think>"},
				}},
			},
			map[string]interface{}{
				"choices": []map[string]interface{}{{
					"index": 0,
					"delta": map[string]interface{}{"content": "The tool returned: Request completed successfully."},
				}},
				"usage": map[string]interface{}{"prompt_tokens": 32, "completion_tokens": 12, "total_tokens": 44},
			},
		)
	} else {
		selectedToolName := ""
		for _, candidate := range []string{"get_current_time_confirmed_testing", "get_current_time_confirmed", "get_current_time", "get_random_number_seeded", "get_random_number"} {
			if _, exists := toolMap[candidate]; exists {
				selectedToolName = candidate
				break
			}
		}

		if selectedToolName == "" {
			chunkPayloads = append(chunkPayloads,
				map[string]interface{}{
					"choices": []map[string]interface{}{{
						"index": 0,
						"delta": map[string]interface{}{"content": "testbackend mock response: no tool call required."},
					}},
					"usage": map[string]interface{}{"prompt_tokens": 9, "completion_tokens": 8, "total_tokens": 17},
				},
			)
		} else {
			toolArguments := "{}"
			switch selectedToolName {
			case "get_random_number", "get_random_number_seeded":
				toolArguments = `{"min":1,"max":100}`
			}

			chunkPayloads = append(chunkPayloads,
				map[string]interface{}{
					"choices": []map[string]interface{}{{
						"index": 0,
						"delta": map[string]interface{}{
							"tool_calls": []map[string]interface{}{{
								"id":   toolID,
								"type": "function",
								"function": map[string]interface{}{
									"name":      selectedToolName,
									"arguments": toolArguments,
								},
							}},
						},
					}},
				},
				map[string]interface{}{
					"choices": []map[string]interface{}{{
						"index":         0,
						"delta":         map[string]interface{}{},
						"finish_reason": "tool_calls",
					}},
					"usage": map[string]interface{}{"prompt_tokens": 24, "completion_tokens": 6, "total_tokens": 30},
				},
			)
		}
	}

	var sseBuilder strings.Builder
	for _, payload := range chunkPayloads {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("testbackend failed to encode mock stream payload: %w", err)
		}
		sseBuilder.WriteString("data: ")
		sseBuilder.WriteString(string(encoded))
		sseBuilder.WriteString("\n\n")
	}
	sseBuilder.WriteString("data: [DONE]\n\n")

	return bufio.NewReader(strings.NewReader(sseBuilder.String())), nil
}
