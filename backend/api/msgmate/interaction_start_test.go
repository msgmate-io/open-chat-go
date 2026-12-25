package msgmate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	wsapi "backend/api/websocket"
	"backend/database"
	client "git.msgmate.io/open-chat/open-chat-go-golang-client/goclient"
)

// interactionStartTestOutputs is the step-result map the template tests resolve
// placeholders against.
func interactionStartTestOutputs() map[string]map[string]interface{} {
	return map[string]map[string]interface{}{
		"workspace": {
			"workspace_uuid": "ws-123",
			"project_path":   "/tmp/project",
			"auto_sandbox":   true,
			"port":           1984,
			"nested": map[string]interface{}{
				"sandbox": map[string]interface{}{"workspace_uuid": "ws-nested"},
			},
		},
		"clone": {"branch": "main"},
	}
}

func TestResolveInteractionStartTemplates(t *testing.T) {
	t.Setenv("INTERACTION_START_TEST_URL", "http://forgejo.local")

	tests := []struct {
		name    string
		input   interface{}
		want    string
		wantErr string
	}{
		{name: "simple field", input: "{{startup.workspace.workspace_uuid}}", want: "ws-123"},
		{name: "nested field", input: "{{startup.workspace.nested.sandbox.workspace_uuid}}", want: "ws-nested"},
		{name: "embedded in text", input: "{{startup.workspace.project_path}}/sub", want: "/tmp/project/sub"},
		{name: "bool scalar", input: "{{startup.workspace.auto_sandbox}}", want: "true"},
		{name: "number scalar", input: "{{startup.workspace.port}}", want: "1984"},
		{name: "whole step json", input: "{{startup.clone}}", want: `{"branch":"main"}`},
		{name: "env variable", input: "{{env.INTERACTION_START_TEST_URL}}/owner/repo", want: "http://forgejo.local/owner/repo"},
		{name: "no placeholder", input: "git status", want: "git status"},
		{name: "escaped placeholder is literal", input: `\{{startup.workspace.project_path}}`, want: "{{startup.workspace.project_path}}"},
		{name: "unknown step", input: "{{startup.missing.field}}", wantErr: "unknown interaction_start step"},
		{name: "unknown field", input: "{{startup.workspace.missing}}", wantErr: `has no field "missing"`},
		{name: "unknown nested field", input: "{{startup.workspace.nested.sandbox.missing}}", wantErr: `has no field "nested.sandbox.missing"`},
		{name: "non scalar value", input: "{{startup.workspace.nested}}", wantErr: "non-scalar"},
		{name: "unset env", input: "{{env.INTERACTION_START_TEST_MISSING}}", wantErr: "is not set"},
		{name: "unsupported expression", input: "{{something.else}}", wantErr: "unsupported placeholder"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := resolveInteractionStartValue(tc.input, interactionStartTestOutputs())
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected an error containing %q, got %v", tc.wantErr, resolved)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got, ok := resolved.(string)
			if !ok {
				t.Fatalf("resolved value is not a string: %#v", resolved)
			}
			if got != tc.want {
				t.Fatalf("resolved %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveInteractionStartTemplatesInNestedInput(t *testing.T) {
	input := map[string]interface{}{
		"workspace_uuid": "{{startup.workspace.workspace_uuid}}",
		"options": map[string]interface{}{
			"submodules": true,
			"env":        []interface{}{"A={{startup.clone.branch}}", 42},
		},
	}
	resolved, err := resolveInteractionStartValue(input, interactionStartTestOutputs())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	object, ok := resolved.(map[string]interface{})
	if !ok {
		t.Fatalf("resolved value is not an object: %#v", resolved)
	}
	if object["workspace_uuid"] != "ws-123" {
		t.Fatalf("workspace_uuid = %#v", object["workspace_uuid"])
	}
	options, ok := object["options"].(map[string]interface{})
	if !ok {
		t.Fatalf("options is not an object: %#v", object["options"])
	}
	if options["submodules"] != true {
		t.Fatalf("non-string leaves must be untouched, got %#v", options["submodules"])
	}
	env, ok := options["env"].([]interface{})
	if !ok || len(env) != 2 {
		t.Fatalf("env = %#v", options["env"])
	}
	if env[0] != "A=main" || env[1] != 42 {
		t.Fatalf("env = %#v", env)
	}
}

// interactionStartTestHooks builds recording hooks around a step runner and a
// fake marker store, so the pipeline can be exercised without a bot context.
func interactionStartTestHooks(t *testing.T, run func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error), markers map[string]interactionStartMarker) (interactionStartHooks, *interactionStartTestRecorder) {
	t.Helper()

	previousLoad, previousSave := interactionStartLoadMarker, interactionStartSaveMarker
	interactionStartLoadMarker = func(chatUUID string) (interactionStartMarker, bool) {
		marker, ok := markers[chatUUID]
		return marker, ok
	}
	interactionStartSaveMarker = func(chatUUID string, marker interactionStartMarker) error {
		markers[chatUUID] = marker
		return nil
	}
	resetInteractionStartGuard()
	t.Cleanup(func() {
		interactionStartLoadMarker = previousLoad
		interactionStartSaveMarker = previousSave
		resetInteractionStartGuard()
	})

	recorder := &interactionStartTestRecorder{inputs: map[string]map[string]interface{}{}}
	hooks := interactionStartHooks{
		RunStep: func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
			recorder.order = append(recorder.order, step.ID)
			recorder.inputs[step.ID] = input
			return run(ctx, step, input)
		},
		PersistToolCall: func(callID string, step InteractionStartStep, input map[string]interface{}) {
			recorder.calls = append(recorder.calls, callID)
		},
		PersistToolResult: func(callID string, step InteractionStartStep, result string, failed bool) {
			recorder.results = append(recorder.results, interactionStartTestResult{
				callID: callID,
				stepID: step.ID,
				result: result,
				failed: failed,
			})
		},
		StreamStart: func() { recorder.stream = append(recorder.stream, "start") },
		StreamStep: func(step InteractionStartStep, input map[string]interface{}, result string, status string) {
			recorder.stream = append(recorder.stream, step.ID+":"+status)
		},
		StreamEnd: func() { recorder.stream = append(recorder.stream, "end") },
		Logf:      func(format string, args ...interface{}) {},
	}
	return hooks, recorder
}

type interactionStartTestRecorder struct {
	order   []string
	inputs  map[string]map[string]interface{}
	calls   []string
	results []interactionStartTestResult
	stream  []string
}

type interactionStartTestResult struct {
	callID string
	stepID string
	result string
	failed bool
}

func interactionStartTestConfig(t *testing.T, raw string) InteractionStartConfig {
	t.Helper()
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	cfg, enabled, err := parseInteractionStartConfig(decoded)
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	if !enabled {
		t.Fatalf("config did not enable the pipeline")
	}
	return cfg
}

// TestRunInteractionStartPipelineThreadsStepOutputs is the sequencing contract:
// steps run in declaration order and each step sees the previously resolved
// outputs of the steps before it.
func TestRunInteractionStartPipelineThreadsStepOutputs(t *testing.T) {
	cfg := interactionStartTestConfig(t, `{
		"steps": [
			{"id": "sandbox", "tool": "coder_select_workspace", "input": {"auto_sandbox": true}},
			{"id": "checkout", "tool": "git_clone", "input": {"destination": "{{startup.sandbox.project_path}}"}},
			{"id": "setup", "tool": "coder_bash", "input": {
				"workspace_uuid": "{{startup.sandbox.sandbox.workspace_uuid}}",
				"previous_ok": "{{startup.checkout.ok}}"
			}}
		]
	}`)

	markers := map[string]interactionStartMarker{}
	hooks, recorder := interactionStartTestHooks(t, func(_ context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
		switch step.ID {
		case "sandbox":
			return `{"sandbox": {"workspace_uuid": "ws-1"}, "project_path": "/work/project"}`, nil
		case "checkout":
			return `{"ok": true}`, nil
		case "setup":
			return `{"command_output": "workspace ready"}`, nil
		default:
			return "", errors.New("unexpected step")
		}
	}, markers)

	if err := runInteractionStartPipeline(context.Background(), "chat-1", cfg, hooks); err != nil {
		t.Fatalf("pipeline failed: %v", err)
	}

	if got := strings.Join(recorder.order, ","); got != "sandbox,checkout,setup" {
		t.Fatalf("step order = %q", got)
	}
	if got := recorder.inputs["checkout"]["destination"]; got != "/work/project" {
		t.Fatalf("checkout destination = %#v", got)
	}
	if got := recorder.inputs["setup"]["workspace_uuid"]; got != "ws-1" {
		t.Fatalf("setup workspace_uuid = %#v", got)
	}
	if got := recorder.inputs["setup"]["previous_ok"]; got != "true" {
		t.Fatalf("setup previous_ok = %#v", got)
	}
	if len(recorder.results) != 3 {
		t.Fatalf("expected 3 persisted results, got %d", len(recorder.results))
	}
	for _, result := range recorder.results {
		if result.failed {
			t.Fatalf("step %q unexpectedly persisted as failed", result.stepID)
		}
	}
	marker, ok := markers["chat-1"]
	if !ok {
		t.Fatalf("completion marker was not persisted")
	}
	if len(marker.Steps) != 3 {
		t.Fatalf("marker steps = %#v", marker.Steps)
	}
	if got := marker.Steps["sandbox"]["project_path"]; got != "/work/project" {
		t.Fatalf("marker sandbox project_path = %#v", got)
	}
	if marker.CompletedAt.IsZero() {
		t.Fatalf("marker has no completion timestamp")
	}
}

// TestRunInteractionStartPipelineFailOnError covers both policies: the default
// true stops at the failing step, false logs and continues.
func TestRunInteractionStartPipelineFailOnError(t *testing.T) {
	raw := `{
		"steps": [
			{"id": "sandbox", "tool": "coder_select_workspace", "input": {}},
			{"id": "checkout", "tool": "git_clone", "input": {}},
			{"id": "setup", "tool": "coder_bash", "input": {}}
		]
	}`

	t.Run("fail_on_error true stops", func(t *testing.T) {
		cfg := interactionStartTestConfig(t, raw)
		markers := map[string]interactionStartMarker{}
		hooks, recorder := interactionStartTestHooks(t, func(_ context.Context, step InteractionStartStep, _ map[string]interface{}) (string, error) {
			if step.ID == "checkout" {
				return "", errors.New("clone failed: repository not found")
			}
			return `{"ok": true}`, nil
		}, markers)

		err := runInteractionStartPipeline(context.Background(), "chat-fail", cfg, hooks)
		if err == nil {
			t.Fatalf("expected the pipeline to fail")
		}
		if !strings.Contains(err.Error(), "checkout") || !strings.Contains(err.Error(), "clone failed") {
			t.Fatalf("error does not name the failing step: %v", err)
		}
		if got := strings.Join(recorder.order, ","); got != "sandbox,checkout" {
			t.Fatalf("step order = %q, setup must not run", got)
		}
		failedRows := 0
		for _, result := range recorder.results {
			if result.stepID == "checkout" {
				if !result.failed || !strings.Contains(result.result, "clone failed") {
					t.Fatalf("failing step result row = %#v", result)
				}
				failedRows++
			}
		}
		if failedRows != 1 {
			t.Fatalf("expected exactly one persisted failure row, got %d", failedRows)
		}
		if _, saved := markers["chat-fail"]; saved {
			t.Fatalf("a failed startup must not persist the completion marker")
		}
	})

	t.Run("fail_on_error false continues", func(t *testing.T) {
		cfg := interactionStartTestConfig(t, `{
			"fail_on_error": false,
			"steps": [
				{"id": "sandbox", "tool": "coder_select_workspace", "input": {}},
				{"id": "checkout", "tool": "git_clone", "input": {}},
				{"id": "setup", "tool": "coder_bash", "input": {"error": "{{startup.checkout.error}}"}}
			]
		}`)
		markers := map[string]interactionStartMarker{}
		hooks, recorder := interactionStartTestHooks(t, func(_ context.Context, step InteractionStartStep, _ map[string]interface{}) (string, error) {
			if step.ID == "checkout" {
				return "", errors.New("clone failed: repository not found")
			}
			return `{"ok": true}`, nil
		}, markers)

		if err := runInteractionStartPipeline(context.Background(), "chat-continue", cfg, hooks); err != nil {
			t.Fatalf("fail_on_error=false must not abort the pipeline: %v", err)
		}
		if got := strings.Join(recorder.order, ","); got != "sandbox,checkout,setup" {
			t.Fatalf("step order = %q", got)
		}
		if got := recorder.inputs["setup"]["error"]; got != "clone failed: repository not found" {
			t.Fatalf("failed step output was not threadable: %#v", got)
		}
		if _, saved := markers["chat-continue"]; !saved {
			t.Fatalf("the completion marker must be persisted once every step ran")
		}
	})
}

// TestRunInteractionStartPipelineMarkerPreventsRerun covers idempotency: a chat
// whose completion marker exists never runs its steps again, and a persisted
// marker survives the in-process guard.
func TestRunInteractionStartPipelineMarkerPreventsRerun(t *testing.T) {
	cfg := interactionStartTestConfig(t, `{
		"steps": [{"id": "sandbox", "tool": "coder_select_workspace", "input": {}}]
	}`)
	markers := map[string]interactionStartMarker{}
	runs := 0
	hooks, _ := interactionStartTestHooks(t, func(_ context.Context, _ InteractionStartStep, _ map[string]interface{}) (string, error) {
		runs++
		return `{"workspace_uuid": "ws-1"}`, nil
	}, markers)

	if err := runInteractionStartPipeline(context.Background(), "chat-once", cfg, hooks); err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if runs != 1 {
		t.Fatalf("first run executed %d steps, want 1", runs)
	}
	// A later process would not carry the in-process claim; simulate that so
	// the marker alone has to prevent the re-run.
	resetInteractionStartGuard()
	if err := runInteractionStartPipeline(context.Background(), "chat-once", cfg, hooks); err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if runs != 1 {
		t.Fatalf("steps re-ran despite the completion marker (%d runs)", runs)
	}
}

// TestRunInteractionStartPipelineInProcessGuard covers the marker-less fallback:
// when the marker cannot be persisted, the same process must still not execute
// the steps twice.
func TestRunInteractionStartPipelineInProcessGuard(t *testing.T) {
	cfg := interactionStartTestConfig(t, `{
		"steps": [{"id": "sandbox", "tool": "coder_select_workspace", "input": {}}]
	}`)
	markers := map[string]interactionStartMarker{}
	runs := 0
	hooks, _ := interactionStartTestHooks(t, func(_ context.Context, _ InteractionStartStep, _ map[string]interface{}) (string, error) {
		runs++
		return `{}`, nil
	}, markers)
	// A process without a database handle cannot persist the marker.
	interactionStartSaveMarker = func(string, interactionStartMarker) error {
		return errors.New("no database handle is available")
	}

	if err := runInteractionStartPipeline(context.Background(), "chat-guard", cfg, hooks); err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if err := runInteractionStartPipeline(context.Background(), "chat-guard", cfg, hooks); err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if runs != 1 {
		t.Fatalf("in-process guard did not prevent a second run (%d runs)", runs)
	}
}

// TestInteractionStartMarkerCapsStepOutputs keeps a large tool dump from
// turning the persisted completion marker into a multi-megabyte settings blob.
func TestInteractionStartMarkerCapsStepOutputs(t *testing.T) {
	outputs := map[string]map[string]interface{}{
		"small": {"workspace_uuid": "ws-1"},
		"huge":  {"stdout": strings.Repeat("x", interactionStartMarkerStepOutputLimit+1)},
	}
	capped := interactionStartMarkerOutputs(outputs)
	if capped["small"]["workspace_uuid"] != "ws-1" {
		t.Fatalf("small output was altered: %#v", capped["small"])
	}
	if capped["huge"]["truncated"] != true {
		t.Fatalf("oversized output was persisted verbatim: %#v", capped["huge"])
	}
	if outputs["huge"]["stdout"] == nil {
		t.Fatalf("the live outputs must stay untouched for template resolution")
	}
	if interactionStartMarkerOutputs(nil) != nil {
		t.Fatalf("no outputs must stay nil")
	}
}

// TestRunConfiguredInteractionStartAgentTurnGate pins the rule that an
// integration-owned agent turn only runs the startup on the chat's first turn.
// The config names an unregistered tool, so a run would fail visibly; a nil
// error therefore proves the pipeline was skipped.
func TestRunConfiguredInteractionStartAgentTurnGate(t *testing.T) {
	previousLoad := interactionStartLoadMarker
	previousAllowed := interactionStartAgentTurnAllowed
	interactionStartLoadMarker = func(string) (interactionStartMarker, bool) { return interactionStartMarker{}, false }
	t.Cleanup(func() {
		interactionStartLoadMarker = previousLoad
		interactionStartAgentTurnAllowed = previousAllowed
		resetInteractionStartGuard()
	})

	configMap := map[string]interface{}{
		interactionStartConfigKey: map[string]interface{}{
			"steps": []interface{}{
				map[string]interface{}{"id": "sandbox", "tool": "interaction_start_test_unregistered_tool"},
			},
		},
	}
	var message wsapi.NewMessage
	message.Content.ChatUUID = "chat-agent-gate"
	handler := &AIHandlerImpl{}

	t.Run("later agent turn is skipped", func(t *testing.T) {
		resetInteractionStartGuard()
		interactionStartAgentTurnAllowed = func(*AIHandlerImpl, string) bool { return false }
		if err := handler.runConfiguredInteractionStart(context.Background(), message, configMap, map[string]interface{}{}, true); err != nil {
			t.Fatalf("a later agent turn must skip the startup, got error: %v", err)
		}
	})

	t.Run("first agent turn runs the startup", func(t *testing.T) {
		resetInteractionStartGuard()
		interactionStartAgentTurnAllowed = func(*AIHandlerImpl, string) bool { return true }
		err := handler.runConfiguredInteractionStart(context.Background(), message, configMap, map[string]interface{}{}, true)
		if err == nil || !strings.Contains(err.Error(), "interaction_start_test_unregistered_tool") {
			t.Fatalf("the first agent turn must run the startup and fail on the unknown tool, got: %v", err)
		}
	})

	t.Run("completed startup is skipped before the turn check", func(t *testing.T) {
		resetInteractionStartGuard()
		interactionStartAgentTurnAllowed = func(*AIHandlerImpl, string) bool {
			t.Fatalf("the turn check must not run for a completed startup")
			return false
		}
		interactionStartLoadMarker = func(string) (interactionStartMarker, bool) {
			return interactionStartMarker{CompletedAt: time.Now().UTC()}, true
		}
		if err := handler.runConfiguredInteractionStart(context.Background(), message, configMap, map[string]interface{}{}, true); err != nil {
			t.Fatalf("a completed startup must be skipped, got error: %v", err)
		}
	})
}

func TestParseInteractionStartConfig(t *testing.T) {
	t.Run("absent is disabled", func(t *testing.T) {
		if _, enabled, err := parseInteractionStartConfig(nil); err != nil || enabled {
			t.Fatalf("nil config: enabled=%v err=%v", enabled, err)
		}
	})
	t.Run("empty steps is disabled", func(t *testing.T) {
		cfg, enabled, err := parseInteractionStartConfig(map[string]interface{}{"steps": []interface{}{}})
		if err != nil || enabled {
			t.Fatalf("empty steps: enabled=%v err=%v", enabled, err)
		}
		if !cfg.FailOnError || cfg.Timeout != 900*time.Second {
			t.Fatalf("defaults not applied: %#v", cfg)
		}
	})
	t.Run("defaults and overrides", func(t *testing.T) {
		cfg, enabled, err := parseInteractionStartConfig(map[string]interface{}{
			"fail_on_error":   false,
			"timeout_seconds": float64(120),
			"steps": []interface{}{
				map[string]interface{}{"id": "a", "tool": "git_clone", "input": map[string]interface{}{"ref": "main"}},
			},
		})
		if err != nil || !enabled {
			t.Fatalf("parse: enabled=%v err=%v", enabled, err)
		}
		if cfg.FailOnError || cfg.Timeout != 120*time.Second {
			t.Fatalf("overrides not applied: %#v", cfg)
		}
		if len(cfg.Steps) != 1 || cfg.Steps[0].Input["ref"] != "main" {
			t.Fatalf("steps = %#v", cfg.Steps)
		}
	})
	errorCases := map[string]map[string]interface{}{
		"duplicate id": {"steps": []interface{}{
			map[string]interface{}{"id": "a", "tool": "git_clone"},
			map[string]interface{}{"id": "a", "tool": "git_clone"},
		}},
		"missing id":     {"steps": []interface{}{map[string]interface{}{"tool": "git_clone"}}},
		"missing tool":   {"steps": []interface{}{map[string]interface{}{"id": "a"}}},
		"bad input":      {"steps": []interface{}{map[string]interface{}{"id": "a", "tool": "git_clone", "input": "nope"}}},
		"bad failure":    {"fail_on_error": "yes", "steps": []interface{}{}},
		"bad timeout":    {"timeout_seconds": 0.0, "steps": []interface{}{}},
		"bad steps type": {"steps": "sandbox"},
	}
	for name, raw := range errorCases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := parseInteractionStartConfig(raw); err == nil {
				t.Fatalf("expected an error for %s", name)
			}
		})
	}
}

