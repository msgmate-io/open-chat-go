package tokenwaste

import (
	"fmt"
	"sort"
	"strings"
)

// Baseline waste report (ci#1669).
//
// The per-chat tool-call budget (ci#709) caps a turn but says nothing about
// *where* the tokens went. Backend logs on ci.msgmate.io showed coding turns
// burning the full 500-call budget with 20-30 minute durations, repeated reads
// and auto-continue spinning, but there was no aggregation that turned those
// logs into a comparable baseline.
//
// This file owns that aggregation. It is deliberately dependency free (stdlib
// only) and works on plain numbers, so it can be fed from the usage envelope
// (ci#1358), from the sandbox matrix report (ci#1364) or from a live chat
// without importing the runtime.

// Waste patterns reported by the baseline analysis. The values are stable
// identifiers: they are used as config keys and as markdown anchors.
const (
	PatternRepeatedToolCalls = "repeated_tool_calls"
	PatternOversizedResults  = "oversized_tool_results"
	PatternLoopedFailures    = "looped_tool_failures"
	PatternPlanDuplication   = "plan_duplication"
	PatternAutoContinueSpin  = "auto_continue_spin"
	PatternSaturationWait    = "provider_saturation"
	PatternBudgetExhausted   = "tool_call_budget_exhausted"
	PatternLongTurn          = "long_turn"
)

// LongTurnSeconds is the turn duration above which a turn counts as long. The
// observed 20-30 minute coding turns on ci.msgmate.io are far above it.
const LongTurnSeconds = 900

// LoopedFailureThreshold is the number of failed tool calls in one turn above
// which the turn counts as a failed tool loop.
const LoopedFailureThreshold = 5

// Interaction is one coding interaction as seen by the baseline analysis.
//
// Every counter is optional; a zero value simply does not contribute to that
// pattern. Token counts follow the usage envelope (ci#1358).
type Interaction struct {
	BotUUID   string `json:"bot_uuid,omitempty"`
	Lane      string `json:"lane,omitempty"`
	ChatUUID  string `json:"chat_uuid,omitempty"`
	Model     string `json:"model,omitempty"`
	TaskClass string `json:"task_class,omitempty"`

	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	CachedTokens     int `json:"cached_tokens,omitempty"`
	ReasoningTokens  int `json:"reasoning_tokens,omitempty"`

	// ToolCalls counts every executed tool call in the interaction.
	ToolCalls int `json:"tool_calls,omitempty"`
	// ToolCallsFailed counts tool calls that returned an error.
	ToolCallsFailed int `json:"tool_calls_failed,omitempty"`
	// RepeatedToolCalls counts tool calls whose (tool, args) pair had already
	// been issued earlier in the same interaction.
	RepeatedToolCalls int `json:"repeated_tool_calls,omitempty"`
	// ToolResultBytes is the total byte size of the tool results appended to
	// the transcript.
	ToolResultBytes int `json:"tool_result_bytes,omitempty"`
	// OversizedToolResults counts results that exceeded the per-result cap.
	OversizedToolResults int `json:"oversized_tool_results,omitempty"`
	// TruncatedToolResultBytes is the number of bytes the caps removed.
	TruncatedToolResultBytes int `json:"truncated_tool_result_bytes,omitempty"`
	// PlanDuplications counts plan/plan-update messages that repeated a plan
	// already present in the interaction.
	PlanDuplications int `json:"plan_duplications,omitempty"`

	// DurationSeconds is the wall-clock duration of the interaction.
	DurationSeconds float64 `json:"duration_seconds,omitempty"`
	// SaturationWaits counts provider-saturation waits (queued retries).
	SaturationWaits int `json:"saturation_waits,omitempty"`
	// AutoContinues counts auto-continue rounds.
	AutoContinues int `json:"auto_continues,omitempty"`
	// ToolCallBudgetExceeded reports that the interaction hit its tool-call cap.
	ToolCallBudgetExceeded bool `json:"tool_call_budget_exceeded,omitempty"`
}

// TotalTokens is the full token envelope of the interaction.
func (i Interaction) TotalTokens() int {
	return i.PromptTokens + i.CompletionTokens + i.ReasoningTokens
}

