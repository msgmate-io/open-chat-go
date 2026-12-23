#!/usr/bin/env bash
# Regression tests for the `dev` -> `main` promotion hop (ci#1367).
#
# The hop - job `open-dev-to-main-promotion-pr` in
# `.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml` - is the ONLY
# deployment path to ci.msgmate.io: it opens/refreshes the single
# `[Dev promotion]` PR and the merge of that PR is what deploys. On the r118
# consolidation it died at "Set up job" in ~1s on three consecutive runs
# (14117/14120/14121: the dev push plus two `callback_action=dev_promotion_hop`
# re-drives), so there was no PR, no preview deployment, and nothing but a red
# job said so.
#
# Two failure classes are pinned here:
#   1. the job must stay *runnable*: no job-level `concurrency:` (a runner-side
#      "Set up job" rejection on Forgejo) and a job-level `if:` that is purely
#      event-based (Forgejo does not evaluate `needs.*` at job level reliably);
#   2. a hop that produces nothing must be *visible*: the divergence guard runs
#      `always()` and fails loudly, it always knows the merge target (event
#      fallback) instead of silently skipping, and the hop itself fails loudly
#      when its merge target is missing.
#
# The shipped step shells are extracted by anchor and executed against a stub
# `curl`, so the duplicate-closing / label-repair / error behaviour is tested as
# it ships rather than as a copy of it.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
workflow="${repo_root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
case_no=0

pass() { case_no=$(( case_no + 1 )); printf 'ok %d - %s\n' "$case_no" "$1"; }
fail() {
  case_no=$(( case_no + 1 ))
  printf 'not ok %d - %s\n' "$case_no" "$1"
  failures=$(( failures + 1 ))
}

assert_eq() { # <expected> <actual> <description>
  if [ "$1" = "$2" ]; then pass "$3"; else fail "$3 (expected=$1 actual=$2)"; fi
}

assert_contains() { # <haystack> <needle> <description>
  case "$1" in
    *"$2"*) pass "$3" ;;
    *) fail "$3 (missing: $2)" ;;
  esac
}

assert_missing() { # <haystack> <needle> <description>
  case "$1" in
    *"$2"*) fail "$3 (found: $2)" ;;
    *) pass "$3" ;;
  esac
}

# --- extract the shipped step shells ----------------------------------------
# Anchored on the step name, then on its `run: |` block. Step bodies are
# indented by 10 spaces; the block scalar strips exactly that indentation, so
# the extraction does too (a heredoc terminator has to end up at column 0). A
# moved anchor yields an empty extraction, which fails loudly below instead of
# passing on nothing.
extract_raw() { # <step name>
  awk -v anchor="- name: $1" '
    $0 == "      " anchor { step = 1; next }
    step && !run && /^        run: \|/ { run = 1; next }
    run {
      if ($0 ~ /^[[:space:]]*$/) { print ""; next }
      match($0, /^ */)
      if (RLENGTH < 10) { exit }
      line = substr($0, 11)
      print line
    }
  ' "$workflow"
}

# `${{ ... }}` templates become a literal token: the shell text is not rendered
# here (ci#1207 - a template inside a `${VAR:-fallback}` expansion is not even
# valid bash) and every value the tests need arrives through the environment.
templated() { printf '%s\n' "$1" | sed 's/\${{[^}]*}}/ci1367-template/g'; }

open_raw="$(extract_raw 'Open or refresh dev to main promotion PR')"
converge_raw="$(extract_raw 'Converge on exactly one dev to main promotion PR')"
guard_raw="$(extract_raw 'Assert a dev/main divergence has an open promotion PR')"

open_block="$(templated "$open_raw")"
converge_block="$(templated "$converge_raw")"
guard_block="$(templated "$guard_raw")"

for pair in "open:${open_block}" "converge:${converge_block}" "guard:${guard_block}"; do
  name="${pair%%:*}"
  body="${pair#*:}"
  if [ -n "$body" ]; then
    pass "${name} step shell extracted from the workflow"
  else
    fail "${name} step shell extracted from the workflow (anchor moved?)"
  fi