// TestInteractionStartMarkerPersistsThroughChatSettings covers the persistence
// path: the marker is stored in the chat-settings row and preserves the keys it
// does not own.
func TestInteractionStartMarkerPersistsThroughChatSettings(t *testing.T) {
	db := setupStreamingPersistenceTestDB(t)
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })

	chat := database.Chat{Model: database.Model{UUID: "chat-marker-test"}, ChatType: "conversation"}
	if err := db.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	if err := db.Create(&database.ChatSettings{
		ChatId:     chat.ID,
		ConfigData: json.RawMessage(`{"title":"existing title"}`),
	}).Error; err != nil {
		t.Fatalf("create chat settings: %v", err)
	}

	marker := interactionStartMarker{
		CompletedAt: time.Now().UTC().Truncate(time.Second),
		Steps: map[string]map[string]interface{}{
			"sandbox": {"workspace_uuid": "ws-1"},
		},
	}
	if err := saveInteractionStartMarkerToDB(chat.UUID, marker); err != nil {
		t.Fatalf("save marker: %v", err)
	}

	loaded, ok := loadInteractionStartMarkerFromDB(chat.UUID)
	if !ok {
		t.Fatalf("marker was not found after it was persisted")
	}
	if !loaded.CompletedAt.Equal(marker.CompletedAt) {
		t.Fatalf("completed_at = %v, want %v", loaded.CompletedAt, marker.CompletedAt)
	}
	if got := loaded.Steps["sandbox"]["workspace_uuid"]; got != "ws-1" {
		t.Fatalf("step output = %#v", loaded.Steps)
	}

	settings := database.ChatSettings{}
	if err := db.Where("chat_id = ?", chat.ID).First(&settings).Error; err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	config := map[string]interface{}{}
	if err := json.Unmarshal(settings.ConfigData, &config); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if config["title"] != "existing title" {
		t.Fatalf("the marker save dropped unrelated chat settings: %#v", config)
	}
}

