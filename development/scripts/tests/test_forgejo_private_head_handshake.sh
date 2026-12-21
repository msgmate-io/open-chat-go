#!/usr/bin/env bash
# Unit tests for the private CI per-head handshake in
# development/scripts/forgejo-api.sh (ci#1248).
#
# The private CI repository owns the asynchronous full-profile suite and reports
# its per-head verdict as `private_ci_tests_<sha8>_{pending,success,failure}` labels on
# the public pull request. The public side CLAIMS the head with `pending` before
# dispatching, so any second event for the same commit (a label event, a re-run,
# a duplicate push notification) must never start a second private run - and a
# verdict that already exists must never be overwritten or released.
#
# Everything below is hermetic: the forgejo_api_* primitives are replaced by a
# in-memory stub, so no network, token or repository is touched.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
# shellcheck source=../forgejo-api.sh
source "${script_dir}/../forgejo-api.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
case_no=0

# --- stub of the Forgejo REST primitives ------------------------------------
# pr-labels.txt  - the labels currently on the pull request (one per line)
# repo-labels.txt - the repository label names (the `ensure` target)
# create.log     - every label the ensure helper created
pr_labels=""
repo_labels=""
create_log=""
stub_get_calls=0
stub_add_calls=0
stub_delete_calls=0
fail_get=""
fail_add=""

reset_stub() {
  pr_labels="$work/pr-labels.txt"
  repo_labels="$work/repo-labels.txt"
  create_log="$work/create.log"
  : >"$pr_labels"
  : >"$repo_labels"
  : >"$create_log"
  stub_get_calls=0
  stub_add_calls=0
  stub_delete_calls=0
  fail_get=""
  fail_add=""
}

forgejo_api_get() {
  local path="$1"
  stub_get_calls=$((stub_get_calls + 1))
  if [ -n "$fail_get" ]; then
    printf 'stub: GET %s rejected\n' "$path" >&2
    return 1
  fi
  # The issue paths are matched first: a `case` glob `*` also matches `/`, so
  # `repos/*/labels?limit=100` would otherwise swallow the issue label list.
  case "$path" in
    repos/*/issues/*/labels?limit=100)
      jq -R -s 'split("\n") | map(select(length > 0)) | map({name: .})' <"$pr_labels"
      ;;
    repos/*/labels?limit=100)
      jq -R -s 'split("\n") | map(select(length > 0)) | map({name: .})' <"$repo_labels"
      ;;
    repos/*/labels/*)
      wanted="${path##*/}"
      if grep -qx "$wanted" "$repo_labels"; then
        printf '{"name":"%s"}\n' "$wanted"
      else
        printf 'stub: GET %s not found\n' "$path" >&2
        return 1
      fi
      ;;
    *)
      printf 'stub: unexpected GET %s\n' "$path" >&2
      return 1
      ;;
  esac
}

forgejo_api_post() {
  local path="$1" body="${2:-}"
  # Issue paths first: a `case` glob `*` also matches `/`, so `repos/*/labels`
  # would otherwise swallow `repos/<owner>/<repo>/issues/<n>/labels`.
  case "$path" in
    repos/*/issues/*/labels)
      stub_add_calls=$((stub_add_calls + 1))
      if [ -n "$fail_add" ]; then
        printf 'stub: POST %s rejected\n' "$path" >&2
        return 1
      fi
      printf '%s\n' "$body" | jq -r '.labels[]' >>"$pr_labels"
      printf '{}\n'
      ;;
    repos/*/labels)
      printf '%s\n' "$body" | jq -r '.name' >>"$create_log"
      printf '%s\n' "$body" | jq -r '.name' >>"$repo_labels"
      printf '{}\n'
      ;;
    *)
      printf 'stub: unexpected POST %s\n' "$path" >&2
      return 1
      ;;
  esac
}

forgejo_api_delete() {
  local path="$1" name tmp
  stub_delete_calls=$((stub_delete_calls + 1))
  case "$path" in
    repos/*/issues/*/labels/*)
      name="${path##*/}"
      tmp="$work/pr-labels.tmp"
      # Drop only the first occurrence, mirroring one label instance.
      awk -v n="$name" 'BEGIN{done=0} { if (!done && $0 == n) { done=1; next } print }' \
        "$pr_labels" >"$tmp"
      mv "$tmp" "$pr_labels"
      ;;
    *)
      printf 'stub: unexpected DELETE %s\n' "$path" >&2
      return 1
      ;;
  esac
}

# --- assertion helpers ------------------------------------------------------
assert_eq() {
  local expected="$1" actual="$2" description="$3"
  case_no=$((case_no + 1))
  if [ "$expected" = "$actual" ]; then
    printf 'ok %d - %s\n' "$case_no" "$description"
  else
    printf 'not ok %d - %s (expected=%q actual=%q)\n' "$case_no" "$description" "$expected" "$actual"
    failures=$((failures + 1))
  fi
}

