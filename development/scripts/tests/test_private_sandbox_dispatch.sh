#!/usr/bin/env bash
# Regression tests for the private sandbox dispatch (ci#1242).
#
# The label detection step exports `should_sandbox_test` carrying the matched
# *label string* (`sandbox-test`, `sandbox-test:<tag>`) -- never the literal
# `true`. The dispatch step compared it against `"true"`, so the comparison could
# never match and every dispatch posted `sandbox_enabled=false`: the private
# suite was skipped even when the PR explicitly asked for it, and because the
# suite simply did not run nothing ever went red.
#
# These tests execute the *shipped* dispatch step shell with a stub `curl` and
# inspect the JSON body that would be posted, the same "pin the shipped shell"
# approach the ci-flows tests use for the merge gate.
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
  if [ "$1" = "$2" ]; then
    pass "$3"
  else
    fail "$3 (expected=$1 actual=$2)"
  fi
}

# --- extract the shipped dispatch step shell --------------------------------
# Anchored on the step name, then on its `run: |` block; the block body is
# indented by 10 spaces, so the first shallower non-empty line ends it. A moved
# anchor makes the extraction empty and the test fails loudly instead of
# silently passing on nothing.
run_block="$(
  awk '
    /- name: Dispatch private sandbox workflow in CI repository/ { step = 1; next }
    step && !run && /^        run: \|/ { run = 1; next }
    run {
      if ($0 ~ /^[[:space:]]*$/) { print ""; next }
      match($0, /^ */)
      if (RLENGTH < 10) { exit }
      print
    }
  ' "$workflow"
)"

if [ -n "$run_block" ]; then
  pass "dispatch step shell extracted from the workflow"
else
  fail "dispatch step shell extracted from the workflow (anchor moved?)"
fi

# The step's `env:` block that binds the label outputs into the shell. The
# truthiness test below only matters if the label output actually reaches the
# step: dropping the binding (or renaming the output) would leave
# SHOULD_SANDBOX empty and silently post sandbox_enabled=false again.
step_env="$(
  awk '
    /- name: Dispatch private sandbox workflow in CI repository/ { step = 1; next }
    step && /^        run: \|/ { exit }
    step { print }
  ' "$workflow"
)"
if [ -n "$step_env" ]; then
  pass "dispatch step env block extracted from the workflow"
else
  fail "dispatch step env block extracted from the workflow (anchor moved?)"
fi

# ci#1242: the label output must be forwarded as-is (the label string is the
# payload), and the tag selector must come from the same label detection.
if grep -Eq 'SHOULD_SANDBOX:.*outputs\.should_sandbox_test' <<< "$step_env"; then
  pass "the dispatch step is wired to outputs.should_sandbox_test"
else
  fail "the dispatch step is wired to outputs.should_sandbox_test"
fi
if grep -Eq 'LABEL_TAGS:.*outputs\.should_sandbox_tags' <<< "$step_env"; then
  pass "the dispatch step is wired to outputs.should_sandbox_tags"
else
  fail "the dispatch step is wired to outputs.should_sandbox_tags"
fi
if grep -Fq 'CI_REPO: msgmate-io/open-chat-go-private-simulation-tests' <<< "$step_env" \
  && grep -Fq 'IMAGE_URL: ${{ needs.build-backend-image-once.outputs.full_image_url }}' <<< "$step_env"; then
  pass "the dispatch targets the simulation repository with the full PR-head image"
else
  fail "the dispatch targets the simulation repository with the full PR-head image"
fi

# The old, broken truthiness test must not come back: `should_sandbox_test` is a
# label string, so only "non-empty" can mean enabled.
if grep -q 'SHOULD_SANDBOX:-}" = "true"' <<< "$run_block"; then
  fail "dispatch shell does not compare the label output against \"true\""
else
  pass "dispatch shell does not compare the label output against \"true\""
fi

# --- the rest of the wiring: guard, label reset and the label's shape --------
# A payload pin only proves what the dispatch step posts for a *given* output
# value. The ci#1242 symptom (no private run for a PR that asked for one) can
# also reappear one step earlier: a guard that never runs the dispatch step for
# a sandbox label, or a reset that blanks the output, both leave the payload
# assertions above untouched while silently skipping the suite forever.
job_block="$(
  awk '
    /^  dispatch-private-sandbox-tests:/ { job = 1; next }
    job && /^  [a-zA-Z0-9_-]+:$/ { exit }
    job { print }
  ' "$workflow"
)"
if [ -n "$job_block" ]; then
  pass "private dispatch job extracted from the workflow"
