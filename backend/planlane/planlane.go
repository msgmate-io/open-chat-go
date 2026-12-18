// Package planlane codifies the plan-lane contract of the CI development loop
// (ci#1665).
//
// The development loop dispatches coder bots in lanes: a planning lane that
// turns a ticket into an implementation plan and an implementation lane that
// writes the code. Historically every unowned actionable ticket went through the
// plan lane first, which doubled workspace setup and tool context for tickets
// that were already well scoped, and planning interactions occasionally burned
// hundreds of tool calls (some hit the per-chat cap of 500) without ever posting
// a plan.
//
// The rules that caused that are collected here as plain, dependency free data
// and decisions so the dispatcher, the coder runtime and the reporting can share
// one definition:
//
//   - Budget: bounded execution allowance for a planning interaction
//     (tool_call_max_total / tool_call_max_failed), plus the escalation
//     threshold that ends a stalling plan instead of re-dispatching it forever.
//   - PlanPromptGuidance: plan-only, read-only prompt guidance.
//   - FastLaneSettings: which tickets skip the plan lane entirely.
//   - Evaluate: the escalation decision for an observed plan interaction.
//   - Metrics: the plan-lane duration/tool-call record used by reporting.
//
// Everything here works on plain numbers and label sets, so it can be unit
// tested, driven from a dispatcher, or reconstructed from an interaction record
// without importing the runtime.
package planlane

import (
	"fmt"
	"sort"
	"strings"
)

// Lane names as they appear in the development loop ledger and in reporting.
const (
	LanePlan      = "plan"
	LaneImplement = "implement"
)

// Defaults for the plan lane. A plan is a bounded read/analyse/summarise task,
// so its allowance is a fraction of the implementation lane's (which is allowed
// to run the full per-chat budget of 500 calls).
//
// The numbers below mirror the committed deployment delta
// (config-deltas/plan-bot-fast-model.yaml in msgmate-io/open-chat-go-ci). They
// are enforced here as a *ceiling* because toolbudget resolves the per-chat caps
// as a maximum over all config sources including the compiled-in default, so a
// config-only reduction never binds on its own.
const (
	// DefaultPlanToolCallMaxTotal bounds the total tool calls of one planning
	// interaction.
	DefaultPlanToolCallMaxTotal = 100
	// DefaultPlanToolCallMaxFailed bounds failed tool calls in a planning
	// interaction. A plan turn that keeps hitting rejected calls (for example
	// mutating commands rejected by plan mode) is wasting the budget.
	DefaultPlanToolCallMaxFailed = 10
	// DefaultPlanEscalateAfterCalls is the tool-call threshold after which a
	// plan interaction that still has not produced a plan is escalated instead
	// of being dispatched again.
	DefaultPlanEscalateAfterCalls = 60
	// DefaultPlanDurationBudgetSeconds bounds wall-clock time of a plan turn.
	DefaultPlanDurationBudgetSeconds = 900
)

// DefaultPlanModel is the fast planning model the plan lane routes to on
// ci.msgmate.io. Kept in sync with the deployment config delta documented in
// DEVELOPMENT.md ("Plan lane model routing", ci#1666).
const DefaultPlanModel = "deepseek/deepseek-v4-flash-0731"

// DefaultDirectImplementLabels lists the labels that make a ticket skip the plan
// lane: the ticket is already scoped or explicitly marked as directly
// implementable. It mirrors direct_implement_labels of the code-factory
// integration settings and of the CI planner.
var DefaultDirectImplementLabels = []string{
	"direct-implement",
	"ready-for-implement",
	"ready-for-agent",
	"lane:implement",
	"plan-skip",
}

// Escalation reasons returned by Evaluate. They are stable strings so they can
// be used as log fields and metric labels.
const (
	// ReasonPlanPosted means the interaction produced a plan: nothing to do.
	ReasonPlanPosted = "plan_posted"
	// ReasonWithinBudget means the plan is still missing but the interaction is
	// still inside its allowance: keep going.
	ReasonWithinBudget = "within_budget"
	// ReasonToolBudgetExhausted means the total tool-call allowance was spent
	// without a plan.
	ReasonToolBudgetExhausted = "tool_budget_exhausted"
	// ReasonFailedToolBudgetExhausted means too many tool calls failed without a
	// plan (the plan-mode 400 loop).
	ReasonFailedToolBudgetExhausted = "failed_tool_budget_exhausted"
	// ReasonEscalateAfterCalls means the plan is still missing after the
	// escalation threshold: hand the ticket to the implement lane.
	ReasonEscalateAfterCalls = "escalate_after_calls"
	// ReasonDurationExhausted means the plan turn exceeded its wall-clock budget.
	ReasonDurationExhausted = "duration_exhausted"
)

