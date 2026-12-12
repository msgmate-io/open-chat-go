package obs

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The budget logic is asserted in CI (ci#1274 test plan) with a synthetic
// fixture, so the evaluator must be pure: no clock, no server.
func TestEvaluateBudgetsPassesWithinBudget(t *testing.T) {
	measured := []RouteLatency{
		{Route: RouteActionTasks, Count: 50, P95Ms: 140},
		{Route: RouteMessagesList, Count: 50, P95Ms: 199},
		{Route: RouteChatStatus, Count: 50, P95Ms: 90},
		{Route: RouteChatStates, Count: 50, P95Ms: 400},
		{Route: RouteStreamingMessage, Count: 50, P95Ms: 120},
	}
	report := EvaluateBudgets(measured, DefaultBudgets())
	if !report.Passed {
		t.Fatalf("expected pass, got breaches %+v missing %+v", report.Breaches, report.Missing)
	}
	if len(report.Breaches) != 0 {
		t.Fatalf("expected no breaches, got %+v", report.Breaches)
	}
}

func TestEvaluateBudgetsFailsOnBreach(t *testing.T) {
	// The deliberate 2x slowdown scenario from the acceptance criteria: a
	// 150 ms action-tasks budget with a 300 ms measurement must fail.
	measured := []RouteLatency{
		{Route: RouteActionTasks, Count: 50, P95Ms: 300},
		{Route: RouteMessagesList, Count: 50, P95Ms: 100},
		{Route: RouteChatStatus, Count: 50, P95Ms: 50},
		{Route: RouteChatStates, Count: 50, P95Ms: 100},
		{Route: RouteStreamingMessage, Count: 50, P95Ms: 100},
	}
	report := EvaluateBudgets(measured, DefaultBudgets())
	if report.Passed {
		t.Fatal("expected a breach report for a 2x action-tasks slowdown")
	}
	if len(report.Breaches) != 1 {
		t.Fatalf("expected exactly one breach, got %+v", report.Breaches)
	}
	breach := report.Breaches[0]
	if breach.Route != RouteActionTasks || breach.Budget != BudgetActionTasksP95Ms || breach.Actual != 300 {
		t.Fatalf("unexpected breach payload: %+v", breach)
	}
	if !strings.Contains(breach.String(), "exceeds budget") {
		t.Fatalf("unexpected breach text: %s", breach.String())
	}
	if !strings.Contains(FormatReport(report), "BREACH") {
		t.Fatalf("markdown report should flag the breach:\n%s", FormatReport(report))
	}
}

func TestEvaluateBudgetsTreatsMissingRouteAndThinSamplesAsFailures(t *testing.T) {
	measured := []RouteLatency{
		{Route: RouteActionTasks, Count: 2, P95Ms: 10},
		{Route: RouteMessagesList, Count: 50, P95Ms: 10},
		{Route: RouteChatStatus, Count: 50, P95Ms: 10},
	}
	report := EvaluateBudgets(measured, DefaultBudgets())
	if report.Passed {
		t.Fatal("missing routes and a thin sample set must fail the evaluation")
	}
	missing := strings.Join(report.Missing, ",")
	if !strings.Contains(missing, RouteChatStates) || !strings.Contains(missing, RouteStreamingMessage) {
		t.Fatalf("expected the two unobserved routes as missing, got %q", missing)
	}
	if len(report.Breaches) != 1 || report.Breaches[0].Route != RouteActionTasks {
		t.Fatalf("expected a thin-sample breach for action-tasks, got %+v", report.Breaches)
	}
}

func TestDecodeSnapshotAcceptsMetricsBodyAndArray(t *testing.T) {
	body := Snapshot{RouteLatency: []RouteLatency{{Route: RouteChatStatus, Count: 3, P95Ms: 12}}}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	decoded, err := DecodeSnapshot(strings.NewReader(string(encoded)))
	if err != nil || len(decoded) != 1 || decoded[0].Route != RouteChatStatus {
		t.Fatalf("metrics body decode failed: %v %+v", err, decoded)
	}

	array := `[{"route":"GET /chats/action-tasks","count":10,"p95_ms":151.5}]`
	decoded, err = DecodeSnapshot(strings.NewReader(array))
	if err != nil || len(decoded) != 1 || decoded[0].P95Ms != 151.5 {
		t.Fatalf("array decode failed: %v %+v", err, decoded)
	}

	if _, err := DecodeSnapshot(strings.NewReader("")); err == nil {
		t.Fatal("empty payload must be an error, not a silent pass")
	}
}

// End-to-end through the recorder: real observations, real percentiles, real
// budget verdict.
func TestRecorderToBudgetVerdict(t *testing.T) {
	r := NewRecorder()
	for _, route := range HotRoutes() {
		for i := 0; i < 40; i++ {
			r.Observe(route, 10*time.Millisecond, http.StatusOK)
		}
	}
	report := EvaluateBudgets(r.Snapshot(), DefaultBudgets())
	if !report.Passed {
		t.Fatalf("healthy traffic should pass, got %+v", report.Breaches)
	}

	// Now replay the regression: a 2x+ slowdown of action-tasks.
	for i := 0; i < 40; i++ {
		r.Observe(RouteActionTasks, 320*time.Millisecond, http.StatusOK)
	}
	report = EvaluateBudgets(r.Snapshot(), DefaultBudgets())
	if report.Passed {
		t.Fatal("a 2x action-tasks slowdown must breach the budget")
	}
}