else
  fail "private dispatch job extracted from the workflow (anchor moved?)"
fi

build_job_block="$(
  awk '
    /^  build-backend-image-once:/ { job = 1; next }
    job && /^  [a-zA-Z0-9_-]+:$/ { exit }
    job { print }
  ' "$workflow"
)"
if grep -Fq 'full_image_url:' <<< "$build_job_block" \
  && grep -Fq 'INTEGRATION_PROFILE=full' <<< "$build_job_block" \
  && grep -Fq 'steps.full_image.outputs.image_url' <<< "$build_job_block"; then
  pass "the image job builds and exports a full PR-head image"
else
  fail "the image job builds and exports a full PR-head image"
fi

if grep -Fq 'CI_REPO: msgmate-io/open-chat-go-private-simulation-tests' "$workflow"; then
  pass "the private verdict gate reads the simulation repository"
else
  fail "the private verdict gate reads the simulation repository"
fi

# The job guard decides whether the dispatch step runs at all. It must treat a
# sandbox label like a test label: both outputs are label *strings*, so the
# non-empty check is the only correct truthiness test for them.
if grep -Fq "outputs.should_sandbox_test != ''" <<< "$job_block"; then
  pass "the private dispatch guard runs for a sandbox label output"
else
  fail "the private dispatch guard runs for a sandbox label output"
fi

# The promotion PR (the one PR that must always run the heavy private suite)
# carries every suite label, but `sandbox-test` has no tag suffix. Pinning the
# label shape catches a tag selector that would otherwise dispatch a suite the
# runner cannot run, and it documents that the output really is a label string.
promotion_block="$(
  awk '
    /Production promotion PR: forcing full test suite/ { found = 1; next }
    found && /The `dev` -> `main` promotion PR/ { exit }
    found { print }
  ' "$workflow"
)"
if [ -n "$promotion_block" ]; then
  pass "production promotion label block extracted from the workflow"
else
  fail "production promotion label block extracted from the workflow (anchor moved?)"
fi
assert_eq "sandbox-test" "$(sed -n 's/^ *SHOULD_SANDBOX_TEST="\(.*\)"$/\1/p' <<< "$promotion_block")" \
  "the promotion PR requests the private suite with the plain 'sandbox-test' label"
assert_eq "" "$(sed -n 's/^ *SHOULD_SANDBOX_TAGS="\(.*\)"$/\1/p' <<< "$promotion_block")" \
  "the promotion PR's plain label carries no explicit tag set"

# Consolidation PRs carry the mandatory private gate but not the sandbox-test
# label, so the context step must force the sandbox flag too; otherwise the
# image job skips the full PR-head image and the suite falls back to old
# committed defaults.
consolidation_block="$(
  awk '
    /Consolidation PRs also carry the mandatory private full-profile/ { found = 1; next }
    found && /# ci#833:/ { exit }
    found { print }
  ' "$workflow"
)"
if [ -n "$consolidation_block" ]; then
  pass "consolidation label block extracted from the workflow"
else
  fail "consolidation label block extracted from the workflow (anchor moved?)"
fi
assert_eq "sandbox-test" "$(sed -n 's/^ *SHOULD_SANDBOX_TEST="\(.*\)"$/\1/p' <<< "$consolidation_block")" \
  "the consolidation PR requests the private suite with the plain 'sandbox-test' label"
assert_eq "" "$(sed -n 's/^ *SHOULD_SANDBOX_TAGS="\(.*\)"$/\1/p' <<< "$consolidation_block")" \
  "the consolidation PR's plain label carries no explicit tag set"

# The `ci-private-*` handshake label events only re-evaluate the merge gate:
# they reset the outputs so the suites are not dispatched a second time. If that
# reset kept `should_sandbox_test` populated, every private status label change
# would dispatch the heavy suite again.
reset_line="$(grep -F 'SHOULD_TEST="";' "$workflow" || true)"
if [ -n "$reset_line" ] \
  && grep -Fq 'SHOULD_SANDBOX_TEST="";' <<< "$reset_line" \
  && grep -Fq 'SHOULD_SANDBOX_TAGS=""' <<< "$reset_line"; then
  pass "the private-CI handshake label events reset the sandbox output"