done

# --- job shape: the job must not be rejected during "Set up job" ------------
job_block="$(
  awk '
    /^  open-dev-to-main-promotion-pr:/ { job = 1; print; next }
    job && /^  [A-Za-z0-9_-]+:$/ { exit }
    job { print }
  ' "$workflow"
)"
if [ -n "$job_block" ]; then
  pass "promotion job block extracted from the workflow"
else
  fail "promotion job block extracted from the workflow (anchor moved?)"
fi

# ci#1367: the job-level `concurrency` block is what made the runner reject this
# job at "Set up job" on three consecutive dev pushes. Serialisation belongs to
# the `Converge on exactly one dev to main promotion PR` step; an `environment:`
# is the same class of setup-time gate.
assert_missing "$job_block" "    concurrency:" \
  "promotion job carries no job-level concurrency block (ci#1367)"
assert_missing "$job_block" "    environment:" \
  "promotion job carries no job-level environment block (ci#1367)"
assert_contains "$job_block" "Converge on exactly one dev to main promotion PR" \
  "in-step serialisation replaces the job-level lock"
# ci#1367: the hop only talks to the Forgejo API. It must not pay for (and be
# taken down by) a docker/buildx/compose download prologue on the way in.
assert_contains "$job_block" "Ensure hop prerequisites" \
  "hop verifies jq/curl instead of installing a toolchain"
assert_missing "$job_block" "download.docker.com" \
  "hop does not download a docker release (ci#1367)"
assert_contains "$job_block" "apt-get install -y -qq jq" \
  "hop provisions jq when the runner image lacks it (ci#1367)"
assert_missing "$job_block" "apt-get install -y -qq docker" \
  "hop still does not boot a CI toolchain it does not use (ci#1367)"

# NOTE: the extractor must read the stream to EOF. An `exit` inside a
# `printf | awk` pipeline closes the read end while `printf` is still writing,
# the producer takes SIGPIPE, and `set -o pipefail` turns the whole extraction
# into exit 141 - which the gate reports as a red `Pin Freshness Gate` after a
# handful of passing checks (observed in CI on 2026-12-14). Clearing the flag
# stops the printing at the same line without killing the producer.
job_if="$(
  # here-string, not a pipe: awk exits early and would SIGPIPE the writer,
  # which pipefail turns into a fatal 141 (ci#1611).
  awk '
    /^    if: \|/ { cond = 1; next }
    cond && /^    [A-Za-z_-]+:/ { cond = 0 }
    cond { print }
  ' <<<"$job_block"
)"
if [ -n "$job_if" ]; then
  pass "promotion job-level if block extracted"
else
  fail "promotion job-level if block extracted (anchor moved?)"
fi

# Forgejo re-evaluates `needs.*` after a job starts and then cancels it, so the
# job gate must be event-only; the merge target is decided inside the step.
assert_missing "$job_if" "needs." \
  "promotion job-level if is event-only, no needs.* (ci#1367)"
assert_contains "$job_if" "base.ref == 'dev'" "job-level if covers a merge into dev"
assert_contains "$job_if" "refs/heads/dev" "job-level if covers a push to dev"
assert_contains "$job_if" "callback_action == 'dev_promotion_hop'" \
  "job-level if covers the dev_promotion_hop re-drive"
# ci#1386: the promotion merge's push to `main` must re-open the hop in the
# same run, so the PR is closed only for the duration of the merge.
assert_contains "$job_if" "refs/heads/main" \
  "job-level if covers the push to main produced by a promotion merge (ci#1386)"
assert_contains "$job_block" "needs: [resolve-merged-deployment]" \
  "promotion job still depends on resolve-merged-deployment"

# ci#1207: a `needs.*.outputs` template interpolated into the `run:` body is
# substituted into the shell text; the merge target must arrive via `env:`.
assert_contains "$job_block" \
  'MERGE_TARGET: ${{ needs.resolve-merged-deployment.outputs.merge_target }}' \
  "promotion step receives merge_target through env"