# assert_claim EXPECTED_RC [EXPECTED_STATE] DESCRIPTION - claims repo#7 for sha
# "$claim_sha" and asserts the exit code plus the printed head state.
assert_claim() {
  local expected_rc="$1" expected_state="$2" description="$3"
  local rc=0 state=""
  state="$(forgejo_private_head_claim "open-chat/open-chat-go" 7 "$claim_sha")" || rc=$?
  assert_eq "$expected_rc" "$rc" "${description} [exit code]"
  assert_eq "$expected_state" "$state" "${description} [printed state]"
}

# simulate_event DESCRIPTION - runs the dispatch decision the public workflow
# step takes (claim -> dispatch on 0, skip on 1, fail on anything else) and
# counts how many private runs would actually start.
dispatched_runs=0
event_errors=0
simulate_event() {
  local rc=0 state=""
  state="$(forgejo_private_head_claim "open-chat/open-chat-go" 7 "$claim_sha")" || rc=$?
  case "$rc" in
    0) dispatched_runs=$((dispatched_runs + 1)) ;;
    1) : ;;
    *) event_errors=$((event_errors + 1)) ;;
  esac
  printf '%s\n' "$state"
}

claim_sha="0123abcd"
repo="open-chat/open-chat-go"

# --- a fresh head is claimed exactly once -----------------------------------
reset_stub
assert_claim 0 "pending" "a fresh head is claimed as pending"
assert_eq "private_ci_tests_0123abcd_pending" "$(tr '\n' ' ' <"$pr_labels" | sed 's/ *$//')" \
  "the claim adds exactly one pending label to the pull request"
assert_eq "private_ci_tests_0123abcd_pending" "$(tr '\n' ' ' <"$create_log" | sed 's/ *$//')" \
  "the per-head label is created in the repository before it is applied"

# The same head a second time (a label-event re-run / a duplicate event) must
# NOT dispatch again and must not duplicate the label.
assert_claim 1 "pending" "a second event for the same head skips dispatch"
assert_eq 1 "$(grep -c '^private_ci_tests_0123abcd_pending$' "$pr_labels")" \
  "the pending label is not duplicated by a repeated claim"
assert_eq 1 "$(grep -c '^private_ci_tests_0123abcd_pending$' "$create_log")" \
  "the per-head repository label is created exactly once"

# --- a verdict for the head is terminal -------------------------------------
reset_stub
printf 'private_ci_tests_0123abcd_success\n' >>"$pr_labels"
assert_claim 1 "success" "a success head never dispatches again"
assert_eq "private_ci_tests_0123abcd_success" "$(tr '\n' ' ' <"$pr_labels" | sed 's/ *$//')" \
  "a success head is left untouched"

reset_stub
printf 'private_ci_tests_0123abcd_failure\n' >>"$pr_labels"
assert_claim 1 "failure" "a failure head never dispatches again"

# --- labels of another commit must never silence a new push -----------------
reset_stub
printf 'private_ci_tests_ffffffff_success\nprivate_ci_tests_eeeeeeee_failure\n' >>"$pr_labels"
assert_claim 0 "pending" "a stale verdict for an older commit does not silence the new head"

# --- a rejected dispatch releases the claim so the head stays retryable ------
reset_stub
assert_claim 0 "pending" "claim before a dispatch that is going to be rejected"
forgejo_private_head_release "$repo" 7 "$claim_sha"
assert_eq "" "$(tr '\n' ' ' <"$pr_labels" | sed 's/ *$//')" \
  "releasing a pending claim removes the pending label"
assert_eq 2 "$stub_delete_calls" "releasing a pending claim removes new and legacy pending labels"
assert_claim 0 "pending" "a released head can be claimed again by the next event"

# A verdict is never released: a rejected late dispatch must not erase a result.
reset_stub
printf 'private_ci_tests_0123abcd_success\n' >>"$pr_labels"
forgejo_private_head_release "$repo" 7 "$claim_sha"
assert_eq "private_ci_tests_0123abcd_success" "$(tr '\n' ' ' <"$pr_labels" | sed 's/ *$//')" \
  "a success verdict is never released"
assert_eq 0 "$stub_delete_calls" "nothing is deleted for a success head"

reset_stub
printf 'private_ci_tests_0123abcd_failure\n' >>"$pr_labels"
forgejo_private_head_release "$repo" 7 "$claim_sha"
assert_eq "private_ci_tests_0123abcd_failure" "$(tr '\n' ' ' <"$pr_labels" | sed 's/ *$//')" \
  "a failure verdict is never released"

reset_stub
forgejo_private_head_release "$repo" 7 "$claim_sha"
assert_eq 0 "$stub_delete_calls" "releasing an unhandled head is a no-op"

# --- read/claim failures are reported, and nothing is dispatched ------------
reset_stub
fail_get="1"
assert_claim 2 "" "an unreadable label list is reported (rc 2), never treated as 'unhandled'"

