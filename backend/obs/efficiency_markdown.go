package obs

import (
	"fmt"
	"strings"
)

// MayDispatch is the loop-controller gate of the ticket budget (ci#1366). A
// controller asks it before it dispatches another attempt and stops the ticket
// (reporting the reason) instead of retrying it forever.
func (r TicketEfficiencyReport) MayDispatch(ticket, repo string) (bool, string) {
	for _, eff := range r.Tickets {
		if eff.Ticket != ticket {
			continue
		}
		if repo != "" && eff.Repo != "" && eff.Repo != repo {
			continue
		}
		if eff.OverBudget {
			return false, eff.BudgetReason
		}
		return true, ""
	}
	return true, ""
}

// Markdown renders the dev-loop efficiency report as the compact comment the
// scheduled dev-loop workflow posts: tokens per merged PR, tokens per ticket
// attempt, the top spenders, the cache-hit ratio trend and the tickets that
// exceeded their budget. It carries aggregates only, never message content.
func (r TicketEfficiencyReport) Markdown() string {
	var b strings.Builder
	b.WriteString("### Dev-loop token efficiency\n\n")
	fmt.Fprintf(&b, "- tokens per merged PR: **%s**\n", formatTokens(r.Totals.TokensPerMergedPR))
	fmt.Fprintf(&b, "- tokens per ticket attempt: **%s**\n", formatTokens(r.Totals.TokensPerAttempt))
	fmt.Fprintf(&b, "- tickets: %d, interactions: %d, merged PRs: %d\n",
		r.Totals.Tickets, r.Totals.Interactions, r.Totals.MergedPRs)
	fmt.Fprintf(&b, "- total spend: %s tokens, $%.2f, cache-hit ratio %.1f%%\n",
		formatTokens(float64(r.Totals.Tokens)), r.Totals.CostUSD, r.Totals.CacheHitRatio*100)

	if len(r.OverBudget) > 0 {
		b.WriteString("\n#### Over budget (do not retry silently)\n\n")
		for _, eff := range r.OverBudget {
			fmt.Fprintf(&b, "- `%s`: %s\n", ticketLabel(eff), eff.BudgetReason)
		}
	} else {
		b.WriteString("\nNo ticket exceeded its token budget.\n")
	}

	if len(r.TopSpenders) > 0 {
		b.WriteString("\n#### Top spenders\n\n")
		for _, spender := range r.TopSpenders {
			fmt.Fprintf(&b, "- `%s`: %s tokens over %d attempts ($%.2f)\n",
				ticketLabel(TicketEfficiency{Ticket: spender.Ticket, Repo: spender.Repo}),
				formatTokens(float64(spender.Tokens)), spender.Attempts, spender.CostUSD)
		}
	}

	b.WriteString("\n#### Cache-hit ratio trend\n\n")
	if len(r.CacheHitTrend) == 0 {
		b.WriteString("_no timestamped interactions in the window yet._\n")
	}
	for _, point := range r.CacheHitTrend {
		fmt.Fprintf(&b, "- %s: %.1f%% (%s cached of %s prompt tokens)\n",
			point.Day, point.CacheHitRatio*100,
			formatTokens(float64(point.CachedTokens)), formatTokens(float64(point.PromptTokens)))
	}

	if r.UnattributedInteractions > 0 {
		fmt.Fprintf(&b, "\n_%d interactions carried no `issue:`/`repo:` tag and are unattributed._\n",
			r.UnattributedInteractions)
	}
	return b.String()
}

func ticketLabel(eff TicketEfficiency) string {
	if eff.Repo == "" {
		return eff.Ticket
	}
	return eff.Ticket + " @ " + eff.Repo
}

func formatTokens(value float64) string {
	switch {
	case value >= 1_000_000:
		return fmt.Sprintf("%.2fM", value/1_000_000)
	case value >= 1_000:
		return fmt.Sprintf("%.1fk", value/1_000)
	default:
		return fmt.Sprintf("%.0f", value)
	}
}
