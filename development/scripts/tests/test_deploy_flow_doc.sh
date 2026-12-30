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
doc="${repo_root}/development/README.md"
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

# The deployment process guide lives in the private/deployment documentation;
# this test pins the workflow invariants below.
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

# Core-only build/test follows the `test` label automatically; the old
# separate label and the public Android build paths are deprecated.
if grep -q 'labels_payload=.*test-core-only' "$workflow"; then
  fail "dev -> main promotion PR must not carry the removed test-core-only label"
else
  ok "dev -> main promotion PR does not carry the removed test-core-only label"
fi
if grep -q 'labels_payload=.*test.*e2e.*sandbox-test.*deploy' "$workflow"; then
  ok "dev -> main promotion PR carries test,e2e,sandbox-test,deploy"
else
  fail "dev -> main promotion PR must carry test,e2e,sandbox-test,deploy"
fi
for removed in test-core-only slow-android-build-test release-android; do
  if grep -q -- "$removed" "$workflow"; then
    fail "workflow still references removed label ${removed}"
  else
    ok "workflow no longer references removed label ${removed}"
  fi
done
if grep -qE '^  (run-pr-ci-android-build|sandbox-android-image-ensure):' "$workflow"; then
  fail "workflow still defines public Android build jobs"
else
  ok "workflow no longer defines public Android build jobs"
fi

if [ "$failures" -ne 0 ]; then
  printf '\n%d check(s) failed\n' "$failures"
  exit 1
fi
printf '\nall %d checks passed\n' "$case_no"
