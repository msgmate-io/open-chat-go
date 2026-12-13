package obs

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Token and cost budget per interaction and per ticket
// (msgmate-io/open-chat-go-ci#1366, part of the token-efficiency initiative
// ci#1357).
//
// Every dispatched agent interaction is tagged with the unit of work it serves
// (`issue:<n>` / `repo:<r>`), and the provider-reported usage is already
// persisted on each message (`meta_data.token_usage`). This file turns those
// tags plus that usage into the dev-loop efficiency signal: tokens and cost per
// interaction, per ticket attempt and per merged PR, the top spenders, the
// cache-hit ratio trend, and the tickets that blew their budget.
//
// The aggregation is pure (no database, no clock) so the whole report is
// assertable in a unit test and stable across runs.

const (
	// DefaultMaxTokensPerTicket is the ceiling one ticket may burn across all of
	// its attempts before the loop controller reports it as over budget.
	DefaultMaxTokensPerTicket int64 = 6000000
	// DefaultMaxTokensPerAttempt is the ceiling of one interaction (attempt).
	DefaultMaxTokensPerAttempt int64 = 2000000
	// DefaultMaxAttempts bounds how often a ticket may be dispatched before it
	// is reported instead of retried forever.
	DefaultMaxAttempts = 3
	// DefaultMaxCostUSDPerTicket is the cost ceiling per ticket, evaluated only
	// for the interactions whose provider reported a numeric cost.
	DefaultMaxCostUSDPerTicket = 5.0

	topSpendersLimit = 10
	tagIssuePrefix   = "issue:"
	tagRepoPrefix    = "repo:"
	tagPRPrefix      = "pr:"
)

// BudgetConfig are the ceilings the loop controller evaluates (ci#1366).
type BudgetConfig struct {
	MaxTokensPerTicket  int64   `json:"max_tokens_per_ticket"`
	MaxTokensPerAttempt int64   `json:"max_tokens_per_attempt"`
	MaxAttempts         int     `json:"max_attempts"`
	MaxCostUSDPerTicket float64 `json:"max_cost_usd_per_ticket"`
}

// DefaultBudgetConfig is the compiled-in dev-loop budget.
func DefaultBudgetConfig() BudgetConfig {
	return BudgetConfig{
		MaxTokensPerTicket:  DefaultMaxTokensPerTicket,
		MaxTokensPerAttempt: DefaultMaxTokensPerAttempt,
		MaxAttempts:         DefaultMaxAttempts,
		MaxCostUSDPerTicket: DefaultMaxCostUSDPerTicket,
	}
}

// Normalised fills unset (non-positive) ceilings with the defaults, so an
// explicitly passed zero can never silently disable budget reporting.
func (c BudgetConfig) Normalised() BudgetConfig {
	defaults := DefaultBudgetConfig()
	if c.MaxTokensPerTicket <= 0 {
		c.MaxTokensPerTicket = defaults.MaxTokensPerTicket
	}
	if c.MaxTokensPerAttempt <= 0 {
		c.MaxTokensPerAttempt = defaults.MaxTokensPerAttempt
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = defaults.MaxAttempts
	}
	if c.MaxCostUSDPerTicket <= 0 {
		c.MaxCostUSDPerTicket = defaults.MaxCostUSDPerTicket
	}
	return c
}

// NormaliseTicket canonicalises a ticket reference so `ci#1366`, `CI#1366 `,
// `issue:1366` and `#1366` all aggregate into one ticket.
func NormaliseTicket(ref string) string {
	ref = strings.ToLower(strings.TrimSpace(ref))
	for _, prefix := range []string{"ci#", "gh#", "issue:", "ticket:", "issue/#", "#"} {
		if strings.HasPrefix(ref, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(ref, prefix))
		}
	}
	return ref
}

