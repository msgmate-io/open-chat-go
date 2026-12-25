package msgmate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wsapi "backend/api/websocket"
	"backend/chatstate"
	"backend/database"
	"backend/logging"
	client "git.msgmate.io/open-chat/open-chat-go-golang-client/goclient"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This file implements the config-declared `interaction_start` pipeline
// (ci#1760): a bot's shared config may declare a list of server-side tool steps
// that run once per chat, strictly sequentially, *before* the model is invoked.
// The steps prepare the sandbox/workspace a coding agent needs (select a
// sandbox, clone the repository, run the workspace setup script), so the first
// model turn already starts with a prepared environment.
//
// The startup tool calls and their results are part of the interaction's audit
// trail (they are persisted as chat rows) but they are never part of the model
// context: every row carries `{"context": {"exclude": true}}` and
// buildOpenAIMessages/loadContextMessages/countConversationalMessages drop
// exactly those rows.
//
// Ordering: the startup rows must be the FIRST messages of the chat, before the
// user's message. The message-send / interaction-create paths therefore persist
// a human->bot message as a hidden pending row (soft-deleted, meta
// `interaction_start_pending`) when interaction_start is configured and its
// marker is absent. The bot-reply worker calls EnsureConfiguredInteractionStart
// BEFORE releasing that row, then promotes it with a created_at strictly after
// the startup rows. Idempotency and multi-worker safety ride the existing
// completion marker plus a durable claim/failure state in ChatSettings
// (interaction_start_claim); cancellation releases the claim. Chats without
// interaction_start (or whose marker exists) are completely unchanged.
//
// Example (chat config = the merged bot `default_shared_config`):
//
//	interaction_start:
//	  fail_on_error: true          # default true; false logs and continues
//	  timeout_seconds: 900         # default 900, applied per step
//	  steps:
//	    - id: sandbox
//	      tool: coder_select_workspace
//	      input: {auto_sandbox: true, mode: build, interaction: autonomous}
//	    - id: checkout
//	      tool: git_clone
//	      input:
//	        repository: open-chat-go
//	        destination: "{{startup.sandbox.project_path}}"
//	        ref: main
//	        submodules: true
//	        mode: reuse
//	    - id: setup
//	      tool: coder_bash
//	      input:
//	        workspace_uuid: "{{startup.sandbox.workspace_uuid}}"
//	        command: development/scripts/setup_workspace.sh
const (
	// interactionStartConfigKey is the chat-config key holding the pipeline.
	interactionStartConfigKey = chatstate.InteractionStartConfigKey
	// interactionStartRowMetadataKey marks a persisted startup row and carries
	// the step id/tool name it belongs to.
	interactionStartRowMetadataKey = "interaction_start"
	// interactionStartContextExcludeKey is the nested metadata key
	// (`context.exclude`) that keeps a row out of the model context. Its shared
	// definition lives in chatstate so the chat-send path can use it too.
	interactionStartContextExcludeKey = chatstate.ContextExcludedMetadataKey
	// interactionStartMarkerSettingsKey is the chat-settings key the completion
	// marker is persisted under (alongside the auto-continue state keys).
	interactionStartMarkerSettingsKey = chatstate.InteractionStartMarkerSettingsKey
	// interactionStartClaimSettingsKey holds the durable cross-worker claim
	// (status running/failed) so two bot-reply workers never run the startup
	// concurrently or promote a pending user message before it completed.
	interactionStartClaimSettingsKey = chatstate.InteractionStartClaimSettingsKey

	defaultInteractionStartTimeoutSeconds = 900
)

// InteractionStartStep is one config-declared startup step.
type InteractionStartStep struct {
	// ID uniquely names the step; `{{startup.<id>...}}` placeholders address
	// its result.
	ID string
	// Tool is the tool instantiated by name for this step.
	Tool string
	// Input is the raw step input; placeholders are resolved before the tool
	// runs.
	Input map[string]interface{}
}

// InteractionStartConfig is the parsed `interaction_start` chat-config block.
type InteractionStartConfig struct {
	// FailOnError stops the interaction when a step fails (default true). With
	// false the failure is logged, persisted on the step's result row and the
	// remaining steps still run.
	FailOnError bool
	// Timeout is applied per step.
	Timeout time.Duration
	// Steps run strictly sequentially in declaration order.
	Steps []InteractionStartStep
}

// interactionStartMarker is the persisted completion marker: it records that
// the chat already ran its startup and the result output of every step (so a
// later turn could reason about - or replay - the startup without re-running
// it).
type interactionStartMarker struct {
	CompletedAt time.Time                         `json:"completed_at"`
	Steps       map[string]map[string]interface{} `json:"steps,omitempty"`
}

// interactionStartHooks are the side effects of one startup run. The pipeline
// owns sequencing/idempotency/template resolution; everything that needs a live
// bot context (tool execution, row persistence, streaming) is injected so the
// pipeline is testable without a network or a bot.
type interactionStartHooks struct {
	// RunStep executes one step's tool with the already-resolved input. It must
	// honour ctx (the pipeline applies the per-step timeout to it).
	RunStep func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error)
	// PersistToolCall writes the assistant tool-call row of a step.
	PersistToolCall func(callID string, step InteractionStartStep, input map[string]interface{})
	// PersistToolResult writes the tool-result row of a step. failed marks the
	// row as a failed call.
	PersistToolResult func(callID string, step InteractionStartStep, result string, failed bool)
	// StreamStart/StreamStep/StreamEnd drive the chat UI progress frames.
	StreamStart func()
	StreamStep  func(step InteractionStartStep, input map[string]interface{}, result string, status string)
	StreamEnd   func()
	// Logf receives progress/continuation messages; defaults to logging.Infof.
	Logf func(format string, args ...interface{})
}

