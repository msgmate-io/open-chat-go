#!/usr/bin/env bash
# Regression tests for the `main` -> `production` promotion PR labels in
# .forgejo/workflows/run-pr-ci-tests-and-deployments.yaml (ci#1300).
#
# The production promotion PR used to be opened with an empty label set and the
# labels were attached afterwards with a bare
# `POST /issues/<n>/labels`. Label events are excluded from
# `pull_request.types` (ci#1267), so nothing ever retriggered the run and the
# promotion landed on a PR whose CI snapshot had no automated labels at all:
# every suite was skipped (PR #55).
#
# These assertions pin the shape that fixes it, hermetically (the workflow file
# is parsed as text; no network, token or repository is touched):
#
#   * the automated label set is resolved once into ids and names, and an empty
#     repository label set fails the step loudly instead of silently skipping,
#   * the promotion PR is created with the labels inline in the create body, so
#     the first `opened` payload already carries the snapshot,
#   * an existing promotion PR is refreshed in place (PATCH) instead of being
#     closed and recreated, which would cancel its labelled run (ci#833 / G2),
#   * a refresh only tops up the labels that are actually missing,
#   * the label set is read back and a still-incomplete set is a hard `::error::`
#     failure,
#   * the step neither re-dispatches the workflow (that runs the merged-deploy
#     arm, a real deployment) nor closes/reopens the PR (that lands in the
#     merged-deploy cancellation group).
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
workflow="${PR_CI_WORKFLOW:-${repo_root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
case_no=0

check() {
  # check <description> <command...>
  local description="$1"
  shift
  case_no=$((case_no + 1))
  if "$@"; then
    printf 'ok %d - %s\n' "$case_no" "$description"
  else
    printf 'not ok %d - %s\n' "$case_no" "$description" >&2
    failures=$((failures + 1))
  fi
}

check_contains() {
  # check_contains <description> <needle> : needle must appear in the step text
  local description="$1" needle="$2"
  case_no=$((case_no + 1))
  if grep -qF -- "$needle" "${work}/step.txt"; then
    printf 'ok %d - %s\n' "$case_no" "$description"
  else
    printf 'not ok %d - %s (missing: %s)\n' "$case_no" "$description" "$needle" >&2
    failures=$((failures + 1))
  fi
}

check_absent() {
  # check_absent <description> <needle> : needle must NOT appear in the step text
  local description="$1" needle="$2"
  case_no=$((case_no + 1))
  if grep -qF -- "$needle" "${work}/step.txt"; then
    printf 'not ok %d - %s (found: %s)\n' "$case_no" "$description" "$needle" >&2
    failures=$((failures + 1))
  else
    printf 'ok %d - %s\n' "$case_no" "$description"
  fi
}

if [ ! -f "$workflow" ]; then
  printf 'test_production_promotion_pr_labels: FAILED (workflow not found: %s)\n' "$workflow" >&2
  exit 1
fi

# Slice the `Open or refresh main to production promotion PR` step out of the
# workflow and join its line continuations, so assertions can look at the final
# shell text instead of the YAML wrapping.
step_marker='- name: Open or refresh main to production promotion PR'
awk -v marker="$step_marker" '
  index($0, marker) { in_step = 1; print; next }
  in_step && /^      - name:/ { in_step = 0 }
  in_step && /^    [a-z#]/ { in_step = 0 }
  in_step { print }
' "$workflow" | awk '
  { line = $0
    if (sub(/\\$/, "", line)) { pending = pending line " "; next }
    print pending line; pending = ""
  }
  END { if (pending != "") print pending }
' >"${work}/step.txt"

case_no=$((case_no + 1))
if [ -s "${work}/step.txt" ]; then
  printf 'ok %d - the production promotion step is present and non-empty\n' "$case_no"
else
  printf 'not ok %d - the production promotion step was not found (marker: %s)\n' \
    "$case_no" "$step_marker" >&2
  failures=$((failures + 1))
fi

# A step that cannot be found would make every following assertion vacuous.
if [ ! -s "${work}/step.txt" ]; then
  printf 'test_production_promotion_pr_labels: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi

# 1. The automated label set is resolved once, into ids (for the create body) and
#    names (for the read-back comparison).
check_contains 'resolves the automated label set once into automated_label_set' \
  'automated_label_set="$(curl'
check_contains 'derives the label ids used by the create body' \
  'label_ids="$(printf'
check_contains 'derives the expected label names used by the verification' \
  'expected_labels="$(printf'
check_contains 'restricts the label set to the automated promotion labels' \
  'select(.name as $n | $want | index($n))'
check_contains 'fails loudly when the repository defines no automated label' \
  '::error::'

# 2. The labels go into the create body, so the very first `opened` payload
#    carries the snapshot that selects the suites.
check_contains 'sends the labels inline in the promotion PR create body' \
  'labels: $labels'

# 3. An open promotion PR is refreshed in place instead of closed and recreated.
check_contains 'refreshes the open promotion PR with a PATCH' \
  '-X PATCH'
check_absent 'never closes the promotion PR to recreate it' \
  '"state": "closed"'

# 4. The top-up only POSTs the labels that are actually missing.
check_contains 'computes the labels the promotion PR is missing' \
  'missing_labels="$(jq'
check_contains 'tops up only the missing labels' \
  'add_labels "${pr_number}" "${missing_labels}"'
check_absent 'never re-POSTs the full automated label set blindly' \
  'add_labels "${pr_number}" "${expected_labels}"'

# 5. The applied label set is read back and an incomplete set fails the step.
check_contains 'reads the applied labels back' \
  'verified_labels="$(curl'
check_contains 'compares the read-back labels against the expected set' \
  'still_missing="$(jq'
check_contains 'fails the step when the labels are still incomplete' \
  'if [ "${still_missing}" != "[]" ]; then'

# 6. No re-dispatch and no close/reopen: a dispatch of this workflow runs the
#    merged-deploy arm (a real deployment) and closed/reopened land in the
#    merged-deploy cancellation group.
check_absent 'never re-dispatches the workflow from the promotion step' \
  '/dispatches'
check_absent 'never reopens the promotion PR' \
  '/reopen'

if [ "$failures" -ne 0 ]; then
  printf 'test_production_promotion_pr_labels: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf 'test_production_promotion_pr_labels: OK (%d checks)\n' "$case_no"
