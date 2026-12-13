#!/usr/bin/env bash
# Guard against OpenRouter per-key spend limits (ci#1288).
#
# At 02:16Z the deployment-wide OpenRouter key hit its per-key spend limit
# ($1000.01 of $1000) and EVERY agent turn failed with HTTP 403 `key_limit`
# for ~20 minutes: no automatic detection, no fallback.
#
# This script polls https://openrouter.ai/api/v1/key with the deployment key
# and files a tracker ticket (the existing CI-failure relay path) when
#   * usage / limit >= OPENROUTER_BUDGET_WARN_RATIO (default 0.9), or
#   * the key is already exhausted (usage >= limit), or
#   * the reported `limit` / `usage` changed since the last observation.
#
# It never prints the key. It is safe to run from a scheduled workflow
# (every 15 minutes) and is a no-op when no key is configured.
#
# Usage:
#   OPENROUTER_API_KEY=... ./openrouter-key-budget-guard.sh          # check + alert
#   OPENROUTER_API_KEY=... ./openrouter-key-budget-guard.sh --dry-run # print only
#
# Environment:
#   OPENROUTER_API_KEY              deployment key to inspect (required for a real check)
#   OPENROUTER_BUDGET_WARN_RATIO    alert threshold, default 0.9
#   FORGEJO_TOKEN                   token used to open the tracker ticket
#   FORGEJO_URL                     default https://git.msgmate.io
#   TRACKER_REPO                    default msgmate-io/open-chat-go-ci
#   STATE_FILE                      where the last limit/usage is remembered
#                                   (default ${TMPDIR:-/tmp}/openrouter-key-budget.state)
set -euo pipefail

DRY_RUN=0
[ "${1:-}" = "--dry-run" ] && DRY_RUN=1

FORGEJO_URL="${FORGEJO_URL:-https://git.msgmate.io}"
TRACKER_REPO="${TRACKER_REPO:-msgmate-io/open-chat-go-ci}"
WARN_RATIO="${OPENROUTER_BUDGET_WARN_RATIO:-0.9}"
STATE_FILE="${STATE_FILE:-${TMPDIR:-/tmp}/openrouter-key-budget.state}"
MARKER="openrouter-key-budget-guard"

log() { printf '%s\n' "$*"; }

if [ -z "${OPENROUTER_API_KEY:-}" ]; then
	log "openrouter-key-budget-guard: OPENROUTER_API_KEY is not set - nothing to check."
	exit 0
fi

if ! command -v jq >/dev/null 2>&1; then
	log "openrouter-key-budget-guard: jq is required" >&2
	exit 2
fi

# GET /api/v1/key -> {"data":{"label":..,"usage":..,"limit":..,"limit_remaining":..,
#                               "is_free_tier":..,"rate_limit":{..}}}
# The key is passed via a header file so it never shows up in the process list.
header_file="$(mktemp)"
trap 'rm -f "$header_file"' EXIT
printf 'Authorization: Bearer %s\n' "$OPENROUTER_API_KEY" >"$header_file"
chmod 600 "$header_file"

payload="$(curl -fsS --max-time 20 -H "@${header_file}" https://openrouter.ai/api/v1/key)" || {
	log "openrouter-key-budget-guard: could not read key usage from OpenRouter" >&2
	exit 1
}

usage="$(jq -r '.data.usage // empty' <<<"$payload")"
limit="$(jq -r '.data.limit // empty' <<<"$payload")"
remaining="$(jq -r '.data.limit_remaining // empty' <<<"$payload")"
label="$(jq -r '.data.label // "deployment key"' <<<"$payload")"

if [ -z "$usage" ] || [ -z "$limit" ] || [ "$limit" = "null" ]; then
	log "openrouter-key-budget-guard: key '$label' has no spend limit configured (usage=$usage) - nothing to guard."
	exit 0
fi

read -r warn exhausted ratio <<<"$(jq -rn \
	--argjson usage "$usage" --argjson limit "$limit" --argjson warn "$WARN_RATIO" '
	($limit > 0) as $bounded |
	(if $bounded then ($usage / $limit) else 0 end) as $ratio |
	[ (if $bounded and $ratio >= $warn then 1 else 0 end),
	  (if $bounded and $usage >= $limit then 1 else 0 end),
	  ($ratio | . * 10000 | round | . / 10000) ] | @tsv')"