else
  fail "the private-CI handshake label events reset the sandbox output"
fi

# --- ci#1242: the truthiness bug must not reappear anywhere else -------------
# The dispatch shell was only one of several steps that read the label output.
# A single reintroduced `= "true"` comparison *anywhere* in the shipped workflow
# disables the suite again just as silently, so audit every mention instead of
# only the one step that broke: `should_sandbox_test`/`SHOULD_SANDBOX` carry the
# label string, so only a non-empty check may gate on them.
# A correct comparison against the empty string (`!= ''`) has no quoted `true`
# operand, so it never trips this audit; the allowlisted `[ "${{ ... != '' }}" =
# "true" ]` form is excluded because the output name is followed by `!=`, not by
# the comparison operator.
#
# The pattern is a function so the audit can be proved to *bite*: a grep that
# matches nothing because the file moved (or the pattern rotted) would otherwise
# pass silently, which is the exact failure mode this ticket is about.
find_truthiness_bugs() { # <file>
  grep -nE '(should_sandbox_test|SHOULD_SANDBOX)[^=!]*=[[:space:]]*["'\'']true' "$1" || true
}

# Negative control: the shell that shipped the bug must still be detected.
cat > "${work}/known-bug.yaml" <<'YAML'
          if [ "${{ needs.run-pr-ci-tests-and-deployments.outputs.should_sandbox_test }}" = "true" ]; then
            SHOULD_SANDBOX_ENABLED=true
YAML
assert_eq "1" "$(find_truthiness_bugs "${work}/known-bug.yaml" | wc -l | tr -d ' ')" \
  "the truthiness audit detects the known-bad comparison"

# Positive control: the shipped fixes must not be flagged. Both the shell
# non-empty check and the templated `!= ''` form are legitimate.
cat > "${work}/known-good.yaml" <<'YAML'
          SHOULD_SANDBOX: ${{ needs.run-pr-ci-tests-and-deployments.outputs.should_sandbox_test }}
          if [ -n "${SHOULD_SANDBOX:-}" ]; then
          if: steps.context.outputs.should_sandbox_test != ''
          if [ "${{ needs.run-pr-ci-tests-and-deployments.outputs.should_sandbox_test != '' }}" = "true" ]; then
YAML
assert_eq "" "$(find_truthiness_bugs "${work}/known-good.yaml")" \
  "the truthiness audit accepts the non-empty and != '' forms"

bad_comparisons="$(find_truthiness_bugs "$workflow")"
assert_eq "" "$bad_comparisons" \
  "no workflow step compares the sandbox label output against a literal \"true\""

# --- stub curl: answers the label list, the repo probe and the dispatch -----
# The helper library passes `-o <file>` for the body and prints the status code
# via `-w '%{http_code}'`, so the stub writes the body to the -o target and
# echoes a status code, exactly like curl would.
mkdir -p "${work}/bin"
cat > "${work}/bin/curl" <<'STUB'
#!/usr/bin/env bash
# Minimal curl stand-in: no network, and it records the dispatched payload.
out=""; data=""; url=""; method="GET"
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --data-binary) data="$2"; shift 2 ;;
    -X) method="$2"; shift 2 ;;
    -H|-w|--connect-timeout|--max-time) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
