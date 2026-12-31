package msgmate

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// ci#1956: an elided tool result must never point the agent at a remedy that
// does not exist (the payload of a git_*/hive_mind_* tool is not a workspace
// file, so "call coder_read" was a dead end), and a JSON payload must stay
// parseable after elision.

func toolElisionTestJSONPayload(n int) string {
	items := make([]map[string]interface{}, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, map[string]interface{}{
			"index": i,
			"body":  strings.Repeat("x", 120),
		})
	}
	encoded, err := json.Marshal(map[string]interface{}{
		"items": items,
		"total": n,
	})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestCapToolResultForContextKeepsJSONParseableAndNamesNoFakeRemedy(t *testing.T) {
	if SpillToolResultForContext != nil {
		t.Skip("spill hook installed by another test")
	}
	limits := ToolContextLimits{MaxResultBytes: ToolContextResultCapBytes}
	payload := toolElisionTestJSONPayload(30)
	if utf8.RuneCountInString(payload) <= ToolContextResultCapBytes {
		t.Fatalf("test payload is too small: %d runes", utf8.RuneCountInString(payload))
	}

	capped := capToolResultForContextForCall("git_list_issues", "call-1", payload, limits)
	if !json.Valid([]byte(strings.TrimSpace(capped))) {
		t.Fatalf("elided JSON result is not parseable: %q", capped)
	}
	if got := utf8.RuneCountInString(capped); got > ToolContextResultCapBytes {
		t.Fatalf("cap violated: replayed %d runes", got)
	}
	if strings.Contains(capped, "coder_read") {
		t.Fatalf("elision note named the non-existent coder_read remedy: %q", capped)
	}
	if !strings.Contains(capped, ToolContextTruncationMarker) {
		t.Fatalf("elided payload omitted the truncation marker: %q", capped)
	}

	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(capped), &decoded); err != nil {
		t.Fatalf("elided payload does not unmarshal: %v", err)
	}
	if elided, ok := decoded["_tool_result_elided"].(bool); !ok || !elided {
		t.Fatalf("elided payload is missing the _tool_result_elided flag: %v", decoded)
	}
}

func TestCapToolResultForContextNamesSpilledPathWhenHookInstalled(t *testing.T) {
	original := SpillToolResultForContext
	t.Cleanup(func() { SpillToolResultForContext = original })

	var calls int
	var gotTool, gotCall string
	SpillToolResultForContext = func(toolName, callID, payload string) (string, bool) {
		calls++
		gotTool, gotCall = toolName, callID
		if utf8.RuneCountInString(payload) <= ToolContextResultCapBytes {
			t.Errorf("spill hook got a payload that was not over the cap: %d runes", utf8.RuneCountInString(payload))
		}
		return ".openchat-tool-results/call-1.json", true
	}

	limits := ToolContextLimits{MaxResultBytes: ToolContextResultCapBytes}
	capped := capToolResultForContextForCall("git_list_issues", "call-1", toolElisionTestJSONPayload(30), limits)

	if calls != 1 {
		t.Fatalf("spill hook called %d times, want exactly 1", calls)
	}
	if gotTool != "git_list_issues" || gotCall != "call-1" {
		t.Fatalf("spill hook got (%q, %q), want the call identity", gotTool, gotCall)
	}
	if !strings.Contains(capped, ".openchat-tool-results/call-1.json") {
		t.Fatalf("elision note did not name the spilled file: %q", capped)
	}
	if !json.Valid([]byte(strings.TrimSpace(capped))) {
		t.Fatalf("elided JSON result with a spilled file is not parseable: %q", capped)
	}
	if got := utf8.RuneCountInString(capped); got > ToolContextResultCapBytes {
		t.Fatalf("cap violated with a spilled file: replayed %d runes", got)
	}
}

func TestCapToolResultForContextIgnoresHookThatSpillsNothing(t *testing.T) {
	original := SpillToolResultForContext
	t.Cleanup(func() { SpillToolResultForContext = original })
	SpillToolResultForContext = func(string, string, string) (string, bool) { return "", false }

	limits := ToolContextLimits{MaxResultBytes: ToolContextResultCapBytes}
	capped := capToolResultForContextForCall("hive_mind_observe_list", "call-2", toolElisionTestJSONPayload(30), limits)

	if strings.Contains(capped, "coder_read") {
		t.Fatalf("elision note named a coder_read remedy although nothing was spilled: %q", capped)
	}
	if !strings.Contains(capped, ToolContextTruncationMarker) {
		t.Fatalf("elided payload omitted the truncation marker: %q", capped)
	}
	if got := utf8.RuneCountInString(capped); got > ToolContextResultCapBytes {
		t.Fatalf("cap violated: replayed %d runes", got)
	}
}

func TestCapToolResultForContextPlainTextStaysWithinCap(t *testing.T) {
	for _, limit := range []int{64, 200, ToolContextResultCapBytes} {
		payload := strings.Repeat("line of a git diff\n", 200)
		capped := capToolResultForContextForCall("git_diff", "call-3", payload, ToolContextLimits{MaxResultBytes: limit})
		if got := utf8.RuneCountInString(capped); got > limit {
			t.Fatalf("cap %d violated: replayed %d runes", limit, got)
		}
		if !utf8.ValidString(capped) {
			t.Fatalf("cap %d produced invalid UTF-8", limit)
		}
		if strings.Contains(capped, "coder_read") {
			t.Fatalf("cap %d named the non-existent coder_read remedy: %q", limit, capped)
		}
	}
}