// TestInteractionStartRowsAreExcludedFromModelContext is the ci#1760 contract:
// startup rows are visible in the chat (they are persisted) but never reach the
// model context.
func TestInteractionStartRowsAreExcludedFromModelContext(t *testing.T) {
	excludedMeta := func(step string) *map[string]interface{} {
		meta := map[string]interface{}{
			"context":           map[string]interface{}{"exclude": true},
			"interaction_start": map[string]interface{}{"step": step, "tool": "coder_bash"},
		}
		return &meta
	}
	previousMeta := func() *map[string]interface{} {
		meta := map[string]interface{}{"finished": true}
		return &meta
	}

	startupToolCalls := []interface{}{
		map[string]interface{}{
			"id":        "call-startup",
			"name":      "coder_bash",
			"arguments": `{"command":"development/scripts/setup_workspace.sh"}`,
			"result":    `{"stdout":"workspace ready"}`,
			"status":    ToolCallStatusSucceeded,
		},
	}

	// Paginated message rows are newest-first.
	rows := []client.ListedMessage{
		{
			SenderUUID: "bot-1",
			DataType:   "text",
			Text:       "Here is the real answer.",
			MetaData:   previousMeta(),
		},
		{
			SenderUUID: "bot-1",
			DataType:   "text",
			ToolCalls:  &startupToolCalls,
			MetaData:   excludedMeta("setup"),
		},
		{
			SenderUUID: "bot-1",
			DataType:   "text",
			Text:       `{"stdout":"workspace ready"}`,
			MetaData:   excludedMeta("setup"),
		},
		{
			SenderUUID: "user-1",
			DataType:   "text",
			Text:       "please implement the feature",
		},
	}

	if !isContextExcludedMessage(rows[1]) || !isContextExcludedMessage(rows[2]) {
		t.Fatalf("startup rows are not reported as context-excluded")
	}
	if isContextExcludedMessage(rows[0]) || isContextExcludedMessage(rows[3]) {
		t.Fatalf("ordinary rows were reported as context-excluded")
	}
	if !isNonConversationalMessage(rows[1]) || !isNonConversationalMessage(rows[2]) {
		t.Fatalf("startup rows must not be conversational")
	}

	if got := countConversationalMessages(rows); got != 2 {
		t.Fatalf("countConversationalMessages = %d, want 2", got)
	}

	trimmed := trimMessagesToContextWindow(rows, 2)
	if len(trimmed) != 4 {
		t.Fatalf("trim kept %d rows, want every row for a budget of 2 conversational messages", len(trimmed))
	}
	trimmed = trimMessagesToContextWindow(rows, 1)
	if len(trimmed) != 1 {
		t.Fatalf("trim kept %d rows, want the newest conversational row only", len(trimmed))
	}
	if trimmed[0].Text != "Here is the real answer." {
		t.Fatalf("trim tail = %#v", trimmed[0])
	}

	handler := &AIHandlerImpl{botContext: &BotContext{Client: client.NewClient("http://127.0.0.1:1")}}
	handler.botContext.Client.User = client.User{UUID: "bot-1"}

	var current wsapi.NewMessage
	current.Content.ChatUUID = "chat-1"
	current.Content.SenderUUID = "user-1"
	current.Content.Text = "please implement the feature"

	messages := handler.buildOpenAIMessages(&client.PaginatedMessages{Rows: rows}, current, "system prompt", "backend")

	for _, message := range messages {
		role, _ := message["role"].(string)
		if role == "tool" {
			t.Fatalf("startup tool result reached the model context: %#v", message)
		}
		if role == "assistant" {
			if content, _ := message["content"].(string); strings.Contains(content, "workspace ready") {
				t.Fatalf("startup result text reached the model context: %#v", message)
			}
			if _, hasCalls := message["tool_calls"]; hasCalls {
				t.Fatalf("startup tool call reached the model context: %#v", message)
			}
		}
	}

	joined, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	if strings.Contains(string(joined), "call-startup") || strings.Contains(string(joined), "workspace ready") {
		t.Fatalf("startup rows leaked into the model context: %s", string(joined))
	}
	if !strings.Contains(string(joined), "Here is the real answer.") {
		t.Fatalf("the ordinary assistant row was dropped: %s", string(joined))
	}
	if !strings.Contains(string(joined), "please implement the feature") {
		t.Fatalf("the user message was dropped: %s", string(joined))
	}
}
