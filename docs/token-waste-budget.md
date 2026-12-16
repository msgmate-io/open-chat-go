# Token and tool-call waste budgets (ci#1669)

Backend logs on `ci.msgmate.io` show coding turns consuming the full 500
tool-call per-chat budget (`exceeded maximum number of tool calls (500)`),
20–30 minute turn durations and auto-continue spinning. This document is the
baseline, the guard rails and the reporting procedure for that waste.

The implementation lives in `backend/tokenwaste` (analysis + config block) and
`backend/cmd/tokenwastecheck` (report renderer). Nothing in that package talks
to a database or the network: it consumes a plain JSON baseline document, so the
same numbers can be produced by a SQL query, a log scrape or the usage envelope
of a live turn.

## Baseline procedure

1. Extract one row per coding interaction from the usage envelopes of the last
   N days (the query below is read-only and selects no message content).
2. Store the rows as a baseline document (schema:
   `backend/tokenwaste.Interaction`).
3. Render the markdown report and post it on the tracker ticket:

```bash
cd backend
go run ./cmd/tokenwastecheck -in baseline.json -out baseline.md
```

`-fail-on-alert` makes the command exit non-zero when a budget alert fires, so
the same check can run as a scheduled summary job instead of a manual report.

### Baseline document

```json
{
  "generated_at": "2026-01-01T00:00:00Z",
  "source": "ci.msgmate.io",
  "limits": { "tool_call_cap": 500, "max_continuations": 6 },
  "interactions": [
    {
      "bot_uuid": "…",
      "lane": "coding",
      "chat_uuid": "…",
      "model": "…",
      "task_class": "implementation",
      "prompt_tokens": 412000,
      "cached_tokens": 90000,
      "completion_tokens": 21000,
      "reasoning_tokens": 4000,
      "tool_calls": 500,
      "tool_calls_failed": 11,
      "repeated_tool_calls": 180,
      "tool_result_bytes": 4194304,
      "oversized_tool_results": 9,
      "truncated_tool_result_bytes": 1048576,
      "plan_duplications": 3,
      "duration_seconds": 1680,
      "saturation_waits": 6,
      "auto_continues": 14,
      "tool_call_budget_exceeded": true
    }
  ]
}
```

The `interactions` array is exactly what a per-chat rollup of the usage envelope
(`backend/usageobs`) produces; no message text, no prompts and no user data are
part of the document, which keeps the report safe to paste on a ticket.

### Extraction query

Per-interaction counters are derived from the usage envelope rows; the
tool-call counters come from the tool-call audit trail. Both are aggregated, not
raw.

> **Note on names.** The repository does not persist a usage-envelope table: the
> per-turn token accounting is emitted by `backend/usageobs` and summarised by
> `backend/coderperf`, while tool-call detail lives with the message records
> (`backend/database/message_tool_calls.go`). The statement below is therefore a
> *template*: map `usage_envelopes` / `tool_call_audit` onto whatever export the
> deployment actually has (log-derived table, analytics replica or a
> `coderperf` dump) and keep the projection — the column set is what
> `tokenwaste.Interaction` consumes.

```sql
-- One row per coding interaction (chat turn) over the last 14 days.
SELECT
  e.bot_uuid,
  e.lane,
  e.chat_uuid,
  e.model,
  e.task_class,
  SUM(e.prompt_tokens)                             AS prompt_tokens,
  SUM(e.cached_tokens)                             AS cached_tokens,
  SUM(e.completion_tokens)                         AS completion_tokens,
  SUM(COALESCE(e.reasoning_tokens, 0))             AS reasoning_tokens,
  COUNT(t.id)                                      AS tool_calls,
  COUNT(t.id) FILTER (WHERE t.error IS NOT NULL)   AS tool_calls_failed,
  COUNT(t.id) FILTER (WHERE t.duplicate)           AS repeated_tool_calls,
  COALESCE(SUM(t.result_bytes), 0)                 AS tool_result_bytes,
  COUNT(t.id) FILTER (WHERE t.result_bytes > 32768) AS oversized_tool_results,
  COALESCE(SUM(t.truncated_bytes), 0)              AS truncated_tool_result_bytes,
  COUNT(t.id) FILTER (WHERE t.name = 'update_plan' AND t.duplicate) AS plan_duplications,
  EXTRACT(EPOCH FROM (e.finished_at - e.started_at)) AS duration_seconds,
  COUNT(t.id) FILTER (WHERE t.saturation_wait)     AS saturation_waits,
  COUNT(t.id) FILTER (WHERE t.auto_continue)       AS auto_continues,
  (COUNT(t.id) >= e.tool_call_cap)                 AS tool_call_budget_exceeded
FROM usage_envelopes e
LEFT JOIN tool_call_audit t ON t.turn_id = e.turn_id
WHERE e.created_at > now() - interval '14 days'
GROUP BY e.turn_id, e.bot_uuid, e.lane, e.chat_uuid, e.model, e.task_class,
         e.started_at, e.finished_at, e.tool_call_cap;
```

