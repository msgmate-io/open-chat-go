// Package coderperf is the umbrella reporting surface for msgmate coder token
// efficiency (ci#1357).
//
// The leaves deliver the individual measurements: the complete provider usage
// envelope per bot turn (ci#1358), the prompt-prefix stability and cache-hit
// accounting (ci#1359), the reused workspace context (ci#1360), the hive-mind
// retrieval tools (ci#1361), the compact tool-call summaries in the model
// context (ci#1363), the sandbox matrix usage report (ci#1364) and the
// cache-miss efficiency gate (ci#1365).
//
// This package does not re-implement any of them. It composes their numbers
// into one per-chat efficiency report and turns the umbrella's baseline/target
// table into explicit pass/fail verdicts, so a regression in *any* of the four
// tracked metrics is reported by a single call instead of by four separate
// bespoke checks.
//
// Everything here is deliberately dependency free (stdlib only) and works on
// plain numbers, so it can be fed from the sandbox matrix report, from unit
// tests or from a live chat without importing the runtime.
package coderperf

import "fmt"

// TurnUsage is the token accounting of a single bot turn. It is the shape the
// usage envelope of ci#1358 is flattened into for aggregation.
type TurnUsage struct {
	// PromptTokens is the total prompt (input) token count of the turn.
	PromptTokens int
	// CachedTokens is prompt_tokens_details.cached_tokens as reported by the
	// provider; 0 means the provider did not serve the prefix from cache.
	CachedTokens int
	// CompletionTokens is the visible completion token count.
	CompletionTokens int
	// ReasoningTokens is the reasoning/thinking token count, if reported.
	ReasoningTokens int
	// ToolCallTokens is the token count attributable to tool-call descriptors
	// in the model context (ci#1363 summaries, not raw arguments).
	ToolCallTokens int
	// CoderReadCalls counts coder_read invocations in the turn.
	CoderReadCalls int
	// ToolContextBytes is the byte size of the tool-call payloads injected
	// into the model context for the turn.
	ToolContextBytes int
}

// ChatReport is the aggregate of a coder chat (one or more turns). The
// per-task metrics are expressed per *completed task*, so the caller supplies
// the number of completed tasks when deriving rates.
type ChatReport struct {
	Turns            int
	PromptTokens     int
	CachedTokens     int
	CompletionTokens int
	ReasoningTokens  int
	ToolCallTokens   int
	CoderReadCalls   int
	ToolContextBytes int
}

// NewChatReport aggregates the per-turn usages of a single coder chat.
//
// Cached tokens are clamped to the prompt total: providers occasionally report
// a cache read larger than the prompt of the turn when a shared prefix spans
// turns, and an unbounded ratio above 1.0 would silently mask a regression.
func NewChatReport(turns []TurnUsage) ChatReport {
	report := ChatReport{Turns: len(turns)}
	for _, turn := range turns {
		report.PromptTokens += turn.PromptTokens
		report.CachedTokens += turn.CachedTokens
		report.CompletionTokens += turn.CompletionTokens
		report.ReasoningTokens += turn.ReasoningTokens
		report.ToolCallTokens += turn.ToolCallTokens
		report.CoderReadCalls += turn.CoderReadCalls
		report.ToolContextBytes += turn.ToolContextBytes
	}
	if report.CachedTokens > report.PromptTokens {
		report.CachedTokens = report.PromptTokens
	}
	if report.CachedTokens < 0 {
		report.CachedTokens = 0
	}
	return report
}

// TotalTokens is the full envelope: prompt plus completion plus reasoning.
func (r ChatReport) TotalTokens() int {
	return r.PromptTokens + r.CompletionTokens + r.ReasoningTokens
}

// CacheHitRatio is cached_tokens / prompt_tokens. An empty report returns 0.
func (r ChatReport) CacheHitRatio() float64 {
	if r.PromptTokens <= 0 {
		return 0
	}
	return float64(r.CachedTokens) / float64(r.PromptTokens)
}

// PromptTokensPerTask is the prompt token spend per completed coder task. A
// non-positive task count falls back to one task so the metric stays defined.
func (r ChatReport) PromptTokensPerTask(tasks int) float64 {
	return float64(r.PromptTokens) / float64(nonZero(tasks))
}

// CoderReadCallsPerTask is the number of coder_read calls per completed task.
func (r ChatReport) CoderReadCallsPerTask(tasks int) float64 {
	return float64(r.CoderReadCalls) / float64(nonZero(tasks))
}

// ToolContextBytesPerTurn is the tool-call context payload per turn.
func (r ChatReport) ToolContextBytesPerTurn() float64 {
	return float64(r.ToolContextBytes) / float64(nonZero(r.Turns))
}

func nonZero(n int) int {
	if n <= 0 {
		return 1
	}
	return n
}

// Baseline is the pre-optimisation measurement recorded on the umbrella ticket.
// The zero value is meaningful: an unset field is simply not compared.
type Baseline struct {
	PromptTokensPerTask     float64
	CacheHitRatio           float64
	CoderReadCallsPerTask   float64
	ToolContextBytesPerTurn float64
}