assert_missing "$open_raw" '${{ needs.' \
  "open step shell text carries no needs.* interpolation (ci#1207)"
assert_missing "$guard_raw" '${{ needs.' \
  "guard step shell text carries no needs.* interpolation (ci#1207)"
assert_contains "$open_block" '::error::' \
  "a missing merge target reports ::error:: instead of skipping"
assert_contains "$open_block" 'exit 1' \
  "a missing merge target fails the hop step"
# ci#1386: Forgejo answers `pulls?...&head=<owner>:<branch>` with HTTP 200 and an
# EMPTY list, so a sweep that trusts that filter concludes "no open promotion PR"
# while the PR it just refreshed sits open - and the hop reds on every dev push
# (run 16312, job 86485). The sweep must list and filter locally.
assert_missing "$converge_block" 'head=${REPO_OWNER}' \
  "converge does not rely on the GitHub-only head filter (Forgejo returns an empty list)"
assert_contains "$converge_block" 'pulls?state=open&per_page=50' \
  "converge lists the open PRs without host-specific filters"

# --- guard shape: a dead hop must be visible --------------------------------
guard_job="$(
  awk '
    /^  dev-promotion-divergence-guard:/ { job = 1; print; next }
    job && /^  [A-Za-z0-9_-]+:$/ { exit }
    job { print }
  ' "$workflow"
)"
if [ -n "$guard_job" ]; then
  pass "divergence guard job block extracted from the workflow"
else
  fail "divergence guard job block extracted from the workflow (anchor moved?)"
fi
guard_if="$(
  # here-string, not a pipe (ci#1611): early awk exit must not SIGPIPE.
  awk '
    /^    if: \|/ { cond = 1; next }
    cond && /^    [A-Za-z_-]+:/ { cond = 0 }
    cond { print }
  ' <<<"$guard_job"
)"
if [ -n "$guard_if" ]; then
  pass "guard job-level if block extracted"
else
  fail "guard job-level if block extracted (anchor moved?)"
fi
assert_contains "$guard_if" "always()" \
  "guard runs always(), even when the hop job was rejected at setup"
assert_missing "$guard_if" "needs." \
  "guard job-level if is event-only, no needs.* (ci#1367)"
assert_contains "$guard_if" "base.ref == 'dev'" \
  "guard is scoped to a merge into dev"
assert_contains "$guard_if" "refs/heads/dev" "guard is scoped to a push to dev"
assert_contains "$guard_if" "callback_action == 'dev_promotion_hop'" \
  "guard is scoped to the dev_promotion_hop re-drive"
assert_contains "$guard_if" "refs/heads/main" \
  "guard also watches the push to main a promotion merge produces (ci#1386)"
assert_contains "$guard_job" "needs: [resolve-merged-deployment, open-dev-to-main-promotion-pr]" \
  "guard depends on the hop job it watches"
assert_contains "$guard_job" \
  'PROMOTION_JOB_RESULT: ${{ needs.open-dev-to-main-promotion-pr.result }}' \
  "guard learns the hop job result through env, not shell interpolation"
assert_contains "$guard_block" '::error::Dead dev -> main hop' \
  "guard fails loudly on a dead hop"
assert_contains "$guard_block" 'callback_action=dev_promotion_hop' \
  "guard names the supported re-drive"

# --- workflow hygiene: no literal dotted template marker --------------------
# ci#1367 root cause: Forgejo scans every `run:` body of the file for a template
# marker and parses what follows as an expression. A placeholder that starts
# with a dot - previously written out inside two explanatory comments - lexes as
# a variable access beginning with '.', so the run step fails with
# "unexpected token '.'" and the runner marks the whole JOB "not usable". That
# is the "Set up job" abort in ~1s on run 14117/14120/14121, and it is why the
# hop produced no PR and no preview deployment. It must never come back, in any
# job of any workflow: keep the markers out of `run:` bodies entirely (write
# "expression template" instead) and decide from `env:`.
dotted_markers="$(grep -rn '\${{[[:space:]]*\.' \
  "$repo_root/.forgejo/workflows/" || true)"
