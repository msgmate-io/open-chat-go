#!/usr/bin/env bash
# Regression tests for the E2E shard compose isolation (ci#1322).
#
# E2E shard 3/4 of consolidation run r112 (open-chat-go#85) died during stack
# bring-up, not in a test:
#
#   failed to bind host port 0.0.0.0:6380 for TCP: port is already allocated
#
# The job addressed the *default* compose project (the checkout directory), so a
# stack left over from an earlier run on the same pod still published 1984/6380
# and the new shard could not bind them. The gate then reported a plain test
# failure.
#
# These tests drive the shipped development/scripts/e2e_compose_project.sh with a
# stub `docker` on PATH, so the naming, the reclaim and the bounded failure path
# are pinned without a daemon. The last block pins the *workflow wiring*: both
# the bring-up and the teardown step must go through the helper, and the old
# inline `docker ps --filter publish=...` hack must not come back.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
helper="${repo_root}/development/scripts/e2e_compose_project.sh"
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
    fail "$3 (expected='$1' actual='$2')"
  fi
}
assert_contains() { # <haystack-file> <needle> <description>
  if grep -Fq -- "$2" "$1"; then
    pass "$3"
  else
    fail "$3 (missing: $2)"
  fi
}
assert_not_contains() { # <haystack-file> <needle> <description>
  if grep -Fq -- "$2" "$1"; then
    fail "$3 (unexpected: $2)"
  else
    pass "$3"
  fi
}

[ -f "$helper" ] || { echo "not ok 1 - missing ${helper}"; exit 1; }
[ -f "$workflow" ] || { echo "not ok 2 - missing ${workflow}"; exit 1; }

bash -n "$helper" || { echo "not ok 3 - ${helper} does not parse"; exit 1; }
pass "the compose helper parses"

# --- docker stub ------------------------------------------------------------
# State lives in $DOCKER_STUB_STATE: one container id per line, each of the form
# "<id> <published-port>". `ps -q --filter publish=<port>` lists the ids for
# that port, `rm -f <ids...>` drops them, everything else is only logged.
mkdir -p "${work}/bin"
cat > "${work}/bin/docker" <<'STUB'
#!/usr/bin/env bash
set -uo pipefail
printf '%s\n' "$*" >> "${DOCKER_STUB_LOG}"

state="${DOCKER_STUB_STATE}"
case "${1:-}" in
  ps)
    port=""
    prev=""
    for arg in "$@"; do
      case "$arg" in
        publish=*) port="${arg#publish=}" ;;
      esac
      prev="$arg"
    done
    [ -n "$port" ] || exit 0
    while read -r id held; do
      [ -n "${id:-}" ] || continue
      [ "$held" = "$port" ] && printf '%s\n' "$id"
    done < "$state"
    ;;
  rm)
    for arg in "$@"; do
      case "$arg" in
        -f|-*) continue ;;
      esac
      # A container that keeps holding its port simulates a wedged stack.
      if grep -qx -- "${arg}" "${DOCKER_STUB_STICKY:-/nonexistent}" 2>/dev/null; then
        continue
      fi
      grep -v "^${arg} " "$state" > "${state}.tmp" 2>/dev/null || true
      mv "${state}.tmp" "$state"
    done
    ;;
  compose)
    # `docker compose ... down` of our own project would drop our containers
    # too; the stub keeps state untouched so the reclaim path is exercised.
    ;;
esac
exit 0
STUB
chmod +x "${work}/bin/docker"

# run_helper <args...>: runs the helper against the stub; stdout in ${work}/out,
# stderr in ${work}/err, exit status returned.
run_helper() {
  : > "${DOCKER_STUB_LOG}"
  : > "${work}/out"
  : > "${work}/err"
  (
    cd "$repo_root"
    PATH="${work}/bin:${PATH}" \
      E2E_RUN_ID="${E2E_RUN_ID:-112}" \
      E2E_SHARD="${E2E_SHARD:-3}" \
      E2E_PORT_RECLAIM_RETRIES="${E2E_PORT_RECLAIM_RETRIES:-3}" \
      E2E_PORT_RECLAIM_BACKOFF="${E2E_PORT_RECLAIM_BACKOFF:-0}" \
      DOCKER_STUB_LOG="${DOCKER_STUB_LOG}" \
      DOCKER_STUB_STATE="${DOCKER_STUB_STATE}" \
      DOCKER_STUB_STICKY="${DOCKER_STUB_STICKY:-}" \
      E2E_COMPOSE_FILE=docker-compose.ci.yaml \
      bash "$helper" "$@"
  ) > "${work}/out" 2> "${work}/err"
}