// Budget is the bounded execution allowance of one planning interaction.
//
// Zero values fall back to the package defaults via Normalize, so a partially
// configured deployment cannot accidentally mean "unlimited".
type Budget struct {
	// ToolCallMaxTotal maps to tool_call_max_total.
	ToolCallMaxTotal int `json:"tool_call_max_total,omitempty"`
	// ToolCallMaxFailed maps to tool_call_max_failed.
	ToolCallMaxFailed int `json:"tool_call_max_failed,omitempty"`
	// EscalateAfterCalls is the "plan still missing" threshold.
	EscalateAfterCalls int `json:"escalate_after_calls,omitempty"`
	// DurationBudgetSeconds bounds wall-clock time of the interaction.
	DurationBudgetSeconds int `json:"duration_budget_seconds,omitempty"`
	// Model is the planning model the lane is routed to.
	Model string `json:"model,omitempty"`
}

// DefaultPlanBudget returns the plan-lane budget shipped as the default.
func DefaultPlanBudget() Budget {
	return Budget{
		ToolCallMaxTotal:      DefaultPlanToolCallMaxTotal,
		ToolCallMaxFailed:     DefaultPlanToolCallMaxFailed,
		EscalateAfterCalls:    DefaultPlanEscalateAfterCalls,
		DurationBudgetSeconds: DefaultPlanDurationBudgetSeconds,
		Model:                 DefaultPlanModel,
	}
}

// Normalize replaces zero or negative fields with the defaults, so callers can
// treat any Budget value as complete.
func (b Budget) Normalize() Budget {
	def := DefaultPlanBudget()
	if b.ToolCallMaxTotal <= 0 {
		b.ToolCallMaxTotal = def.ToolCallMaxTotal
	}
	if b.ToolCallMaxFailed <= 0 {
		b.ToolCallMaxFailed = def.ToolCallMaxFailed
	}
	if b.EscalateAfterCalls <= 0 {
		b.EscalateAfterCalls = def.EscalateAfterCalls
	}
	if b.DurationBudgetSeconds <= 0 {
		b.DurationBudgetSeconds = def.DurationBudgetSeconds
	}
	if strings.TrimSpace(b.Model) == "" {
		b.Model = def.Model
	}
	return b
}

// Validate reports whether the budget is internally consistent. It is meant for
// config application time, not for the hot path.
func (b Budget) Validate() error {
	n := b.Normalize()
	if n.EscalateAfterCalls > n.ToolCallMaxTotal {
		return fmt.Errorf(
			"planlane: escalate_after_calls (%d) must not exceed tool_call_max_total (%d)",
			n.EscalateAfterCalls, n.ToolCallMaxTotal,
		)
	}
	if n.ToolCallMaxFailed > n.ToolCallMaxTotal {
		return fmt.Errorf(
			"planlane: tool_call_max_failed (%d) must not exceed tool_call_max_total (%d)",
			n.ToolCallMaxFailed, n.ToolCallMaxTotal,
		)
	}
	return nil
}

// ApplyCeiling clamps an already resolved per-chat tool-call budget to the plan
// lane allowance and returns the effective (total, failed) caps.
//
// This is required because toolbudget.ResolveToolCallBudget resolves the caps as
// the *maximum* over the chat snapshot, the chat config, the bot config and the
// compiled-in default (a fleet-wide floor of 500). A plan bot that merely
// declares a smaller tool_call_max_total therefore keeps the 500-call cap: the
// plan lane has to clamp the resolved budget explicitly, and it must do so as a
// ceiling and not as another max() participant.
func ApplyCeiling(maxTotal, maxFailed int, b Budget) (int, int) {
	n := b.Normalize()
	if maxTotal <= 0 || maxTotal > n.ToolCallMaxTotal {
		maxTotal = n.ToolCallMaxTotal
	}
	if maxFailed <= 0 || maxFailed > n.ToolCallMaxFailed {
		maxFailed = n.ToolCallMaxFailed
	}
	return maxTotal, maxFailed
}

// Observation is what the loop knows about a plan interaction when it decides
// whether to escalate.
type Observation struct {
	// ToolCalls is the number of tool calls the interaction performed.
	ToolCalls int `json:"tool_calls,omitempty"`
	// FailedToolCalls is the number of rejected/failed tool calls.
	FailedToolCalls int `json:"failed_tool_calls,omitempty"`
	// DurationSeconds is the wall-clock duration of the interaction.
	DurationSeconds int `json:"duration_seconds,omitempty"`
	// PlanPosted reports whether the interaction posted its plan comment.
	PlanPosted bool `json:"plan_posted,omitempty"`
}

