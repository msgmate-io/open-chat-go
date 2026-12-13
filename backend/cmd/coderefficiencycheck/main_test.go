package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReport(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "coder-efficiency.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write report: %v", err)
	}
	return path
}

const passingReport = `{
  "completed_tasks": 2,
  "turns": [
    {"prompt_tokens": 3000, "cached_tokens": 2400, "coder_read_calls": 2, "tool_context_bytes": 8000},
    {"prompt_tokens": 3000, "cached_tokens": 2400, "coder_read_calls": 1, "tool_context_bytes": 6000}
  ],
  "baseline": {"prompt_tokens_per_task": 10000, "coder_read_calls_per_task": 8, "tool_context_bytes_per_turn": 40000},
  "targets": {"prompt_tokens_reduction": 0.40, "cache_hit_ratio_floor": 0.60,
              "coder_read_reduction": 0.50, "tool_context_bytes_reduction": 0.60}
}`

func TestRunPassesOnMeasuredTargets(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-report", writeReport(t, passingReport)}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "all token-efficiency targets met") {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "cache_hit_ratio=0.8000") {
		t.Fatalf("stdout = %q, want the cache hit ratio", stdout.String())
	}
}

func TestRunFailsOnCacheMiss(t *testing.T) {
	uncached := strings.ReplaceAll(passingReport, `"cached_tokens": 2400`, `"cached_tokens": 0`)
	var stdout, stderr bytes.Buffer
	code := run([]string{"-report", writeReport(t, uncached)}, &stdout, &stderr)
	if code != exitRegressed {
		t.Fatalf("exit code = %d, want %d", code, exitRegressed)
	}
	if !strings.Contains(stderr.String(), "cache_hit_ratio") {
		t.Fatalf("stderr = %q, want the failing metric", stderr.String())
	}
}

func TestRunUsageErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d for a missing -report", code, exitUsage)
	}
	if code := run([]string{"-report", filepath.Join(t.TempDir(), "nope.json")}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d for an unreadable report", code, exitUsage)
	}
}

func TestRunWithoutComparableMetric(t *testing.T) {
	bare := `{"completed_tasks": 1, "turns": [{"prompt_tokens": 100, "cached_tokens": 90}]}`
	path := writeReport(t, bare)

	var stdout, stderr bytes.Buffer
	if code := run([]string{"-report", path}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d without a baseline", code, exitOK)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-report", path, "-strict"}, &stdout, &stderr); code != exitRegressed {
		t.Fatalf("exit code = %d, want %d in strict mode", code, exitRegressed)
	}
}