// WasteRatio is the share of the token envelope spent on patterns that are pure
// re-work: repeated tool calls, oversized results, looped failures and plan
// duplication. It is a heuristic ratio, not a billing number.
//
// Repeated calls and oversized results are attributed via the transcript byte
// share, because a repeated read re-sends the whole prefix and the result.
func (i Interaction) WasteRatio() float64 {
	total := i.TotalTokens()
	if total <= 0 {
		return 0
	}
	wasted := 0
	if i.ToolCalls > 0 {
		repeated := float64(i.RepeatedToolCalls) / float64(i.ToolCalls)
		looped := float64(i.ToolCallsFailed) / float64(i.ToolCalls)
		share := repeated
		if looped > share {
			share = looped
		}
		if share > 1 {
			share = 1
		}
		wasted += int(float64(total) * share)
	}
	if i.ToolResultBytes > 0 && i.TruncatedToolResultBytes > 0 {
		share := float64(i.TruncatedToolResultBytes) / float64(i.ToolResultBytes)
		if share > 1 {
			share = 1
		}
		wasted += int(float64(total) * share)
	}
	if i.PlanDuplications > 0 && i.AutoContinues > 0 {
		wasted += total / 10
	}
	if wasted > total {
		wasted = total
	}
	return float64(wasted) / float64(total)
}

// Finding is one detected waste pattern with its measured impact.
type Finding struct {
	Pattern string
	Lane    string
	// Interactions counts the interactions that show the pattern.
	Interactions int
	// ToolCalls is the number of tool calls the pattern wasted.
	ToolCalls int
	// Tokens is the estimated wasted token count.
	Tokens int
	// Detail is a short human readable explanation with the measured numbers.
	Detail string
}

// LaneTotals is the per-lane rollup of the analysis.
type LaneTotals struct {
	Lane              string
	Interactions      int
	PromptTokens      int
	CachedTokens      int
	CompletionTokens  int
	ReasoningTokens   int
	ToolCalls         int
	ToolCallsFailed   int
	RepeatedToolCalls int
	ToolResultBytes   int
	TruncatedBytes    int
	AutoContinues     int
	SaturationWaits   int
	PlanDuplications  int
	DurationSeconds   float64
	BudgetExceeded    int
	LongTurns         int
	WasteRatio        float64
	ToolCallCap       int
	CallsPerTurn      float64
	WastedTokens      int
}

// TotalTokens of the lane.
func (l LaneTotals) TotalTokens() int {
	return l.PromptTokens + l.CompletionTokens + l.ReasoningTokens
}

// Report is the baseline waste report over a set of interactions.
type Report struct {
	Interactions     int
	Lanes            []LaneTotals
	Findings         []Finding
	PromptTokens     int
	CachedTokens     int
	CompletionTokens int
	ReasoningTokens  int
	ToolCalls        int
	WastedTokens     int
	WasteRatio       float64
	Alerts           []string
	Limits           Limits
}

// TotalTokens of the whole report.
func (r Report) TotalTokens() int {
	return r.PromptTokens + r.CompletionTokens + r.ReasoningTokens
}

// Lane returns the rollup of one lane.
func (r Report) Lane(name string) (LaneTotals, bool) {
	key := normalizeKey(name)
	for _, lane := range r.Lanes {
		if normalizeKey(lane.Lane) == key {
			return lane, true
		}
	}
	return LaneTotals{}, false
}