reset_stub
fail_add="1"
assert_claim 2 "" "a failed claim is reported (rc 2) instead of dispatching an unclaimed run"
assert_eq 0 "$(grep -c '^private_ci_tests_' "$pr_labels" || true)" \
  "a failed claim leaves no half-applied label behind"

# --- legacy labels from an older run stay idempotent ------------------------
reset_stub
printf 'ci-private-passed-0123abcd\n' >>"$pr_labels"
assert_claim 1 "success" "a legacy passed label maps to success without dispatching"
reset_stub
printf 'ci-private-failed-0123abcd\n' >>"$pr_labels"
assert_claim 1 "failure" "a legacy failed label maps to failure without dispatching"

# --- end to end: N events for one head start exactly one private run --------
reset_stub
dispatched_runs=0
event_errors=0
simulate_event >/dev/null   # the original push
simulate_event >/dev/null   # a label event re-running the same head
simulate_event >/dev/null   # a manual re-run of the same head
assert_eq 1 "$dispatched_runs" "three events for one head start exactly one private run"
assert_eq 0 "$event_errors" "no event fails the run while the head is legitimately pending"

# ... and a genuinely new head still gets its own run.
claim_sha="4567cdef"
simulate_event >/dev/null
assert_eq 2 "$dispatched_runs" "a new head dispatches its own private run"
assert_claim 1 "pending" "the new head is pending after its own claim"

# --- the shipped workflow wiring -------------------------------------------
workflow="${repo_root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

wiring_case() {
  local description="$1" pattern="$2"
  case_no=$((case_no + 1))
  if grep -qF -- "$pattern" "$workflow"; then
    printf 'ok %d - %s\n' "$case_no" "$description"
  else
    printf 'not ok %d - %s (missing: %s)\n' "$case_no" "$description" "$pattern"
    failures=$((failures + 1))
  fi
}

if [ ! -f "$workflow" ]; then
  printf 'not ok - the PR CI workflow is missing at %s\n' "$workflow"
  failures=$((failures + 1))
else
  wiring_case "the dispatch step claims the head before dispatching" \
    'forgejo_private_head_claim "${SOURCE_REPO}" "${PR_NUMBER}" "${sha8}"'
  wiring_case "a head that already reports skips the dispatch" \
    'skipping dispatch (idempotent per head)'
  wiring_case "an unreadable claim fails the run instead of double-dispatching" \
    'refusing to dispatch a possibly duplicate private run'
  wiring_case "a rejected dispatch releases the claim" \
    'forgejo_private_head_release "${SOURCE_REPO}" "${PR_NUMBER}" "${sha8}"'
  wiring_case "the claim read-modify-write is serialized per PR" \
    'group: private-ci-claim-${{ github.event.pull_request.number || github.sha }}'
  wiring_case "the claim serialization never cancels a waiting run" \
    'cancel-in-progress: false'
  wiring_case "a private-CI control label event stays gate-only (never re-dispatches)" \
    'Private-CI control label change: gate-only run.'

  # The claim must live *before* the dispatch in the same step: a claim added
  # after the dispatch would still allow a duplicate run. (awk, not
  # `grep | head`, so `set -o pipefail` cannot turn a SIGPIPE into a failure.)
  claim_line="$(awk '/forgejo_private_head_claim "\$\{SOURCE_REPO\}"/ { print NR; exit }' "$workflow")"
  dispatch_line="$(awk '/forgejo_dispatch_payload "\$\{CI_REPO\}" "private-sandbox-tests\.yaml"/ { print NR; exit }' "$workflow")"
  case_no=$((case_no + 1))
  if [ -n "$claim_line" ] && [ -n "$dispatch_line" ] && [ "$claim_line" -lt "$dispatch_line" ]; then
    printf 'ok %d - the claim precedes the private dispatch in the step\n' "$case_no"
  else
    printf 'not ok %d - the claim precedes the private dispatch (claim=%s dispatch=%s)\n' \
      "$case_no" "${claim_line:-none}" "${dispatch_line:-none}"
    failures=$((failures + 1))
  fi

  # Every dispatch path of the private suite must go through a claim: a second
  # `forgejo_dispatch_payload ... private-sandbox-tests.yaml` without one would
  # reintroduce the duplicate.
  dispatch_count="$(grep -cF 'forgejo_dispatch_payload "${CI_REPO}" "private-sandbox-tests.yaml"' "$workflow" || true)"
  case_no=$((case_no + 1))
  if [ "${dispatch_count:-0}" -le 2 ]; then
    printf 'ok %d - at most the original dispatch and its single retry remain\n' "$case_no"
  else
    printf 'not ok %d - unexpected private dispatch call sites (%s)\n' "$case_no" "${dispatch_count:-0}"
    failures=$((failures + 1))
  fi
fi

if [ "$failures" -ne 0 ]; then
  printf 'test_forgejo_private_head_handshake: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf 'test_forgejo_private_head_handshake: OK (%d checks)\n' "$case_no"
