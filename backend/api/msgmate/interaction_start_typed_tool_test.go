package msgmate

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	wsapi "backend/api/websocket"
	"backend/database"
)

// interaction_start_typed_test proves the startup executor decodes the resolved
// step input into the tool's typed InputType instead of handing it the raw
// map[string]interface{}. Before ci#1760 landed, every typed integration tool
// (coder_bash, git_clone, coder_read, ...) asserted its input struct and failed
// with "invalid input".
type interactionStartTypedTestInput struct {
	WorkspaceUUID string `json:"workspace_uuid"`
	Command       string `json:"command"`
	RemoteURL     string `json:"remote_url"`
	Ref           string `json:"ref"`
	Depth         int    `json:"depth"`
	Submodules    bool   `json:"submodules"`
	Mode          string `json:"mode"`
}

const (
	interactionStartTypedTestToolName  = "interaction_start_typed_test_tool"
	interactionStartOutputTestToolName = "interaction_start_output_test_tool"
)

func init() {
	registerToolConstructor(interactionStartTypedTestToolName, nil, func() Tool {
		return NewToolFromDefinition(ToolDefinition{
			Name:           interactionStartTypedTestToolName,
			Description:    "test-only typed input tool for interaction_start",
			RequiresInit:   true,
			InputType:      interactionStartTypedTestInput{},
			RequiredParams: []string{},
			Parameters:     map[string]interface{}{},
			RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
				typed, ok := input.(interactionStartTypedTestInput)
				if !ok {
					return "", errInvalidInteractionStartTestInput(input)
				}
				encoded, err := json.Marshal(map[string]interface{}{
					"workspace_uuid": typed.WorkspaceUUID,
					"command":        typed.Command,
					"remote_url":     typed.RemoteURL,
					"ref":            typed.Ref,
					"depth":          typed.Depth,
					"submodules":     typed.Submodules,
					"mode":           typed.Mode,
					"has_runtime":    init["_runtime"] != nil,
				})
				if err != nil {
					return "", err
				}
				return string(encoded), nil
			},
		})
	})
	registerToolConstructor(interactionStartOutputTestToolName, nil, func() Tool {
		return NewToolFromDefinition(ToolDefinition{
			Name:           interactionStartOutputTestToolName,
			Description:    "test-only bootstrap step for interaction_start",
			RequiresInit:   false,
			InputType:      map[string]interface{}{},
			RequiredParams: []string{},
			Parameters:     map[string]interface{}{},
			RunFunction: func(_ interface{}, _ map[string]interface{}) (string, error) {
				return `{"workspace_uuid":"ws-resolved","project_path":"/workspace/coder-test","ssh_server_uuid":"ssh-test"}`, nil
			},
		})
	})
}

func errInvalidInteractionStartTestInput(input interface{}) error {
	return &interactionStartInputError{got: reflect.TypeOf(input)}
}

type interactionStartInputError struct{ got reflect.Type }

func (e *interactionStartInputError) Error() string {
	return "invalid interaction_start typed tool input: got " + e.got.String()
}

func newInteractionStartTypedTestHandler() *AIHandlerImpl {
	return NewAIHandler(&BotContext{
		BotUser: database.User{Model: database.Model{ID: 7, UUID: "bot-uuid"}},
	})
}

func newInteractionStartTypedTestMessage() wsapi.NewMessage {
	message := wsapi.NewMessage{Type: "new_message"}
	message.Content.ChatUUID = "chat-typed"
	message.Content.SenderUUID = "user-uuid"
	return message
}

