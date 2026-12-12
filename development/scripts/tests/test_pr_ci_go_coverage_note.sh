#!/usr/bin/env bash
# Unit test for `development/scripts/pr-ci-go-coverage-note.sh` (ci#1223).
#
# The decision recorded in DEVELOPMENT.md is that the public core-only Go job is
# *not* the verifier for the 19 backend packages that import a private
# `github.com/msgmate-io/*` integration module: the private full-profile suite is.
# The failure mode that made ci#1223 confusing was silence - a green core-only
# run that read as tree coverage - so the note is the deliverable, and this test
# pins it:
#   1. an empty package list emits nothing (full coverage needs no note),
#   2. a non-empty list keeps the run green (exit 0) and names the authoritative
#      verifier in both the annotation and the step summary,
#   3. every affected package is listed, normalised and deduped,
#   4. no `GITHUB_STEP_SUMMARY` means no summary write, and no crash,
#   5. `--help` is a clean exit 0,
#   6. wiring: the forge `run-pr-ci-go-tests` job invokes the helper, the named
#      verifier exists as a job, the name lives in one place only, and this test
#      is registered in the forge workflow's shell self-test block.
# Hermetic: no `go`, no network, all state in a temp dir.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "${script_dir}/../../.." && pwd)"
note="${root}/development/scripts/pr-ci-go-coverage-note.sh"
forge="${root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

[ -f "$note" ] || fail "development/scripts/pr-ci-go-coverage-note.sh must exist"
[ -f "$forge" ] || fail "the forge workflow must exist at .forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

expect_in() {
  local haystack="$1" needle="$2" what="$3"
  printf '%s\n' "$haystack" | grep -Fq -- "$needle" \
    || fail "${what} must mention '${needle}'"
}

expect_absent() {
  local haystack="$1" needle="$2" what="$3"
  if printf '%s\n' "$haystack" | grep -Fqi -- "$needle"; then
    fail "${what} must not mention '${needle}'"
  fi
}

run_note() {
  # run_note <summary-path-or-empty> <stdin-payload>
  local summary="$1" payload="$2"
  if [ -n "$summary" ]; then
    GITHUB_STEP_SUMMARY="$summary" bash "$note" <<< "$payload"
  else
    env -u GITHUB_STEP_SUMMARY bash "$note" <<< "$payload"
  fi
}

# ---------------------------------------------------------------------------
# 1. Empty list: full coverage, so no note, no summary, exit 0.
# ---------------------------------------------------------------------------
summary="${tmp}/summary-empty.md"
: > "$summary"
out="$(run_note "$summary" "")" || fail "an empty package list must exit 0"
[ -z "$(printf '%s' "$out" | tr -d '[:space:]')" ] \
  || fail "an empty package list must emit no note, got: ${out}"
[ ! -s "$summary" ] || fail "an empty package list must not write to GITHUB_STEP_SUMMARY"

# ---------------------------------------------------------------------------
# 2. One package: green and narrow, naming the authoritative verifier.
# ---------------------------------------------------------------------------
summary="${tmp}/summary-one.md"
: > "$summary"
out="$(run_note "$summary" "backend/api/bots")" || fail "a narrowed run must stay exit 0"
expect_in "$out" 'authoritative verifier' "the annotation"
expect_in "$out" 'dispatch-private-sandbox-tests' "the annotation (the verifier's job)"
expect_in "$out" '::warning' "the annotation"
expect_in "$out" 'no verdict' "the annotation"

summary_text="$(cat "$summary")"
expect_in "$summary_text" 'dispatch-private-sandbox-tests' "the step summary"
expect_in "$summary_text" 'authoritative verifier' "the step summary"
expect_in "$summary_text" '1 backend package' "the step summary (the count)"
expect_in "$summary_text" '- `backend/api/bots`' "the step summary (the package list)"

