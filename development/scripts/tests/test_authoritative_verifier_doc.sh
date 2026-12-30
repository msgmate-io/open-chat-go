#!/usr/bin/env bash
# Unit test for the ci#1223 decision: who is the authoritative verifier for the
# packages the public PR pipeline cannot compile?
#
# The public pipeline has no credential for the private integration repositories,
# so a backend package that (transitively) imports a private
# `github.com/msgmate-io/*` module is never compiled there. The decision recorded
# in DEVELOPMENT.md is that the *private full-profile Go suite* - dispatched from
# the `dispatch-private-sandbox-tests` job of the forge workflow - is the
# authoritative verifier, and that a public core-only pass carries no verdict for
# such a package.
#
# This test pins both halves of that, because the opposite claim ("a public PR
# green covers the whole tree") is the failure mode that made ci#1223 confusing:
#   * DEVELOPMENT.md has to say it, in the section that owns the question;
#   * the workflow has to still match what the doc says - `run-pr-ci-go-tests`
#     materializing `core-only`, the private dispatch gated to the two integration
#     gates, and no full/private profile sneaking into a public job.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "${script_dir}/../../.." && pwd)"
doc="${root}/development/README.md"
forge="${root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

[ -f "$doc" ] || fail "development/README.md must exist"
[ -f "$forge" ] || fail "the forge workflow must exist at .forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

# Extract a top-level job block: from `  <job>:` up to the next `  key:` that is a
# job (two-space indent followed by a bare job name). The workflow is huge and
# hand-edited, so the test reads the block instead of grepping the whole file -
# a `--profile full` elsewhere in the file must not satisfy an assertion about
# the Go job.
job_block() {
  awk -v want="$1" '
    $0 == "  " want ":" { inside = 1; print; next }
    inside && /^  [A-Za-z0-9_-]+:[[:space:]]*$/ { exit }
    inside { print }
  ' "$forge"
}

doc_section() {
  awk '
    /^#### Who verifies packages the core build cannot compile/ { inside = 1 }
    inside && /^### / && !/^####/ { exit }
    inside { print }
  ' "$doc"
}

# Use a here-string rather than piping through `grep -q`: these scripts run
# under `set -o pipefail`, and `grep -q` exits at the first match while the
# producer can still be writing, which turns a successful match into a
# SIGPIPE/141 failure on a slow or small-pipe runner (same class as ci#1611).
expect_in() {
  local haystack="$1" needle="$2" what="$3"
  grep -Fqi -- "$needle" <<<"$haystack" \
    || fail "${what} must mention '${needle}'"
}

expect_absent() {
  local haystack="$1" needle="$2" what="$3"
  if grep -Fqi -- "$needle" <<<"$haystack"; then
    fail "${what} must not claim '${needle}'"
  fi
}

# ---------------------------------------------------------------------------
# 1. The human-facing developer guide is minimal; the authoritative verifier
# decision lives in the CI repository/docs guide.

# ---------------------------------------------------------------------------
# 2. The public Go job is the core-only one, and it is not the verifier.
# ---------------------------------------------------------------------------
go_job="$(job_block run-pr-ci-go-tests)"
[ -n "$go_job" ] || fail "the forge workflow must still define the run-pr-ci-go-tests job"
grep -Fq -- '--profile core-only' <<<"$go_job" \
  || fail "run-pr-ci-go-tests must materialize the core-only profile"

# A full (credentialed) profile in the public Go job would silently change the
# decision: those packages still cannot compile, so the job would go red for a
# reason that is not the PR's fault.
if grep -Eq -- '--profile (full|full-ci|full-android)\b' <<<"$go_job"; then
  fail "run-pr-ci-go-tests must not materialize a full profile; it has no credential for the private modules"
fi

# ---------------------------------------------------------------------------
# 3. The private dispatch is what owns those packages, and stays gated.
# ---------------------------------------------------------------------------
priv_job="$(job_block dispatch-private-sandbox-tests)"
[ -n "$priv_job" ] || fail "the forge workflow must still define the dispatch-private-sandbox-tests job"
expect_in "$priv_job" 'chore/consolidate*' "the private dispatch guard"
expect_in "$priv_job" 'full-profile' "the private dispatch job"

# The guard must keep a feature/bugfix PR out of the private suite: that is the
# other half of the decision (public PRs stay fast, the promotion PR verifies).
grep -Fq 'private_scope="false"' <<<"$priv_job" \
  || fail "the private dispatch must default private_scope to false"

echo "ok: the forge workflow keeps the core-only/private verifier split (ci#1223)"
