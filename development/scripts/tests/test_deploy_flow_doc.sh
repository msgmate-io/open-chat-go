#!/usr/bin/env bash
# Hermetic checks for the deploy-process section of DEVELOPMENT.md and the
# single-human-approval-gate contract in the PR CI workflow.
#
# The deploy chain has exactly one human gate: merging the
# `production <- main` pull request. Previews, ci and staging deploy
# automatically once their own gate passes, and no approval tickets are filed.
# These assertions pin the doc and the workflow together so the process cannot
# silently regress to an approval-ticket / extra-gate flow.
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

section="$(awk '/^## Deploy process: one human gate/ {inside = 1} inside && /^## / && !/^## Deploy process: one human gate/ {exit} inside' "$doc")"
if [ -n "$section" ]; then
  ok "DEVELOPMENT.md keeps the one-human-gate deploy section"
else
  fail "DEVELOPMENT.md lost its one-human-gate deploy section"
  section="$(cat "$doc")"
fi

if printf '%s' "$section" | grep -q 'human approval required'; then
  ok "doc names the production PR as the human approval gate"
else
  fail "doc must name 'human approval required' as the only human gate"
fi

for suite in '`test`' '`e2e`' '`test-core-only`' '`sandbox-test`' 'private full-profile'; do
  if printf '%s' "$section" | grep -q -- "$suite"; then
    ok "doc lists the full-suite component ${suite}"
  else
    fail "doc must list the full-suite component ${suite}"
  fi
done

if printf '%s' "$section" | grep -q 'no deploy approval tickets'; then
  ok "doc states that no deploy approval tickets are created"
else
  fail "doc must state that no deploy approval tickets are created"
fi

# The workflow must not create approval issues or apply the deploy-approval
# label anywhere.
if grep -q 'Create deploy approval issue' "$workflow"; then
  fail "workflow still creates deploy approval issues"
else
  ok "workflow no longer creates deploy approval issues"
fi
if grep -qE 'labels/deploy-approval|"deploy-approval"|create_issue' "$workflow"; then
  fail "workflow still applies the deploy-approval label"
else
  ok "workflow no longer applies the deploy-approval label"
fi

# The non-production deploy path is automatic and keeps its end-to-end waiter.
if grep -q '^  dispatch-deploy:$' "$workflow" && grep -q '^  wait-for-deploy:$' "$workflow"; then
  ok "workflow keeps automatic dispatch + wait jobs"
else
  fail "workflow must keep the automatic dispatch-deploy / wait-for-deploy jobs"
fi
if grep -q 'approve-and-dispatch-deploy\|wait-for-approved-deploy' "$workflow"; then
  fail "workflow still carries approval-named deploy jobs"
else
  ok "workflow no longer carries approval-named deploy jobs"
fi

# The private verdict is read from the published report, not a label/needs result.
if grep -q 'ci/sandbox-results' "$workflow"; then
  ok "gate reads the published private report/TSV verdict"
else
  fail "gate must read the private verdict from ci/sandbox-results"
fi

# The dev -> main promotion PR must carry the core-only suite label.
if grep -q 'labels_payload=.*test-core-only' "$workflow"; then
  ok "dev -> main promotion PR carries test-core-only"
else
  fail "dev -> main promotion PR must carry test-core-only"
fi

if [ "$failures" -ne 0 ]; then
  printf '\n%d check(s) failed\n' "$failures"
  exit 1
fi
printf '\nall %d checks passed\n' "$case_no"
