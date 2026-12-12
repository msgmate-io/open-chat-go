package admin

import (
	"backend/database"
	"backend/obs"
	"backend/server/util"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// This file exposes the dev-loop token/cost efficiency report (ci#1366): usage
// is tied to the work item for every interaction tagged `issue:<n>` /
// `repo:<r>`, so the loop can answer "how many tokens did ticket #n cost, and
// how many attempts did that take?" instead of only counting spend per bot.
//
// It carries no provider secrets: only aggregate token/cost numbers and the
// ticket references that were already attached as chat tags.

// messageUsageRow is one chat's message token aggregate.
type messageUsageRow struct {
	ChatId           uint    `gorm:"column:chat_id"`
	Messages         int64   `gorm:"column:messages"`
	PromptTokens     int64   `gorm:"column:prompt_tokens"`
	CompletionTokens int64   `gorm:"column:completion_tokens"`
	CachedTokens     int64   `gorm:"column:cached_tokens"`
	CostUsd          float64 `gorm:"column:cost_usd"`
}

// chatUsageRow is the interaction header (tags + age) that attributes usage to
// a ticket.
type chatUsageRow struct {
	ID        uint                     `gorm:"column:id"`
	UUID      string                   `gorm:"column:uuid"`
	Tags      database.StringSliceJSON `gorm:"column:tags"`
	CreatedAt time.Time                `gorm:"column:created_at"`
}

// @doc:ticket-efficiency
// GetTicketEfficiency aggregates per-interaction token/cost usage into the
// per-ticket dev-loop report: tokens per attempt, tokens per merged PR, top
// spenders, the cache-hit ratio trend and the tickets that exceeded their
// budget (which the loop controller must report instead of retrying forever).
// Admin only. `?hours=<n>` sets the window, `?format=markdown` renders the
// comment-ready report, `?ticket=<ref>` filters one ticket.
func GetTicketEfficiency(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}
	if !user.IsAdmin {
		http.Error(w, "User is not an admin", http.StatusForbidden)
		return
	}

	windowHours := 24 * 7
	if value, convErr := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("hours"))); convErr == nil && value > 0 {
		windowHours = value
	}
	if windowHours > 24*90 {
		windowHours = 24 * 90
	}
	since := time.Now().Add(-time.Duration(windowHours) * time.Hour)

	usages, err := loadInteractionUsages(DB, since, windowHours)
	if err != nil {
		http.Error(w, "Failed to aggregate token usage", http.StatusInternalServerError)
		return
	}

	cfg := obs.DefaultBudgetConfig()
	cfg = resolveBudgetConfig(w, cfg)
	report := obs.BuildTicketReport(usages, cfg)

	if ticket := obs.NormaliseTicket(r.URL.Query().Get("ticket")); ticket != "" {
		report = filterReportByTicket(report, ticket)
	}

	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "markdown") {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write([]byte(report.Markdown()))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		GeneratedAt string `json:"generated_at"`
		WindowHours int    `json:"window_hours"`
		Report      obs.TicketEfficiencyReport
	}{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		WindowHours: windowHours,
		Report:      report,
	})
}

// resolveBudgetConfig overlays the optional budget query parameters on the
// default budget. Reporting is always on (see
// obs.BudgetConfig.Normalised): a disabled budget would silently retry
// forever, which is exactly what ci#1366 forbids.
func resolveBudgetConfig(_ http.ResponseWriter, r *http.Request) obs.BudgetConfig {
	cfg := obs.DefaultBudgetConfig()
	query := r.URL.Query()
	if value, err := strconv.ParseInt(strings.TrimSpace(query.Get("max_attempts")), 10, 64); err == nil && value > 0 {
		cfg.MaxAttempts = int(value)
	}
	if value, err := strconv.ParseInt(strings.TrimSpace(query.Get("max_tokens_per_ticket")), 10, 64); err == nil && value > 0 {
		cfg.MaxTokensPerTicket = value
	}
	if value, err := strconv.ParseFloat(strings.TrimSpace(query.Get("max_cost_per_ticket")), 64); err == nil && value > 0 {
		cfg.MaxCostUSDPerTicket = value
	}
	if value, err := strconv.ParseInt(strings.TrimSpace(query.Get("max_tokens_per_attempt")), 10, 64); err == nil && value > 0 {
		cfg.MaxTokensPerAttempt = value
	}
	return cfg.Normalised()
}

