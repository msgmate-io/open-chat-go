package tokenwaste

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFromConfigDefaults(t *testing.T) {
	l, err := FromConfig("")
	if err != nil {
		t.Fatalf("FromConfig(empty): %v", err)
	}
	if l.ToolCallCap != DefaultToolCallCap {
		t.Fatalf("ToolCallCap = %d, want %d", l.ToolCallCap, DefaultToolCallCap)
	}
	if l.ToolResultMaxBytes != DefaultToolResultMaxBytes {
		t.Fatalf("ToolResultMaxBytes = %d, want %d", l.ToolResultMaxBytes, DefaultToolResultMaxBytes)
	}
	if l.MaxContinuations != DefaultMaxContinuations {
		t.Fatalf("MaxContinuations = %d, want %d", l.MaxContinuations, DefaultMaxContinuations)
	}
}

func TestFromConfigOverridesAndClamps(t *testing.T) {
	raw := `{
	  "token_waste_limits": {
	    "tool_call_cap": 3,
	    "tool_result_max_bytes": 100,
	    "max_continuations": 2,
	    "alert_token_budget": 1000,
	    "alert_waste_ratio": 0.2,
	    "lane_tool_call_caps": {"Triage": 5, "review": 250},
	    "model_routing": {"Triage": "cheap"}
	  }
	}`
	l, err := FromConfig(raw)
	if err != nil {
		t.Fatalf("FromConfig: %v", err)
	}
	if l.ToolCallCap != MinToolCallCap {
		t.Fatalf("ToolCallCap = %d, want clamped %d", l.ToolCallCap, MinToolCallCap)
	}
	if l.ToolResultMaxBytes != MinToolResultMaxBytes {
		t.Fatalf("ToolResultMaxBytes = %d, want clamped %d", l.ToolResultMaxBytes, MinToolResultMaxBytes)
	}
	if l.MaxContinuations != 2 {
		t.Fatalf("MaxContinuations = %d, want 2", l.MaxContinuations)
	}
	if got := l.ToolCallCapForLane("triage"); got != MinToolCallCap {
		t.Fatalf("triage cap = %d, want clamped %d", got, MinToolCallCap)
	}
	if got := l.ToolCallCapForLane("review"); got != 250 {
		t.Fatalf("review cap = %d, want 250", got)
	}
	if got := l.ModelForTask("TRIAGE"); got != "cheap" {
		t.Fatalf("triage model = %q, want cheap", got)
	}
	if got := l.ModelForTask("unknown"); got != "" {
		t.Fatalf("unknown model = %q, want empty", got)
	}
}

func TestFromConfigRejectsGarbage(t *testing.T) {
	if _, err := FromConfig("{not json"); err == nil {
		t.Fatal("FromConfig accepted invalid JSON")
	}
}

func TestLaneDefaultsKeepImplementationUnblocked(t *testing.T) {
	l := DefaultLimits()
	if got := l.ToolCallCapForLane("coding"); got < 500 {
		t.Fatalf("coding cap = %d, want >= 500 so multi-step work is not blocked", got)
	}
	if got := l.ToolCallCapForLane("triage"); got > 200 {
		t.Fatalf("triage cap = %d, want <= 200", got)
	}
	if l.ToolCallsExhausted("coding", 499) {
		t.Fatal("coding lane exhausted before its cap")
	}
	if !l.ToolCallsExhausted("coding", 500) {
		t.Fatal("coding lane not exhausted at its cap")
	}
	if l.ContinuationsExhausted(DefaultMaxContinuations - 1) {
		t.Fatal("continuations exhausted one round early")
	}
}

func TestTruncateToolResult(t *testing.T) {
	small := "ok"
	if got, truncated := TruncateToolResult(small, 64); truncated || got != small {
		t.Fatalf("small result changed: %q truncated=%v", got, truncated)
	}

	big := strings.Repeat("abcdefghij", 200) // 2000 bytes
	got, truncated := TruncateToolResult(big, 512)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if len(got) > 512 {
		t.Fatalf("truncated result is %d bytes, want <= 512", len(got))
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("truncated result lacks marker: %q", got)
	}
	if !strings.HasPrefix(got, "abcdefghij") {
		t.Fatalf("truncated result lost its head: %q", got[:20])
	}
}

func TestTruncateToolResultKeepsUTF8Valid(t *testing.T) {
	big := strings.Repeat("é", 4000) // 2 bytes per rune
	got, truncated := TruncateToolResult(big, 300)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated result is not valid UTF-8")
	}
}