// interactionStartLoadMarker / interactionStartSaveMarker are the persistence
// seams of the completion marker. Overridden by tests.
var (
	interactionStartLoadMarker = loadInteractionStartMarkerFromDB
	interactionStartSaveMarker = saveInteractionStartMarkerToDB
	// interactionStartAgentTurnAllowed decides whether an integration-owned
	// agent turn may still run the startup (a chat's first turn only). It is a
	// seam so tests can make the decision deterministic without a message API.
	interactionStartAgentTurnAllowed = func(aih *AIHandlerImpl, chatUUID string) bool {
		return aih.isFirstInteractionTurn(chatUUID)
	}
)

// interactionStartGuard is the in-process idempotency fallback: when the marker
// cannot be persisted (no database handle), the steps must still not run twice
// in the same process.
var interactionStartGuard = struct {
	sync.Mutex
	claims map[string]struct{}
}{claims: map[string]struct{}{}}

// claimInteractionStart records that this process owns the startup of chatUUID.
// It reports false when this process already claimed it (running or done).
func claimInteractionStart(chatUUID string) bool {
	chatUUID = strings.TrimSpace(chatUUID)
	if chatUUID == "" {
		return false
	}
	interactionStartGuard.Lock()
	defer interactionStartGuard.Unlock()
	if _, claimed := interactionStartGuard.claims[chatUUID]; claimed {
		return false
	}
	interactionStartGuard.claims[chatUUID] = struct{}{}
	return true
}

// resetInteractionStartGuard clears the in-process claims (test helper).
func resetInteractionStartGuard() {
	interactionStartGuard.Lock()
	defer interactionStartGuard.Unlock()
	interactionStartGuard.claims = map[string]struct{}{}
}

// releaseInteractionStart drops the in-process claim of chatUUID (used when a
// startup was cancelled or failed so a later turn can try again).
func releaseInteractionStart(chatUUID string) {
	chatUUID = strings.TrimSpace(chatUUID)
	if chatUUID == "" {
		return
	}
	interactionStartGuard.Lock()
	defer interactionStartGuard.Unlock()
	delete(interactionStartGuard.claims, chatUUID)
}

