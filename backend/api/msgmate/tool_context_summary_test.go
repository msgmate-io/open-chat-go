package msgmate

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// ci#1363: the model context must replay compact summaries of old tool results
// instead of the full payloads, while the newest calls stay complete and the
// assistant's tool_calls schema stays untouched.

// toolContextTestResult builds a large, realistic-looking tool result.
func toolContextTestResult(label string, lines int) string {
	var builder strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&builder, "%s line %03d: the quick brown fox jumps over the lazy dog\n", label, i)
	}
	return builder.String()
}

// toolContextTestTranscript builds an assistant/tool pair per call, mirroring
// what a coder transcript looks like after several rounds.
func toolContextTestTranscript(calls int, resultLines int) []map[string]interface{} {
	messages := []map[string]interface{}{
		{"role": "system", "content": "you are a coder"},
		{"role": "user", "content": "fix the flaky test"},
	}
	for i := 0; i < calls; i++ {
		id := fmt.Sprintf("call_%02d", i)
		messages = append(messages, map[string]interface{}{
			"role":    "assistant",
			"content": "",
			"tool_calls": []interface{}{
				map[string]interface{}{
					"id":   id,
					"type": "function",
					"function": map[string]interface{}{
						"name":      "coder_read",
						"arguments": fmt.Sprintf(`{"path":"backend/file_%02d.go","offset":%d}`, i, i*80),
					},
				},
			},
		})
		messages = append(messages, map[string]interface{}{
			"role":         "tool",
			"tool_call_id": id,
			"content":      toolContextTestResult(fmt.Sprintf("read %02d", i), resultLines),
		})
	}
	return messages
}

// toolRows returns the index/content of every tool row.
func toolRows(messages []map[string]interface{}) []map[string]interface{} {
	rows := []map[string]interface{}{}
	for _, message := range messages {
		if roleOf(message) == "tool" {
			rows = append(rows, message)
		}
	}
	return rows
}

// assertSummaryToolPairingValid fails when a tool row lost its call id or when the
// assistant call that declared it is gone: the invariant that keeps the
// provider from rejecting the request.
func assertSummaryToolPairingValid(t *testing.T, messages []map[string]interface{}) {
	t.Helper()
	declared := map[string]bool{}
	for _, message := range messages {
		for _, call := range toolCallsFromMessage(message) {
			declared[toolCallIDFromMap(call)] = true
		}
	}
	for _, row := range toolRows(messages) {
		id, _ := row["tool_call_id"].(string)
		if id == "" {
			t.Fatalf("tool row lost its tool_call_id: %#v", row)
		}
		if !declared[id] {
			t.Fatalf("tool row %q has no matching assistant tool_call", id)
		}
	}
}

func TestCompactToolResultsForContextSummarisesOldResultsAndKeepsNewestComplete(t *testing.T) {
	limits := ToolContextLimits{MaxResultBytes: ToolContextResultCapBytes, NewestFullResults: ToolContextNewestResultsFull}
	messages := toolContextTestTranscript(6, 120)

	compacted := compactToolResultsForContext(messages, limits)
	rows := toolRows(compacted)
	if len(rows) != 6 {
		t.Fatalf("expected 6 tool rows, got %d", len(rows))
	}

	// The newest calls stay complete (modulo the hard cap).
	for i := len(rows) - limits.NewestFullResults; i < len(rows); i++ {
		content, _ := rows[i]["content"].(string)
		if strings.HasPrefix(content, toolContextSummaryPrefix) {
			t.Fatalf("newest tool result %d was summarised: %q", i, content)
		}
		if utf8.RuneCountInString(content) > limits.MaxResultBytes {
			t.Fatalf("newest tool result %d exceeds the hard cap: %d > %d", i, utf8.RuneCountInString(content), limits.MaxResultBytes)
		}
	}

	// Every older result is a compact summary that names the tool, its target
	// and carries the explicit truncation marker.
	older := rows[:len(rows)-limits.NewestFullResults]
	for i, row := range older {
		content, _ := row["content"].(string)
		if !strings.HasPrefix(content, toolContextSummaryPrefix) {
			t.Fatalf("old tool result %d was not summarised: %q", i, content)
		}
		if !strings.Contains(content, "coder_read") {
			t.Fatalf("summary %d does not name the tool: %q", i, content)
		}
		if !strings.Contains(content, "backend/file_0") {
			t.Fatalf("summary %d does not carry the call target: %q", i, content)
		}
		if !strings.Contains(content, ToolContextTruncationMarker) {
			t.Fatalf("summary %d is missing the truncation marker: %q", i, content)
		}
		if utf8.RuneCountInString(content) > limits.MaxResultBytes {
			t.Fatalf("summary %d exceeds the hard cap", i)
		}
		if strings.Count(content, "\n") != 0 {
			t.Fatalf("summary %d is not a one-liner: %q", i, content)
		}
		// The pairing key is preserved.
		if id, _ := row["tool_call_id"].(string); id == "" {
			t.Fatalf("summary row %d lost its tool_call_id", i)
		}
	}
	assertSummaryToolPairingValid(t, compacted)
}