emit() { # <body> <status>
  [ -n "$out" ] && printf '%s' "$1" > "$out"
  printf '%s' "$2"
}
case "$url" in
  */actions/workflows/*/dispatches)
    printf '%s' "$data" > "${SANDBOX_DISPATCH_CAPTURE:?SANDBOX_DISPATCH_CAPTURE must be set}"
    emit '{}' 204
    ;;
  */issues/*/labels*)
    case "$method" in
      # Claiming the per-head handshake label: accept and report success.
      POST) emit '[]' 200 ;;
      *) emit '[]' 200 ;;
    esac
    ;;
  */repos/*/labels*)
    emit '[]' 200
    ;;
  *)
    emit '{}' 200
    ;;
esac
STUB
chmod +x "${work}/bin/curl"

# run_step <should-sandbox> <label-tags> <capture-file> [record-input]
# Runs the extracted shell exactly as the runner would, with the outputs the
# label detection step produces, and captures the dispatch body.
run_step() {
  local should="$1" tags="$2" capture="$3" record="${4:-}"
  rm -f "$capture"
  (
    cd "$repo_root"
    env \
      PATH="${work}/bin:${PATH}" \
      GITHUB_OUTPUT=/dev/null \
      GITHUB_SERVER_URL=https://git.example.test \
      CI_FORGEJO_TOKEN=test-dispatch-token \
      CI_DISPATCH_TOKEN=test-dispatch-token \
      CI_REF_INPUT=main \
      LW_REF_INPUT=main \
      CI_REPO=msgmate-io/open-chat-go-private-simulation-tests \
      TARGET_REF=main \
      IMAGE_URL=git.msgmate.io/open-chat/open-chat-go:pr-42-0123456789ab-full \
      SOURCE_REPO=msgmate-io/open-chat-go \
      PR_NUMBER=42 \
      SOURCE_SHA=0123456789abcdef0123456789abcdef01234567 \
      BASE_REF=production \
      BOT_USER=tims-ci \
      LABEL_TAGS="$tags" \
      PRIVATE_SANDBOX_TAGS= \
      SHOULD_SANDBOX="$should" \
      RECORD_INPUT="$record" \
      SANDBOX_DISPATCH_CAPTURE="$capture" \
      bash -c "$run_block"
  ) > "${work}/step.log" 2>&1 || {
    printf -- '--- step log ---\n%s\n----------------\n' "$(cat "${work}/step.log")" >&2
    return 1
  }
}

# --- ci#1242: a matched label means enabled ---------------------------------
capture="${work}/payload-tagged.json"
if run_step "sandbox-test:lw" "lw" "$capture"; then
  pass "dispatch step succeeds for a tagged sandbox label"
  assert_eq "true" "$(jq -r '.inputs.sandbox_enabled' "$capture")" \
    "a 'sandbox-test:<tag>' label dispatches sandbox_enabled=true"
  assert_eq "lw" "$(jq -r '.inputs.tags' "$capture")" \
    "the label's tag set is forwarded as tags"
  assert_eq "git.msgmate.io/open-chat/open-chat-go:pr-42-0123456789ab-full" "$(jq -r '.inputs.backend_image' "$capture")" \
    "the dispatch forwards the full PR-head image"
  assert_eq "production" "$(jq -r '.inputs.base_ref' "$capture")" \
    "the dispatch forwards the production base ref"
  assert_eq "replay" "$(jq -r '.inputs.freeze_mode' "$capture")" \
    "an ordinary sandbox dispatch defaults to frozen replay"
else
  fail "dispatch step succeeds for a tagged sandbox label"
fi

capture="${work}/payload-whole-suite.json"
if run_step "sandbox-test" "" "$capture"; then
  pass "dispatch step succeeds for a plain sandbox label"
  assert_eq "true" "$(jq -r '.inputs.sandbox_enabled' "$capture")" \
    "a plain 'sandbox-test' label dispatches sandbox_enabled=true"
  # A plain `sandbox-test` label has no tag set, so the step falls back to the
  # default private suite (`lw`, which the private workflow expands to the
  # native coder + private tests) instead of the unrunnable `all` priority set.
  assert_eq "lw" "$(jq -r '.inputs.tags' "$capture")" \
    "an empty tag set falls back to the default private suite (lw)"
else
  fail "dispatch step succeeds for a plain sandbox label"
fi

# The promotion harness also runs without the label in other paths: the dispatch
# still happens (that is the guard's business), but it must not claim the heavy
# suite was requested.
capture="${work}/payload-no-label.json"
if run_step "" "" "$capture"; then
  pass "dispatch step succeeds without a sandbox label"
  assert_eq "false" "$(jq -r '.inputs.sandbox_enabled' "$capture")" \
    "no sandbox label dispatches sandbox_enabled=false"
else
  fail "dispatch step succeeds without a sandbox label"
fi

capture="${work}/payload-record.json"
if run_step "sandbox-record" "lw" "$capture" "sandbox-record"; then
  pass "dispatch step succeeds for a recording label"
  assert_eq "record" "$(jq -r '.inputs.freeze_mode' "$capture")" \
    "a recording dispatch explicitly selects live record mode"
  assert_eq "true" "$(jq -r '.inputs.record' "$capture")" \
    "a recording dispatch retains interaction recording"
else
  fail "dispatch step succeeds for a recording label"
fi

# --- report -----------------------------------------------------------------
if [ "$failures" -ne 0 ]; then
  printf 'test_private_sandbox_dispatch: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf 'test_private_sandbox_dispatch: OK (%d checks)\n' "$case_no"
