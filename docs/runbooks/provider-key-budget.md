# Runbook: provider key budget exhausted (HTTP 403 `key_limit`)

ci#1288 - at 02:16Z the deployment-wide OpenRouter key hit its per-key spend
limit ($1000.01 of $1000) and **every** agent turn failed with HTTP 403
`key_limit` for ~20 minutes. No detection, no fallback.

## 1. Detection (automatic)

`development/scripts/openrouter-key-budget-guard.sh` polls
`GET https://openrouter.ai/api/v1/key` with the deployment key and files a
tracker ticket (the existing CI-failure relay path) when

* `usage / limit >= OPENROUTER_BUDGET_WARN_RATIO` (default `0.9`) - so a key at
  95% produces a ticket *before* complete exhaustion, or
* the key is already exhausted (`usage >= limit`), or
* the reported `limit` / `usage` changed since the last observation.

It never prints the key. Triage runs are scheduled every 15 minutes; a repeated
observation is appended as a comment on the already-open guard ticket instead of
filing a new one.

Manual check:

```bash
OPENROUTER_API_KEY=... ./development/scripts/openrouter-key-budget-guard.sh --dry-run
```

## 2. What a key_limit looks like to the product

The 403 `key_limit` is now its own failure class, not a code/model error:

* `task_results.failure_reason = provider_budget_exhausted` and
  `provider_budget_exhausted: true` in the failure metadata,
* exempt from the error flag and from the non-fault terminal reasons, so the
  interaction reads as a provider-account capacity stop,
* the user-facing text says "provider budget exhausted" and that an
  administrator has to raise/rotate the key - it does not blame the model,
  the prompt or the code,
* retries use a long back-off (minutes, not seconds) because the condition only
  clears when an operator acts.

## 3. Fallback provider key

Register a second key as an ordinary provider - the registry already discovers
providers from the environment:

```
OPENROUTER_FALLBACK_API_KEY=sk-...            # registers provider openrouter_fallback
OPENROUTER_FALLBACK_API_HOST=https://...      # optional, defaults to the primary host
```

`providerregistry.BudgetFallbackBackend("openrouter")` reports
`openrouter_fallback` when such a key is configured (it only returns the backend
name, never a key value) and `FallbackEndpoint` resolves the host a fallback
should talk to. A `*_fallback` provider has no fallback of its own.

## 4. Recovery

1. Raise the limit on the provider key or rotate in a funded key / enable the
   fallback provider above.
2. New turns resume immediately; the loop controller re-attaches the
   interactions that stalled during the outage on its next pass - no manual
   re-trigger is required for looped agents.
3. Confirm the guard ticket is green again (a new observation is appended) and
   close it.
