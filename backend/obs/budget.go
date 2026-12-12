package obs

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Performance budgets for the hot chat path (msgmate-io/open-chat-go-ci#1274
// item 2). A budget is a p95 ceiling on one route label: the nightly perf
// workflow seeds the fixture (300 chats / 50k messages) and fails when any
// measured route sits above its ceiling.
//
// The numbers are the ones the regressions blew through: the action-tasks poll
// took 4-9 s (budget 150 ms), the un-paginated transcript fetch pulled the whole
// history (budget 200 ms for one page) and the status poll is a single-chat read
// (budget 100 ms).
const (
	BudgetActionTasksP95Ms   = 150.0
	BudgetMessagesListP95Ms  = 200.0
	BudgetChatStatusP95Ms    = 100.0
	BudgetChatStatesP95Ms    = 500.0
	BudgetStreamingP95Ms     = 250.0
	minBudgetSamplesPerRoute = 5
)

// Budget is one asserted p95 ceiling.
type Budget struct {
	Route  string  `json:"route"`
	P95Ms  float64 `json:"p95_ms"`
	Reason string  `json:"reason"`
}

// DefaultBudgets returns the asserted budgets in a stable order.
func DefaultBudgets() []Budget {
	return []Budget{
		{Route: RouteActionTasks, P95Ms: BudgetActionTasksP95Ms, Reason: "4-9 s action-tasks poll regression"},
		{Route: RouteMessagesList, P95Ms: BudgetMessagesListP95Ms, Reason: "un-paginated transcript fetch regression"},
		{Route: RouteChatStatus, P95Ms: BudgetChatStatusP95Ms, Reason: "single-chat status poll"},
		{Route: RouteChatStates, P95Ms: BudgetChatStatesP95Ms, Reason: "batched sidebar state poll (up to 100 chats)"},
		{Route: RouteStreamingMessage, P95Ms: BudgetStreamingP95Ms, Reason: "streaming-message head fetch"},
	}
}

// Breach is one budget violation.
type Breach struct {
	Route   string  `json:"route"`
	Budget  float64 `json:"budget_p95_ms"`
	Actual  float64 `json:"actual_p95_ms"`
	Samples uint64  `json:"samples"`
	Reason  string  `json:"reason"`
}

func (b Breach) String() string {
	return fmt.Sprintf("%s: p95 %.2f ms exceeds budget %.2f ms (%d samples)%s",
		b.Route, b.Actual, b.Budget, b.Samples, suffix(b.Reason))
}

func suffix(reason string) string {
	if strings.TrimSpace(reason) == "" {
		return ""
	}
	return " -- " + reason
}

// Report is the machine-readable verdict the nightly workflow publishes as an
// artifact and fails on.
type Report struct {
	Budgets  []Budget       `json:"budgets"`
	Routes   []RouteLatency `json:"routes"`
	Breaches []Breach       `json:"breaches"`
	Missing  []string       `json:"missing_routes"`
	Passed   bool           `json:"passed"`
}

// EvaluateBudgets compares the measured per-route percentiles against the
// budgets. A route that was never observed is a *missing* entry and therefore a
// breach: silently skipping it would let a renamed or dropped route disable its
// own guard.
func EvaluateBudgets(measured []RouteLatency, budgets []Budget) Report {
	byRoute := make(map[string]RouteLatency, len(measured))
	for _, m := range measured {
		byRoute[m.Route] = m
	}
	report := Report{Budgets: budgets, Routes: measured, Passed: true}
	if len(budgets) == 0 {
		budgets = DefaultBudgets()
		report.Budgets = budgets
	}
	sort.Slice(report.Routes, func(i, j int) bool { return report.Routes[i].Route < report.Routes[j].Route })

	for _, budget := range budgets {
		m, ok := byRoute[budget.Route]
		if !ok || m.Count == 0 {
			report.Missing = append(report.Missing, budget.Route)
			report.Passed = false
			continue
		}
		if m.P95Ms > budget.P95Ms {
			report.Breaches = append(report.Breaches, Breach{
				Route:   budget.Route,
				Budget:  budget.P95Ms,
				Actual:  m.P95Ms,
				Samples: m.Count,
				Reason:  budget.Reason,
			})
			report.Passed = false
			continue
		}
		// A single fast sample trivially satisfies every percentile, so a route
		// under minBudgetSamplesPerRoute is not trusted either.
		if m.Count < minBudgetSamplesPerRoute {
			report.Breaches = append(report.Breaches, Breach{
				Route:   budget.Route,
				Budget:  budget.P95Ms,
				Actual:  m.P95Ms,
				Samples: m.Count,
				Reason:  fmt.Sprintf("too few samples (need >= %d), percentile is not meaningful", minBudgetSamplesPerRoute),
			})
			report.Passed = false
		}
	}
	if len(report.Breaches) == 0 && len(report.Missing) == 0 {
		report.Breaches = nil
	}
	return report
}

// DecodeSnapshot reads the perf run's JSON payload. Both the `/metrics` body
// ({"route_latency":[...]}) and a bare array of samples are accepted, so the
// workflow can feed either the server response or a scraper output.
func DecodeSnapshot(r io.Reader) ([]RouteLatency, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("empty latency payload")
	}
	if strings.HasPrefix(trimmed, "[") {
		var routes []RouteLatency
		if err := json.Unmarshal([]byte(trimmed), &routes); err != nil {
			return nil, fmt.Errorf("decode route array: %w", err)
		}
		return routes, nil
	}
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(trimmed), &snapshot); err != nil {
		return nil, fmt.Errorf("decode metrics snapshot: %w", err)
	}
	return snapshot.RouteLatency, nil
}

// FormatReport renders the human-readable verdict the workflow posts to the
// job summary.
func FormatReport(report Report) string {
	var b strings.Builder
	b.WriteString("| route | p50 | p95 | budget | samples | verdict |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	breached := make(map[string]Breach, len(report.Breaches))
	for _, br := range report.Breaches {
		breached[br.Route] = br
	}
	measured := make(map[string]RouteLatency, len(report.Routes))
	for _, m := range report.Routes {
		measured[m.Route] = m
	}
	for _, budget := range report.Budgets {
		m := measured[budget.Route]
		verdict := "ok"
		if _, bad := breached[budget.Route]; bad {
			verdict = "BREACH"
		}
		if m.Count == 0 {
			verdict = "MISSING"
		}
		fmt.Fprintf(&b, "| %s | %.1f ms | %.1f ms | %.0f ms | %d | %s |\n",
			budget.Route, m.P50Ms, m.P95Ms, budget.P95Ms, m.Count, verdict)
	}
	if report.Passed {
		b.WriteString("\nAll p95 budgets satisfied.\n")
	} else {
		b.WriteString("\nBudget breaches:\n")
		for _, br := range report.Breaches {
			fmt.Fprintf(&b, "- %s\n", br.String())
		}
		for _, route := range report.Missing {
			fmt.Fprintf(&b, "- %s: route was never observed\n", route)
		}
	}
	return b.String()
}
