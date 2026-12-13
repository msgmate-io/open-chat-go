package coderperf

import (
	"encoding/json"
	"fmt"
	"os"
)

// Report is the on-disk shape of a coder efficiency measurement. It is what the
// sandbox matrix (ci#1364) writes per coder chat and what the efficiency gate
// (ci#1365) reads back, so the numbers are produced once and gated reproducibly.
//
// Example:
//
//	{
//	  "completed_tasks": 2,
//	  "turns": [
//	    {"prompt_tokens": 3000, "cached_tokens": 2400, "coder_read_calls": 2, "tool_context_bytes": 8000},
//	    {"prompt_tokens": 3000, "cached_tokens": 2400, "coder_read_calls": 1, "tool_context_bytes": 6000}
//	  ],
//	  "baseline": {"prompt_tokens_per_task": 10000, "cache_hit_ratio": 0.02},
//	  "targets": {"prompt_tokens_reduction": 0.40, "cache_hit_ratio_floor": 0.60}
//	}
type Report struct {
	// CompletedTasks is the number of coder tasks the chat finished; per-task
	// metrics are divided by it.
	CompletedTasks int `json:"completed_tasks"`
	// Turns is the per-turn usage of the chat, in order.
	Turns []TurnUsage `json:"turns"`
	// Baseline is the pre-optimisation measurement, usually recorded on the
	// tracker. Missing fields are not compared.
	Baseline Baseline `json:"baseline"`
	// Targets is the required change relative to Baseline.
	Targets Targets `json:"targets"`
}