// Decision is the escalation verdict for one plan interaction.
type Decision struct {
	// Escalate reports whether the ticket must be handed to the implement lane
	// (or flagged for a human) instead of being planned again.
	Escalate bool `json:"escalate,omitempty"`
	// Reason is one of the Reason* constants.
	Reason string `json:"reason"`
}

// Evaluate decides whether a plan interaction that has not produced a plan yet
// should be escalated. A posted plan always wins, so a productive turn is never
// penalised for being long.
func Evaluate(budget Budget, obs Observation) Decision {
	b := budget.Normalize()

	if obs.PlanPosted {
		return Decision{Reason: ReasonPlanPosted}
	}
	if obs.FailedToolCalls >= b.ToolCallMaxFailed {
		return Decision{Escalate: true, Reason: ReasonFailedToolBudgetExhausted}
	}
	if obs.ToolCalls >= b.ToolCallMaxTotal {
		return Decision{Escalate: true, Reason: ReasonToolBudgetExhausted}
	}
	if obs.ToolCalls >= b.EscalateAfterCalls {
		return Decision{Escalate: true, Reason: ReasonEscalateAfterCalls}
	}
	if obs.DurationSeconds >= b.DurationBudgetSeconds {
		return Decision{Escalate: true, Reason: ReasonDurationExhausted}
	}
	return Decision{Reason: ReasonWithinBudget}
}

// FastLaneSettings configures the fast lane: tickets that skip planning because
// they are already scoped (explicit label) or because the intended change is
// clearly small (diff hint).
type FastLaneSettings struct {
	// DirectImplementLabels makes a ticket skip the plan lane.
	DirectImplementLabels []string `json:"direct_implement_labels,omitempty"`
	// MaxDiffHintFiles is the largest touched-file count still considered a
	// straightforward change.
	MaxDiffHintFiles int `json:"max_diff_hint_files,omitempty"`
	// MaxDiffHintLines is the largest touched-line count still considered a
	// straightforward change.
	MaxDiffHintLines int `json:"max_diff_hint_lines,omitempty"`
}

// Default fast-lane thresholds. A hint of "two files, twenty lines" is a change
// a planning turn cannot improve on, so the implementer is dispatched directly.
const (
	DefaultMaxDiffHintFiles = 2
	DefaultMaxDiffHintLines = 40
)

// DefaultFastLaneSettings returns the shipped fast-lane configuration.
func DefaultFastLaneSettings() FastLaneSettings {
	return FastLaneSettings{
		DirectImplementLabels: append([]string(nil), DefaultDirectImplementLabels...),
		MaxDiffHintFiles:      DefaultMaxDiffHintFiles,
		MaxDiffHintLines:      DefaultMaxDiffHintLines,
	}
}

// Normalize replaces unset fields with the defaults.
func (s FastLaneSettings) Normalize() FastLaneSettings {
	def := DefaultFastLaneSettings()
	if len(s.DirectImplementLabels) == 0 {
		s.DirectImplementLabels = def.DirectImplementLabels
	}
	if s.MaxDiffHintFiles <= 0 {
		s.MaxDiffHintFiles = def.MaxDiffHintFiles
	}
	if s.MaxDiffHintLines <= 0 {
		s.MaxDiffHintLines = def.MaxDiffHintLines
	}
	return s
}

// TicketHint is the part of a ticket the fast-lane decision needs.
type TicketHint struct {
	// Labels are the ticket's label names.
	Labels []string `json:"labels,omitempty"`
	// DiffHintFiles is the touched-file count promised by the ticket, 0 if the
	// ticket carries no diff hint.
	DiffHintFiles int `json:"diff_hint_files,omitempty"`
	// DiffHintLines is the touched-line count promised by the ticket, 0 if the
	// ticket carries no diff hint.
	DiffHintLines int `json:"diff_hint_lines,omitempty"`
}

// SkipPlan reports whether the ticket bypasses the plan lane, together with the
// reason ("label:<name>", "diff-hint" or "" when planning is required).
func (s FastLaneSettings) SkipPlan(h TicketHint) (bool, string) {
	n := s.Normalize()
	for _, label := range sortedLower(n.DirectImplementLabels) {
		for _, have := range h.Labels {
			if strings.EqualFold(strings.TrimSpace(have), label) {
				return true, "label:" + label
			}
		}
	}
	if h.DiffHintFiles > 0 && h.DiffHintLines > 0 &&
		h.DiffHintFiles <= n.MaxDiffHintFiles && h.DiffHintLines <= n.MaxDiffHintLines {
		return true, "diff-hint"
	}
	return false, ""
}