func TestRunInteractionStartStepDecodesTypedToolInput(t *testing.T) {
	aih := newInteractionStartTypedTestHandler()
	step := InteractionStartStep{
		ID:   "clone",
		Tool: interactionStartTypedTestToolName,
		Input: map[string]interface{}{
			"remote_url":     "http://forgejo:3000/fixture/open-chat-go.git",
			"workspace_uuid": "ws-1",
			"ref":            "main",
			"depth":          0,
			"submodules":     true,
			"mode":           "replace",
		},
	}

	result, err := aih.runInteractionStartStep(context.Background(), newInteractionStartTypedTestMessage(), step, step.Input, map[string]interface{}{})
	if err != nil {
		t.Fatalf("runInteractionStartStep: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		t.Fatalf("decode typed tool result %q: %v", result, err)
	}
	if decoded["remote_url"] != "http://forgejo:3000/fixture/open-chat-go.git" {
		t.Fatalf("remote_url = %#v", decoded["remote_url"])
	}
	if decoded["ref"] != "main" || decoded["mode"] != "replace" || decoded["submodules"] != true {
		t.Fatalf("scalar fields were not decoded into the typed struct: %#v", decoded)
	}
	if decoded["workspace_uuid"] != "ws-1" || decoded["command"] != "" {
		t.Fatalf("typed fields = %#v", decoded)
	}
	if decoded["has_runtime"] != true {
		t.Fatalf("trusted runtime init was not merged into the tool init")
	}
}

func TestRunInteractionStartStepTemplatesBeforeTypedDecode(t *testing.T) {
	cfg := interactionStartTestConfig(t, `{
		"steps": [
			{"id": "select", "tool": "`+interactionStartOutputTestToolName+`", "input": {}},
			{"id": "clone", "tool": "`+interactionStartTypedTestToolName+`", "input": {
				"workspace_uuid": "{{startup.select.workspace_uuid}}",
				"command": "cd {{startup.select.project_path}}",
				"depth": 0,
				"submodules": true,
				"mode": "replace"
			}}
		]
	}`)
	markers := map[string]interactionStartMarker{}
	aih := newInteractionStartTypedTestHandler()
	message := newInteractionStartTypedTestMessage()
	hooks, recorder := interactionStartTestHooks(t, func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
		return aih.runInteractionStartStep(ctx, message, step, input, map[string]interface{}{})
	}, markers)

	if err := runInteractionStartPipeline(context.Background(), "chat-templates", cfg, hooks); err != nil {
		t.Fatalf("pipeline failed: %v", err)
	}
	if got := recorder.inputs["clone"]["workspace_uuid"]; got != "ws-resolved" {
		t.Fatalf("clone input was not templated before decoding: %#v", recorder.inputs["clone"])
	}
	if got := recorder.inputs["clone"]["command"]; got != "cd /workspace/coder-test" {
		t.Fatalf("embedded template was not substituted: %#v", got)
	}
	var last interactionStartTestResult
	for _, result := range recorder.results {
		if result.stepID == "clone" {
			last = result
		}
	}
	if last.failed {
		t.Fatalf("typed tool step failed: %s", last.result)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(last.result), &decoded); err != nil {
		t.Fatalf("decode clone result %q: %v", last.result, err)
	}
	if decoded["workspace_uuid"] != "ws-resolved" || decoded["command"] != "cd /workspace/coder-test" {
		t.Fatalf("typed tool received %#v, want templated values", decoded)
	}
	if decoded["has_runtime"] != true {
		t.Fatalf("trusted runtime missing from templated step")
	}
}

func TestRunInteractionStartStepParseErrorIsClearAndHonoursFailOnError(t *testing.T) {
	rawFatal := `{
		"steps": [
			{"id": "clone", "tool": "` + interactionStartTypedTestToolName + `", "input": {"depth": "not-a-number"}},
			{"id": "after", "tool": "` + interactionStartOutputTestToolName + `", "input": {}}
		]
	}`
	aih := newInteractionStartTypedTestHandler()
	message := newInteractionStartTypedTestMessage()

	t.Run("fail_on_error true aborts with a per-step error", func(t *testing.T) {
		cfg := interactionStartTestConfig(t, rawFatal)
		markers := map[string]interactionStartMarker{}
		hooks, recorder := interactionStartTestHooks(t, func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
			return aih.runInteractionStartStep(ctx, message, step, input, map[string]interface{}{})
		}, markers)
		err := runInteractionStartPipeline(context.Background(), "chat-parse-fatal", cfg, hooks)
		if err == nil {
			t.Fatalf("expected a parse failure to abort the pipeline")
		}
		for _, want := range []string{"clone", interactionStartTypedTestToolName, "invalid", "cannot unmarshal"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not contain %q", err.Error(), want)
			}
		}
		if got := strings.Join(recorder.order, ","); got != "clone" {
			t.Fatalf("step order = %q, the step after a fatal parse error must not run", got)
		}
		if len(recorder.results) != 1 || !recorder.results[0].failed {
			t.Fatalf("parse failure was not persisted as a failed step: %#v", recorder.results)
		}
		if _, saved := markers["chat-parse-fatal"]; saved {
			t.Fatalf("a failed startup must not persist the completion marker")
		}
	})

	t.Run("fail_on_error false records the failure and continues", func(t *testing.T) {
		cfg := interactionStartTestConfig(t, `{
			"fail_on_error": false,
			"steps": [
				{"id": "clone", "tool": "`+interactionStartTypedTestToolName+`", "input": {"depth": "not-a-number"}},
				{"id": "after", "tool": "`+interactionStartOutputTestToolName+`", "input": {}}
			]
		}`)
		markers := map[string]interactionStartMarker{}
		hooks, recorder := interactionStartTestHooks(t, func(ctx context.Context, step InteractionStartStep, input map[string]interface{}) (string, error) {
			return aih.runInteractionStartStep(ctx, message, step, input, map[string]interface{}{})
		}, markers)
		if err := runInteractionStartPipeline(context.Background(), "chat-parse-continue", cfg, hooks); err != nil {
			t.Fatalf("fail_on_error=false must not abort: %v", err)
		}
		if got := strings.Join(recorder.order, ","); got != "clone,after" {
			t.Fatalf("step order = %q", got)
		}
		failed := 0
		for _, result := range recorder.results {
			if result.stepID == "clone" && result.failed && strings.Contains(result.result, "invalid") {
				failed++
			}
		}
		if failed == 0 {
			t.Fatalf("parse failure was not recorded on the clone step: %#v", recorder.results)
		}
		if _, saved := markers["chat-parse-continue"]; !saved {
			t.Fatalf("completion marker missing after fail_on_error=false run")
		}
	})
}