func TestCompactToolResultsForContextPreservesAssistantToolCallsAndInput(t *testing.T) {
	limits := ToolContextLimits{MaxResultBytes: 200, NewestFullResults: 1}
	messages := toolContextTestTranscript(4, 60)
	original := toolContextTestTranscript(4, 60)

	compacted := compactToolResultsForContext(messages, limits)
	if len(compacted) != len(original) {
		t.Fatalf("message count changed: %d != %d", len(compacted), len(original))
	}
	for i := range original {
		if roleOf(original[i]) == "tool" {
			continue
		}
		if fmt.Sprintf("%#v", compacted[i]) != fmt.Sprintf("%#v", original[i]) {
			t.Fatalf("non-tool message %d was rewritten: %#v", i, compacted[i])
		}
	}
	// The input slice itself is not mutated (the compaction returns a copy).
	if rows := toolRows(messages); strings.HasPrefix(rows[0]["content"].(string), toolContextSummaryPrefix) {
		t.Fatalf("compaction mutated the caller's messages in place")
	}
	for _, message := range compacted {
		for _, call := range toolCallsFromMessage(message) {
			function, _ := call["function"].(map[string]interface{})
			if function == nil {
				t.Fatalf("tool_call lost its function block: %#v", call)
			}
			for _, key := range []string{"name", "arguments"} {
				if _, ok := function[key]; !ok {
					t.Fatalf("tool_call function lost %q: %#v", key, function)
				}
			}
		}
	}
	assertSummaryToolPairingValid(t, compacted)
}

func TestCapToolResultForContextEnforcesHardByteCap(t *testing.T) {
	caps := []int{64, 200, 2000, ToolContextResultCapBytes}
	for _, limit := range caps {
		limits := ToolContextLimits{MaxResultBytes: limit}
		payload := toolContextTestResult("dump", 400)
		capped := capToolResultForContext(payload, limits)
		if got := utf8.RuneCountInString(capped); got > limit {
			t.Fatalf("cap %d violated: replayed %d runes", limit, got)
		}
		if !utf8.ValidString(capped) {
			t.Fatalf("cap %d produced invalid UTF-8", limit)
		}
		if !strings.Contains(capped, ToolContextTruncationMarker) {
			t.Fatalf("cap %d omitted the truncation marker", limit)
		}
		if strings.HasPrefix(capped, payload) {
			t.Fatalf("cap %d did not elide anything", limit)
		}
	}
	// A small result passes through untouched.
	small := "func main() {}\n"
	if got := capToolResultForContext(small, ToolContextLimits{MaxResultBytes: 2000}); got != small {
		t.Fatalf("small result was rewritten: %q", got)
	}
	// A zero cap disables the guard.
	long := toolContextTestResult("dump", 400)
	if got := capToolResultForContext(long, ToolContextLimits{MaxResultBytes: 0}); got != long {
		t.Fatalf("a zero cap must disable truncation")
	}
	// Multi-byte payloads stay valid UTF-8 and inside the cap.
	multibyte := strings.Repeat("日本語のツール出力です。", 400)
	for _, limit := range []int{60, 300} {
		capped := capToolResultForContext(multibyte, ToolContextLimits{MaxResultBytes: limit})
		if !utf8.ValidString(capped) {
			t.Fatalf("multibyte cap %d produced invalid UTF-8", limit)
		}
		if got := utf8.RuneCountInString(capped); got > limit {
			t.Fatalf("multibyte cap %d violated: %d runes", limit, got)
		}
	}
}

