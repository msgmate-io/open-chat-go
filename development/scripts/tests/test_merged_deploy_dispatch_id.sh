#!/usr/bin/env bash
# Hermetic checks for the merged-CI deploy dispatch id (ci#1305).
#
# One `main` merge raises TWO runs of run-pr-ci-tests-and-deployments.yaml -
# `pull_request: closed` and the `push` to `main`, about a second apart, with
# the same SHA. Both reach `dispatch-merged-ci-deployment`, so the dispatch id
# that is handed to the private deploy-trigger workflow MUST be a function of the
# deployed SHA. A `github.run_id`-keyed id gave each arm its own deploy-trigger
# concurrency group, its own deploy-approval ticket and its own inner deploy
# run; the private repository's per-deployment concurrency then cancelled one of
# them and the losing ticket reported a bogus "failed" (ci#1305: ticket for
# `ci-merged-12767-1` while `ci-merged-12764-1` deployed the very same SHA).
#
# The assertions below are textual on purpose: the id derivation lives in a
# workflow shell step, which cannot be sourced, so we pin the invariant that
# keeps the two arms converging.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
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

[ -f "$workflow" ] || { echo "not ok 1 - missing ${workflow}"; exit 1; }

# The CI dispatch id must not be derived from the run identity: that is what
# created two groups/tickets/deploy runs for one merge.
if grep -q 'DISPATCH_RUN_ID: ci-merged-${{ github.run_id }}' "$workflow"; then
  fail "merged CI dispatch id must not be keyed on github.run_id"
else
  ok "merged CI dispatch id is not keyed on github.run_id"
fi

if grep -q '^      DISPATCH_RUN_ID_PREFIX: ci-merged$' "$workflow"; then
  ok "merged CI dispatch id carries the ci-merged prefix"
else
  fail "merged CI dispatch id prefix (DISPATCH_RUN_ID_PREFIX: ci-merged) is missing"
fi

# Both the `pull_request: closed` arm and the `push` arm resolve `target_ref`
# from the promotion SHA, so deriving the id from it makes the arms converge.
if grep -qE 'dispatch_run_id="\$\{DISPATCH_RUN_ID_PREFIX\}-\$\(printf .%s. "\$target_ref"' "$workflow"; then
  ok "merged CI dispatch id is derived from the deployed SHA (target_ref)"
else
  fail "merged CI dispatch id must be derived from \$target_ref"
fi

if grep -q 'echo "dispatch_run_id=${dispatch_run_id}" >> "$GITHUB_OUTPUT"' "$workflow"; then
  ok "merged CI dispatch id is exported to the guard step outputs"
else
  fail "merged CI dispatch id must be exported via \$GITHUB_OUTPUT"
fi

# The payload must carry the SHA-keyed id, not the job env from an earlier era.
if grep -q -- '--arg dispatchRunId "${{ steps.guard.outputs.dispatch_run_id }}"' "$workflow"; then
  ok "deploy-trigger payload uses the SHA-keyed dispatch id"
else
  fail "deploy-trigger payload must use steps.guard.outputs.dispatch_run_id"
fi

# --- the derivation itself, replayed on the two real arms -------------------
# Same merge, two events: identical target_ref -> identical id.
derive() {
  local target_ref="$1"
  printf '%s-%s' "ci-merged" "$(printf '%s' "$target_ref" | cut -c1-12)"
}

sha="7249bade116ffa480956e62987cb46b9ae70d78d"
id_pr_arm="$(derive "$sha")"
id_push_arm="$(derive "$sha")"
if [ "$id_pr_arm" = "$id_push_arm" ] && [ "$id_pr_arm" = "ci-merged-7249bade116f" ]; then
  ok "both merge arms derive the same 12-char SHA-keyed dispatch id"
else
  fail "merge arms diverged: ${id_pr_arm} vs ${id_push_arm}"
fi

# A different SHA must still produce a different id (no over-collapsing).
if [ "$(derive 0000000000000000000000000000000000000000)" != "$id_pr_arm" ]; then
  ok "distinct SHAs keep distinct dispatch ids"
else
  fail "distinct SHAs must not collapse onto one dispatch id"
fi

if [ "$failures" -ne 0 ]; then
  printf '\n%d check(s) failed\n' "$failures"
  exit 1
fi
printf '\nall %d checks passed\n' "$case_no"
