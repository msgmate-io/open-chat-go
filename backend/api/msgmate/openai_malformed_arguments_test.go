package msgmate

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// nonObjectArgsRecordingTool counts executions and remembers the input it was
// handed, so a test can prove that a non-object argument payload never reached
// a tool body.
type nonObjectArgsRecordingTool struct {
	*BaseTool
	runs  int
	input interface{}
}

func (t *nonObjectArgsRecordingTool) RunTool(input interface{}) (string, error) {
	t.runs++
	t.input = input
	return "tool-ran", nil
}

// TestProcessParsedToolCallRejectsNonObjectArguments is the regression for the
// "coder_read returned null" failure: a streamed call whose arguments are the
// literal JSON string `null` used to be dispatched with nil input, because
// ParseArguments unmarshals `null` into a nil value without error. The call must
// instead be recorded as malformed with a correction instruction, and the tool
// must not run.
func TestProcessParsedToolCallRejectsNonObjectArguments(t *testing.T) {
	for _, arguments := range []string{"null", " null ", "[]", "123", `"x"`, "true", "   "} {
		t.Run(arguments, func(t *testing.T) {
			tool := &nonObjectArgsRecordingTool{BaseTool: &BaseTool{ToolName: "coder_read"}}
			toolMap := map[string]Tool{"coder_read": tool}
			toolChan := make(chan ToolCall, 8)
			result := &toolCallResult{}

			processParsedToolCall(
				context.Background(),
				"call-1",
				"coder_read",
				arguments,
				toolMap,
				map[string]string{},
				result,
				toolChan,
			)

			if tool.runs != 0 {
				t.Fatalf("a non-object argument payload must not execute the tool, ran %d time(s)", tool.runs)
			}
			if result.status != ToolCallStatusFailed {
				t.Fatalf("expected the call to be recorded as failed, got %q", result.status)
			}
			if !result.usedTool {
				t.Fatalf("a malformed call must keep the turn alive (usedTool)")
			}
			if !strings.Contains(result.result, "not executed") || !strings.Contains(result.result, "Re-issue") {
				t.Fatalf("the model must be told to re-issue the call, got %q", result.result)
			}
			if !strings.Contains(result.result, "not a JSON object") && strings.TrimSpace(arguments) != "" {
				t.Fatalf("the correction must say the arguments were not a JSON object, got %q", result.result)
			}
			if result.arguments == "null" || !json.Valid([]byte(result.arguments)) {
				t.Fatalf("the persisted transcript arguments must be a valid JSON object, got %q", result.arguments)
			}
			var decoded map[string]interface{}
			if err := json.Unmarshal([]byte(result.arguments), &decoded); err != nil {
				t.Fatalf("the persisted transcript arguments must be a JSON object, got %q: %v", result.arguments, err)
			}
			if len(result.calls) != 1 || result.calls[0].status != ToolCallStatusFailed {
				t.Fatalf("expected exactly one failed executed-call record, got %+v", result.calls)
			}
			select {
			case event := <-toolChan:
				if event.Status != ToolCallStatusFailed {
					t.Fatalf("the surfaced tool-call event must be a failure, got %q", event.Status)
				}
			default:
				t.Fatalf("expected a failed tool-call event to be surfaced")
			}
		})
	}
}

// TestProcessParsedToolCallExecutesObjectArguments makes sure the new guard does
// not swallow the legitimate shapes: `{}` (no arguments) and a populated object
// still reach the tool.
func TestProcessParsedToolCallExecutesObjectArguments(t *testing.T) {
	for _, arguments := range []string{"{}", `{ "path" : "notes.md" }`} {
		t.Run(arguments, func(t *testing.T) {
			tool := &nonObjectArgsRecordingTool{BaseTool: &BaseTool{ToolName: "coder_read"}}
			toolMap := map[string]Tool{"coder_read": tool}
			toolChan := make(chan ToolCall, 8)
			result := &toolCallResult{}

			processParsedToolCall(
				context.Background(),
				"call-1",
				"coder_read",
				arguments,
				toolMap,
				map[string]string{},
				result,
				toolChan,
			)

			if tool.runs != 1 {
				t.Fatalf("a JSON object payload must execute the tool exactly once, ran %d time(s)", tool.runs)
			}
			if result.status != ToolCallStatusSucceeded {
				t.Fatalf("expected the call to succeed, got %q (%s)", result.status, result.error)
			}
			if result.result != "tool-ran" {
				t.Fatalf("expected the tool result to reach the turn, got %q", result.result)
			}
		})
	}
}

// TestProcessParsedToolCallRecordsEmptyArgumentsAsMalformed keeps the existing
// truncation behaviour: a call with no argument bytes at all is still recorded
// as malformed instead of ending the turn silently.
func TestProcessParsedToolCallRecordsEmptyArgumentsAsMalformed(t *testing.T) {
	tool := &nonObjectArgsRecordingTool{BaseTool: &BaseTool{ToolName: "coder_read"}}
	toolMap := map[string]Tool{"coder_read": tool}
	toolChan := make(chan ToolCall, 8)
	result := &toolCallResult{}

	processParsedToolCall(
		context.Background(),
		"call-1",
		"coder_read",
		"",
		toolMap,
		map[string]string{},
		result,
		toolChan,
	)

	if tool.runs != 0 {
		t.Fatalf("an empty argument payload must not execute the tool, ran %d time(s)", tool.runs)
	}
	if result.status != ToolCallStatusFailed {
		t.Fatalf("expected the call to be recorded as failed, got %q", result.status)
	}
	if !strings.Contains(result.result, "truncated") {
		t.Fatalf("the correction must explain the call was truncated, got %q", result.result)
	}
	if result.arguments != "{}" {
		t.Fatalf("expected empty arguments to be persisted as {}, got %q", result.arguments)
	}
}

// TestProcessStreamingResponseReaderRejectsNullArguments proves the guard also
// covers the streamed entry point, where `if call.arguments == ""` let a "null"
// payload through to execution.
func TestProcessStreamingResponseReaderRejectsNullArguments(t *testing.T) {
	tool := &nonObjectArgsRecordingTool{BaseTool: &BaseTool{ToolName: "coder_read"}}
	toolMap := map[string]Tool{"coder_read": tool}

	sse := sseFromToolCallChunks([]map[string]interface{}{
		toolCallChunk("call-1", "coder_read", "null"),
	})

	result, err := processStreamingResponseReader(
		context.Background(),
		bufio.NewReader(strings.NewReader(sse)),
		toolMap,
		map[string]string{},
		make(chan string, 8),
		make(chan *TokenUsage, 2),
		make(chan ToolCall, 8),
	)
	if err != nil {
		t.Fatalf("stream processing failed: %v", err)
	}
	if result == nil {
		t.Fatalf("expected a non-nil result")
	}
	if tool.runs != 0 {
		t.Fatalf("a streamed null-argument call must not execute the tool, ran %d time(s)", tool.runs)
	}
	if result.status != ToolCallStatusFailed {
		t.Fatalf("expected the streamed call to be recorded as failed, got %q", result.status)
	}
	if !strings.Contains(result.result, "not a JSON object") {
		t.Fatalf("the correction must name the non-object arguments, got %q", result.result)
	}
}