The baseline is posted on the ticket by running the command above over that
extract; the analysis (per-lane totals, ranked waste patterns, budget alerts) is
computed by `tokenwaste.Analyze`.

## Waste patterns and what the report measures

| Pattern | Measured as | Guard rail |
| --- | --- | --- |
| `repeated_tool_calls` | tool calls whose `(tool, args)` pair already appeared in the same interaction | per-lane tool-call cap + repeat accounting |
| `oversized_tool_results` | result bytes above the per-result cap, and the bytes the caps removed | `tool_result_max_bytes` |
| `looped_tool_failures` | ≥ 5 failed tool calls in one interaction | `max_continuations` |
| `plan_duplication` | repeated `update_plan` calls carrying an unchanged plan | prompt + duplicate accounting |
| `auto_continue_spin` | auto-continue rounds above the configured cap | `max_continuations` |
| `provider_saturation` | queued provider-saturation waits | scheduler concurrency (see ci#833) |
| `tool_call_budget_exhausted` | interaction hit its lane tool-call cap | per-lane caps |
| `long_turn` | duration ≥ 900 s | per-lane caps |

## Config-backed guard rails

The block is read from the chat/bot shared config under the key
`token_waste_limits`; both a bare block and the `{"token_waste_limits": {…}}`
wrapper are accepted:

```json
{
  "token_waste_limits": {
    "tool_call_cap": 500,
    "lane_tool_call_caps": {
      "coding": 500,
      "implementation": 500,
      "review": 200,
      "triage": 120,
      "analysis": 120,
      "docs": 120
    },
    "tool_result_max_bytes": 32768,
    "max_continuations": 6,
    "alert_token_budget": 400000,
    "alert_waste_ratio": 0.35,
    "model_routing": {
      "implementation": "coding",
      "review": "coding",
      "triage": "cheap",
      "analysis": "cheap",
      "docs": "cheap"
    }
  }
}
```

### Documented thresholds (no legitimate multi-step work is blocked)

- **Implementation/coding lanes keep the historic 500-call cap.** The cap that
  produced the log lines stays the ceiling for real implementation work; the
  analysis lanes get the tighter caps because a triage/report turn that needs
  hundreds of tool calls is already a loop.
- **`MinToolCallCap = 40`.** A hand-written config block cannot clamp a lane
  below 40 calls; a misconfiguration therefore cannot dead-end a coder turn.
- **`MinToolResultMaxBytes = 2 KiB`.** Truncation always keeps the head and the
  tail of a result (the command echo and the trailing error/summary) plus a
  marker naming the omitted byte count and suggesting a line-range read.
- **`max_continuations = 6`.** A healthy implementation turn auto-continues a
  handful of times; the observed spins ran 12–14 rounds. 6 leaves headroom for
  long-but-productive turns while cutting the spin.
- **Alerts are advisory.** `alert_token_budget` (400k tokens) and
  `alert_waste_ratio` (35 %) raise report lines; they never terminate a turn.

Model routing is expressed as task classes (`coding`, `cheap`), not provider
model ids, so operators map the classes to concrete models in the same block.
That keeps provider changes out of the code path and lets a triage turn route to
a cheap model while implementation turns keep the strong one.

## Before/after measurement

1. Render the baseline report from the last 14 days before the change
   (`tokenwastecheck -in before.json`), post it on the ticket.
2. Apply the config block to the deployment.
3. Render the same report over the equivalent window after the change.
4. Compare, per lane: `calls/turn`, `budget hits`, `long turns`, and the
   `est. wasted tokens` column of the waste-pattern table. The report's totals
   are the measurement; no separate dashboard is required, and
   `-fail-on-alert` turns the same output into a scheduled gate.

The waste ratio is a heuristic attribution of the token envelope to re-work
(repeated calls, truncated bytes, looped failures, plan duplication), not a
billing figure.
