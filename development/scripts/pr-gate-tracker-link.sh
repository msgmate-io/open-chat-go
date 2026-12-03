#!/usr/bin/env bash
# ci#1224: the ci#813 tracker-link rule validated the *format* of a
# `Closes msgmate-io/open-chat-go-ci#<n>` line and nothing else, so a feature PR
# could name an umbrella tracker and, on merge, mark a whole multi-PR effort
# complete while its sibling implementations were still open. All five ci#1207
# candidates carried `Closes msgmate-io/open-chat-go-ci#1207`.
#
# This helper adds the missing half of the rule: resolve the referenced issue and
# refuse it when it carries the `tracker` label. A tracker is closed by its own
# consolidation/final PR, never by a feature PR.
#
# The format half is untouched: the reference must still be a standalone line -
# no bullet, no bold marker, no backtick span, no trailing prose. This helper
# only ever looks at a line the ci#813 rule already accepted.
#
# Fail-safe by design: when the lookup cannot be resolved (404, network, missing
# token, rate limit) the helper degrades to the format-only verdict of ci#813
# instead of turning a GitHub API hiccup into a CI blocker. A silent wrong pass
# is bad; a noisy wrong fail on every API blip is worse.
#
# Usage: pr-gate-tracker-link.sh <pr-body-file>
#
# Environment:
#   PR_GATE_TOKEN           API token (falls back to GH_TOKEN / GITHUB_TOKEN)
#   PR_GATE_API_BASE        API root (default https://api.github.com)
#   PR_GATE_TRACKER_LABELS  space-separated label names that mean "tracker"
#                           (default: "tracker umbrella" - `umbrella` is the
#                           spelling the forge-side merge gate already uses for
#                           the same concept, so both must block)
#
# Exit codes:
#   0  pass - the target is not a tracker, there is no standalone Closes line,
#      or the lookup failed and the rule degraded to format-only
#   1  the standalone Closes line names a tracker issue
#   2  usage error (missing/unreadable body file)
set -uo pipefail

body_file="${1:-}"
if [ -z "$body_file" ] || [ ! -r "$body_file" ]; then
  printf 'usage: %s <pr-body-file>\n' "$(basename "$0")" >&2
  exit 2
fi

# Anchored and exact, identical to the ci#813 rule in .github/workflows/pr-gate.yaml:
# the whole line must be the reference, nothing else.
pattern='Closes msgmate-io/open-chat-go-ci#[0-9]+'
lines="$(grep -Ex "$pattern" "$body_file" || true)"
if [ -z "$lines" ]; then
  echo "no standalone 'Closes msgmate-io/open-chat-go-ci#<n>' line; the ci#813 format rule owns that verdict"
  exit 0
fi

api_base="${PR_GATE_API_BASE:-https://api.github.com}"
token="${PR_GATE_TOKEN:-${GH_TOKEN:-${GITHUB_TOKEN:-}}}"
tracker_labels="${PR_GATE_TRACKER_LABELS:-tracker umbrella}"

auth=()
if [ -n "$token" ]; then
  auth=(-H "Authorization: Bearer $token")
fi

# Every standalone line is checked, not just the first: a body carrying both a
# leaf and a tracker reference must not slip through on ordering. Numbers are
# deduplicated so a repeated reference costs one lookup.
checked=""
verdict=0
while IFS= read -r line; do
  [ -n "$line" ] || continue
  number="${line##*#}"
  case " $checked " in
    *" $number "*) continue ;;
  esac
  checked="$checked $number"

  url="$api_base/repos/msgmate-io/open-chat-go-ci/issues/$number"
  issue_json="$(curl -fsSL --max-time 20 \
    -H 'Accept: application/vnd.github+json' \
    -H 'X-GitHub-Api-Version: 2022-11-28' \
    ${auth[@]+"${auth[@]}"} \
    "$url" 2>/dev/null)"
  rc=$?

  if [ "$rc" -ne 0 ] || [ -z "$issue_json" ]; then
    echo "::warning title=PR Gate::could not resolve msgmate-io/open-chat-go-ci#${number} (lookup exit ${rc}); keeping the format-only ci#813 verdict for that line (ci#1224)"
    continue
  fi

  # Prefer jq (present in CI); fall back to a narrow grep so the helper still
  # works in a bare sandbox. Both only ever read label names.
  labels=""
  if command -v jq >/dev/null 2>&1; then
    labels="$(printf '%s' "$issue_json" | jq -r '(.labels // [])[] | if type == "object" then .name else . end' 2>/dev/null || true)"
  fi
  if [ -z "$labels" ]; then
    labels="$(printf '%s' "$issue_json" \
      | grep -o '"labels"[[:space:]]*:[[:space:]]*\[[^]]*\]' \
      | grep -o '"name"[[:space:]]*:[[:space:]]*"[^"]*"' \
      | sed 's/.*"\([^"]*\)"$/\1/' || true)"
  fi

  for want in $tracker_labels; do
    if printf '%s\n' "$labels" | grep -Fxiq "$want"; then
      echo "::error title=PR Gate::the line '${line}' names msgmate-io/open-chat-go-ci#${number}, which is a '${want}' issue (ci#1224)"
      echo "A tracker is closed by its own consolidation/final PR, never by a feature PR: linking it here would mark the whole multi-PR effort complete on merge while its sibling PRs are still open."
      echo "Reference the leaf issue this PR implements instead - one standalone line, e.g. 'Closes msgmate-io/open-chat-go-ci#<leaf>'."
      verdict=1
      break 2
    fi
  done

  echo "linked issue msgmate-io/open-chat-go-ci#${number} is not a tracker (labels: $(printf '%s' "$labels" | tr '\n' ',' | sed 's/,$//;s/^$/(none)/'))"
done <<EOF
$lines
EOF

exit "$verdict"