// interactionStartClaim is the durable cross-worker startup state persisted in
// the chat-settings row. It is separate from the completion marker: a failed
// or cancelled attempt is visible here without pretending the startup completed.
type interactionStartClaim struct {
	Owner     string    `json:"owner,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	Status    string    `json:"status,omitempty"`
	Error     string    `json:"error,omitempty"`
}

const (
	interactionStartClaimRunning = "running"
	interactionStartClaimFailed  = "failed"
)

// interactionStartClaimOutcome is the result of trying to claim the startup.
type interactionStartClaimOutcome string

const (
	interactionStartOutcomeClaimed   interactionStartClaimOutcome = "claimed"
	interactionStartOutcomeCompleted interactionStartClaimOutcome = "completed"
	interactionStartOutcomeRunning   interactionStartClaimOutcome = "running"
	interactionStartOutcomeFailed    interactionStartClaimOutcome = "failed"
)

var interactionStartTokenSeq atomic.Uint64

func newInteractionStartClaimToken() string {
	return fmt.Sprintf("startup-%d-%d", time.Now().UnixNano(), interactionStartTokenSeq.Add(1))
}

// Seams for the durable claim state; tests can override them without a database.
var (
	interactionStartClaimDurable   = claimInteractionStartInDB
	interactionStartFailDurable    = failInteractionStartInDB
	interactionStartReleaseDurable = releaseInteractionStartInDB
	interactionStartClaimPollDelay = 200 * time.Millisecond
)

// claimInteractionStartInDB atomically claims chatUUID's startup for owner.
func claimInteractionStartInDB(chatUUID, owner string, staleAfter time.Duration) (interactionStartClaimOutcome, interactionStartClaim, error) {
	db := database.GetGlobalDB()
	if db == nil {
		return interactionStartOutcomeRunning, interactionStartClaim{}, fmt.Errorf("no database handle is available")
	}
	chatID, err := interactionStartChatID(db, chatUUID)
	if err != nil {
		return interactionStartOutcomeRunning, interactionStartClaim{}, err
	}
	var (
		outcome interactionStartClaimOutcome = interactionStartOutcomeRunning
		current interactionStartClaim
	)
	err = db.Transaction(func(tx *gorm.DB) error {
		// Serialize claim decisions per chat. SQLite serializes writes at the
		// database level and does not support SELECT ... FOR UPDATE.
		if tx.Dialector.Name() != "sqlite" {
			var chat database.Chat
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&chat, chatID).Error; err != nil {
				return err
			}
		}
		settings := database.ChatSettings{}
		findErr := tx.Where("chat_id = ?", chatID).First(&settings).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		config := map[string]interface{}{}
		if findErr == nil && len(settings.ConfigData) > 0 {
			if err := json.Unmarshal(settings.ConfigData, &config); err != nil {
				return err
			}
		}
		if _, completed := config[interactionStartMarkerSettingsKey]; completed {
			outcome = interactionStartOutcomeCompleted
			return nil
		}
		if raw, exists := config[interactionStartClaimSettingsKey]; exists {
			if encoded, marshalErr := json.Marshal(raw); marshalErr == nil {
				_ = json.Unmarshal(encoded, &current)
			}
		}
		now := time.Now().UTC()
		if current.Status == interactionStartClaimFailed {
			outcome = interactionStartOutcomeFailed
			return nil
		}
		if current.Status == interactionStartClaimRunning && current.Owner != "" {
			stale := staleAfter
			if stale <= 0 {
				stale = defaultInteractionStartTimeoutSeconds * time.Second
			}
			if current.StartedAt.IsZero() || now.Sub(current.StartedAt) < stale {
				outcome = interactionStartOutcomeRunning
				return nil
			}
		}
		current = interactionStartClaim{Owner: owner, StartedAt: now, Status: interactionStartClaimRunning}
		config[interactionStartClaimSettingsKey] = current
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		if findErr != nil {
			if err := tx.Create(&database.ChatSettings{ChatId: chatID, ConfigData: encoded}).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&settings).Update("config_data", database.JSONRaw(encoded)).Error; err != nil {
			return err
		}
		outcome = interactionStartOutcomeClaimed
		return nil
	})
	if err != nil {
		return outcome, current, err
	}
	return outcome, current, nil
}

// failInteractionStartInDB records a terminal failure of the current worker's
// claim so another waiting worker does not promote the pending message.
func failInteractionStartInDB(chatUUID, owner string, failure error) error {
	db := database.GetGlobalDB()
	if db == nil {
		return fmt.Errorf("no database handle is available")
	}
	chatID, err := interactionStartChatID(db, chatUUID)
	if err != nil {
		return err
	}
	message := ""
	if failure != nil {
		message = failure.Error()
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() != "sqlite" {
			var chat database.Chat
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&chat, chatID).Error; err != nil {
				return err
			}
		}
		settings := database.ChatSettings{}
		findErr := tx.Where("chat_id = ?", chatID).First(&settings).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		config := map[string]interface{}{}
		if findErr == nil && len(settings.ConfigData) > 0 {
			_ = json.Unmarshal(settings.ConfigData, &config)
		}
		config[interactionStartClaimSettingsKey] = interactionStartClaim{
			Owner:     owner,
			StartedAt: time.Now().UTC(),
			Status:    interactionStartClaimFailed,
			Error:     message,
		}
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		if findErr != nil {
			return tx.Create(&database.ChatSettings{ChatId: chatID, ConfigData: encoded}).Error
		}
		return tx.Model(&settings).Update("config_data", database.JSONRaw(encoded)).Error
	})
}

// releaseInteractionStartInDB removes the current worker's running claim (used
// on cancellation so the startup can be retried by a later turn).
func releaseInteractionStartInDB(chatUUID, owner string) error {
	db := database.GetGlobalDB()
	if db == nil {
		return fmt.Errorf("no database handle is available")
	}
	chatID, err := interactionStartChatID(db, chatUUID)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() != "sqlite" {
			var chat database.Chat
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&chat, chatID).Error; err != nil {
				return err
			}
		}
		settings := database.ChatSettings{}
		findErr := tx.Where("chat_id = ?", chatID).First(&settings).Error
		if findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return nil
			}
			return findErr
		}
		config := map[string]interface{}{}
		if len(settings.ConfigData) > 0 {
			_ = json.Unmarshal(settings.ConfigData, &config)
		}
		current := interactionStartClaim{}
		if raw, exists := config[interactionStartClaimSettingsKey]; exists {
			if encoded, marshalErr := json.Marshal(raw); marshalErr == nil {
				_ = json.Unmarshal(encoded, &current)
			}
		}
		if current.Owner != owner || current.Status != interactionStartClaimRunning {
			return nil
		}
		delete(config, interactionStartClaimSettingsKey)
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		return tx.Model(&settings).Update("config_data", database.JSONRaw(encoded)).Error
	})
}

// parseInteractionStartConfig parses the raw `interaction_start` config value.
// It reports whether the pipeline is enabled at all: an absent block or an
// empty step list is a no-op, a malformed block is an error.
func parseInteractionStartConfig(raw interface{}) (InteractionStartConfig, bool, error) {
	cfg := InteractionStartConfig{
		FailOnError: true,
		Timeout:     defaultInteractionStartTimeoutSeconds * time.Second,
	}
	if raw == nil {
		return cfg, false, nil
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return cfg, true, fmt.Errorf("interaction_start must be an object")
	}
	if value, exists := obj["fail_on_error"]; exists {
		flag, isBool := value.(bool)
		if !isBool {
			return cfg, true, fmt.Errorf("interaction_start.fail_on_error must be a boolean")
		}
		cfg.FailOnError = flag
	}
	if value, exists := obj["timeout_seconds"]; exists {
		seconds, ok := interactionStartNumber(value)
		if !ok || seconds <= 0 {
			return cfg, true, fmt.Errorf("interaction_start.timeout_seconds must be a positive number")
		}
		cfg.Timeout = time.Duration(seconds * float64(time.Second))
	}
	rawSteps, exists := obj["steps"]
	if !exists || rawSteps == nil {
		return cfg, false, nil
	}
	stepList, ok := rawSteps.([]interface{})
	if !ok {
		return cfg, true, fmt.Errorf("interaction_start.steps must be an array")
	}
	seen := map[string]struct{}{}
	for index, rawStep := range stepList {
		stepObj, ok := rawStep.(map[string]interface{})
		if !ok {
			return cfg, true, fmt.Errorf("interaction_start.steps[%d] must be an object", index)
		}
		id, _ := stepObj["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			return cfg, true, fmt.Errorf("interaction_start.steps[%d].id must be a non-empty string", index)
		}
		if _, duplicate := seen[id]; duplicate {
			return cfg, true, fmt.Errorf("interaction_start.steps[%d].id %q is duplicated", index, id)
		}
		seen[id] = struct{}{}
		tool, _ := stepObj["tool"].(string)
		tool = strings.TrimSpace(tool)
		if tool == "" {
			return cfg, true, fmt.Errorf("interaction_start.steps[%d].tool must be a non-empty string", index)
		}
		input := map[string]interface{}{}
		if rawInput, exists := stepObj["input"]; exists && rawInput != nil {
			inputObj, ok := rawInput.(map[string]interface{})
			if !ok {
				return cfg, true, fmt.Errorf("interaction_start.steps[%d].input must be an object", index)
			}
			input = inputObj
		}
		cfg.Steps = append(cfg.Steps, InteractionStartStep{ID: id, Tool: tool, Input: input})
	}
	return cfg, len(cfg.Steps) > 0, nil
}

// interactionStartNumber converts a config number to float64.
func interactionStartNumber(raw interface{}) (float64, bool) {
	switch typed := raw.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case json.Number:
		value, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return value, true
	default:
		return 0, false
	}
}

// interactionStartPlaceholderPattern matches a `{{ ... }}` placeholder and, as
// a whole match, its escaped `\{{ ... }}` form (which is emitted literally).
var interactionStartPlaceholderPattern = regexp.MustCompile(`\\?\{\{[^{}]*\}\}`)

// resolveInteractionStartValue resolves every placeholder in a step input
// recursively, returning the same shape with string leaves substituted.
func resolveInteractionStartValue(value interface{}, outputs map[string]map[string]interface{}) (interface{}, error) {
	switch typed := value.(type) {
	case string:
		return resolveInteractionStartString(typed, outputs)
	case map[string]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, raw := range typed {
			resolved, err := resolveInteractionStartValue(raw, outputs)
			if err != nil {
				return nil, fmt.Errorf("input[%q]: %w", key, err)
			}
			out[key] = resolved
		}
		return out, nil
	case []interface{}:
		out := make([]interface{}, len(typed))
		for index, raw := range typed {
			resolved, err := resolveInteractionStartValue(raw, outputs)
			if err != nil {
				return nil, fmt.Errorf("input[%d]: %w", index, err)
			}
			out[index] = resolved
		}
		return out, nil
	default:
		return value, nil
	}
}

// resolveInteractionStartString substitutes the placeholders of one string. A
// string without placeholders is returned unchanged; `\{{...}}` escapes a
// placeholder so it is emitted literally.
func resolveInteractionStartString(text string, outputs map[string]map[string]interface{}) (string, error) {
	matches := interactionStartPlaceholderPattern.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	var builder strings.Builder
	last := 0
	for _, index := range matches {
		start, end := index[0], index[1]
		builder.WriteString(text[last:start])
		token := text[start:end]
		if strings.HasPrefix(token, `\`) {
			builder.WriteString(token[1 : end-start])
			last = end
			continue
		}
		expression := strings.TrimSpace(token[2 : len(token)-2])
		replacement, err := resolveInteractionStartExpression(expression, outputs)
		if err != nil {
			return "", err
		}
		builder.WriteString(replacement)
		last = end
	}
	builder.WriteString(text[last:])
	return builder.String(), nil
}

// resolveInteractionStartExpression resolves one placeholder expression:
//
//	{{env.NAME}}                      process environment (unset is an error)
//	{{startup.<id>.<field>[.sub...]}} a scalar field of a previous step's result
//	{{startup.<id>}}                  the whole step result as JSON text
func resolveInteractionStartExpression(expression string, outputs map[string]map[string]interface{}) (string, error) {
	if expression == "" {
		return "", fmt.Errorf("empty placeholder")
	}
	if name, isEnv := strings.CutPrefix(expression, "env."); isEnv {
		name = strings.TrimSpace(name)
		if name == "" {
			return "", fmt.Errorf("placeholder %q does not name an environment variable", expression)
		}
		value, exists := os.LookupEnv(name)
		if !exists {
			return "", fmt.Errorf("environment variable %q is not set", name)
		}
		return value, nil
	}
	path, isStartup := strings.CutPrefix(expression, "startup.")
	if !isStartup {
		return "", fmt.Errorf("unsupported placeholder %q (expected startup.* or env.*)", expression)
	}
	segments := strings.Split(path, ".")
	stepID := strings.TrimSpace(segments[0])
	if stepID == "" {
		return "", fmt.Errorf("invalid placeholder %q", expression)
	}
	output, exists := outputs[stepID]
	if !exists {
		return "", fmt.Errorf("unknown interaction_start step %q", stepID)
	}
	if len(segments) == 1 {
		encoded, err := json.Marshal(output)
		if err != nil {
			return "", fmt.Errorf("interaction_start step %q result is not JSON-serializable: %w", stepID, err)
		}
		return string(encoded), nil
	}
	var current interface{} = output
	trail := make([]string, 0, len(segments)-1)
	for _, rawSegment := range segments[1:] {
		segment := strings.TrimSpace(rawSegment)
		if segment == "" {
			return "", fmt.Errorf("invalid placeholder %q", expression)
		}
		trail = append(trail, segment)
		object, isObject := current.(map[string]interface{})
		if !isObject {
			return "", fmt.Errorf("placeholder %q addresses %q of a non-object value", expression, strings.Join(trail, "."))
		}
		next, exists := object[segment]
		if !exists {
			return "", fmt.Errorf("interaction_start step %q has no field %q", stepID, strings.Join(trail, "."))
		}
		current = next
	}
	scalar, ok := interactionStartScalarString(current)
	if !ok {
		return "", fmt.Errorf("placeholder %q resolved to a non-scalar value", expression)
	}
	return scalar, nil
}

// interactionStartScalarString renders a scalar placeholder value as text.
func interactionStartScalarString(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case bool:
		return strconv.FormatBool(typed), true
	case json.Number:
		return typed.String(), true
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprintf("%v", typed), true
	default:
		return "", false
	}
}

// decodeInteractionStartStepResult turns a tool result into the output map a
// later step addresses through `{{startup.<id>.<field>}}`. A JSON object is
// used as-is, any other JSON value (or plain text) is wrapped under "result".
func decodeInteractionStartStepResult(result string) map[string]interface{} {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return map[string]interface{}{}
	}
	var object map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &object); err == nil && object != nil {
		return object
	}
	var decoded interface{}
	if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
		return map[string]interface{}{"result": decoded}
	}
	return map[string]interface{}{"result": trimmed}
}

// interactionStartMarkerStepOutputLimit caps how much of a single step's output
// is persisted in the completion marker. The marker lives on the chat's
// settings row, so a command dump must not turn it into a multi-megabyte blob;
// the live step outputs (used for template resolution) stay untouched.
const interactionStartMarkerStepOutputLimit = 64 * 1024

// interactionStartMarkerOutputs prepares the step outputs stored in the marker.
func interactionStartMarkerOutputs(outputs map[string]map[string]interface{}) map[string]map[string]interface{} {
	if len(outputs) == 0 {
		return nil
	}
	out := make(map[string]map[string]interface{}, len(outputs))
	for stepID, output := range outputs {
		encoded, err := json.Marshal(output)
		if err == nil && len(encoded) > interactionStartMarkerStepOutputLimit {
			out[stepID] = map[string]interface{}{
				"truncated": true,
				"bytes":     len(encoded),
			}
			continue
		}
		out[stepID] = output
	}
	return out
}

// runInteractionStartPipeline runs the configured steps sequentially, threading
// each step's output into the placeholders of the following steps. It is
// idempotent per chat: an existing completion marker or an earlier in-process
// run short-circuits it.
func runInteractionStartPipeline(ctx context.Context, chatUUID string, cfg InteractionStartConfig, hooks interactionStartHooks) error {
	if len(cfg.Steps) == 0 {
		return nil
	}
	logf := hooks.Logf
	if logf == nil {
		logf = logging.Infof
	}
	chatUUID = strings.TrimSpace(chatUUID)
	if chatUUID == "" {
		return fmt.Errorf("interaction_start needs the chat identity of the running turn")
	}
	if _, completed := interactionStartLoadMarker(chatUUID); completed {
		logf("interaction_start: chat %s already completed its startup, skipping", chatUUID)
		return nil
	}
	if !claimInteractionStart(chatUUID) {
		logf("interaction_start: startup of chat %s already ran in this process, skipping", chatUUID)
		return nil
	}
	return executeInteractionStartPipeline(ctx, chatUUID, cfg, hooks, logf)
}

// executeInteractionStartPipeline runs the steps of a startup whose claim the
// caller already owns. It persists the completion marker on success and
// returns the step error under fail_on_error=true (without saving a marker).
func executeInteractionStartPipeline(ctx context.Context, chatUUID string, cfg InteractionStartConfig, hooks interactionStartHooks, logf func(string, ...interface{})) error {
	if logf == nil {
		logf = logging.Infof
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultInteractionStartTimeoutSeconds * time.Second
	}

	if hooks.StreamStart != nil {
		hooks.StreamStart()
	}
	if hooks.StreamEnd != nil {
		defer hooks.StreamEnd()
	}

	outputs := map[string]map[string]interface{}{}
	runID := time.Now().UTC().UnixNano()
	for index, step := range cfg.Steps {
		callID := fmt.Sprintf("interaction_start_%s_%d_%d", step.ID, runID, index)
		input, resolveErr := resolveInteractionStartStepInput(step, outputs)
		if resolveErr != nil {
			if hooks.PersistToolCall != nil {
				hooks.PersistToolCall(callID, step, step.Input)
			}
			if hooks.PersistToolResult != nil {
				hooks.PersistToolResult(callID, step, resolveErr.Error(), true)
			}
			if hooks.StreamStep != nil {
				hooks.StreamStep(step, step.Input, resolveErr.Error(), ToolCallStatusFailed)
			}
			if failErr := interactionStartStepFailure(cfg, logf, step, resolveErr, outputs); failErr != nil {
				return failErr
			}
			continue
		}
		if hooks.PersistToolCall != nil {
			hooks.PersistToolCall(callID, step, input)
		}
		if hooks.StreamStep != nil {
			hooks.StreamStep(step, input, "", ToolCallStatusOngoing)
		}

		logf("interaction_start: running step %q (%s)", step.ID, step.Tool)
		stepCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
		result, runErr := hooks.RunStep(stepCtx, step, input)
		cancel()
		if ctxErr := ctx.Err(); ctxErr != nil {
			// A user stop / superseding message must abort the startup, not be
			// reported as a step failure.
			return ctxErr
		}
		if runErr != nil {
			if stepCtx.Err() == context.DeadlineExceeded {
				runErr = fmt.Errorf("timed out after %s: %w", cfg.Timeout, runErr)
			}
			if hooks.PersistToolResult != nil {
				hooks.PersistToolResult(callID, step, runErr.Error(), true)
			}
			if hooks.StreamStep != nil {
				hooks.StreamStep(step, input, runErr.Error(), ToolCallStatusFailed)
			}
			if failErr := interactionStartStepFailure(cfg, logf, step, runErr, outputs); failErr != nil {
				return failErr
			}
			continue
		}

		outputs[step.ID] = decodeInteractionStartStepResult(result)
		if hooks.PersistToolResult != nil {
			hooks.PersistToolResult(callID, step, result, false)
		}
		if hooks.StreamStep != nil {
			hooks.StreamStep(step, input, result, ToolCallStatusSucceeded)
		}
	}

	marker := interactionStartMarker{CompletedAt: time.Now().UTC(), Steps: interactionStartMarkerOutputs(outputs)}
	if err := interactionStartSaveMarker(chatUUID, marker); err != nil {
		// The in-process guard already keeps the steps single-run, so a marker
		// that could not be persisted is a warning, not a turn failure.
		logging.Errorf("interaction_start: could not persist completion marker for chat %s: %v", chatUUID, err)
	}
	logf("interaction_start: chat %s completed %d startup step(s)", chatUUID, len(cfg.Steps))
	return nil
}

// ensureInteractionStartCompleted is the cross-worker-safe startup gate used by
// the bot-reply worker before it releases a pending user message. A durable
// claim in the chat-settings row guarantees exactly one worker executes the
// steps; a concurrent worker waits for the completion marker (or observes a
// terminal failure) instead of promoting its message early. Cancellation
// releases the claim so a later turn can run the startup again.
func ensureInteractionStartCompleted(ctx context.Context, chatUUID string, cfg InteractionStartConfig, hooks interactionStartHooks) error {
	if len(cfg.Steps) == 0 {
		return nil
	}
	logf := hooks.Logf
	if logf == nil {
		logf = logging.Infof
	}
	chatUUID = strings.TrimSpace(chatUUID)
	if chatUUID == "" {
		return fmt.Errorf("interaction_start needs the chat identity of the running turn")
	}
	if _, completed := interactionStartLoadMarker(chatUUID); completed {
		logf("interaction_start: chat %s already completed its startup, skipping", chatUUID)
		return nil
	}
	staleAfter := cfg.Timeout * time.Duration(len(cfg.Steps))
	if staleAfter <= 0 {
		staleAfter = defaultInteractionStartTimeoutSeconds * time.Second
	}
	staleAfter += 5 * time.Minute

	// Without a database handle fall back to the in-process guard (test hosts
	// and embedded use); the marker is persisted via the same seam.
	if database.GetGlobalDB() == nil {
		if !claimInteractionStart(chatUUID) {
			logf("interaction_start: startup of chat %s already ran in this process, skipping", chatUUID)
			return nil
		}
		err := executeInteractionStartPipeline(ctx, chatUUID, cfg, hooks, logf)
		if err != nil {
			releaseInteractionStart(chatUUID)
		}
		return err
	}

	owner := newInteractionStartClaimToken()
	for {
		outcome, claim, err := interactionStartClaimDurable(chatUUID, owner, staleAfter)
		if err != nil {
			return fmt.Errorf("interaction_start: could not claim startup for chat %s: %w", chatUUID, err)
		}
		switch outcome {
		case interactionStartOutcomeCompleted:
			logf("interaction_start: chat %s already completed its startup, skipping", chatUUID)
			return nil
		case interactionStartOutcomeFailed:
			if strings.TrimSpace(claim.Error) != "" {
				return fmt.Errorf("interaction_start: startup of chat %s failed: %s", chatUUID, claim.Error)
			}
			return fmt.Errorf("interaction_start: startup of chat %s failed", chatUUID)
		case interactionStartOutcomeRunning:
			delay := interactionStartClaimPollDelay
			if delay <= 0 {
				delay = 200 * time.Millisecond
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		case interactionStartOutcomeClaimed:
			// Mirror the claim into the in-process guard so a later call in the
			// same process (e.g. GenerateResponse right after promotion) still
			// short-circuits even if the marker could not be persisted.
			claimInteractionStart(chatUUID)
			err := executeInteractionStartPipeline(ctx, chatUUID, cfg, hooks, logf)
			if err != nil {
				releaseInteractionStart(chatUUID)
				if ctx.Err() != nil {
					_ = interactionStartReleaseDurable(chatUUID, owner)
					return ctx.Err()
				}
				if failErr := interactionStartFailDurable(chatUUID, owner, err); failErr != nil {
					logging.Errorf("interaction_start: could not persist failure state for chat %s: %v", chatUUID, failErr)
				}
				return err
			}
			return nil
		}
	}
}

// EnsureConfiguredInteractionStart is the worker-side pre-materialization gate:
// it runs the config-declared startup pipeline before a pending user message is
// revealed, waiting for another worker's startup if one is already in flight.
func (aih *AIHandlerImpl) EnsureConfiguredInteractionStart(ctx context.Context, message wsapi.NewMessage, configMap map[string]interface{}, toolInit map[string]interface{}) error {
	cfg, enabled, err := parseInteractionStartConfig(configMap[interactionStartConfigKey])
	if err != nil {
		return fmt.Errorf("invalid interaction_start config: %w", err)
	}
	if !enabled {
		return nil
	}
	if _, completed := interactionStartLoadMarker(message.Content.ChatUUID); completed {
		return nil
	}
	return ensureInteractionStartCompleted(ctx, message.Content.ChatUUID, cfg, newInteractionStartHooks(aih, message, toolInit))
}

// resolveInteractionStartStepInput resolves a step's placeholders, reporting a
// clear error naming the step.
func resolveInteractionStartStepInput(step InteractionStartStep, outputs map[string]map[string]interface{}) (map[string]interface{}, error) {
	resolved, err := resolveInteractionStartValue(step.Input, outputs)
	if err != nil {
		return nil, fmt.Errorf("step %q: %w", step.ID, err)
	}
	input, ok := resolved.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("step %q: input did not resolve to an object", step.ID)
	}
	return input, nil
}

// interactionStartStepFailure applies the `fail_on_error` policy of a failed
// step: stop with a clear error, or log the failure, remember it on the step
// output and continue.
func interactionStartStepFailure(cfg InteractionStartConfig, logf func(string, ...interface{}), step InteractionStartStep, stepErr error, outputs map[string]map[string]interface{}) error {
	if cfg.FailOnError {
		return fmt.Errorf("interaction_start step %q (%s) failed: %w", step.ID, step.Tool, stepErr)
	}
	logf("interaction_start: step %q failed, continuing because fail_on_error is false: %v", step.ID, stepErr)
	outputs[step.ID] = map[string]interface{}{"error": stepErr.Error()}
	return nil
}

// runConfiguredInteractionStart is the GenerateResponse entry point: it parses
// the pipeline from the chat config and runs it before the model is invoked.
func (aih *AIHandlerImpl) runConfiguredInteractionStart(ctx context.Context, message wsapi.NewMessage, configMap map[string]interface{}, toolInit map[string]interface{}, hasAgentSpec bool) error {
	cfg, enabled, err := parseInteractionStartConfig(configMap[interactionStartConfigKey])
	if err != nil {
		return fmt.Errorf("invalid interaction_start config: %w", err)
	}
	if !enabled {
		return nil
	}
	// An integration-owned agent turn carries a turn spec on every turn; the
	// startup belongs to the first turn of the chat only. A chat that already
	// completed its startup needs neither the marker reload below nor an extra
	// history read.
	if hasAgentSpec {
		if _, completed := interactionStartLoadMarker(message.Content.ChatUUID); completed {
			return nil
		}
		if !interactionStartAgentTurnAllowed(aih, message.Content.ChatUUID) {
			logging.Debugf("interaction_start: chat %s is past its first turn, skipping the startup for an agent turn", message.Content.ChatUUID)
			return nil
		}
	}
	return runInteractionStartPipeline(ctx, message.Content.ChatUUID, cfg, newInteractionStartHooks(aih, message, toolInit))
}

// isFirstInteractionTurn reports whether the running turn is the chat's first
// conversational turn. The triggering message is already persisted, so a first
// turn sees at most that single conversational row.
func (aih *AIHandlerImpl) isFirstInteractionTurn(chatUUID string) bool {
	if aih == nil || aih.botContext == nil || aih.botContext.Client == nil {
		return true
	}
	err, page := aih.botContext.Client.GetMessages(chatUUID, 1, 2)
	if err != nil {
		// Conservative: an unreadable history must not run the startup on a
		// later turn of a long agent chat.
		return false
	}
	conversational := 0
	for _, row := range page.Rows {
		if isNonConversationalMessage(row) {
			continue
		}
		conversational++
	}
	return conversational <= 1
}

// newInteractionStartHooks builds the live side effects of a startup run: tool
// execution with the trusted runtime, hidden persisted rows and UI progress
// frames.
func newInteractionStartHooks(aih *AIHandlerImpl, message wsapi.NewMessage, toolInit map[string]interface{}) interactionStartHooks {
	sessionID := fmt.Sprintf("%s-interaction-start-%d", message.Content.ChatUUID, time.Now().UnixNano())
	var (
		seq      int64
		streamed []interface{}
	)
	nextSeq := func() int64 {
		seq++
		return seq
	}
	stream := func(step InteractionStartStep, input map[string]interface{}, result string, status string) {
		if aih == nil || aih.botContext == nil || aih.botContext.WSHandler == nil {
			return
		}
		frame := map[string]interface{}{
			"id":     step.ID,
			"name":   step.Tool,
			"result": truncatePersistedToolResult(result),
			"status": status,
		}
		if len(input) > 0 {
			frame["arguments"] = input
		}
		updated := false
		for index, raw := range streamed {
			existing, ok := raw.(map[string]interface{})
			if !ok || existing["id"] != step.ID {
				continue
			}
			for key, value := range frame {
				existing[key] = value
			}
			streamed[index] = existing
			updated = true
			break
		}
		if !updated {
			streamed = append(streamed, frame)
		}
		meta := map[string]interface{}{
			"partial_phase":    "interaction_start",
			"startup_step":     step.ID,
			"startup_tool":     step.Tool,
			"startup_status":   status,
			"startup_progress": len(streamed),
		}
		aih.botContext.WSHandler.MessageHandler.SendMessage(
			aih.botContext.WSHandler,
			message.Content.SenderUUID,
			aih.botContext.WSHandler.MessageHandler.NewPartialMessage(
				message.Content.ChatUUID,
				message.Content.SenderUUID,
				sessionID,
				nextSeq(),
				"",
				[]string{""},
				&meta,
				&streamed,
				nil,
			),
		)
	}
	streamPartial := func(frameType string) {
		if aih == nil || aih.botContext == nil || aih.botContext.WSHandler == nil {
			return
		}
		var payload []byte
		switch frameType {
		case "start":
			payload = aih.botContext.WSHandler.MessageHandler.StartPartialMessage(
				message.Content.ChatUUID,
				message.Content.SenderUUID,
				sessionID,
			)
		case "end":
			payload = aih.botContext.WSHandler.MessageHandler.EndPartialMessage(
				message.Content.ChatUUID,
				message.Content.SenderUUID,
				sessionID,
			)
		}
		if payload == nil {
			return
		}
		aih.botContext.WSHandler.MessageHandler.SendMessage(
			aih.botContext.WSHandler,
			message.Content.SenderUUID,
			payload,
		)
	}
	return interactionStartHooks{
		RunStep: func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
			return aih.runInteractionStartStep(ctx, message, step, input, toolInit)
		},
		PersistToolCall: func(callID string, step InteractionStartStep, input map[string]interface{}) {
			meta := interactionStartRowMetadata(step)
			meta["tool_call_id"] = callID
			toolCalls := []interface{}{map[string]interface{}{
				"id":        callID,
				"name":      step.Tool,
				"arguments": input,
				"status":    ToolCallStatusOngoing,
			}}
			aih.persistInteractionStartRow(message, "", meta, &toolCalls)
		},
		PersistToolResult: func(callID string, step InteractionStartStep, result string, failed bool) {
			meta := interactionStartRowMetadata(step)
			meta["tool_call_id"] = callID
			status := ToolCallStatusSucceeded
			if failed {
				status = ToolCallStatusFailed
				meta["error"] = result
			}
			meta["status"] = status
			aih.persistInteractionStartRow(message, truncatePersistedToolResult(result), meta, nil)
		},
		StreamStart: func() { streamPartial("start") },
		StreamStep:  stream,
		StreamEnd:   func() { streamPartial("end") },
	}
}

// interactionStartRowMetadata builds the metadata of a persisted startup row:
// it is visible in the chat UI but excluded from the model context.
func interactionStartRowMetadata(step InteractionStartStep) map[string]interface{} {
	return map[string]interface{}{
		interactionStartContextExcludeKey: map[string]interface{}{"exclude": true},
		interactionStartRowMetadataKey: map[string]interface{}{
			"step": step.ID,
			"tool": step.Tool,
		},
	}
}

// persistInteractionStartRow writes one startup row through the same message
// path the tool loop uses.
func (aih *AIHandlerImpl) persistInteractionStartRow(message wsapi.NewMessage, text string, meta map[string]interface{}, toolCalls *[]interface{}) {
	if aih == nil || aih.botContext == nil || aih.botContext.Client == nil {
		return
	}
	payload := client.SendMessage{
		Text:      text,
		MetaData:  &meta,
		ToolCalls: toolCalls,
	}
	if err := aih.botContext.Client.SendChatMessage(message.Content.ChatUUID, payload); err != nil {
		logging.Errorf("interaction_start: failed to persist startup row for chat %s: %v", message.Content.ChatUUID, err)
	}
}

// runInteractionStartStep instantiates a step's tool by name and runs it with
// the same trusted runtime a model-issued call receives. The tool needs no
// confirmation: the startup pipeline is server-side.
func (aih *AIHandlerImpl) runInteractionStartStep(ctx context.Context, message wsapi.NewMessage, step InteractionStartStep, input map[string]interface{}, toolInit map[string]interface{}) (string, error) {
	EnsureExternalToolsRegistered()
	tool, found := NewToolByName(step.Tool)
	if !found || tool == nil {
		return "", fmt.Errorf("tool %q is not registered", step.Tool)
	}
	runtime := trustedToolRuntime(aih, message.Content.ChatUUID, message.Content.SenderUUID)
	initData, ok := toolInit[step.Tool]
	if !ok {
		initData, ok = toolInit[tool.GetToolName()]
	}
	if !ok {
		initData = map[string]interface{}{}
	}
	tool.SetInitData(mergeToolInitWithTrustedRuntime(initData, runtime))
	arguments, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("could not encode %s step input: %w", step.Tool, err)
	}
	toolInput, parseErr := tool.ParseArguments(string(arguments))
	if parseErr != nil {
		return "", fmt.Errorf("invalid %s input: %w", step.Tool, parseErr)
	}
	if contextTool, isContextTool := tool.(ContextTool); isContextTool {
		return contextTool.RunToolContext(ctx, toolInput)
	}
	return tool.RunTool(toolInput)
}

// isContextExcludedMessage reports whether a stored row is marked to stay out
// of the model context (`{"context": {"exclude": true}}`, ci#1760). The
// interaction_start startup rows are visible in the chat UI/audit trail but must
// never reach the provider transcript.
func isContextExcludedMessage(msg client.ListedMessage) bool {
	return chatstate.IsContextExcludedMetadata(msg.MetaData)
}

// loadInteractionStartMarkerFromDB reads the persisted startup marker of a chat
// from its chat-settings row.
func loadInteractionStartMarkerFromDB(chatUUID string) (interactionStartMarker, bool) {
	marker := interactionStartMarker{}
	db := database.GetGlobalDB()
	if db == nil {
		return marker, false
	}
	chatID, err := interactionStartChatID(db, chatUUID)
	if err != nil {
		return marker, false
	}
	settings := database.ChatSettings{}
	if err := db.Where("chat_id = ?", chatID).First(&settings).Error; err != nil {
		return marker, false
	}
	if len(settings.ConfigData) == 0 {
		return marker, false
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(settings.ConfigData, &config); err != nil {
		return marker, false
	}
	raw, exists := config[interactionStartMarkerSettingsKey]
	if !exists {
		return marker, false
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return marker, false
	}
	if err := json.Unmarshal(encoded, &marker); err != nil {
		return marker, false
	}
	return marker, true
}

// saveInteractionStartMarkerToDB persists the startup marker of a chat next to
// the other chat-settings state, preserving the keys it does not own.
func saveInteractionStartMarkerToDB(chatUUID string, marker interactionStartMarker) error {
	db := database.GetGlobalDB()
	if db == nil {
		return fmt.Errorf("no database handle is available")
	}
	chatID, err := interactionStartChatID(db, chatUUID)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		settings := database.ChatSettings{}
		findErr := tx.Where("chat_id = ?", chatID).First(&settings).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		config := map[string]interface{}{}
		if findErr == nil && len(settings.ConfigData) > 0 {
			_ = json.Unmarshal(settings.ConfigData, &config)
		}
		config[interactionStartMarkerSettingsKey] = marker
		delete(config, interactionStartClaimSettingsKey)
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		if findErr != nil {
			return tx.Create(&database.ChatSettings{ChatId: chatID, ConfigData: encoded}).Error
		}
		return tx.Model(&settings).Update("config_data", database.JSONRaw(encoded)).Error
	})
}

// interactionStartChatID resolves the numeric chat id of a chat UUID.
func interactionStartChatID(db *gorm.DB, chatUUID string) (uint, error) {
	var chat database.Chat
	if err := db.Where("uuid = ?", strings.TrimSpace(chatUUID)).First(&chat).Error; err != nil {
		return 0, err
	}
	return chat.ID, nil
}