# ---------------------------------------------------------------------------
# 3. Several packages: normalised to `backend/<pkg>`, deduped, sorted.
# ---------------------------------------------------------------------------
summary="${tmp}/summary-many.md"
: > "$summary"
payload=$'./api/bots\nbackend/api/bots\nagentdefaults\n\n   backend/agentdefaults/   \n...\nbackend/coordination'
out="$(run_note "$summary" "$payload")" || fail "a narrowed run must stay exit 0"
summary_text="$(cat "$summary")"
expect_in "$summary_text" '- `backend/api/bots`' "the step summary"
expect_in "$summary_text" '- `backend/agentdefaults`' "the step summary"
expect_in "$summary_text" '- `backend/coordination`' "the step summary"
[ "$(printf '%s\n' "$summary_text" | grep -c '^- `backend/')" -eq 3 ] \
  || fail "the package list must be normalised and deduped to 3 entries"
expect_absent "$summary_text" '...' "the step summary (glob noise must be dropped)"
expect_in "$summary_text" '3 backend package' "the step summary (the count)"

# argv is accepted too, and behaves like stdin.
summary="${tmp}/summary-argv.md"
: > "$summary"
out="$(GITHUB_STEP_SUMMARY="$summary" bash "$note" backend/api/bots)" \
  || fail "a narrowed run must stay exit 0"
expect_in "$(cat "$summary")" '- `backend/api/bots`' "the step summary (argv form)"

# ---------------------------------------------------------------------------
# 4. No GITHUB_STEP_SUMMARY: still green, still annotated, no crash.
# ---------------------------------------------------------------------------
out="$(run_note "" "backend/api/bots")" || fail "an unset GITHUB_STEP_SUMMARY must not fail the run"
expect_in "$out" 'authoritative verifier' "the annotation without a summary file"

# ---------------------------------------------------------------------------
# 5. --help is a clean exit 0.
# ---------------------------------------------------------------------------
bash "$note" --help >/dev/null || fail "--help must exit 0"

# ---------------------------------------------------------------------------
# 6. Wiring: the note is actually emitted by the job it describes, and the
#    verifier it names is a real job in the same workflow.
# ---------------------------------------------------------------------------
# Extract a top-level job block: from `  <job>:` to the next `  key:` at the same
# indent. The workflow is huge and hand-edited, so assert against the block.
job_block() {
  awk -v want="$1" '
    $0 ~ "^  " want ":$" { inside = 1; print; next }
    inside && /^  [A-Za-z0-9_-]+:$/ { exit }
    inside { print }
  ' "$forge"
}

go_job="$(job_block run-pr-ci-go-tests)"
[ -n "$go_job" ] || fail "the forge workflow must still define the run-pr-ci-go-tests job"
printf '%s\n' "$go_job" | grep -Fq -- 'development/scripts/pr-ci-go-coverage-note.sh' \
  || fail "the public core-only Go job must emit the coverage note"
printf '%s\n' "$go_job" | grep -Fq -- '--profile core-only' \
  || fail "run-pr-ci-go-tests must still materialize the core-only profile"

defs="$(grep -c '^VERIFIER_JOB=' "$note")"
[ "$defs" -eq 1 ] || fail "VERIFIER_JOB must be declared exactly once in the helper, found ${defs}"
uses="$(grep -c '\${VERIFIER_JOB}' "$note")"
[ "$uses" -ge 2 ] || fail "VERIFIER_JOB must be used in both the annotation and the summary, found ${uses}"

verifier="$(sed -n 's/^VERIFIER_JOB="\(.*\)"$/\1/p' "$note")"
printf '%s\n' "$(job_block "$verifier")" | grep -Fq . \
  || fail "the named verifier '${verifier}' must exist as a job in the forge workflow"
[ -n "$(job_block dispatch-private-sandbox-tests)" ] \
  || fail "the private full-profile dispatch job must still exist"

grep -Fq 'bash development/scripts/tests/test_pr_ci_go_coverage_note.sh' "$forge" \
  || fail "this test must be registered in the forge workflow's shell self-test block"

echo "ok: the core-only Go job names the authoritative verifier and lists the packages it cannot compile (ci#1223)"
