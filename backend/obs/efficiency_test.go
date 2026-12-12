package obs

import (
	"strings"
	"testing"
	"time"
)

func TestTicketOfNormalisesReferences(t *testing.T) {
	cases := map[string]string{
		"issue:1366": "1366",
		"ci#1366":    "1366",
		"CI#1366 ":   "1366",
		"#1366":      "1366",
	}
	for tag, want := range cases {
		ticket, _ := TicketOf([]string{tag, "repo:open-chat-go"})
		if ticket != want {
			t.Fatalf("TicketOf(%q) = %q, want %q", tag, ticket, want)
		}
	}
	if ticket, repo := TicketOf([]string{"repo:open-chat-go"}); ticket != "" || repo != "open-chat-go" {
		t.Fatalf("unattributed interaction mis-attributed: ticket=%q repo=%q", ticket, repo)
	}
}

func TestBuildTicketReportAggregatesPerTicketAndMerge(t *testing.T) {
	base := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	usages := []InteractionUsage{
		{UUID: "a", Tags: []string{"issue:1366", "repo:open-chat-go"}, CreatedAt: base,
			Messages: 4, PromptTokens: 300, CompletionTokens: 100, CachedTokens: 150},
		{UUID: "b", Tags: []string{"ci#1366", "repo:open-chat-go", "pr:12", "merged"}, CreatedAt: base.Add(24 * time.Hour),
			Messages: 2, TotalTokens: 600, PromptTokens: 500, CachedTokens: 250, CostUSD: 0.5},
		{UUID: "c", Tags: []string{"repo:open-chat-go"}, CreatedAt: base, Messages: 1, TotalTokens: 50},
	}
	report := BuildTicketReport(usages, BudgetConfig{})

	if report.UnattributedInteractions != 1 {
		t.Fatalf("unattributed = %d, want 1", report.UnattributedInteractions)
	}
	if len(report.Tickets) != 1 {
		t.Fatalf("tickets = %d, want 1 (%+v)", len(report.Tickets), report.Tickets)
	}
	eff := report.Tickets[0]
	if eff.Ticket != "1366" || eff.Repo != "open-chat-go" {
		t.Fatalf("ticket = %q/%q", eff.Ticket, eff.Repo)
	}
	if eff.Attempts != 2 || eff.MergedPRs != 1 {
		t.Fatalf("attempts/merges = %d/%d, want 2/1", eff.Attempts, eff.MergedPRs)
	}
	if eff.Tokens != 1000 {
		t.Fatalf("tokens = %d, want 1000", eff.Tokens)
	}
	if eff.TokensPerAttempt != 500 || eff.TokensPerMerge != 1000 {
		t.Fatalf("per-attempt/per-merge = %v/%v", eff.TokensPerAttempt, eff.TokensPerMerge)
	}
	if len(report.CacheHitTrend) != 2 || report.CacheHitTrend[0].Day != "2024-05-01" {
		t.Fatalf("trend = %+v", report.CacheHitTrend)
	}
	if len(report.TopSpenders) != 1 || report.TopSpenders[0].Ticket != "1366" {
		t.Fatalf("top spenders = %+v", report.TopSpenders)
	}
}

func TestReportFlagsOverBudgetTicketsAndGatesDispatch(t *testing.T) {
	cfg := BudgetConfig{MaxTokensPerTicket: 1000, MaxTokensPerAttempt: 10000, MaxAttempts: 5}
	usages := []InteractionUsage{
		{Tags: []string{"issue:7"}, TotalTokens: 900},
		{Tags: []string{"issue:7"}, TotalTokens: 900},
		{Tags: []string{"issue:9"}, TotalTokens: 100},
	}
	report := BuildTicketReport(usages, cfg)
	if len(report.OverBudget) != 1 || report.OverBudget[0].Ticket != "7" {
		t.Fatalf("over budget = %+v", report.OverBudget)
	}
	if allowed, reason := report.MayDispatch("7", ""); allowed || reason == "" {
		t.Fatalf("ticket 7 should be gated, got allowed=%v reason=%q", allowed, reason)
	}
	if allowed, _ := report.MayDispatch("9", ""); !allowed {
		t.Fatal("ticket 9 is inside budget and must dispatch")
	}
	if allowed, _ := report.MayDispatch("1234", ""); !allowed {
		t.Fatal("an unseen ticket must dispatch")
	}
	markdown := report.Markdown()
	for _, want := range []string{"tokens per merged PR", "tokens per ticket attempt", "Over budget", "Top spenders", "Cache-hit ratio trend"} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, markdown)
		}
	}
}

func TestNormaliseBudgetConfigNeverDisablesReporting(t *testing.T) {
	cfg := BudgetConfig{}.Normalised()
	defaults := DefaultBudgetConfig()
	if cfg != defaults {
		t.Fatalf("normalised = %+v, want %+v", cfg, defaults)
	}
}