// Targets is the umbrella's target table, expressed as the change the change
// must achieve relative to Baseline.
type Targets struct {
	// PromptTokensReduction is the required relative cut of prompt tokens per
	// task, e.g. 0.40 for the ticket's "-40%".
	PromptTokensReduction float64
	// CacheHitRatioFloor is the absolute floor for cached/prompt, e.g. 0.60.
	CacheHitRatioFloor float64
	// CoderReadReduction is the required relative cut of coder_read calls per
	// task, e.g. 0.50 for "-50%".
	CoderReadReduction float64
	// ToolContextBytesReduction is the required relative cut of tool-call
	// context bytes per turn, e.g. 0.60 for "-60%".
	ToolContextBytesReduction float64
}

// Metric names used in Verdicts; they are stable keys for machine consumers.
const (
	MetricPromptTokensPerTask     = "prompt_tokens_per_task"
	MetricCacheHitRatio           = "cache_hit_ratio"
	MetricCoderReadCallsPerTask   = "coder_read_calls_per_task"
	MetricToolContextBytesPerTurn = "tool_context_bytes_per_turn"
)

// Verdict is one row of the efficiency report: the measured value, the value it
// is compared against, and whether it satisfies the target.
type Verdict struct {
	Metric   string
	Baseline float64
	Current  float64
	Target   float64
	Pass     bool
	// Detail is a short human readable explanation, e.g.
	// "cache hit ratio 0.12 below floor 0.60".
	Detail string
}

// Evaluate compares a chat report against the umbrella baseline and targets and
// returns one verdict per tracked metric. Metrics without a baseline or without
// a target are skipped, so partial baselines do not produce bogus failures.
func Evaluate(baseline Baseline, targets Targets, report ChatReport, tasks int) []Verdict {
	var verdicts []Verdict

	if baseline.PromptTokensPerTask > 0 && targets.PromptTokensReduction > 0 {
		current := report.PromptTokensPerTask(tasks)
		limit := baseline.PromptTokensPerTask * (1 - targets.PromptTokensReduction)
		verdicts = append(verdicts, verdict(
			MetricPromptTokensPerTask,
			baseline.PromptTokensPerTask,
			current,
			limit,
			current <= limit,
			"prompt tokens per task %.0f above target ceiling %.0f (-%.0f%% of baseline %.0f)",
			current, limit, targets.PromptTokensReduction*100, baseline.PromptTokensPerTask,
		))
	}

	if targets.CacheHitRatioFloor > 0 {
		current := report.CacheHitRatio()
		verdicts = append(verdicts, verdict(
			MetricCacheHitRatio,
			baseline.CacheHitRatio,
			current,
			targets.CacheHitRatioFloor,
			current >= targets.CacheHitRatioFloor,
			"cache hit ratio %.2f below floor %.2f",
			current, targets.CacheHitRatioFloor,
		))
	}

	if baseline.CoderReadCallsPerTask > 0 && targets.CoderReadReduction > 0 {
		current := report.CoderReadCallsPerTask(tasks)
		limit := baseline.CoderReadCallsPerTask * (1 - targets.CoderReadReduction)
		verdicts = append(verdicts, verdict(
			MetricCoderReadCallsPerTask,
			baseline.CoderReadCallsPerTask,
			current,
			limit,
			current <= limit,
			"coder_read calls per task %.2f above target ceiling %.2f (-%.0f%% of baseline %.2f)",
			current, limit, targets.CoderReadReduction*100, baseline.CoderReadCallsPerTask,
		))
	}

	if baseline.ToolContextBytesPerTurn > 0 && targets.ToolContextBytesReduction > 0 {
		current := report.ToolContextBytesPerTurn()
		limit := baseline.ToolContextBytesPerTurn * (1 - targets.ToolContextBytesReduction)
		verdicts = append(verdicts, verdict(
			MetricToolContextBytesPerTurn,
			baseline.ToolContextBytesPerTurn,
			current,
			limit,
			current <= limit,
			"tool-call context bytes per turn %.0f above target ceiling %.0f (-%.0f%% of baseline %.0f)",
			current, limit, targets.ToolContextBytesReduction*100, baseline.ToolContextBytesPerTurn,
		))
	}

	return verdicts
}

func verdict(metric string, baseline, current, target float64, pass bool, failFormat string, args ...any) Verdict {
	detail := "ok"
	if !pass {
		detail = fmt.Sprintf(failFormat, args...)
	}
	return Verdict{
		Metric:   metric,
		Baseline: baseline,
		Current:  current,
		Target:   target,
		Pass:     pass,
		Detail:   detail,
	}
}

// Failed reports whether any verdict of the report failed, and returns the
// failing verdicts. It is the single predicate a CI gate needs to call.
func Failed(verdicts []Verdict) (bool, []Verdict) {
	var failed []Verdict
	for _, v := range verdicts {
		if !v.Pass {
			failed = append(failed, v)
		}
	}
	return len(failed) > 0, failed
}

// String renders the report as a compact multi-line block for chat logs,
// sandbox matrix output and PR comments.
func (v Verdict) String() string {
	status := "PASS"
	if !v.Pass {
		status = "FAIL"
	}
	return fmt.Sprintf("%-28s %s current=%.4f target=%.4f baseline=%.4f (%s)",
		v.Metric, status, v.Current, v.Target, v.Baseline, v.Detail)
}
