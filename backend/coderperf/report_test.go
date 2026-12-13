package coderperf

import (
	"strings"
	"testing"
)

func TestNewChatReportAggregatesAndClamps(t *testing.T) {
	report := NewChatReport([]TurnUsage{
		{PromptTokens: 1000, CachedTokens: 900, CompletionTokens: 100, ReasoningTokens: 20, ToolCallTokens: 40, CoderReadCalls: 2, ToolContextBytes: 4096},
		{PromptTokens: 500, CachedTokens: 800, CompletionTokens: 50, CoderReadCalls: 1, ToolContextBytes: 1024},
	})

	if report.Turns != 2 {
		t.Fatalf("turns = %d, want 2", report.Turns)
	}
	if report.PromptTokens != 1500 || report.CompletionTokens != 150 || report.ReasoningTokens != 20 {
		t.Fatalf("token sums wrong: %+v", report)
	}
	if report.ToolCallTokens != 40 || report.CoderReadCalls != 3 || report.ToolContextBytes != 5120 {
		t.Fatalf("tool sums wrong: %+v", report)
	}
	// 900 + 800 = 1700 cached > 1500 prompt: clamped to the prompt total.
	if report.CachedTokens != 1500 {
		t.Fatalf("cached tokens = %d, want 1500 (clamped)", report.CachedTokens)
	}
	if got := report.CacheHitRatio(); got != 1.0 {
		t.Fatalf("cache hit ratio = %v, want 1.0", got)
	}
	if got := report.TotalTokens(); got != 1670 {
		t.Fatalf("total tokens = %d, want 1670", got)
	}
}

func TestChatReportEmptyAndDefensive(t *testing.T) {
	var empty ChatReport
	if empty.CacheHitRatio() != 0 {
		t.Fatalf("empty cache hit ratio = %v, want 0", empty.CacheHitRatio())
	}
	if empty.PromptTokensPerTask(0) != 0 {
		t.Fatalf("empty prompt tokens per task = %v, want 0", empty.PromptTokensPerTask(0))
	}
	// A negative cached count must not produce a negative ratio.
	neg := NewChatReport([]TurnUsage{{PromptTokens: 100, CachedTokens: -10}})
	if neg.CacheHitRatio() != 0 {
		t.Fatalf("negative cache hit ratio = %v, want 0", neg.CacheHitRatio())
	}
}

func TestPerTaskRates(t *testing.T) {
	report := NewChatReport([]TurnUsage{
		{PromptTokens: 1200, CoderReadCalls: 3},
		{PromptTokens: 800, CoderReadCalls: 1},
	})
	if got := report.PromptTokensPerTask(4); got != 500 {
		t.Fatalf("prompt tokens per task = %v, want 500", got)
	}
	if got := report.CoderReadCallsPerTask(2); got != 2 {
		t.Fatalf("coder_read calls per task = %v, want 2", got)
	}
	if got := report.ToolContextBytesPerTurn(); got != 0 {
		t.Fatalf("tool context bytes per turn = %v, want 0", got)
	}
	// A non-positive task count falls back to a single task.
	if got := report.PromptTokensPerTask(0); got != 2000 {
		t.Fatalf("prompt tokens per task(0) = %v, want 2000", got)
	}
}

func TestEvaluatePassesOnTarget(t *testing.T) {
	baseline := Baseline{
		PromptTokensPerTask:     10000,
		CacheHitRatio:           0.02,
		CoderReadCallsPerTask:   8,
		ToolContextBytesPerTurn: 40000,
	}
	targets := Targets{
		PromptTokensReduction:     0.40,
		CacheHitRatioFloor:        0.60,
		CoderReadReduction:        0.50,
		ToolContextBytesReduction: 0.60,
	}
	report := NewChatReport([]TurnUsage{
		{PromptTokens: 3000, CachedTokens: 2400, CoderReadCalls: 2, ToolContextBytes: 8000},
		{PromptTokens: 3000, CachedTokens: 2400, CoderReadCalls: 1, ToolContextBytes: 6000},
	})

	verdicts := Evaluate(baseline, targets, report, 2)
	if len(verdicts) != 4 {
		t.Fatalf("verdicts = %d, want 4: %+v", len(verdicts), verdicts)
	}
	if failed, bad := Failed(verdicts); failed {
		t.Fatalf("unexpected failures: %+v", bad)
	}
	for _, v := range verdicts {
		if v.Detail != "ok" {
			t.Fatalf("verdict %s detail = %q, want ok", v.Metric, v.Detail)
		}
	}
}

func TestEvaluateFailsOnCacheMissRegression(t *testing.T) {
	baseline := Baseline{PromptTokensPerTask: 10000}
	targets := Targets{PromptTokensReduction: 0.40, CacheHitRatioFloor: 0.60}
	// No cached tokens at all: the silent prefix-instability regression.
	report := NewChatReport([]TurnUsage{{PromptTokens: 3000, CoderReadCalls: 1}, {PromptTokens: 3000}})

	verdicts := Evaluate(baseline, targets, report, 1)
	failed, bad := Failed(verdicts)
	if !failed {
		t.Fatal("expected a failure for a zero cache hit ratio")
	}
	if len(bad) != 1 || bad[0].Metric != MetricCacheHitRatio {
		t.Fatalf("failing verdicts = %+v, want only %s", bad, MetricCacheHitRatio)
	}
	if !strings.Contains(bad[0].Detail, "below floor") {
		t.Fatalf("detail = %q, want it to mention the floor", bad[0].Detail)
	}
	if got := bad[0].String(); !strings.Contains(got, "FAIL") {
		t.Fatalf("String() = %q, want a FAIL marker", got)
	}
}

func TestEvaluateFailsOnReadAndPayloadRegression(t *testing.T) {
	baseline := Baseline{CoderReadCallsPerTask: 8, ToolContextBytesPerTurn: 40000}
	targets := Targets{CoderReadReduction: 0.50, ToolContextBytesReduction: 0.60}
	report := NewChatReport([]TurnUsage{{PromptTokens: 100, CoderReadCalls: 6, ToolContextBytes: 30000}})

	failed, bad := Failed(Evaluate(baseline, targets, report, 1))
	if !failed {
		t.Fatal("expected failures for coder_read and tool-context regressions")
	}
	if len(bad) != 2 {
		t.Fatalf("failing verdicts = %+v, want 2", bad)
	}
}

func TestEvaluateSkipsUnbaselinedMetrics(t *testing.T) {
	// Nothing is known yet: no verdicts, no failures, no bogus gate.
	verdicts := Evaluate(Baseline{}, Targets{CacheHitRatioFloor: 0.60}, NewChatReport(nil), 1)
	if len(verdicts) != 1 {
		t.Fatalf("verdicts = %d, want only the cache floor", len(verdicts))
	}
	verdicts = Evaluate(Baseline{}, Targets{}, NewChatReport(nil), 1)
	if len(verdicts) != 0 {
		t.Fatalf("verdicts = %d, want 0", len(verdicts))
	}
	if failed, _ := Failed(verdicts); failed {
		t.Fatal("no verdicts must not fail the gate")
	}
}