// TestInteractionStartTypedShapesForRealIntegrationTools guards the exact
// nested/root field shapes used by git_clone and coder_bash through the same
// GenericTool.ParseArguments path the startup executor now calls.
func TestInteractionStartTypedShapesForRealIntegrationTools(t *testing.T) {
	type gitCloneTargetShape struct {
		Kind          string `json:"kind"`
		WorkspaceUUID string `json:"workspace_uuid,omitempty"`
		SSHServerUUID string `json:"ssh_server_uuid,omitempty"`
		Path          string `json:"path,omitempty"`
		Destination   string `json:"destination,omitempty"`
	}
	type gitCloneShape struct {
		RemoteURL  string              `json:"remote_url,omitempty"`
		Target     gitCloneTargetShape `json:"target"`
		Ref        string              `json:"ref,omitempty"`
		Depth      int                 `json:"depth,omitempty"`
		Submodules bool                `json:"submodules,omitempty"`
		Mode       string              `json:"mode,omitempty"`
	}
	type coderBashShape struct {
		Command       string `json:"command"`
		WorkspaceUUID string `json:"workspace_uuid"`
	}

	gitTool := NewToolFromDefinition(ToolDefinition{
		Name:      "shape_git_clone",
		InputType: gitCloneShape{},
		RunFunction: func(input interface{}, _ map[string]interface{}) (string, error) {
			if _, ok := input.(gitCloneShape); !ok {
				return "", errInvalidInteractionStartTestInput(input)
			}
			return "{}", nil
		},
	})
	bashTool := NewToolFromDefinition(ToolDefinition{
		Name:      "shape_coder_bash",
		InputType: coderBashShape{},
		RunFunction: func(input interface{}, _ map[string]interface{}) (string, error) {
			if _, ok := input.(coderBashShape); !ok {
				return "", errInvalidInteractionStartTestInput(input)
			}
			return "{}", nil
		},
	})

	cases := []struct {
		name  string
		tool  Tool
		input map[string]interface{}
	}{
		{
			name: "git_clone",
			tool: gitTool,
			input: map[string]interface{}{
				"remote_url": "http://forgejo:3000/fixture/open-chat-go.git",
				"target": map[string]interface{}{
					"kind":           "workspace",
					"workspace_uuid": "ws-1",
					"destination":    "open-chat-go",
				},
				"ref":        "main",
				"depth":      0,
				"submodules": true,
				"mode":       "replace",
			},
		},
		{
			name: "coder_bash",
			tool: bashTool,
			input: map[string]interface{}{
				"command":        "git status",
				"workspace_uuid": "ws-1",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			arguments, err := json.Marshal(tc.input)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			parsed, err := tc.tool.ParseArguments(string(arguments))
			if err != nil {
				t.Fatalf("ParseArguments: %v", err)
			}
			if _, ok := parsed.(map[string]interface{}); ok {
				t.Fatalf("ParseArguments returned an untyped map for %s", tc.name)
			}
			if _, err := tc.tool.RunTool(parsed); err != nil {
				t.Fatalf("RunTool rejected parsed input: %v", err)
			}
		})
	}

	// Also exercise the real tools when the compiled integration definitions are
	// present in this test binary.
	for _, tc := range []struct {
		name  string
		input map[string]interface{}
	}{
		{
			name: "git_clone",
			input: map[string]interface{}{
				"remote_url": "http://forgejo:3000/fixture/open-chat-go.git",
				"target": map[string]interface{}{
					"kind":           "workspace",
					"workspace_uuid": "ws-1",
					"destination":    "open-chat-go",
				},
				"ref":        "main",
				"depth":      0,
				"submodules": true,
				"mode":       "replace",
			},
		},
		{
			name: "coder_bash",
			input: map[string]interface{}{
				"command":        "git status",
				"workspace_uuid": "ws-1",
			},
		},
	} {
		tool, found := NewToolByName(tc.name)
		if !found {
			t.Logf("real %s tool not registered in this test binary; synthetic shape covered above", tc.name)
			continue
		}
		arguments, err := json.Marshal(tc.input)
		if err != nil {
			t.Fatalf("marshal %s: %v", tc.name, err)
		}
		parsed, err := tool.ParseArguments(string(arguments))
		if err != nil {
			t.Fatalf("real %s ParseArguments: %v", tc.name, err)
		}
		if _, ok := parsed.(map[string]interface{}); ok {
			t.Fatalf("real %s ParseArguments returned an untyped map", tc.name)
		}
	}
}