// sortedLower normalises labels once so matching is deterministic and
// case/whitespace insensitive.
func sortedLower(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, l := range labels {
		l = strings.ToLower(strings.TrimSpace(l))
		if l != "" {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}

// Metrics is the plan-lane record reported per ticket (ci#1665 acceptance:
// "metrics show plan-lane tool calls and duration drop"). It is deliberately
// plain data so the reporting layer can aggregate it and compare it against the
// implementation lane.
type Metrics struct {
	// Lane is LanePlan or LaneImplement.
	Lane string `json:"lane"`
	// Model is the model the lane was routed to.
	Model string `json:"model,omitempty"`
	// ToolCalls is the tool calls spent in the lane.
	ToolCalls int `json:"tool_calls,omitempty"`
	// FailedToolCalls is the rejected/failed tool calls in the lane.
	FailedToolCalls int `json:"failed_tool_calls,omitempty"`
	// DurationSeconds is the wall-clock duration of the lane interaction.
	DurationSeconds int `json:"duration_seconds,omitempty"`
	// PlanSkipped reports that the fast lane bypassed planning.
	PlanSkipped bool `json:"plan_skipped,omitempty"`
	// PlanSkipReason is the SkipPlan reason when PlanSkipped is true.
	PlanSkipReason string `json:"plan_skip_reason,omitempty"`
	// Escalated reports that the plan lane handed the ticket to implementation.
	Escalated bool `json:"escalated,omitempty"`
	// EscalationReason is the Evaluate reason when Escalated is true.
	EscalationReason string `json:"escalation_reason,omitempty"`
}

// MetricsFor builds the plan-lane metrics record from a budget, the observation
// and the (optional) fast-lane decision.
func MetricsFor(budget Budget, obs Observation, skipReason string) Metrics {
	b := budget.Normalize()
	m := Metrics{
		Lane:            LanePlan,
		Model:           b.Model,
		ToolCalls:       obs.ToolCalls,
		FailedToolCalls: obs.FailedToolCalls,
		DurationSeconds: obs.DurationSeconds,
	}
	if skipReason != "" {
		m.PlanSkipped = true
		m.PlanSkipReason = skipReason
	}
	if d := Evaluate(b, obs); d.Escalate {
		m.Escalated = true
		m.EscalationReason = d.Reason
	}
	return m
}

// PlanPromptGuidance is the plan-only prompt guidance appended to the plan bot's
// instructions. It keeps the planning turn read-only, single-shot and cheap: no
// mutating commands (which plan mode rejects anyway, each rejection burning a
// tool call and a failed-call allowance), no implementation, one plan comment.
const PlanPromptGuidance = `You are running in the PLAN lane. Your only deliverable is one implementation plan comment.

Rules:
- Explore read-only: read the ticket, the relevant files and DEVELOPMENT.md. Do not edit files, do not run mutating shell commands, do not create branches, commits or PRs. In this lane such calls are rejected ("This chat is in plan mode") and only consume your tool budget.
- Batch your reads and stop exploring as soon as you can name the files to change, the approach and the test to run. Do not exhaustively survey the repository.
- Post exactly one comment on the ticket containing: what changes, which files, the test/verification command, and the risks. Then stop; do not start implementing and do not re-plan.
- If the ticket is already small enough to implement directly, say so in one line and stop: the loop will dispatch the implement lane.`

// ToolBudgetDelta renders the config-delta snippet that applies the plan-lane
// budget to a bot's default shared config. It is documentation-as-code: the
// development loop commits it to msgmate-io/open-chat-go-ci and the deploy
// workflow merges it onto the live config (see DEVELOPMENT.md).
func ToolBudgetDelta(botName string, b Budget) []string {
	n := b.Normalize()
	base := fmt.Sprintf("bootstrap.bots[bot.name=%s].default_shared_config.", botName)
	return []string{
		fmt.Sprintf("%stool_call_max_total\n  value: %d", base, n.ToolCallMaxTotal),
		fmt.Sprintf("%stool_call_max_failed\n  value: %d", base, n.ToolCallMaxFailed),
		fmt.Sprintf("%smodel\n  value: %s", base, n.Model),
	}
}