// TicketOf returns the ticket and repository an interaction's tags name. An
// interaction without an `issue:`/`ci#`/`gh#` tag names no ticket and is
// reported as unattributed instead of being guessed into one.
func TicketOf(tags []string) (ticket, repo string) {
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		switch {
		case strings.HasPrefix(tag, tagIssuePrefix),
			strings.HasPrefix(tag, "ci#"),
			strings.HasPrefix(tag, "gh#"),
			strings.HasPrefix(tag, "#"):
			if normalised := NormaliseTicket(tag); normalised != "" {
				ticket = normalised
			}
		case strings.HasPrefix(tag, tagRepoPrefix):
			repo = strings.TrimSpace(strings.TrimPrefix(tag, tagRepoPrefix))
		}
	}
	return ticket, repo
}

// MergedPR extracts the PR identity of an interaction and whether the pair
// reports it as merged. Both the `pr:<n>` identity and the merge marker are
// tags stamped by the dev loop when a PR lands, so a ticket's tokens-per-merge
// is aggregatable without a second source of truth.
func MergedPR(tags []string) (pr string, merged bool) {
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		switch {
		case strings.HasPrefix(tag, tagPRPrefix):
			ident := strings.TrimSpace(strings.TrimPrefix(tag, tagPRPrefix))
			if ident != "" && ident != "merged" {
				pr = ident
			}
		case tag == "merged", tag == "pr-merged", tag == "merged:true", tag == "pr_state:merged":
			merged = true
		case strings.HasPrefix(tag, "pr_merged:"):
			merged = true
			if ident := strings.TrimSpace(strings.TrimPrefix(tag, "pr_merged:")); pr == "" {
				pr = ident
			}
		}
	}
	return pr, merged
}

// InteractionUsage is one dispatched interaction reduced to what the efficiency
// report needs: its tags, when it ran, and the provider-reported usage.
type InteractionUsage struct {
	UUID             string
	Tags             []string
	CreatedAt        time.Time
	Messages         int64
	TotalTokens      int64
	PromptTokens     int64
	CompletionTokens int64
	CachedTokens     int64
	CostUSD          float64
}

// Tokens is the interaction's token count: the provider total when it reports
// one, otherwise prompt+completion.
func (u InteractionUsage) Tokens() int64 {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.PromptTokens + u.CompletionTokens
}

// TicketEfficiency is one ticket's aggregated dev-loop cost.
type TicketEfficiency struct {
	Ticket           string  `json:"ticket"`
	Repo             string  `json:"repo,omitempty"`
	Interactions     int     `json:"interactions"`
	Attempts         int     `json:"attempts"`
	MergedPRs        int     `json:"merged_prs"`
	Messages         int64   `json:"messages"`
	Tokens           int64   `json:"tokens"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CachedTokens     int64   `json:"cached_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	CacheHitRatio    float64 `json:"cache_hit_ratio"`
	TokensPerAttempt float64 `json:"tokens_per_attempt"`
	TokensPerMerge   float64 `json:"tokens_per_merge"`
	OverBudget       bool    `json:"over_budget"`
	BudgetReason     string  `json:"budget_reason,omitempty"`
}

