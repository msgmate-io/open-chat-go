# planlane - plan-lane contract of the CI development loop (ci#1665)

`planlane` codifies the plan-lane tool budget, the plan fast lane, the
escalation decision and the plan-lane metrics record that the CI development
loop applies to the `msgmate-coder-plan-bot` lane. The package is pure (no
I/O) so the CI dev-loop controller and the code-factory integration derive the
same settings from one place.

## Budget

`DefaultPlanBudget()` is the plan-lane allowance: a fraction of the
implementer allowance for total tool calls, failed tool calls and wall clock
(`DefaultPlanToolCallMaxTotal`, `DefaultPlanToolCallMaxFailed`,
`DefaultPlanDurationBudgetSeconds`). `Budget.Normalize()` clamps empty or
out-of-range values back to the defaults, so a partially configured plan bot
can never silently inherit the implementer budget.
`ToolBudgetDelta(botName, budget)` renders the `tool_call_max_total` /
`tool_call_max_failed` bot settings for the plan lane.

## Fast lane (skip plan)

`FastLaneSettings.SkipPlan(TicketHint)` reports whether a ticket may bypass
the plan interaction and be dispatched straight to the implement lane:

- the ticket carries a direct-implement label (the same label set as
  `direct_implement_labels` in the code-factory settings and the CI planner),
  or
- the ticket carries a small-diff hint (a bounded file/line estimate).

Labels are compared case-insensitively. The second return value is a stable
reason string, usable as a log field and as the `skip_reason` metric label.

## Escalation and metrics

`Evaluate(budget, observation)` returns `Continue` / `Finished` / `Escalate`.
A plan interaction that has not posted its plan comment after
`DefaultPlanEscalateAfterCalls` tool calls, or that exhausts its failed-call
or wall-clock budget, is escalated instead of being allowed to loop.
`MetricsFor(budget, observation, skipReason)` returns the plan-lane
record (total/failed tool calls, duration, escalation reason, skip reason)
that the dev loop scrapes for plan-lane tool-call and duration metrics.

## Model routing (ci.msgmate.io)

The plan-lane model is configured independently of the implementer model:

- implement lane: the repository default coder model;
- plan lane (`msgmate-coder-plan-bot`): a smaller/faster planning model, the
  tightened `tool_call_max_total` / `tool_call_max_failed` from
  `DefaultPlanBudget()`, and plan-only prompt guidance - read-only
  exploration, no mutating commands, post one plan comment and stop;
- a finished plan interaction releases the ticket to the implement lane
  (plan -> implement handoff contract).

Applying those values to the deployed bot configuration is tracker-side
(`development/ci` config deltas, outside this repository).