assert_eq "" "$dotted_markers" \
  "no workflow carries a literal dotted template marker (ci#1367)"

# --- dynamic: run the shipped shells against a stub API ---------------------
mkdir -p "$work/bin" "$work/fixture"

cat >"$work/bin/curl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
method=GET
url=""
want_method=0
for arg in "$@"; do
  if [ "$want_method" = "1" ]; then method="$arg"; want_method=0; continue; fi
  case "$arg" in
    -X) want_method=1 ;;
    http://*|https://*) url="$arg" ;;
  esac
done
printf '%s %s\n' "$method" "$url" >>"${CI1367_CURL_LOG:?}"
fixture="${CI1367_FIXTURE:?}"
target="${url%%\?*}"
case "$target" in
  */compare/main...dev) cat "$fixture/compare.json" ;;
  */git/refs/heads/dev) cat "$fixture/ref.json" ;;
  */pulls)
    # Accept both fixture shapes: a list of open PRs, or the single PR written
    # by `promotion_pr`. Forgejo answers with a list; normalise here so a case
    # writes the shape it cares about.
    if [ "$method" = "POST" ]; then
      echo '{"number":99}'
    else
      jq -s 'if length == 1 and (.[0] | type) != "array" then . else .[0] end' \
        "$fixture/pulls.json"
    fi
    ;;
  # Forgejo answers a label LIST with an array; the create/repair POSTs ignore
  # the body, so one shape serves both.
  */labels) echo '[]' ;;
  *)
    if [[ "$target" =~ /pulls/[0-9]+$ ]]; then cat "$fixture/pr.json"; else echo '{}'; fi
    ;;
esac
STUB
chmod +x "$work/bin/curl"

export PATH="$work/bin:$PATH"
export GITHUB_API_URL="https://ci.invalid/api/v1"
export GITHUB_SERVER_URL="https://ci.invalid"
export CI1367_CURL_LOG="$work/curl.log"
export CI1367_FIXTURE="$work/fixture"
export PR_TOKEN="ci1367-token"
export REPOSITORY="open-chat/open-chat-go"
export REPO_OWNER="open-chat"
export SERVER_URL="git.msgmate.io"

out=""
rc=0
run_step() { # <shell file>
  : >"$CI1367_CURL_LOG"
  set +e
  out="$(bash "$1" 2>&1)"
  rc=$?
  set -e
}

fixture_compare() { # <ahead_by>
  jq -n --argjson ahead "$1" \
    '{ahead_by: $ahead, total_commits: $ahead,
      commits: [{sha: "1111111111111111111111111111111111111111",
                 commit: {message: "chore: consolidate ci#1367"}}]}' \
    >"$CI1367_FIXTURE/compare.json"
  jq -n '[{ref: "refs/heads/dev", object: {sha: "1111111111111111111111111111111111111111"}}]' \
    >"$CI1367_FIXTURE/ref.json"
}
promotion_pr() { # <number> [label...]
  local number="$1"; shift
  local labels='[]'
  local label
  for label in "$@"; do
    labels="$(jq -c --arg l "$label" '. + [{name: $l}]' <<<"$labels")"
  done
  jq -n --argjson number "$number" --argjson labels "$labels" \
    '{number: $number, state: "open", title: "[Dev promotion] dev -> main",
      head: {ref: "dev", sha: "1111111111111111111111111111111111111111"},
      base: {ref: "main"}, labels: $labels}'
}

printf '%s\n' "$guard_block" >"$work/guard.sh"
printf '%s\n' "$converge_block" >"$work/converge.sh"
printf '%s\n' "$open_block" >"$work/open.sh"

export MERGE_TARGET="dev"
export EVENT_BASE_REF=""
export EVENT_REF_NAME="dev"
export PROMOTION_JOB_RESULT="skipped"