func TestCompactToolResultsForContextIsStableAcrossRepeatedRounds(t *testing.T) {
	limits := ToolContextLimits{MaxResultBytes: 300, NewestFullResults: 2}
	first := compactToolResultsForContext(toolContextTestTranscript(2, 40), limits)
	// Round two: the transcript grows by one more round and is compacted again.
	grown := append([]map[string]interface{}{}, first...)
	for _, message := range toolContextTestTranscript(1, 40)[2:] {
		if roleOf(message) == "tool" {
			// Simulate a full payload stored for the new round.
			grown = append(grown, message)
			continue
		}
		grown = append(grown, message)
	}
	second := compactToolResultsForContext(grown, limits)
	for i, row := range toolRows(second) {
		content, _ := row["content"].(string)
		if strings.Count(content, toolContextSummaryPrefix) > 1 {
			t.Fatalf("summary row %d was summarised repeatedly: %q", i, content)
		}
	}
	assertSummaryToolPairingValid(t, second)
}

func TestCompactToolResultsForContextMultiTurnValidity(t *testing.T) {
	limits := ToolContextLimits{MaxResultBytes: 500, NewestFullResults: 2}
	// Simulate a coder sandbox transcript that is rebuilt turn after turn: each
	// turn appends one more assistant/tool pair and re-assembles the context.
	var history []map[string]interface{}
	history = append(history, map[string]interface{}{"role": "system", "content": "coder"})
	history = append(history, map[string]interface{}{"role": "user", "content": "fix the bug"})
	for turn := 0; turn < 8; turn++ {
		history = append(history, map[string]interface{}{
			"role":    "assistant",
			"content": "reading the file",
			"tool_calls": []interface{}{
				map[string]interface{}{
					"id":   fmt.Sprintf("turn_%02d", turn),
					"type": "function",
					"function": map[string]interface{}{
						"name":      "coder_read",
						"arguments": fmt.Sprintf(`{"path":"backend/pkg_%02d/file.go"}`, turn),
					},
				},
			},
		})
		history = append(history, map[string]interface{}{
			"role":         "tool",
			"tool_call_id": fmt.Sprintf("turn_%02d", turn),
			"content":      toolContextTestResult(fmt.Sprintf("turn %02d", turn), 150),
		})

		assembled := compactToolResultsForContext(history, limits)
		if len(assembled) != len(history) {
			t.Fatalf("turn %d: message count changed", turn)
		}
		assertSummaryToolPairingValid(t, assembled)
		rows := toolRows(assembled)
		newest := rows[len(rows)-1]["content"].(string)
		if strings.HasPrefix(newest, toolContextSummaryPrefix) {
			t.Fatalf("turn %d: the newest tool result must stay complete", turn)
		}
		if want := fmt.Sprintf("turn %02d line 149", turn); !strings.Contains(newest, want) {
			t.Fatalf("turn %d: the newest result lost its tail content (%q)", turn, want)
		}
		olderEnd := len(rows) - limits.NewestFullResults
		if olderEnd < 0 {
			olderEnd = 0
		}
		for _, row := range rows[:olderEnd] {
			if content, _ := row["content"].(string); !strings.HasPrefix(content, toolContextSummaryPrefix) {
				t.Fatalf("turn %d: an old tool result stayed complete", turn)
			}
		}
	}
}

func TestCompactToolResultsForContextShrinksThePrompt(t *testing.T) {
	limits := ToolContextLimits{MaxResultBytes: ToolContextResultCapBytes, NewestFullResults: ToolContextNewestResultsFull}
	messages := toolContextTestTranscript(20, 200)

	before := 0
	for _, message := range messages {
		if content, ok := message["content"].(string); ok {
			before += len(content)
		}
	}
	compacted := compactToolResultsForContext(messages, limits)
	after := 0
	for _, message := range compacted {
		if content, ok := message["content"].(string); ok {
			after += len(content)
		}
	}
	if after >= before {
		t.Fatalf("context did not shrink: %d -> %d bytes", before, after)
	}
	// A long transcript of large reads must collapse well below half the
	// original payload, which is what makes prompt tokens per turn drop.
	if after*2 > before {
		t.Fatalf("expected at least a 50%% reduction, got %d -> %d bytes", before, after)
	}
	t.Logf("ci#1363 context shrink: %d -> %d bytes (%.1f%% smaller) over %d tool calls",
		before, after, 100*(1-float64(after)/float64(before)), 20)
}