// Analyze aggregates the interactions into a baseline report and applies the
// configured alert thresholds.
func Analyze(interactions []Interaction, limits Limits) Report {
	limits = limits.Normalized()
	report := Report{Interactions: len(interactions), Limits: limits}

	type laneAcc struct {
		LaneTotals
		modelSeen map[string]int
	}
	accs := map[string]*laneAcc{}
	var order []string

	// Pattern accumulators, keyed by pattern|lane.
	type patAcc struct {
		interactions int
		toolCalls    int
		tokens       int
		detail       []string
	}
	pats := map[string]*patAcc{}
	var patOrder []string
	addPat := func(pattern, lane string, interactions, toolCalls, tokens int, detail string) {
		key := pattern + "|" + normalizeKey(lane)
		acc, ok := pats[key]
		if !ok {
			acc = &patAcc{}
			pats[key] = acc
			patOrder = append(patOrder, key)
		}
		acc.interactions += interactions
		acc.toolCalls += toolCalls
		acc.tokens += tokens
		if detail != "" {
			acc.detail = append(acc.detail, detail)
		}
	}

	for _, in := range interactions {
		laneName := strings.TrimSpace(in.Lane)
		if laneName == "" {
			laneName = "unlabelled"
		}
		key := normalizeKey(laneName)
		acc, ok := accs[key]
		if !ok {
			acc = &laneAcc{LaneTotals: LaneTotals{Lane: laneName}, modelSeen: map[string]int{}}
			accs[key] = acc
			order = append(order, key)
		}
		model := strings.TrimSpace(in.Model)
		if model != "" {
			acc.modelSeen[model]++
		}

		total := in.TotalTokens()
		wasted := int(in.WasteRatio() * float64(total))

		acc.Interactions++
		acc.PromptTokens += in.PromptTokens
		acc.CachedTokens += in.CachedTokens
		acc.CompletionTokens += in.CompletionTokens
		acc.ReasoningTokens += in.ReasoningTokens
		acc.ToolCalls += in.ToolCalls
		acc.ToolCallsFailed += in.ToolCallsFailed
		acc.RepeatedToolCalls += in.RepeatedToolCalls
		acc.ToolResultBytes += in.ToolResultBytes
		acc.TruncatedBytes += in.TruncatedToolResultBytes
		acc.AutoContinues += in.AutoContinues
		acc.SaturationWaits += in.SaturationWaits
		acc.PlanDuplications += in.PlanDuplications
		acc.DurationSeconds += in.DurationSeconds
		acc.WastedTokens += wasted

		report.PromptTokens += in.PromptTokens
		report.CachedTokens += in.CachedTokens
		report.CompletionTokens += in.CompletionTokens
		report.ReasoningTokens += in.ReasoningTokens
		report.ToolCalls += in.ToolCalls
		report.WastedTokens += wasted

		if in.ToolCallBudgetExceeded {
			acc.BudgetExceeded++
			addPat(PatternBudgetExhausted, laneName, 1, in.ToolCalls, total,
				fmt.Sprintf("%s hit the %d-call cap", in.ChatUUID, limits.ToolCallCapForLane(laneName)))
		}
		if in.DurationSeconds >= LongTurnSeconds {
			acc.LongTurns++
			addPat(PatternLongTurn, laneName, 1, 0, 0,
				fmt.Sprintf("%s ran %.0fs", in.ChatUUID, in.DurationSeconds))
		}
		if in.RepeatedToolCalls > 0 {
			addPat(PatternRepeatedToolCalls, laneName, 1, in.RepeatedToolCalls,
				scaleTokens(total, in.RepeatedToolCalls, maxInt(in.ToolCalls, in.RepeatedToolCalls)),
				fmt.Sprintf("%s repeated %d/%d calls", in.ChatUUID, in.RepeatedToolCalls, in.ToolCalls))
		}
		if in.OversizedToolResults > 0 || in.TruncatedToolResultBytes > 0 {
			addPat(PatternOversizedResults, laneName, 1, 0,
				scaleTokens(total, in.TruncatedToolResultBytes, maxInt(in.ToolResultBytes, in.TruncatedToolResultBytes)),
				fmt.Sprintf("%s had %d oversized results (%d bytes truncated)", in.ChatUUID, in.OversizedToolResults, in.TruncatedToolResultBytes))
		}
		if in.ToolCallsFailed >= LoopedFailureThreshold {
			addPat(PatternLoopedFailures, laneName, 1, in.ToolCallsFailed,
				scaleTokens(total, in.ToolCallsFailed, maxInt(in.ToolCalls, in.ToolCallsFailed)),
				fmt.Sprintf("%s failed %d tool calls", in.ChatUUID, in.ToolCallsFailed))
		}
		if in.PlanDuplications > 0 {
			addPat(PatternPlanDuplication, laneName, 1, 0, total/10,
				fmt.Sprintf("%s re-sent %d plans", in.ChatUUID, in.PlanDuplications))
		}
		if in.AutoContinues > limits.MaxContinuations {
			addPat(PatternAutoContinueSpin, laneName, 1, 0, total/10,
				fmt.Sprintf("%s auto-continued %dx (cap %d)", in.ChatUUID, in.AutoContinues, limits.MaxContinuations))
		}
		if in.SaturationWaits > 0 {
			addPat(PatternSaturationWait, laneName, 1, 0, 0,
				fmt.Sprintf("%s waited on saturation %dx", in.ChatUUID, in.SaturationWaits))
		}
	}

	sort.Strings(order)
	for _, key := range order {
		acc := accs[key]
		acc.ToolCallCap = limits.ToolCallCapForLane(acc.Lane)
		if acc.Interactions > 0 {
			acc.CallsPerTurn = float64(acc.ToolCalls) / float64(acc.Interactions)
		}
		if total := acc.TotalTokens(); total > 0 {
			acc.WasteRatio = float64(acc.WastedTokens) / float64(total)
		}
		report.Lanes = append(report.Lanes, acc.LaneTotals)
	}

	sort.Strings(patOrder)
	for _, key := range patOrder {
		acc := pats[key]
		parts := strings.SplitN(key, "|", 2)
		detail := ""
		if len(acc.detail) > 0 {
			sort.Strings(acc.detail)
			shown := acc.detail
			if len(shown) > 3 {
				shown = shown[:3]
			}
			detail = strings.Join(shown, "; ")
			if len(acc.detail) > len(shown) {
				detail += fmt.Sprintf(" (+%d more)", len(acc.detail)-len(shown))
			}
		}
		report.Findings = append(report.Findings, Finding{
			Pattern:      parts[0],
			Lane:         parts[1],
			Interactions: acc.interactions,
			ToolCalls:    acc.toolCalls,
			Tokens:       acc.tokens,
			Detail:       detail,
		})
	}
	sort.SliceStable(report.Findings, func(a, b int) bool {
		if report.Findings[a].Tokens != report.Findings[b].Tokens {
			return report.Findings[a].Tokens > report.Findings[b].Tokens
		}
		return report.Findings[a].Pattern < report.Findings[b].Pattern
	})

	if total := report.TotalTokens(); total > 0 {
		report.WasteRatio = float64(report.WastedTokens) / float64(total)
	}
	report.Alerts = report.alertLines()
	return report
}