# 1. dev ahead of main, no promotion PR: the guard goes red instead of silent.
fixture_compare 2
echo '[]' >"$CI1367_FIXTURE/pulls.json"
run_step "$work/guard.sh"
assert_eq 1 "$rc" "guard fails when dev is ahead of main with no promotion PR"
assert_contains "$out" "::error::Dead dev -> main hop" "guard names the dead hop"
assert_contains "$out" "callback_action=dev_promotion_hop" \
  "guard names the supported re-drive"

# 2. one open, correctly labelled promotion PR: green.
fixture_compare 2
promotion_pr 7 test e2e deploy sandbox-test >"$CI1367_FIXTURE/pulls.json"
run_step "$work/guard.sh"
assert_eq 0 "$rc" "guard passes on a live hop"
assert_contains "$out" "hop is alive" "guard reports the live hop"

# 3. the promotion PR lost a deploy label: red (that PR would not deploy).
promotion_pr 7 test e2e >"$CI1367_FIXTURE/pulls.json"
run_step "$work/guard.sh"
assert_eq 1 "$rc" "guard fails when the promotion PR lost deploy/sandbox-test"
assert_contains "$out" "missing the automated label(s) deploy sandbox-test" \
  "guard names the labels the promotion PR is missing"

# 4. dev not ahead of main: nothing to promote, nothing to complain about.
fixture_compare 0
echo '[]' >"$CI1367_FIXTURE/pulls.json"
run_step "$work/guard.sh"
assert_eq 0 "$rc" "guard passes when dev is not ahead of main"

# 5. ci#1367: no resolved merge target (the hop's upstream job failed or was
#    rejected at "Set up job") but the event itself is a dev push. The guard
#    must still check instead of skipping - this is exactly the r118 state.
fixture_compare 4
echo '[]' >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="" EVENT_BASE_REF="" EVENT_REF_NAME="dev" run_step "$work/guard.sh"
assert_eq 1 "$rc" "guard checks the hop when the merge target is missing but the event is a dev push"
assert_contains "$out" "::error::Dead dev -> main hop" \
  "guard reports the dead hop from the event fallback"

# 6. no merge target and no dev event: genuinely not ours, skip quietly.
fixture_compare 4
echo '[]' >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="" EVENT_BASE_REF="feat/some-feature" EVENT_REF_NAME="feat/some-feature" \
  run_step "$work/guard.sh"
assert_eq 0 "$rc" "guard skips a run that is not a dev hop"

# 7. converge: dev ahead, no PR. Fails loudly - the state the r118 run left.
fixture_compare 3
echo '[]' >"$CI1367_FIXTURE/pulls.json"
run_step "$work/converge.sh"
assert_eq 1 "$rc" "converge fails when dev is ahead of main with no promotion PR"
assert_contains "$out" "::error::dev is 3 commit(s) ahead of main but no open [Dev promotion] PR" \
  "converge names the missing PR and the divergence"

# 8. converge: two promotion PRs (the open-chat-go#92/#93 duplicate). Keep the
#   oldest, close the other, never leave two deployment paths open.
fixture_compare 3
{
  promotion_pr 5 test e2e deploy sandbox-test
  promotion_pr 9 test e2e deploy sandbox-test
} | jq -s '.' >"$CI1367_FIXTURE/pulls.json"
promotion_pr 5 test e2e deploy sandbox-test >"$CI1367_FIXTURE/pr.json"
run_step "$work/converge.sh"
assert_eq 0 "$rc" "converge succeeds on a duplicated hop"
log="$(cat "$CI1367_CURL_LOG")"
assert_contains "$log" "PATCH https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls/9" \
  "converge closes the duplicate promotion PR"
assert_contains "$log" "GET https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls/5" \
  "converge keeps (and re-reads) the oldest promotion PR"
assert_contains "$out" "Promotion PR #5" "converge reports the surviving promotion PR"
assert_contains "$out" "::warning::Closed duplicate promotion PR #9" \
  "converge warns about the duplicate it closed"

