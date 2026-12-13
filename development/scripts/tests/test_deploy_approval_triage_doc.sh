#!/usr/bin/env bash
# Hermetic checks for the deploy-approval triage section of DEVELOPMENT.md
# (ci#1316).
#
# ci#1316 was a `[Deploy approval] ci ...` ticket whose deploy failed on two
# targets (runs 13020, 13025). The doc claimed three things about such tickets
# that are simply not true, and each one sends a triaging agent down the wrong
# path:
#
#   1. "closes the issue itself once the deploy settles" - `deploy-trigger.yaml`
#      closes the ticket only when *every* target reported success; a failed
#      target leaves the ticket OPEN with a `failed` verdict comment. An open
#      approval ticket therefore means "red deploy", not "nobody closed it".
#   2. `ci-merged-<run_id>-<run_attempt>` - the CI dispatch id is keyed on the
#      deployed SHA (`ci-merged-<sha12>`, ci#1305), and the trigger appends
#      `-<deployment>` for the per-target run.
#   3. "list them with `state=closed`" - that search hides exactly the failed
#      dispatches it is supposed to find, because a failure keeps the ticket
#      open.
#
# The assertions are textual on purpose: the semantics live in the CI
# repository's `deploy-trigger.yaml` (not vendored here), so the doc is the only
# artefact this repository can pin, plus the id derivation that IS in this
# repository.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
doc="${repo_root}/DEVELOPMENT.md"
workflow="${repo_root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

failures=0
case_no=0

fail() {
  case_no=$((case_no + 1))
  printf 'not ok %d - %s\n' "$case_no" "$1"
  failures=$((failures + 1))
}

ok() {
  case_no=$((case_no + 1))
  printf 'ok %d - %s\n' "$case_no" "$1"
}

for f in "$doc" "$workflow"; do
  [ -f "$f" ] || { echo "not ok 1 - missing ${f}"; exit 1; }
done

# Isolate the deploy-approval section so an unrelated bullet elsewhere in the
# doc cannot satisfy (or break) these checks.
section="$(awk '/^## Deploy-approval dispatch tickets/ {inside = 1} inside && /^## / && !/^## Deploy-approval dispatch tickets/ {exit} inside' "$doc")"
if [ -n "$section" ]; then
  ok "DEVELOPMENT.md keeps a deploy-approval dispatch section"
else
  fail "DEVELOPMENT.md lost its deploy-approval dispatch section"
  section="$(cat "$doc")"
fi

# 1. A failed target leaves the ticket open; the doc must say so.
if printf '%s' "$section" | grep -q 'only when every target deployed'; then
  ok "doc states the trigger closes the ticket only on full success"
else
  fail "doc must state that a failed target leaves the approval ticket open"
fi

if printf '%s' "$section" | grep -q 'leaves the issue \*\*open\*\*'; then
  ok "doc states a failed target leaves the issue open"
else
  fail "doc must say a failed target leaves the issue open"
fi

# ... and it must not drift back to the "settles/closed" story it had before.
if printf '%s' "$section" | grep -q 'closes the issue itself once the deploy settles'; then
  fail "doc regressed to 'closes the issue once the deploy settles'"
else
  ok "doc no longer claims the ticket always settles to closed"
fi

if printf '%s' "$section" | grep -q 'nothing closes the approval issue'; then
  fail "doc regressed to the 'a manual id never closes the ticket' story"
else
  ok "doc no longer blames a manual dispatch id for an open ticket"
fi

# 2. The verdict query must not be restricted to closed tickets.
if printf '%s' "$section" | grep -q 'data-urlencode state=all'; then
  ok "doc queries verdicts with state=all"
else
  fail "verdict query must use state=all (state=closed hides failed dispatches)"
fi

if printf '%s' "$section" | grep -q 'data-urlencode state=closed'; then
  fail "doc regressed to a state=closed-only verdict query"
else
  ok "doc does not restrict the verdict query to closed tickets"
fi

# The doc must name both verdicts, since only one of them closes the ticket.
if printf '%s' "$section" | grep -q 'finished: \*\*failed\*\*'; then
  ok "doc documents the failed verdict comment"
else
  fail "doc must document the 'finished: **failed**' verdict comment"
fi

# 3. The CI dispatch id shape documented here is derived in the workflow; pin
#    both ends so the doc and the workflow cannot disagree.
if grep -q '^      DISPATCH_RUN_ID_PREFIX: ci-merged$' "$workflow" &&
  grep -q "dispatch_run_id=\"\${DISPATCH_RUN_ID_PREFIX}-\$(printf '%s' \"\$target_ref\" | cut -c1-12)\"" "$workflow"; then
  if printf '%s' "$section" | grep -q 'ci-merged-<sha12>'; then
    ok "doc's ci-merged-<sha12> id matches the SHA-keyed workflow derivation"
  else
    fail "doc must describe the CI dispatch id as ci-merged-<sha12>"
  fi
else
  fail "workflow no longer derives the CI dispatch id from the first 12 SHA chars"
fi

if printf '%s' "$section" | grep -q 'ci-merged-<run_id>-<run_attempt>'; then
  fail "doc regressed to the run-keyed ci-merged-<run_id>-<run_attempt> id"
else
  ok "doc no longer documents a run-keyed ci-merged id"
fi

# The per-target suffix is what the approval tickets actually show.
if printf '%s' "$section" | grep -q -- '-<deployment>'; then
  ok "doc explains the -<deployment> suffix on the per-target run"
else
  fail "doc must explain the -<deployment> suffix appended per target"
fi

if [ "$failures" -ne 0 ]; then
  printf '\n%d check(s) failed\n' "$failures"
  exit 1
fi
printf '\nall %d checks passed\n' "$case_no"