export DOCKER_STUB_LOG="${work}/docker.log"
export DOCKER_STUB_STATE="${work}/docker.state"
export DOCKER_STUB_STICKY="${work}/docker.sticky"
: > "${DOCKER_STUB_STATE}"
: > "${DOCKER_STUB_STICKY}"

# --- naming: per run AND per shard ------------------------------------------
name_run112_shard3="$(
  cd "$repo_root"
  E2E_RUN_ID=112 E2E_SHARD=3 bash "$helper" name 2>/dev/null
)"
assert_eq "oc-e2e-112-3" "$name_run112_shard3" \
  "the project name carries the run id and the shard (ci#1322)"

name_run112_shard4="$(
  cd "$repo_root"
  E2E_RUN_ID=112 E2E_SHARD=4 bash "$helper" name 2>/dev/null
)"
if [ "$name_run112_shard3" != "$name_run112_shard4" ]; then
  pass "two shards of the same run get different project names"
else
  fail "shards of the same run must not share a compose project name"
fi

name_run113_shard3="$(
  cd "$repo_root"
  E2E_RUN_ID=113 E2E_SHARD=3 bash "$helper" name 2>/dev/null
)"
if [ "$name_run112_shard3" != "$name_run113_shard3" ]; then
  pass "two runs get different project names"
else
  fail "consecutive runs must not share a compose project name"
fi

# The default compose project is the checkout directory; the helper must never
# emit it, whatever the inputs.
case "$name_run112_shard3" in
  oc-e2e-*) pass "the project name is not the checkout-derived default" ;;
  *) fail "the project name must never be the checkout-derived default (got '${name_run112_shard3}')" ;;
esac

# GITHUB_RUN_ID is the run identity the workflow actually exposes.
from_github_run_id="$(
  cd "$repo_root"
  GITHUB_RUN_ID=4242 E2E_SHARD=1 bash "$helper" name 2>/dev/null
)"
assert_eq "oc-e2e-4242-1" "$from_github_run_id" \
  "GITHUB_RUN_ID is honoured as the run identity"

# A shard expression such as "3/4" must still yield a valid compose name.
sanitised="$(
  cd "$repo_root"
  E2E_RUN_ID=112 E2E_SHARD='3/4' bash "$helper" name 2>/dev/null
)"
case "$sanitised" in
  *[!a-z0-9_-]*) fail "a shard like '3/4' must sanitise into a valid compose project name (got '${sanitised}')" ;;
  oc-e2e-*) pass "a shard like '3/4' sanitises into a valid compose project name" ;;
  *) fail "unexpected sanitised project name '${sanitised}'" ;;
esac

# Missing identity must fail loudly (a silent fallback to the default project is
# exactly the ci#1322 bug).
set +e
(
  cd "$repo_root"
  env -u E2E_RUN_ID -u GITHUB_RUN_ID E2E_SHARD=3 bash "$helper" name
) > /dev/null 2>&1
status=$?
set -e
assert_eq "3" "$status" "a missing run identity exits 3 instead of using the default project"

# A caller-supplied default project name is refused, not silently shared.
set +e
(
  cd "$repo_root"
  COMPOSE_PROJECT_NAME=open-chat-go E2E_RUN_ID=112 E2E_SHARD=3 bash "$helper" prepare
) > /dev/null 2>&1
status=$?
set -e
assert_eq "3" "$status" "a non per-run COMPOSE_PROJECT_NAME is refused"

# ... while a per-run name is accepted verbatim.
accepted="$(
  cd "$repo_root"
  COMPOSE_PROJECT_NAME=oc-e2e-999-2 E2E_RUN_ID=112 E2E_SHARD=3 bash "$helper" name 2>/dev/null
)"
assert_eq "oc-e2e-999-2" "$accepted" "a per-run COMPOSE_PROJECT_NAME is honoured"

# --- prepare: reclaim the host ports ----------------------------------------
# A leftover stack from an earlier run still publishes both E2E ports.
printf 'aaa111 1984\nbbb222 6380\n' > "$DOCKER_STUB_STATE"
: > "$DOCKER_STUB_STICKY"
set +e
run_helper prepare
status=$?
set -e
assert_eq "0" "$status" "prepare succeeds once the stale port holders are removed"
assert_contains "$DOCKER_STUB_LOG" "compose --project-name oc-e2e-112-3" \
  "prepare addresses the per-run project name"