func TestAnalyzeDetectsWastePatterns(t *testing.T) {
	interactions := []Interaction{
		{
			ChatUUID: "chat-a", Lane: "coding", Model: "big",
			PromptTokens: 400000, CompletionTokens: 20000,
			ToolCalls: 500, ToolCallsFailed: 9, RepeatedToolCalls: 220,
			ToolResultBytes: 4 << 20, OversizedToolResults: 7,
			TruncatedToolResultBytes: 1 << 20, PlanDuplications: 2,
			DurationSeconds: 1500, SaturationWaits: 4, AutoContinues: 12,
			ToolCallBudgetExceeded: true,
		},
		{
			ChatUUID: "chat-b", Lane: "triage", Model: "cheap",
			PromptTokens: 12000, CompletionTokens: 800,
			ToolCalls: 12, DurationSeconds: 60,
		},
	}
	report := Analyze(interactions, DefaultLimits())

	if report.Interactions != 2 {
		t.Fatalf("Interactions = %d, want 2", report.Interactions)
	}
	if len(report.Lanes) != 2 {
		t.Fatalf("lanes = %d, want 2", len(report.Lanes))
	}
	coding, ok := report.Lane("coding")
	if !ok {
		t.Fatal("coding lane missing")
	}
	if coding.BudgetExceeded != 1 || coding.LongTurns != 1 {
		t.Fatalf("coding lane budget/long = %d/%d, want 1/1", coding.BudgetExceeded, coding.LongTurns)
	}
	if coding.ToolCallCap != DefaultLaneToolCallCaps["coding"] {
		t.Fatalf("coding cap = %d, want %d", coding.ToolCallCap, DefaultLaneToolCallCaps["coding"])
	}

	patterns := map[string]bool{}
	for _, f := range report.Findings {
		patterns[f.Pattern] = true
	}
	for _, want := range []string{
		PatternBudgetExhausted, PatternLongTurn, PatternRepeatedToolCalls,
		PatternOversizedResults, PatternLoopedFailures, PatternPlanDuplication,
		PatternAutoContinueSpin, PatternSaturationWait,
	} {
		if !patterns[want] {
			t.Fatalf("pattern %q not detected (got %v)", want, patterns)
		}
	}
	if report.WastedTokens <= 0 {
		t.Fatal("no wasted tokens attributed")
	}
	if report.WasteRatio <= 0 || report.WasteRatio > 1 {
		t.Fatalf("WasteRatio = %v, want (0,1]", report.WasteRatio)
	}
	if len(report.Alerts) == 0 {
		t.Fatal("expected budget alerts")
	}
}

func TestAnalyzeCleanRunHasNoFindings(t *testing.T) {
	report := Analyze([]Interaction{{
		ChatUUID: "chat-c", Lane: "coding",
		PromptTokens: 50000, CompletionTokens: 3000, ToolCalls: 40, DurationSeconds: 300,
	}}, DefaultLimits())
	if len(report.Findings) != 0 {
		t.Fatalf("clean run produced findings: %+v", report.Findings)
	}
	if len(report.Alerts) != 0 {
		t.Fatalf("clean run produced alerts: %v", report.Alerts)
	}
	if report.WasteRatio != 0 {
		t.Fatalf("WasteRatio = %v, want 0", report.WasteRatio)
	}
}

func TestReportMarkdown(t *testing.T) {
	doc := Document{
		Source: "ci.msgmate.io",
		Interactions: []Interaction{{
			ChatUUID: "chat-a", Lane: "coding", PromptTokens: 400000,
			ToolCalls: 500, RepeatedToolCalls: 200, ToolCallBudgetExceeded: true,
			DurationSeconds: 1500,
		}},
	}
	md := doc.Report().Markdown(doc.Title())
	for _, want := range []string{
		"ci.msgmate.io", "## Per lane", "## Waste patterns", "## Alerts",
		PatternBudgetExhausted, "coding",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
}

func TestDocumentRoundTrip(t *testing.T) {
	doc := Document{Source: "ci.msgmate.io", Interactions: []Interaction{{Lane: "coding", ToolCalls: 5}}}
	var buf strings.Builder
	if err := EncodeDocument(&buf, doc); err != nil {
		t.Fatalf("EncodeDocument: %v", err)
	}
	got, err := DecodeDocument(strings.NewReader(buf.String()))
	if err != nil {
		t.Fatalf("DecodeDocument: %v", err)
	}
	if got.Source != doc.Source || len(got.Interactions) != 1 || got.Interactions[0].ToolCalls != 5 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}