// Spender is one entry of the top-spenders list.
type Spender struct {
	Ticket   string  `json:"ticket"`
	Repo     string  `json:"repo,omitempty"`
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"cost_usd"`
	Attempts int     `json:"attempts"`
}

// CacheHitPoint is one day of the cache-hit ratio trend.
type CacheHitPoint struct {
	Day           string  `json:"day"`
	PromptTokens  int64   `json:"prompt_tokens"`
	CachedTokens  int64   `json:"cached_tokens"`
	CacheHitRatio float64 `json:"cache_hit_ratio"`
}

// TicketTotals is the report-wide roll-up.
type TicketTotals struct {
	Tickets           int     `json:"tickets"`
	Interactions      int     `json:"interactions"`
	MergedPRs         int     `json:"merged_prs"`
	Tokens            int64   `json:"tokens"`
	CostUSD           float64 `json:"cost_usd"`
	PromptTokens      int64   `json:"prompt_tokens"`
	CachedTokens      int64   `json:"cached_tokens"`
	CacheHitRatio     float64 `json:"cache_hit_ratio"`
	TokensPerAttempt  float64 `json:"tokens_per_attempt"`
	TokensPerMergedPR float64 `json:"tokens_per_merged_pr"`
}

// TicketEfficiencyReport is the dev-loop efficiency report (ci#1366).
type TicketEfficiencyReport struct {
	Budget                   BudgetConfig       `json:"budget"`
	Tickets                  []TicketEfficiency `json:"tickets"`
	TopSpenders              []Spender          `json:"top_spenders"`
	OverBudget               []TicketEfficiency `json:"over_budget"`
	CacheHitTrend            []CacheHitPoint    `json:"cache_hit_trend"`
	Totals                   TicketTotals       `json:"totals"`
	UnattributedInteractions int                `json:"unattributed_interactions"`
}

// BuildTicketReport aggregates per-interaction usage into the per-ticket,
// per-attempt and per-merge numbers of the dev-loop report, and flags every
// ticket that exceeded its budget.
func BuildTicketReport(usages []InteractionUsage, cfg BudgetConfig) TicketEfficiencyReport {
	cfg = cfg.Normalised()
	report := TicketEfficiencyReport{Budget: cfg}
	type ticketAgg struct {
		eff    TicketEfficiency
		merged map[string]struct{}
	}
	byTicket := map[string]*ticketAgg{}
	order := make([]string, 0, len(usages))
	trend := map[string]*CacheHitPoint{}
	var promptTotal, cachedTotal int64

	for _, usage := range usages {
		tokens := usage.Tokens()
		report.Totals.Tokens += tokens
		report.Totals.CostUSD += usage.CostUSD
		report.Totals.Interactions++
		report.Totals.PromptTokens += usage.PromptTokens
		report.Totals.CachedTokens += usage.CachedTokens
		promptTotal += usage.PromptTokens
		cachedTotal += usage.CachedTokens
		if !usage.CreatedAt.IsZero() {
			day := usage.CreatedAt.UTC().Format("2006-01-02")
			point := trend[day]
			if point == nil {
				point = &CacheHitPoint{Day: day}
				trend[day] = point
			}
			point.PromptTokens += usage.PromptTokens
			point.CachedTokens += usage.CachedTokens
		}

		ticket, repo := TicketOf(usage.Tags)
		if ticket == "" {
			report.UnattributedInteractions++
			continue
		}
		key := ticket + " " + repo
		entry := byTicket[key]
		if entry == nil {
			entry = &ticketAgg{
				eff:    TicketEfficiency{Ticket: ticket, Repo: repo},
				merged: map[string]struct{}{},
			}
			byTicket[key] = entry
			order = append(order, key)
		}
		entry.eff.Interactions++
		entry.eff.Attempts++
		entry.eff.Messages += usage.Messages
		entry.eff.Tokens += tokens
		entry.eff.PromptTokens += usage.PromptTokens
		entry.eff.CachedTokens += usage.CachedTokens
		entry.eff.CostUSD += usage.CostUSD
		if pr, merged := MergedPR(usage.Tags); merged {
			ident := pr
			if ident == "" {
				ident = "interaction:" + usage.UUID
			}
			entry.merged[ident] = struct{}{}
		}
	}

	for _, key := range order {
		entry := byTicket[key]
		eff := entry.eff
		eff.MergedPRs = len(entry.merged)
		if eff.PromptTokens > 0 {
			eff.CacheHitRatio = float64(eff.CachedTokens) / float64(eff.PromptTokens)
		}
		if eff.Attempts > 0 {
			eff.TokensPerAttempt = float64(eff.Tokens) / float64(eff.Attempts)
		}
		if eff.MergedPRs > 0 {
			eff.TokensPerMerge = float64(eff.Tokens) / float64(eff.MergedPRs)
		}
		eff.BudgetReason = budgetReason(eff, cfg)
		eff.OverBudget = eff.BudgetReason != ""
		report.Totals.Tickets++
		report.Totals.MergedPRs += eff.MergedPRs
		if eff.OverBudget {
			report.OverBudget = append(report.OverBudget, eff)
		}
		report.Tickets = append(report.Tickets, eff)
	}

	sortTickets(report.Tickets)
	sortTickets(report.OverBudget)
	for _, eff := range report.Tickets {
		if len(report.TopSpenders) >= topSpendersLimit {
			break
		}
		report.TopSpenders = append(report.TopSpenders, Spender{
			Ticket:   eff.Ticket,
			Repo:     eff.Repo,
			Tokens:   eff.Tokens,
			CostUSD:  eff.CostUSD,
			Attempts: eff.Attempts,
		})
	}

	days := make([]string, 0, len(trend))
	for day := range trend {
		days = append(days, day)
	}
	sort.Strings(days)
	for _, day := range days {
		point := trend[day]
		if point.PromptTokens > 0 {
			point.CacheHitRatio = float64(point.CachedTokens) / float64(point.PromptTokens)
		}
		report.CacheHitTrend = append(report.CacheHitTrend, *point)
	}

	if report.Totals.Interactions > 0 {
		report.Totals.TokensPerAttempt = float64(report.Totals.Tokens) / float64(report.Totals.Interactions)
	}
	if report.Totals.MergedPRs > 0 {
		report.Totals.TokensPerMergedPR = float64(report.Totals.Tokens) / float64(report.Totals.MergedPRs)
	}
	if promptTotal > 0 {
		report.Totals.CacheHitRatio = float64(cachedTotal) / float64(promptTotal)
	}
	return report
}

func sortTickets(tickets []TicketEfficiency) {
	sort.Slice(tickets, func(i, j int) bool {
		if tickets[i].Tokens == tickets[j].Tokens {
			if tickets[i].Ticket == tickets[j].Ticket {
				return tickets[i].Repo < tickets[j].Repo
			}
			return tickets[i].Ticket < tickets[j].Ticket
		}
		return tickets[i].Tokens > tickets[j].Tokens
	})
}

// budgetReason names the ceiling a ticket blew, or reports "" when the ticket
// is inside its budget.
func budgetReason(eff TicketEfficiency, cfg BudgetConfig) string {
	if cfg.MaxAttempts > 0 && eff.Attempts > cfg.MaxAttempts {
		return fmt.Sprintf("%d attempts exceed the %d-attempt budget (%d tokens, %d merged PRs)",
			eff.Attempts, cfg.MaxAttempts, eff.Tokens, eff.MergedPRs)
	}
	if cfg.MaxTokensPerTicket > 0 && eff.Tokens > cfg.MaxTokensPerTicket {
		return fmt.Sprintf("%d tokens exceed the per-ticket budget of %d (%d attempts, %d merged PRs)",
			eff.Tokens, cfg.MaxTokensPerTicket, eff.Attempts, eff.MergedPRs)
	}
	if cfg.MaxTokensPerAttempt > 0 && eff.Attempts > 0 {
		perAttempt := eff.Tokens / int64(eff.Attempts)
		if perAttempt > cfg.MaxTokensPerAttempt {
			return fmt.Sprintf("average %d tokens per attempt exceed the per-attempt budget of %d",
				perAttempt, cfg.MaxTokensPerAttempt)
		}
	}
	if cfg.MaxCostUSDPerTicket > 0 && eff.CostUSD > cfg.MaxCostUSDPerTicket {
		return fmt.Sprintf("$%.2f costs exceed the per-ticket budget of $%.2f (%d attempts, %d merged PRs)",
			eff.CostUSD, cfg.MaxCostUSDPerTicket, eff.Attempts, eff.MergedPRs)
	}
	return ""
}