// filterReportByTicket narrows the report to one ticket (or repo) reference.
func filterReportByTicket(report obs.TicketEfficiencyReport, ticket string) obs.TicketEfficiencyReport {
	matches := func(row obs.TicketEfficiency) bool {
		return obs.NormaliseTicket(row.Ticket) == ticket ||
			obs.NormaliseTicket(row.Repo) == ticket
	}
	tickets := make([]obs.TicketEfficiency, 0, len(report.Tickets))
	overBudget := make([]obs.TicketEfficiency, 0, len(report.OverBudget))
	for _, row := range report.Tickets {
		if !matches(row) {
			continue
		}
		tickets = append(tickets, row)
		if row.OverBudget {
			overBudget = append(overBudget, row)
		}
	}
	report.Tickets = tickets
	report.OverBudget = overBudget
	return report
}

// loadInteractionUsages reads the window's interactions (chats) and their
// aggregated message token usage. Both SQLite (json_extract) and PostgreSQL
// (->/->>) are supported; the dialect only affects the JSON extraction, the
// aggregation itself stays in Go.
func loadInteractionUsages(DB *gorm.DB, since time.Time, windowHours int) ([]obs.InteractionUsage, error) {
	var chats []chatUsageRow
	if err := DB.Model(&database.Chat{}).
		Select("id, uuid, tags, created_at").
		Where("created_at > ?", since).
		Scan(&chats).Error; err != nil {
		return nil, err
	}

	var rows []messageUsageRow
	if err := DB.Raw(messageUsageAggregateQuery(DB.Dialector.Name(), windowHours)).Scan(&rows).Error; err != nil {
		return nil, err
	}
	usageByChat := make(map[uint]messageUsageRow, len(rows))
	for _, row := range rows {
		usageByChat[row.ChatId] = row
	}

	usages := make([]obs.InteractionUsage, 0, len(chats))
	for _, chat := range chats {
		row := usageByChat[chat.ID]
		usage := obs.InteractionUsage{
			UUID:             chat.UUID,
			Tags:             []string(chat.Tags),
			CreatedAt:        chat.CreatedAt,
			Messages:         row.Messages,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			CachedTokens:     row.CachedTokens,
			TotalTokens:      row.PromptTokens + row.CompletionTokens,
			CostUSD:          row.CostUsd,
		}
		if usage.Tokens() == 0 && len(usage.Tags) == 0 {
			continue
		}
		usages = append(usages, usage)
	}
	return usages, nil
}

// messageUsageAggregateQuery builds the per-chat token aggregate. Cost is only
// summed when the provider reported a numeric cost, so a stray string value
// cannot break the report.
func messageUsageAggregateQuery(dialect string, windowHours int) string {
	if dialect == "postgres" {
		return fmt.Sprintf(`
SELECT m.chat_id AS chat_id,
  count(*) AS messages,
  COALESCE(SUM((m.meta_data->'token_usage'->>'prompt_tokens')::bigint),0) AS prompt_tokens,
  COALESCE(SUM((m.meta_data->'token_usage'->>'completion_tokens')::bigint),0) AS completion_tokens,
  COALESCE(SUM((m.meta_data->'token_usage'->'prompt_tokens_details'->>'cached_tokens')::bigint),0) AS cached_tokens,
  COALESCE(SUM(CASE WHEN jsonb_typeof(m.meta_data->'token_usage'->'cost_usd') = 'number'
    THEN (m.meta_data->'token_usage'->>'cost_usd')::numeric ELSE 0 END),0) AS cost_usd
FROM messages m
WHERE m.meta_data ? 'token_usage' AND m.created_at > now() - interval '%d hours'
GROUP BY m.chat_id`, windowHours)
	}
	return fmt.Sprintf(`
SELECT m.chat_id AS chat_id,
  count(*) AS messages,
  COALESCE(SUM(json_extract(m.meta_data,'$.token_usage.prompt_tokens')),0) AS prompt_tokens,
  COALESCE(SUM(json_extract(m.meta_data,'$.token_usage.completion_tokens')),0) AS completion_tokens,
  COALESCE(SUM(json_extract(m.meta_data,'$.token_usage.prompt_tokens_details.cached_tokens')),0) AS cached_tokens,
  COALESCE(SUM(CASE WHEN json_type(m.meta_data,'$.token_usage.cost_usd') IN ('integer','real')
    THEN json_extract(m.meta_data,'$.token_usage.cost_usd') ELSE 0 END),0) AS cost_usd
FROM messages m
WHERE json_extract(m.meta_data,'$.token_usage') IS NOT NULL
  AND m.created_at > datetime('now', '-%d hours')
GROUP BY m.chat_id`, windowHours)
}