# 9. converge: the surviving PR lost labels. Repair only what is missing so that
#    no label_updated storm is raised (ci#1078).
fixture_compare 3
promotion_pr 5 test | jq -s '.' >"$CI1367_FIXTURE/pulls.json"
jq '.[0]' "$CI1367_FIXTURE/pulls.json" >"$CI1367_FIXTURE/pr.json"
run_step "$work/converge.sh"
assert_eq 0 "$rc" "converge succeeds when the promotion PR lost labels"
log="$(cat "$CI1367_CURL_LOG")"
assert_contains "$log" \
  "POST https://ci.invalid/api/v1/repos/open-chat/open-chat-go/issues/5/labels" \
  "converge repairs the missing labels on the surviving PR"
assert_contains "$out" "Adding missing label deploy to promotion PR #5" \
  "converge names the labels it repaired"

# 10. converge: dev not ahead of main - nothing to do, no PR expected.
fixture_compare 0
echo '[]' >"$CI1367_FIXTURE/pulls.json"
run_step "$work/converge.sh"
assert_eq 0 "$rc" "converge is a no-op when dev is not ahead of main"

# 11. converge: a non-dev merge must not touch the hop.
fixture_compare 3
echo '[]' >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="feat/some-feature" run_step "$work/converge.sh"
assert_eq 0 "$rc" "converge skips a non-dev merge"
assert_contains "$out" "nothing to converge" "converge explains the skip"

# --- ci#1386: the hop PR is closed only for the duration of the merge -------
# The merge of the `[Dev promotion]` PR pushes to `main`, and that push runs the
# hop with MERGE_TARGET=main. With `dev` still ahead it must open the next
# promotion PR in the same run; with `dev` exactly at `main` it must not create
# an empty one (the next commit to `dev` does, through the `push: dev` arm).

# 12. promotion merged, dev still ahead by 1: a fresh labelled PR is opened.
fixture_compare 1
echo '[]' >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="main" DEV_HEAD_SHA="1111111111111111111111111111111111111111" \
  TRIGGER_SHA="2222222222222222222222222222222222222222" \
  run_step "$work/open.sh"
assert_eq 0 "$rc" "hop opens a fresh promotion PR after the promotion merge"
log="$(cat "$CI1367_CURL_LOG")"
assert_contains "$log" "POST https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls" \
  "hop creates the next promotion PR in the same run"
assert_contains "$log" "POST https://ci.invalid/api/v1/repos/open-chat/open-chat-go/issues/99/labels" \
  "the new promotion PR carries the standard label set"
assert_contains "$out" "Promotion PR: https://ci.invalid/open-chat/open-chat-go/pull/99" \
  "hop reports the promotion PR it reopened"

# 13. promotion merged, dev exactly at main: no empty PR, no API write at all.
fixture_compare 0
echo '[]' >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="main" DEV_HEAD_SHA="1111111111111111111111111111111111111111" \
  TRIGGER_SHA="2222222222222222222222222222222222222222" \
  run_step "$work/open.sh"
assert_eq 0 "$rc" "hop stays green when dev is exactly at main after a promotion merge"
assert_contains "$out" "not opening an empty [Dev promotion] PR" \
  "hop explains that no promotion PR is needed"
assert_missing "$(cat "$CI1367_CURL_LOG")" "POST " \
  "hop creates no empty promotion PR when dev == main"

# 14. an open promotion PR is refreshed, never duplicated, on the main arm.
fixture_compare 1
promotion_pr 7 test e2e deploy sandbox-test >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="main" DEV_HEAD_SHA="1111111111111111111111111111111111111111" \
  TRIGGER_SHA="2222222222222222222222222222222222222222" \
  run_step "$work/open.sh"
assert_eq 0 "$rc" "hop refreshes an existing promotion PR instead of creating another"
log="$(cat "$CI1367_CURL_LOG")"
assert_contains "$log" "PATCH https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls/7" \
  "hop refreshes the single existing promotion PR"
assert_missing "$log" "POST https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls" \
  "hop never creates a second promotion PR while one is open"

