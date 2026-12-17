package planlane

import (
	"strings"
	"testing"
)

func TestDefaultPlanBudgetIsBoundedAndValid(t *testing.T) {
	b := DefaultPlanBudget()
	if err := b.Validate(); err != nil {
		t.Fatalf("default budget must validate: %v", err)
	}
	// The plan lane is a read/analyse/summarise task: its allowance must stay
	// well below the per-chat implementation budget (500 calls) so a planning
	// turn cannot burn the whole chat.
	if b.ToolCallMaxTotal >= 500 {
		t.Fatalf("plan tool_call_max_total = %d, want < 500", b.ToolCallMaxTotal)
	}
	if b.EscalateAfterCalls >= b.ToolCallMaxTotal {
		t.Fatalf("escalate_after_calls = %d, want < tool_call_max_total %d",
			b.EscalateAfterCalls, b.ToolCallMaxTotal)
	}
	if b.ToolCallMaxFailed >= b.ToolCallMaxTotal {
		t.Fatalf("plan tool_call_max_failed = %d, want < %d", b.ToolCallMaxFailed, b.ToolCallMaxTotal)
	}
	if b.Model != DefaultPlanModel {
		t.Fatalf("plan model = %q, want %q", b.Model, DefaultPlanModel)
	}
}

func TestBudgetNormalizeFillsZeroValues(t *testing.T) {
	got := Budget{}.Normalize()
	want := DefaultPlanBudget()
	if got != want {
		t.Fatalf("Normalize() = %+v, want %+v", got, want)
	}
	// A partial override keeps the explicit fields and defaults the rest.
	part := Budget{ToolCallMaxTotal: 25}.Normalize()
	if part.ToolCallMaxTotal != 25 {
		t.Fatalf("ToolCallMaxTotal = %d, want 25", part.ToolCallMaxTotal)
	}
	if part.ToolCallMaxFailed != DefaultPlanToolCallMaxFailed {
		t.Fatalf("ToolCallMaxFailed = %d, want default", part.ToolCallMaxFailed)
	}
	if part.Model != DefaultPlanModel {
		t.Fatalf("Model = %q, want default", part.Model)
	}
}

func TestBudgetValidateRejectsInconsistentValues(t *testing.T) {
	cases := map[string]Budget{
		"escalate above total": {ToolCallMaxTotal: 10, EscalateAfterCalls: 20},
		"failed above total":   {ToolCallMaxTotal: 10, ToolCallMaxFailed: 20},
	}
	for name, b := range cases {
		if err := b.Validate(); err == nil {
			t.Fatalf("%s: Validate() = nil, want error", name)
		}
	}
}

func TestEvaluate(t *testing.T) {
	budget := Budget{ToolCallMaxTotal: 40, ToolCallMaxFailed: 6, EscalateAfterCalls: 30, DurationBudgetSeconds: 600}

	tests := []struct {
		name       string
		obs        Observation
		wantEsc    bool
		wantReason string
	}{
		{
			name:       "posted plan wins even after a long turn",
			obs:        Observation{ToolCalls: 120, FailedToolCalls: 9, PlanPosted: true},
			wantReason: ReasonPlanPosted,
		},
		{
			name:       "fresh turn keeps going",
			obs:        Observation{ToolCalls: 5, FailedToolCalls: 1},
			wantReason: ReasonWithinBudget,
		},
		{
			name:       "repeated plan-mode rejections escalate early",
			obs:        Observation{ToolCalls: 8, FailedToolCalls: 6},
			wantEsc:    true,
			wantReason: ReasonFailedToolBudgetExhausted,
		},
		{
			name:       "total budget exhausted",
			obs:        Observation{ToolCalls: 40, FailedToolCalls: 2},
			wantEsc:    true,
			wantReason: ReasonToolBudgetExhausted,
		},
		{
			name:       "still no plan at the escalate threshold",
			obs:        Observation{ToolCalls: 30, FailedToolCalls: 1},
			wantEsc:    true,
			wantReason: ReasonEscalateAfterCalls,
		},
		{
			name:       "wall clock budget exhausted",
			obs:        Observation{ToolCalls: 4, DurationSeconds: 600},
			wantEsc:    true,
			wantReason: ReasonDurationExhausted,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(budget, tc.obs)
			if got.Escalate != tc.wantEsc {
				t.Fatalf("Escalate = %v, want %v (reason %q)", got.Escalate, tc.wantEsc, got.Reason)
			}
			if got.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", got.Reason, tc.wantReason)
			}
		})
	}
}

func TestFastLaneSkipPlanByLabel(t *testing.T) {
	settings := DefaultFastLaneSettings()

	skip, reason := settings.SkipPlan(TicketHint{Labels: []string{"bug", "Ready-For-Implement"}})
	if !skip {
		t.Fatalf("ready-for-implement ticket should skip the plan lane")
	}
	if reason != "label:ready-for-implement" {
		t.Fatalf("reason = %q, want label:ready-for-implement", reason)
	}

	skip, reason = settings.SkipPlan(TicketHint{Labels: []string{" Lane:Implement "}})
	if !skip || reason != "label:lane:implement" {
		t.Fatalf("lane:implement ticket should skip planning, got skip=%v reason=%q", skip, reason)
	}

	skip, reason = settings.SkipPlan(TicketHint{Labels: []string{"bug", "feature"}})
	if skip || reason != "" {
		t.Fatalf("plain ticket must be planned, got skip=%v reason=%q", skip, reason)
	}
}

