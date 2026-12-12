package obs

import (
	"encoding/json"
	"testing"
	"time"
)

func parseFixtures() []InteractionUsage {
	base := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	return []InteractionUsage{
		{UUID: "a", Tags: []string{"issue:1366", "repo:open-chat-go"}, CreatedAt: base,
			Messages: 4, PromptTokens: 300, CompletionTokens: 100, CachedTokens: 150},
		{UUID: "b", Tags: []string{"ci#1366", "repo:open-chat-go", "pr:12", "merged"}, CreatedAt: base.Add(24 * time.Hour),
			Messages: 2, TotalTokens: 600, PromptTokens: 500, CachedTokens: 250, CostUSD: 0.5},
	}
}

// TestParseReportAcceptsEndpointEnvelope pins the loop-controller contract: the
// admin endpoint wraps the report in window metadata, and a controller must be
// able to feed that body in unchanged (ci#1366).
func TestParseReportAcceptsEndpointEnvelope(t *testing.T) {
	report := BuildTicketReport(parseFixtures(), DefaultBudgetConfig())

	body, err := json.Marshal(struct {
		GeneratedAt string `json:"generated_at"`
		WindowHours int    `json:"window_hours"`
		Report      TicketEfficiencyReport
	}{
		GeneratedAt: "2024-05-02T00:00:00Z",
		WindowHours: 168,
		Report:      report,
	})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}

	parsed, err := ParseReport(body)
	if err != nil {
		t.Fatalf("ParseReport(envelope) error: %v", err)
	}
	if parsed.Totals.Tokens != report.Totals.Tokens || len(parsed.Tickets) != len(report.Tickets) {
		t.Fatalf("parsed envelope = %+v, want tokens %d and %d tickets",
			parsed.Totals, report.Totals.Tokens, len(report.Tickets))
	}
}

// TestParseReportAcceptsBareReport keeps cached artifacts usable without an
// envelope.
func TestParseReportAcceptsBareReport(t *testing.T) {
	report := BuildTicketReport(parseFixtures(), DefaultBudgetConfig())

	body, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}

	parsed, err := ParseReport(body)
	if err != nil {
		t.Fatalf("ParseReport(bare) error: %v", err)
	}
	if parsed.Totals.Tokens != report.Totals.Tokens {
		t.Fatalf("parsed tokens = %d, want %d", parsed.Totals.Tokens, report.Totals.Tokens)
	}
}

// TestParseReportRejectsGarbage keeps the controller from acting on a bad body:
// an unparseable or empty payload must be an error, never an empty report that
// looks like "nothing over budget".
func TestParseReportRejectsGarbage(t *testing.T) {
	for name, body := range map[string][]byte{
		"empty":   []byte("   "),
		"notjson": []byte("<html>502 Bad Gateway</html>"),
		"array":   []byte(`[{"ticket":"1366"}]`),
	} {
		if _, err := ParseReport(body); err == nil {
			t.Fatalf("%s: ParseReport() = nil error, want error", name)
		}
	}
}

// TestBlockedTicketsFeedTheLoopGate is the "report over-budget tickets" half of
// the acceptance: the controller only retries tickets that still have budget,
// and MayDispatch refuses exactly the tickets BlockedTickets reports.
func TestBlockedTicketsFeedTheLoopGate(t *testing.T) {
	budget := DefaultBudgetConfig()
	budget.MaxAttempts = 2
	budget.MaxTokensPerTicket = 1000

	usages := append(parseFixtures(), InteractionUsage{
		UUID: "c", Tags: []string{"issue:1400", "repo:open-chat-go"}, CreatedAt: time.Now(),
		Messages: 9, TotalTokens: 25_000, CostUSD: 3,
	})
	report := BuildTicketReport(usages, budget)

	if len(report.OverBudget) == 0 {
		t.Fatalf("expected at least one over-budget ticket, got none: %+v", report.Tickets)
	}
	blocked := report.BlockedTickets()
	if len(blocked) != len(report.OverBudget) {
		t.Fatalf("BlockedTickets() = %d entries, want %d", len(blocked), len(report.OverBudget))
	}
	for _, eff := range blocked {
		if !eff.OverBudget {
			t.Fatalf("BlockedTickets() returned %q which is not over budget", eff.Ticket)
		}
		if allowed, _ := report.MayDispatch(eff.Ticket, eff.Repo); allowed {
			t.Fatalf("MayDispatch(%q) allowed a blocked ticket", eff.Ticket)
		}
	}
}