// JSON tags for the aggregate and per-turn shapes live here so the on-disk
// format is declared in one place instead of being duplicated by every reader.
type turnUsageJSON struct {
	PromptTokens     int `json:"prompt_tokens"`
	CachedTokens     int `json:"cached_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	ReasoningTokens  int `json:"reasoning_tokens"`
	ToolCallTokens   int `json:"tool_call_tokens"`
	CoderReadCalls   int `json:"coder_read_calls"`
	ToolContextBytes int `json:"tool_context_bytes"`
}

type baselineJSON struct {
	PromptTokensPerTask     float64 `json:"prompt_tokens_per_task"`
	CacheHitRatio           float64 `json:"cache_hit_ratio"`
	CoderReadCallsPerTask   float64 `json:"coder_read_calls_per_task"`
	ToolContextBytesPerTurn float64 `json:"tool_context_bytes_per_turn"`
}

type targetsJSON struct {
	PromptTokensReduction     float64 `json:"prompt_tokens_reduction"`
	CacheHitRatioFloor        float64 `json:"cache_hit_ratio_floor"`
	CoderReadReduction        float64 `json:"coder_read_reduction"`
	ToolContextBytesReduction float64 `json:"tool_context_bytes_reduction"`
}

type reportJSON struct {
	CompletedTasks int             `json:"completed_tasks"`
	Turns          []turnUsageJSON `json:"turns"`
	Baseline       baselineJSON    `json:"baseline"`
	Targets        targetsJSON     `json:"targets"`
}

// UnmarshalJSON decodes the snake_case report fields into the Go types.
func (t *TurnUsage) UnmarshalJSON(data []byte) error {
	var raw turnUsageJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*t = TurnUsage{
		PromptTokens:     raw.PromptTokens,
		CachedTokens:     raw.CachedTokens,
		CompletionTokens: raw.CompletionTokens,
		ReasoningTokens:  raw.ReasoningTokens,
		ToolCallTokens:   raw.ToolCallTokens,
		CoderReadCalls:   raw.CoderReadCalls,
		ToolContextBytes: raw.ToolContextBytes,
	}
	return nil
}

// MarshalJSON encodes a turn with the same snake_case field names.
func (t TurnUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(turnUsageJSON{
		PromptTokens:     t.PromptTokens,
		CachedTokens:     t.CachedTokens,
		CompletionTokens: t.CompletionTokens,
		ReasoningTokens:  t.ReasoningTokens,
		ToolCallTokens:   t.ToolCallTokens,
		CoderReadCalls:   t.CoderReadCalls,
		ToolContextBytes: t.ToolContextBytes,
	})
}

// UnmarshalJSON decodes the snake_case baseline fields.
func (b *Baseline) UnmarshalJSON(data []byte) error {
	var raw baselineJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*b = Baseline{
		PromptTokensPerTask:     raw.PromptTokensPerTask,
		CacheHitRatio:           raw.CacheHitRatio,
		CoderReadCallsPerTask:   raw.CoderReadCallsPerTask,
		ToolContextBytesPerTurn: raw.ToolContextBytesPerTurn,
	}
	return nil
}

// MarshalJSON encodes the baseline with the same snake_case field names.
func (b Baseline) MarshalJSON() ([]byte, error) {
	return json.Marshal(baselineJSON{
		PromptTokensPerTask:     b.PromptTokensPerTask,
		CacheHitRatio:           b.CacheHitRatio,
		CoderReadCallsPerTask:   b.CoderReadCallsPerTask,
		ToolContextBytesPerTurn: b.ToolContextBytesPerTurn,
	})
}

// UnmarshalJSON decodes the snake_case target fields.
func (t *Targets) UnmarshalJSON(data []byte) error {
	var raw targetsJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*t = Targets{
		PromptTokensReduction:     raw.PromptTokensReduction,
		CacheHitRatioFloor:        raw.CacheHitRatioFloor,
		CoderReadReduction:        raw.CoderReadReduction,
		ToolContextBytesReduction: raw.ToolContextBytesReduction,
	}
	return nil
}

// MarshalJSON encodes the targets with the same snake_case field names.
func (t Targets) MarshalJSON() ([]byte, error) {
	return json.Marshal(targetsJSON{
		PromptTokensReduction:     t.PromptTokensReduction,
		CacheHitRatioFloor:        t.CacheHitRatioFloor,
		CoderReadReduction:        t.CoderReadReduction,
		ToolContextBytesReduction: t.ToolContextBytesReduction,
	})
}

func (r *Report) marshalJSON() reportJSON {
	turns := make([]turnUsageJSON, 0, len(r.Turns))
	for _, turn := range r.Turns {
		turns = append(turns, turnUsageJSON{
			PromptTokens:     turn.PromptTokens,
			CachedTokens:     turn.CachedTokens,
			CompletionTokens: turn.CompletionTokens,
			ReasoningTokens:  turn.ReasoningTokens,
			ToolCallTokens:   turn.ToolCallTokens,
			CoderReadCalls:   turn.CoderReadCalls,
			ToolContextBytes: turn.ToolContextBytes,
		})
	}
	return reportJSON{
		CompletedTasks: r.CompletedTasks,
		Turns:          turns,
		Baseline: baselineJSON{
			PromptTokensPerTask:     r.Baseline.PromptTokensPerTask,
			CacheHitRatio:           r.Baseline.CacheHitRatio,
			CoderReadCallsPerTask:   r.Baseline.CoderReadCallsPerTask,
			ToolContextBytesPerTurn: r.Baseline.ToolContextBytesPerTurn,
		},
		Targets: targetsJSON{
			PromptTokensReduction:     r.Targets.PromptTokensReduction,
			CacheHitRatioFloor:        r.Targets.CacheHitRatioFloor,
			CoderReadReduction:        r.Targets.CoderReadReduction,
			ToolContextBytesReduction: r.Targets.ToolContextBytesReduction,
		},
	}
}

// MarshalJSON encodes the report with the snake_case field names.
func (r Report) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.marshalJSON())
}

// Chat aggregates the turns of the report into a ChatReport.
func (r Report) Chat() ChatReport {
	return NewChatReport(r.Turns)
}

// Evaluate compares the report against its own baseline and targets, using its
// own completed task count.
func (r Report) Evaluate() []Verdict {
	return Evaluate(r.Baseline, r.Targets, r.Chat(), r.CompletedTasks)
}

// LoadReport reads a report from a JSON file.
func LoadReport(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, fmt.Errorf("read efficiency report %q: %w", path, err)
	}
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		return Report{}, fmt.Errorf("parse efficiency report %q: %w", path, err)
	}
	return report, nil
}