func TestFastLaneSkipPlanByDiffHint(t *testing.T) {
	settings := DefaultFastLaneSettings()

	skip, reason := settings.SkipPlan(TicketHint{DiffHintFiles: 2, DiffHintLines: 40})
	if !skip || reason != "diff-hint" {
		t.Fatalf("small diff hint should skip planning, got skip=%v reason=%q", skip, reason)
	}

	// A hint that promises a large change still needs a plan.
	skip, reason = settings.SkipPlan(TicketHint{DiffHintFiles: 3, DiffHintLines: 120})
	if skip || reason != "" {
		t.Fatalf("large diff hint must be planned, got skip=%v reason=%q", skip, reason)
	}

	// A partial hint (files but no lines) is not a fast-lane signal.
	skip, _ = settings.SkipPlan(TicketHint{DiffHintFiles: 1})
	if skip {
		t.Fatalf("partial diff hint must not skip planning")
	}
}

func TestFastLaneSettingsNormalize(t *testing.T) {
	got := FastLaneSettings{}.Normalize()
	if len(got.DirectImplementLabels) == 0 || got.MaxDiffHintFiles <= 0 || got.MaxDiffHintLines <= 0 {
		t.Fatalf("Normalize() = %+v, want defaults", got)
	}
	// The defaults must not alias the package-level slice.
	got.DirectImplementLabels[0] = "mutated"
	if DefaultDirectImplementLabels[0] == "mutated" {
		t.Fatalf("Normalize() must copy the label slice")
	}
}

func TestMetricsFor(t *testing.T) {
	budget := DefaultPlanBudget()

	skipped := MetricsFor(budget, Observation{}, "label:ready-for-implement")
	if !skipped.PlanSkipped || skipped.PlanSkipReason != "label:ready-for-implement" {
		t.Fatalf("PlanSkipped = %v/%q, want true/label:ready-for-implement", skipped.PlanSkipped, skipped.PlanSkipReason)
	}
	if skipped.Lane != LanePlan || skipped.Model != DefaultPlanModel {
		t.Fatalf("metrics lane/model = %q/%q, want %q/%q", skipped.Lane, skipped.Model, LanePlan, DefaultPlanModel)
	}
	if skipped.Escalated {
		t.Fatalf("empty observation must not escalate")
	}

	stalled := MetricsFor(budget, Observation{ToolCalls: 120, FailedToolCalls: 12, DurationSeconds: 120}, "")
	if !stalled.Escalated || stalled.EscalationReason != ReasonFailedToolBudgetExhausted {
		t.Fatalf("stalled plan metrics = %+v, want escalated/failed budget", stalled)
	}
	if stalled.ToolCalls != 120 || stalled.FailedToolCalls != 12 || stalled.DurationSeconds != 120 {
		t.Fatalf("metrics did not record the observation: %+v", stalled)
	}
}

func TestApplyCeiling(t *testing.T) {
	budget := DefaultPlanBudget()

	// The fleet default of 500 must be clamped down to the plan allowance.
	total, failed := ApplyCeiling(500, 500, budget)
	if total != DefaultPlanToolCallMaxTotal || failed != DefaultPlanToolCallMaxFailed {
		t.Fatalf("ApplyCeiling(500,500) = %d/%d, want %d/%d",
			total, failed, DefaultPlanToolCallMaxTotal, DefaultPlanToolCallMaxFailed)
	}

	// An explicitly smaller chat budget is respected.
	total, failed = ApplyCeiling(10, 2, budget)
	if total != 10 || failed != 2 {
		t.Fatalf("ApplyCeiling(10,2) = %d/%d, want 10/2", total, failed)
	}

	// Unresolved (zero) caps fall back to the plan allowance.
	total, failed = ApplyCeiling(0, 0, budget)
	if total != DefaultPlanToolCallMaxTotal || failed != DefaultPlanToolCallMaxFailed {
		t.Fatalf("ApplyCeiling(0,0) = %d/%d, want the plan allowance", total, failed)
	}
}

func TestPlanPromptGuidanceIsPlanOnly(t *testing.T) {
	// The guidance must state the read-only, single-comment contract in plain
	// words; the test pins the behavioural promises rather than the wording.
	for _, want := range []string{"PLAN lane", "read-only", "mutating", "one comment"} {
		if !strings.Contains(PlanPromptGuidance, want) {
			t.Fatalf("PlanPromptGuidance is missing %q", want)
		}
	}
}

func TestToolBudgetDelta(t *testing.T) {
	lines := ToolBudgetDelta("msgmate-coder-plan-bot", DefaultPlanBudget())
	joined := ""
	for _, l := range lines {
		joined += l + "\n"
	}
	for _, want := range []string{
		"bootstrap.bots[bot.name=msgmate-coder-plan-bot].default_shared_config.tool_call_max_total",
		"bootstrap.bots[bot.name=msgmate-coder-plan-bot].default_shared_config.tool_call_max_failed",
		"bootstrap.bots[bot.name=msgmate-coder-plan-bot].default_shared_config.model",
		DefaultPlanModel,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("delta is missing %q:\n%s", want, joined)
		}
	}
}