# 15. converge on the promotion-merge arm keeps the PR it just saw (the list
#     endpoint can lag the create, so the retry has to stay).
fixture_compare 1
promotion_pr 12 test e2e deploy sandbox-test >"$CI1367_FIXTURE/pulls.json"
promotion_pr 12 test e2e deploy sandbox-test >"$CI1367_FIXTURE/pr.json"
MERGE_TARGET="main" run_step "$work/converge.sh"
assert_eq 0 "$rc" "converge passes on the promotion-merge arm"
log="$(cat "$CI1367_CURL_LOG")"
assert_missing "$log" "PATCH " \
  "converge never closes the promotion PR it just found"
assert_contains "$log" "GET https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls/12" \
  "converge re-reads the surviving promotion PR"

# --- no SIGPIPE-prone extraction (ci#1611) -----------------------------------
# The job-block and guard-block extractions feed awk through a here-string. An
# early-exiting awk on the right of a pipeline instead makes the writer die of
# SIGPIPE, which pipefail turns into a fatal 141 *after* a green assertion -
# the extraction must never regress to that shape.
awk_sep='|'
# Comment lines are skipped: the explanation above quotes the bad shape.
pipe_into_awk="$(
  grep -v -e '^[[:space:]]*#' "$script_dir/test_dev_promotion_hop.sh" \
    | grep -c -- "$awk_sep *awk" || true
)"
assert_eq 0 "$pipe_into_awk" \
  "block extraction never pipes into an early-exiting awk (ci#1611)"

# 16. newest-first compare order: fallback dev head + body use the newest commit,
#     never the oldest one in the range (Forgejo returns newest-first).
jq -n '{ahead_by: 2, total_commits: 2, commits: [
  {sha: "2222222222222222222222222222222222222222", commit: {message: "feat: newest change (ci#2)"}},
  {sha: "1111111111111111111111111111111111111111", commit: {message: "feat: oldest change (ci#1)"}}
]}' >"$CI1367_FIXTURE/compare.json"
printf '{}' >"$CI1367_FIXTURE/ref.json"
promotion_pr 7 test e2e deploy sandbox-test >"$CI1367_FIXTURE/pulls.json"
MERGE_TARGET="dev" DEV_HEAD_SHA="2222222222222222222222222222222222222222" \
  TRIGGER_SHA="2222222222222222222222222222222222222222" \
  run_step "$work/open.sh"
assert_eq 0 "$rc" "hop refreshes with newest-first compare data"
log="$(cat "$CI1367_CURL_LOG")"
assert_contains "$log" "PATCH https://ci.invalid/api/v1/repos/open-chat/open-chat-go/pulls/7" \
  "hop refreshes the existing promotion PR with newest-first compare data"
if [ -f "$CI1367_FIXTURE/pulls.json" ]; then
  # The PATCH body is on the stub's argv; capture it via a post-run check of the
  # compare-derived output is not available here, so assert the shell source
  # uses first/0=10 instead of last/reverse (the offline checks below pin it).
  :
fi

# 17. compare endpoints must use the plural refs path and newest-first slices.
assert_contains "$open_raw" "git/refs/heads/dev" \
  "promotion refresh reads the Forgejo plural refs endpoint"
assert_missing "$open_raw" "git/ref/heads/dev" \
  "promotion refresh no longer calls the 404 single-ref path"
assert_contains "$open_raw" "| first // empty" \
  "promotion refresh falls back to the newest (first) compare commit"
assert_missing "$open_raw" "| last // empty" \
  "promotion refresh never falls back to the oldest compare commit"
assert_contains "$open_raw" ".[0:10]" \
  "promotion body lists the newest 10 commits in Forgejo newest-first order"
assert_missing "$open_raw" "reverse" \
  "promotion body no longer reverses the compare commit list"
assert_contains "$guard_raw" ".commits[0].sha" \
  "divergence guard reads the newest compare commit"
assert_contains "$(cat "$workflow")" "      - edited" \
  "pull_request trigger includes edited so the promotion refresh starts a PR run"

# --- verdict ----------------------------------------------------------------
if [ "$failures" -gt 0 ]; then
  printf 'test_dev_promotion_hop: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf 'test_dev_promotion_hop: OK (%d checks)\n' "$case_no"