assert_contains "$DOCKER_STUB_LOG" "down -v --remove-orphans" \
  "prepare tears the project down with -v --remove-orphans"
assert_contains "$DOCKER_STUB_LOG" "rm -f aaa111 bbb222" \
  "prepare removes the containers still publishing 1984/6380"
assert_contains "$DOCKER_STUB_LOG" "ps -q --filter publish=1984" \
  "prepare looks for holders of port 1984"
assert_contains "$DOCKER_STUB_LOG" "ps -q --filter publish=6380" \
  "prepare looks for holders of port 6380"
assert_contains "${work}/err" "oc-e2e-112-3" \
  "prepare names the project it operates on"

# A foreign project name must still be reclaimed from: reclamation is keyed on
# the published host ports, not on our project.
assert_eq "1" "$(grep -c '^rm -f' "$DOCKER_STUB_LOG" || true)" \
  "prepare reclaims in a single pass once the ports are free"

# --- prepare: a stuck port holder fails loudly, and bounded ----------------
printf 'ccc333 6380\n' > "$DOCKER_STUB_STATE"
printf 'ccc333\n' > "$DOCKER_STUB_STICKY"
set +e
E2E_PORT_RECLAIM_RETRIES=2 E2E_PORT_RECLAIM_BACKOFF=0 run_helper prepare
status=$?
set -e
assert_eq "1" "$status" "prepare exits 1 when a host port cannot be reclaimed"
assert_eq "2" "$(grep -c '^rm -f ccc333' "$DOCKER_STUB_LOG" || true)" \
  "the reclaim attempts are bounded by E2E_PORT_RECLAIM_RETRIES"
assert_contains "${work}/err" "still held" \
  "the failure names the ports that are still held"

# --- down: teardown of the same project, never fatal ------------------------
: > "$DOCKER_STUB_STATE"
: > "$DOCKER_STUB_STICKY"
printf 'ddd444 6380\n' > "$DOCKER_STUB_STATE"
printf 'ddd444\n' > "$DOCKER_STUB_STICKY"
set +e
E2E_PORT_RECLAIM_RETRIES=1 E2E_PORT_RECLAIM_BACKOFF=0 run_helper down
status=$?
set -e
assert_eq "0" "$status" "teardown stays best effort even when a port stays held"
assert_contains "$DOCKER_STUB_LOG" "compose --project-name oc-e2e-112-3" \
  "teardown addresses the same per-run project as the bring-up"
assert_contains "$DOCKER_STUB_LOG" "down -v --remove-orphans" \
  "teardown uses down -v --remove-orphans"

# --- workflow wiring --------------------------------------------------------
job_block="$(
  awk '
    /^  run-pr-ci-e2e-tests:/ { job = 1; next }
    job && /^  [a-zA-Z0-9_-]+:$/ { exit }
    job { print }
  ' "$workflow"
)"
if [ -n "$job_block" ]; then
  pass "the E2E job was extracted from the workflow"
else
  fail "the E2E job was extracted from the workflow (anchor moved?)"
fi

printf '%s\n' "$job_block" > "${work}/job.yaml"

assert_contains "${work}/job.yaml" 'COMPOSE_PROJECT_NAME: oc-e2e-${{ github.run_id }}-${{ matrix.shard }}' \
  "the shard stack runs under a per-run, per-shard compose project name"
assert_contains "${work}/job.yaml" 'bash development/scripts/e2e_compose_project.sh prepare' \
  "the bring-up step goes through the compose helper"
assert_contains "${work}/job.yaml" 'bash development/scripts/e2e_compose_project.sh down' \
  "the teardown step goes through the compose helper"
# The old inline pre-clean combined both port filters into ONE `docker ps`
# call, which docker ANDs - so it matched nothing and never removed a holder.
assert_not_contains "${work}/job.yaml" '--filter "publish=1984" --filter "publish=6380"' \
  "the stale-stack pre-clean no longer relies on a single AND-ed docker ps"
assert_not_contains "${work}/job.yaml" 'docker compose --env-file .ci-e2e.env -f docker-compose.ci.yaml down -v' \
  "teardown no longer calls compose directly (it would share the default project)"

# --- report -----------------------------------------------------------------
if [ "$failures" -ne 0 ]; then
  printf 'test_e2e_compose_project: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf 'test_e2e_compose_project: OK (%d checks)\n' "$case_no"