previous=""
[ -f "$STATE_FILE" ] && previous="$(cat "$STATE_FILE" 2>/dev/null || true)"
current="limit=${limit} usage=${usage}"
changed=0
[ -n "$previous" ] && [ "$previous" != "$current" ] && changed=1
if [ "$DRY_RUN" -eq 0 ]; then
	printf '%s\n' "$current" >"$STATE_FILE"
fi

log "openrouter-key-budget-guard: key='$label' usage=${usage} limit=${limit} remaining=${remaining:-unknown} ratio=${ratio}"

if [ "$warn" -ne 1 ] && [ "$changed" -ne 1 ]; then
	log "openrouter-key-budget-guard: within budget - no alert."
	exit 0
fi

if [ "$exhausted" -eq 1 ]; then
	severity="exhausted"
	headline="OpenRouter deployment key is EXHAUSTED (usage ${usage} of limit ${limit})"
	detail="Every agent turn now fails with HTTP 403 \`key_limit\`. Raise or rotate the key and configure the documented fallback provider key; stalled interactions are re-attached by the loop controller once the key recovers."
elif [ "$warn" -eq 1 ]; then
	severity="warning"
	headline="OpenRouter deployment key at ${ratio} of its spend limit (usage ${usage} of limit ${limit})"
	detail="The deployment-wide key will stop serving at ${limit}. Raise the limit or rotate to the fallback provider key before then; a 403 \`key_limit\` otherwise fails every agent turn."
else
	severity="change"
	headline="OpenRouter deployment key budget changed (usage ${usage} of limit ${limit})"
	detail="The key's reported \`limit\`/\`usage\` changed since the last observation (previous: \`${previous:-none}\`). Confirm the new limit is intended."
fi

title="[ops] ${headline}"
body_file="$(mktemp)"
trap 'rm -f "$header_file" "$body_file"' EXIT
cat >"$body_file" <<EOF
Automated check by \`development/scripts/openrouter-key-budget-guard.sh\` (ci#1288).

- severity: **${severity}**
- key label: \`${label}\`
- usage: \`${usage}\` / limit: \`${limit}\` (remaining: \`${remaining:-unknown}\`, ratio: \`${ratio}\`)
- previous observation: \`${previous:-none}\`

${detail}

Recovery runbook: \`docs/runbooks/provider-key-budget.md\` in the private
\`msgmate-io/open-chat-go-ci\` repository (https://git.msgmate.io/msgmate-io/open-chat-go-ci/src/branch/main/docs/runbooks/provider-key-budget.md);
the public repo no longer carries a docs tree.
EOF

if [ "$DRY_RUN" -eq 1 ]; then
	log "openrouter-key-budget-guard: DRY RUN, would open ticket:"
	log "  title: ${title}"
	sed 's/^/  /' "$body_file"
	exit 0
fi

if [ -z "${FORGEJO_TOKEN:-}" ]; then
	log "openrouter-key-budget-guard: FORGEJO_TOKEN is not set - cannot file the tracker ticket" >&2
	exit 1
fi

api() { curl -fsS -H "Authorization: token ${FORGEJO_TOKEN}" -H 'Content-Type: application/json' "$@"; }

# De-duplicate: reuse an already open ticket created by this guard instead of
# filing one per scheduled run.
existing="$(api "${FORGEJO_URL}/api/v1/repos/${TRACKER_REPO}/issues?state=open&type=issues&limit=100" \
	| jq -r --arg m "$MARKER" '[.[] | select((.body // "") | contains($m)) | .number] | first // empty')"

if [ -n "$existing" ]; then
	api -X POST "${FORGEJO_URL}/api/v1/repos/${TRACKER_REPO}/issues/${existing}/comments" \
		-d "$(jq -n --rawfile b "$body_file" '{body: $b}')" >/dev/null
	log "openrouter-key-budget-guard: commented on existing ticket ${TRACKER_REPO}#${existing}"
	exit 0
fi

issue="$(api -X POST "${FORGEJO_URL}/api/v1/repos/${TRACKER_REPO}/issues" \
	-d "$(jq -n --arg t "$title" --rawfile b "$body_file" '{title: $t, body: $b}')" \
	| jq -r '.number')"
log "openrouter-key-budget-guard: opened ticket ${TRACKER_REPO}#${issue}"
