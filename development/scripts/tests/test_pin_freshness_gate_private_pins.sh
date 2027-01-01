#!/usr/bin/env bash
# Regression test for ci#1961: the `Pin Freshness Gate` must not fail closed on
# private-repo pins during pull-request runs.
#
# The gate shells out to `development/ci/scripts/ci-flows/check_pin_freshness.py`,
# which resolves EVERY tracked pin with `git ls-remote` - including the private
# msgmate-io modules (desktop, gomobile, helm, llm_coding_agents, ...). The
# checker step used to run with no credential at all: the pin-check token was
# only configured in the LATER "frozen check" step of the same job, so each
# private lookup died with a credential error (or with the 403 from the ambient
# actions/checkout extraheader) and the gate reported `ERROR` for those
# components, blocking every pull request (including PR #579).
#
# The invariant pinned here: inside the `Check every tracked pin` step the
# pin-check credential is configured BEFORE the checker runs, and the ambient
# Forgejo extraheader is dropped so it cannot override that credential.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
workflow="${repo_root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

failures=0
case_no=0

pass() { case_no=$(( case_no + 1 )); printf 'ok %d - %s\n' "${case_no}" "$1"; }
fail() {
  case_no=$(( case_no + 1 ))
  printf 'not ok %d - %s\n' "${case_no}" "$1"
  failures=$(( failures + 1 ))
}

assert_contains() { # <haystack> <needle> <description>
  case "$1" in
    *"$2"*) pass "$3" ;;
    *) fail "$3 (missing: $2)" ;;
  esac
}

assert_before() { # <haystack> <first> <second> <description>
  local first_line second_line
  first_line="$(printf '%s\n' "$1" | grep -n -F -m1 -- "$2" | cut -d: -f1 || true)"
  second_line="$(printf '%s\n' "$1" | grep -n -F -m1 -- "$3" | cut -d: -f1 || true)"
  if [ -n "${first_line}" ] && [ -n "${second_line}" ] && [ "${first_line}" -lt "${second_line}" ]; then
    pass "$4"
  else
    fail "$4 (first=$2@${first_line:-none} second=$3@${second_line:-none})"
  fi
}

# Extract the shell body of the pin-check step, from its `- name:` anchor up to
# the next step of the job.
step="$(
  awk '
    /- name: Check every tracked pin against its upstream ref/ { inside = 1 }
    inside && /^      - name: / && $0 !~ /Check every tracked pin/ { exit }
    inside { print }
  ' "${workflow}"
)"

if [ -z "${step}" ]; then
  fail "pin-check step found in the workflow"
else
  pass "pin-check step found in the workflow"
fi

assert_contains "${step}" "PIN_CHECK_TOKEN" "pin-check step receives the pin-check credential"
assert_contains "${step}" "secrets.PIN_CHECK_FORGEJO_TOKEN || secrets.BOT_TOKEN" \
  "pin-check credential falls back to the bot token"
assert_contains "${step}" "development/scripts/git-credentials.sh configure" \
  "pin-check step configures the git credential itself"
assert_contains "${step}" "check_pin_freshness.py" "pin-check step runs the checker"
assert_before "${step}" "git-credentials.sh configure" "check_pin_freshness.py" \
  "credential is configured BEFORE the checker runs"
assert_contains "${step}" "unset-all 'http.https://git.msgmate.io/.extraheader'" \
  "ambient checkout extraheader is dropped so it cannot override the credential"

if [ "${failures}" -ne 0 ]; then
  printf '\n%d of %d assertions failed\n' "${failures}" "${case_no}" >&2
  exit 1
fi
printf '\nall %d assertions passed\n' "${case_no}"
