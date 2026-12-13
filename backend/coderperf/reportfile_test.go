package coderperf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleReport = `{
  "completed_tasks": 2,
  "turns": [
    {"prompt_tokens": 3000, "cached_tokens": 2400, "completion_tokens": 200, "reasoning_tokens": 50,
     "tool_call_tokens": 120, "coder_read_calls": 2, "tool_context_bytes": 8000},
    {"prompt_tokens": 3000, "cached_tokens": 2400, "completion_tokens": 150,
     "coder_read_calls": 1, "tool_context_bytes": 6000}
  ],
  "baseline": {
    "prompt_tokens_per_task": 10000,
    "cache_hit_ratio": 0.02,
    "coder_read_calls_per_task": 8,
    "tool_context_bytes_per_turn": 40000
  },
  "targets": {
    "prompt_tokens_reduction": 0.40,
    "cache_hit_ratio_floor": 0.60,
    "coder_read_reduction": 0.50,
    "tool_context_bytes_reduction": 0.60
  }
}`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp report: %v", err)
	}
	return path
}

func TestLoadReportParsesSnakeCaseFields(t *testing.T) {
	report, err := LoadReport(writeTemp(t, sampleReport))
	if err != nil {
		t.Fatalf("load report: %v", err)
	}
	if report.CompletedTasks != 2 || len(report.Turns) != 2 {
		t.Fatalf("report shape = %+v", report)
	}
	if report.Turns[0].PromptTokens != 3000 || report.Turns[0].CachedTokens != 2400 {
		t.Fatalf("turn[0] = %+v", report.Turns[0])
	}
	if report.Turns[0].ToolCallTokens != 120 || report.Turns[0].ToolContextBytes != 8000 {
		t.Fatalf("turn[0] tool fields = %+v", report.Turns[0])
	}
	if report.Baseline.CoderReadCallsPerTask != 8 {
		t.Fatalf("baseline = %+v", report.Baseline)
	}
	if report.Targets.ToolContextBytesReduction != 0.60 {
		t.Fatalf("targets = %+v", report.Targets)
	}
}

func TestReportEvaluatePassesOnMeasuredTargets(t *testing.T) {
	report, err := LoadReport(writeTemp(t, sampleReport))
	if err != nil {
		t.Fatalf("load report: %v", err)
	}
	chat := report.Chat()
	if chat.CacheHitRatio() != 0.8 {
		t.Fatalf("cache hit ratio = %v, want 0.8", chat.CacheHitRatio())
	}
	if failed, bad := Failed(report.Evaluate()); failed {
		t.Fatalf("unexpected failures: %+v", bad)
	}
}

func TestLoadReportErrors(t *testing.T) {
	if _, err := LoadReport(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("expected an error for a missing report")
	} else if !strings.Contains(err.Error(), "read efficiency report") {
		t.Fatalf("error = %v, want a read error", err)
	}
	if _, err := LoadReport(writeTemp(t, "{not json")); err == nil {
		t.Fatal("expected an error for malformed json")
	} else if !strings.Contains(err.Error(), "parse efficiency report") {
		t.Fatalf("error = %v, want a parse error", err)
	}
}

func TestReportMarshalRoundTrip(t *testing.T) {
	original, err := LoadReport(writeTemp(t, sampleReport))
	if err != nil {
		t.Fatalf("load report: %v", err)
	}
	data, err := original.MarshalJSON()
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	roundTripped, err := LoadReport(writeTemp(t, string(data)))
	if err != nil {
		t.Fatalf("load round-tripped report: %v", err)
	}
	if roundTripped.CompletedTasks != original.CompletedTasks || len(roundTripped.Turns) != len(original.Turns) {
		t.Fatalf("round trip lost turns: %+v", roundTripped)
	}
	if roundTripped.Turns[1].CoderReadCalls != 1 ||
		roundTripped.Baseline.PromptTokensPerTask != original.Baseline.PromptTokensPerTask ||
		roundTripped.Targets.CacheHitRatioFloor != original.Targets.CacheHitRatioFloor {
		t.Fatalf("round trip changed values: %+v", roundTripped)
	}
}

func TestReportEvaluateFailsOnCacheMissOnly(t *testing.T) {
	// Same chat but the provider served no cached prefix: the cache floor must
	// fail while the volume metrics still pass.
	uncached := strings.ReplaceAll(sampleReport, `"cached_tokens": 2400`, `"cached_tokens": 0`)
	report, err := LoadReport(writeTemp(t, uncached))
	if err != nil {
		t.Fatalf("load report: %v", err)
	}
	failed, bad := Failed(report.Evaluate())
	if !failed {
		t.Fatal("expected the cache floor to fail")
	}
	if len(bad) != 1 || bad[0].Metric != MetricCacheHitRatio {
		t.Fatalf("failing verdicts = %+v, want only %s", bad, MetricCacheHitRatio)
	}
}
