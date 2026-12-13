# coderperf — msgmate coder token-efficiency reporting and gate

Umbrella surface for ci#1357. The measuring leaves land their own numbers; this
package composes them into a single per-chat report and evaluates the umbrella's
baseline/target table so a regression in *any* tracked metric fails one gate.

| metric | baseline | target |
| --- | --- | --- |
| prompt tokens per completed coder task | `Baseline.PromptTokensPerTask` | −40% (`Targets.PromptTokensReduction = 0.40`) |
| `cached_tokens / prompt_tokens` | `Baseline.CacheHitRatio` | ≥ 0.60 (`Targets.CacheHitRatioFloor`) |
| `coder_read` calls per task | `Baseline.CoderReadCallsPerTask` | −50% (`Targets.CoderReadReduction = 0.50`) |
| tool-call context bytes per turn | `Baseline.ToolContextBytesPerTurn` | −60% (`Targets.ToolContextBytesReduction = 0.60`) |

Baselines are recorded on the tracker, not in code: a metric whose baseline is
zero is skipped, so a partially measured baseline never produces a bogus failure.

## Wiring

* Per-turn inputs (`TurnUsage`) come from the complete usage envelope of ci#1358
  (prompt / cached / completion / reasoning / tool-call tokens) plus the
  `coder_read` counter and the tool-call context byte size of ci#1363.
* The sandbox matrix report (ci#1364) emits one `ChatReport` per coder chat and
  the cache-hit ratio per test.
* The gate is `Failed(Evaluate(baseline, targets, report, completedTasks))`;
  a non-empty failing verdict list is the regression signal (ci#1365).

## Invariants worth knowing

* `cached_tokens` is clamped to the prompt total: providers can report a cache
  read larger than a single turn's prompt when a prefix spans turns, and a ratio
  above 1.0 would hide a real regression.
* Rates are per *completed task*, not per turn; a non-positive task count falls
  back to one task so the metric stays defined instead of dividing by zero.
* `NewChatReport` and `Evaluate` are pure and stdlib-only, so the same numbers
  work from a unit test, from the sandbox matrix and from a live chat.