func TestResolveToolContextLimitsHonoursEnvOverrides(t *testing.T) {
	defaults := ResolveToolContextLimits(func(string) string { return "" })
	if defaults.MaxResultBytes != ToolContextResultCapBytes || defaults.NewestFullResults != ToolContextNewestResultsFull {
		t.Fatalf("unexpected defaults: %#v", defaults)
	}
	overridden := ResolveToolContextLimits(func(key string) string {
		switch key {
		case ToolContextResultCapBytesEnvKey:
			return "1200"
		case ToolContextNewestResultsFullEnvKey:
			return "1"
		default:
			return ""
		}
	})
	if overridden.MaxResultBytes != 1200 || overridden.NewestFullResults != 1 {
		t.Fatalf("env overrides not applied: %#v", overridden)
	}
	// An unparsable value keeps the compiled-in guard rather than dropping it.
	garbage := ResolveToolContextLimits(func(key string) string {
		switch key {
		case ToolContextResultCapBytesEnvKey:
			return "not-a-number"
		case ToolContextNewestResultsFullEnvKey:
			return "-3"
		default:
			return ""
		}
	})
	if garbage.MaxResultBytes != ToolContextResultCapBytes || garbage.NewestFullResults != ToolContextNewestResultsFull {
		t.Fatalf("unparsable overrides must keep the defaults: %#v", garbage)
	}
}

func TestSummarizeToolResultForContextIsCompactAndLabelled(t *testing.T) {
	result := strings.Repeat("a very long first line of tool output ", 40) + "\nsecond line\nthird line"
	summary := summarizeToolResultForContext("coder_bash", "go test ./backend/api/msgmate/", result, ToolContextLimits{MaxResultBytes: 300})
	if !strings.HasPrefix(summary, toolContextSummaryPrefix) {
		t.Fatalf("summary is not labelled: %q", summary)
	}
	if !strings.Contains(summary, "coder_bash") {
		t.Fatalf("summary does not name the tool: %q", summary)
	}
	if !strings.Contains(summary, "go test ./backend/api/msgmate/") {
		t.Fatalf("summary does not carry the target: %q", summary)
	}
	if !strings.Contains(summary, "3 lines") {
		t.Fatalf("summary does not report the stored line count: %q", summary)
	}
	if !strings.Contains(summary, ToolContextTruncationMarker) {
		t.Fatalf("an over-cap result must carry the truncation marker: %q", summary)
	}
	if utf8.RuneCountInString(summary) > 300 {
		t.Fatalf("summary exceeds the cap: %d runes", utf8.RuneCountInString(summary))
	}
	if strings.Contains(summary, "\n") {
		t.Fatalf("summary must be a one-liner: %q", summary)
	}

	// A small result is summarised without the truncation marker.
	small := summarizeToolResultForContext("coder_list", "/workspace", "file.go\nfile2.go", ToolContextLimits{MaxResultBytes: 300})
	if strings.Contains(small, ToolContextTruncationMarker) {
		t.Fatalf("a small result must not claim truncation: %q", small)
	}
	if !strings.Contains(small, "2 lines") {
		t.Fatalf("unexpected summary: %q", small)
	}

	// Empty output and an unknown tool still produce a usable summary.
	empty := summarizeToolResultForContext("", "", "   ", ToolContextLimits{MaxResultBytes: 300})
	if !strings.Contains(empty, "(no output)") || !strings.Contains(empty, "tool") {
		t.Fatalf("unexpected empty-result summary: %q", empty)
	}
}

func TestToolTargetFromArgumentsHandlesShapes(t *testing.T) {
	cases := map[string]string{
		`{"path":"backend/api/msgmate/openai.go"}`: "backend/api/msgmate/openai.go",
		`{"command":"go test ./..."}`:              "go test ./...",
		`{"pattern":"func roleOf","path":"./api"}`: "./api", // path wins over pattern: it identifies the call target
		`{"offset":10}`:                            "",
		`not-json`:                                 "not-json",
		``:                                         "",
	}
	for raw, want := range cases {
		if got := toolTargetFromArguments(raw); got != want {
			t.Fatalf("toolTargetFromArguments(%q) = %q, want %q", raw, got, want)
		}
	}
	// A decoded map (rather than the raw JSON string) works too.
	got := toolTargetFromArguments(map[string]interface{}{"file_path": "frontend/src/App.tsx"})
	if got != "frontend/src/App.tsx" {
		t.Fatalf("unexpected target from decoded arguments: %q", got)
	}
}