// alertLines renders the budget alerts implied by the configured thresholds.
func (r Report) alertLines() []string {
	var alerts []string
	limits := r.Limits.Normalized()
	if total := r.TotalTokens(); total > limits.AlertTokenBudget {
		alerts = append(alerts, fmt.Sprintf("token budget: %d tokens over the %d-token turn budget",
			total, limits.AlertTokenBudget))
	}
	if r.WasteRatio > limits.AlertWasteRatio {
		alerts = append(alerts, fmt.Sprintf("waste ratio: %.0f%% over the %.0f%% threshold",
			r.WasteRatio*100, limits.AlertWasteRatio*100))
	}
	for _, lane := range r.Lanes {
		if lane.Interactions == 0 {
			continue
		}
		if lane.BudgetExceeded > 0 {
			alerts = append(alerts, fmt.Sprintf("lane %s: %d interaction(s) exhausted the %d-call cap",
				lane.Lane, lane.BudgetExceeded, lane.ToolCallCap))
		}
		if lane.WasteRatio > limits.AlertWasteRatio {
			alerts = append(alerts, fmt.Sprintf("lane %s: waste ratio %.0f%% over the %.0f%% threshold",
				lane.Lane, lane.WasteRatio*100, limits.AlertWasteRatio*100))
		}
	}
	sort.Strings(alerts)
	return alerts
}

// Markdown renders the baseline report as a markdown summary suitable for a
// scheduled post on the tracker ticket.
func (r Report) Markdown(title string) string {
	var b strings.Builder
	if strings.TrimSpace(title) == "" {
		title = "Coder token and tool-call waste baseline"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- interactions: %d\n", r.Interactions)
	fmt.Fprintf(&b, "- tokens: %d prompt / %d cached / %d completion / %d reasoning (%d total)\n",
		r.PromptTokens, r.CachedTokens, r.CompletionTokens, r.ReasoningTokens, r.TotalTokens())
	fmt.Fprintf(&b, "- tool calls: %d\n", r.ToolCalls)
	fmt.Fprintf(&b, "- estimated wasted tokens: %d (%.1f%%)\n", r.WastedTokens, r.WasteRatio*100)
	fmt.Fprintf(&b, "- limits: tool_call_cap=%d tool_result_max_bytes=%d max_continuations=%d alert_token_budget=%d alert_waste_ratio=%.2f\n",
		r.Limits.ToolCallCap, r.Limits.ToolResultMaxBytes, r.Limits.MaxContinuations,
		r.Limits.AlertTokenBudget, r.Limits.AlertWasteRatio)
	b.WriteString("\n")

	b.WriteString("## Per lane\n\n")
	b.WriteString("| lane | turns | tokens | tool calls | calls/turn | cap | waste | budget hits | long turns |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, lane := range r.Lanes {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %.1f | %d | %.0f%% | %d | %d |\n",
			lane.Lane, lane.Interactions, lane.TotalTokens(), lane.ToolCalls,
			lane.CallsPerTurn, lane.ToolCallCap, lane.WasteRatio*100,
			lane.BudgetExceeded, lane.LongTurns)
	}
	b.WriteString("\n")

	b.WriteString("## Waste patterns\n\n")
	if len(r.Findings) == 0 {
		b.WriteString("No waste pattern detected in the analysed interactions.\n\n")
	} else {
		b.WriteString("| pattern | lane | turns | wasted calls | est. wasted tokens | detail |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, f := range r.Findings {
			fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %s |\n",
				f.Pattern, f.Lane, f.Interactions, f.ToolCalls, f.Tokens, f.Detail)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Alerts\n\n")
	if len(r.Alerts) == 0 {
		b.WriteString("No budget alert fired.\n")
	} else {
		for _, a := range r.Alerts {
			fmt.Fprintf(&b, "- %s\n", a)
		}
	}
	return b.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// scaleTokens attributes total tokens to part/whole, clamped to total.
func scaleTokens(total, part, whole int) int {
	if total <= 0 || part <= 0 || whole <= 0 {
		return 0
	}
	if part >= whole {
		return total
	}
	return int(float64(total) * float64(part) / float64(whole))
}
