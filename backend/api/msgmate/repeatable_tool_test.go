package msgmate

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type countingTool struct {
	*BaseTool
	runs int
}

func (t *countingTool) RunTool(input interface{}) (string, error) {
	t.runs++
	return fmt.Sprintf("result-%d", t.runs), nil
}

func executeParsedCall(t *testing.T, tool Tool, name, arguments, id string, executed map[string]string) *toolCallResult {
	t.Helper()
	result := &toolCallResult{}
	processParsedToolCall(
		context.Background(), id, name, arguments,
		map[string]Tool{name: tool}, executed, result, make(chan ToolCall, 4),
	)
	return result
}

func TestRepeatableToolExecutesEveryIdenticalCall(t *testing.T) {
	tool := &countingTool{BaseTool: &BaseTool{ToolName: "computer_use_key", Repeatable: true}}
	executed := map[string]string{}
	first := executeParsedCall(t, tool, "computer_use_key", `{"key":"Return"}`, "call-key-1", executed)
	second := executeParsedCall(t, tool, "computer_use_key", `{"key":"Return"}`, "call-key-2", executed)
	if tool.runs != 2 {
		t.Fatalf("repeatable tool must execute twice, got %d runs", tool.runs)
	}
	if strings.TrimSpace(first.result) != "result-1" || strings.TrimSpace(second.result) != "result-2" {
		t.Fatalf("repeatable calls must get distinct fresh results, got %q then %q", first.result, second.result)
	}
	if strings.Contains(second.result, "duplicate tool call") {
		t.Fatalf("repeatable repeat must not be framed as a duplicate, got %q", second.result)
	}
	if second.duplicateToolCall {
		t.Fatal("repeatable repeat must not be marked as a duplicate tool call")
	}
}

func TestNonRepeatableToolStillDeduplicates(t *testing.T) {
	tool := &countingTool{BaseTool: &BaseTool{ToolName: "coder_read"}}
	executed := map[string]string{}
	first := executeParsedCall(t, tool, "coder_read", `{"path":"a.go"}`, "call-read-1", executed)
	second := executeParsedCall(t, tool, "coder_read", `{"path":"a.go"}`, "call-read-2", executed)
	if tool.runs != 1 {
		t.Fatalf("non-repeatable identical call must not execute twice, got %d runs", tool.runs)
	}
	if first.result != "result-1" {
		t.Fatalf("unexpected first result %q", first.result)
	}
	if !strings.Contains(second.result, "duplicate tool call") || !strings.Contains(second.result, "result-1") {
		t.Fatalf("non-repeatable replay must keep the duplicate frame + cached payload, got %q", second.result)
	}
	if !second.duplicateToolCall {
		t.Fatal("non-repeatable replay must still be flagged as a duplicate")
	}
}
