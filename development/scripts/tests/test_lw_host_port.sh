#!/usr/bin/env bash
# ci#1605: per-run host ports for the Little World sim stacks.
#
# The private `lw_rest_api_*` suite used to publish a fixed host port
# (127.0.0.1:18000) so a concurrent run or an orphaned container from an
# earlier run aborted the private-composite round with
# "Bind for 127.0.0.1:18000 failed: port is already allocated".
#
# The reusable decision logic lives here (the private test definitions live in
# msgmate-io/open-chat-go-ci); this test pins it with a fake `docker` on PATH.
set -uo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
helper="${repo_root}/development/scripts/lw_host_port.sh"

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
assert_match() { # <value> <regex> <description>
  if printf '%s' "$1" | grep -Eq -- "$2"; then
    pass "$3"
  else
    fail "$3 (value='$1' regex='$2')"
  fi
}

# --- static checks -----------------------------------------------------------
bash -n "$helper" 2>"$work/syntax.err"
assert_eq "0" "$?" "helper is syntactically valid bash"

# --- fake docker -------------------------------------------------------------
# Records every invocation and replays a scripted failure list: each call reads
# the next line of $FAKE_DOCKER_FAILS to decide the exit code of `compose up`.
fake_bin="$work/bin"
mkdir -p "$fake_bin"
cat >"$fake_bin/docker" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_DOCKER_LOG"
echo "LW_HOST_PORT=${LW_HOST_PORT:-}" >>"$FAKE_DOCKER_LOG.env"
if [ "${1:-}" = "compose" ] && printf '%s\n' "$*" | grep -q ' up '; then
  if [ -s "${FAKE_DOCKER_FAILS:-/dev/null}" ]; then
    first="$(head -n1 "$FAKE_DOCKER_FAILS")"
    tail -n +2 "$FAKE_DOCKER_FAILS" >"$FAKE_DOCKER_FAILS.next"
    mv "$FAKE_DOCKER_FAILS.next" "$FAKE_DOCKER_FAILS"
    if [ "$first" = "fail" ]; then
      echo "Error response from daemon: Bind for 127.0.0.1:18000 failed: port is already allocated" >&2
      exit 1
    fi
  fi
fi
if [ "${1:-}" = "compose" ] && printf '%s\n' "$*" | grep -q ' port '; then
  echo "${FAKE_DOCKER_PORT:-127.0.0.1:41237}"
fi
exit 0
FAKE
chmod +x "$fake_bin/docker"
export PATH="$fake_bin:$PATH"
export FAKE_DOCKER_LOG="$work/docker.log"
export FAKE_DOCKER_FAILS="$work/fake-fails.txt"
: >"$FAKE_DOCKER_FAILS"

# reset_fake: start a scenario with empty call/env logs.
reset_fake() {
  : >"$FAKE_DOCKER_LOG"
  : >"$FAKE_DOCKER_LOG.env"
}

# --- port: allocates and persists --------------------------------------------
state="$work/state/lw_host_port"
p1="$(bash "$helper" port "$state")"
assert_match "$p1" '^[0-9]+$' "port prints a numeric port"
assert_eq "1" "$(grep -c . "$state")" "port persists the choice in the state file"
p2="$(bash "$helper" port "$state")"
assert_eq "$p1" "$p2" "port is stable across hook processes (setup then verify)"

# A distinct scenario gets its own state file and its own port.
state2="$work/state/lw_host_port_2"
p3="$(bash "$helper" port "$state2")"
assert_match "$p3" '^[0-9]+$' "a second scenario gets a numeric port"

# The chosen port is actually bindable when python3 is available.
if command -v python3 >/dev/null 2>&1; then
  python3 - "$p1" <<'PY' >"$work/bind.err" 2>&1
import socket, sys
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1])))
s.close()
PY
  assert_eq "0" "$?" "the allocated port is free on 127.0.0.1"
fi

# --- resolve: reads back the published port ----------------------------------
resolved="$(FAKE_DOCKER_PORT="127.0.0.1:41237" bash "$helper" resolve lwproj backend 8000)"
assert_eq "41237" "$resolved" "resolve returns the published host port"

# --- up: happy path runs compose exactly once, without prune -----------------
compose="$work/docker-compose.lw.yaml"
: >"$compose"
reset_fake
printf 'ok\n' >"$FAKE_DOCKER_FAILS"
bash "$helper" up "$compose" lwproj >"$work/up1.out" 2>&1
assert_eq "0" "$?" "up succeeds on the first attempt"
assert_eq "0" "$(grep -c 'remove-orphans' "$FAKE_DOCKER_LOG")" "no orphan prune on a clean bring-up"
assert_eq "1" "$(grep -c ' up ' "$FAKE_DOCKER_LOG")" "compose up ran exactly once"

# --- up: bind collision prunes orphans and retries once ----------------------
reset_fake
printf 'fail\nok\n' >"$FAKE_DOCKER_FAILS"
bash "$helper" up "$compose" lwproj >"$work/up2.out" 2>&1
assert_eq "0" "$?" "up recovers from a host-port collision"
assert_eq "1" "$(grep -c 'remove-orphans' "$FAKE_DOCKER_LOG")" "the collision pruned orphans"
assert_eq "1" "$(grep -c 'down --remove-orphans' "$FAKE_DOCKER_LOG")" "the prune used compose down --remove-orphans"
assert_eq "2" "$(grep -c ' up ' "$FAKE_DOCKER_LOG")" "compose up was retried exactly once"
assert_match "$(cat "$work/up2.out")" 'port is already allocated' "the original bind error stays visible in the log"
assert_match "$(sed -n '1p' "$FAKE_DOCKER_LOG.env")" '^LW_HOST_PORT=[0-9]+$' "the first attempt pins a picked port"
assert_match "$(sed -n '3p' "$FAKE_DOCKER_LOG.env")" '^LW_HOST_PORT=[0-9]+$' "the retry exports a freshly picked LW_HOST_PORT"
if [ "$(sed -n '1p' "$FAKE_DOCKER_LOG.env")" != "LW_HOST_PORT=18000" ]; then
  pass "the first attempt no longer defaults to the historic port 18000"
else
  fail "the first attempt still defaults to the historic port 18000"
fi

# --- up: a seeded state file pins the port and is refreshed on collision -----
reset_fake
: >"$FAKE_DOCKER_LOG.env"
state3="$work/state/lw_host_port_3"
printf '18000\n' >"$state3"
printf 'fail\nok\n' >"$FAKE_DOCKER_FAILS"
unset LW_HOST_PORT
bash "$helper" up "$compose" lwproj "$state3" >"$work/up2b.out" 2>&1
assert_eq "0" "$?" "up with a state file recovers from a collision"
assert_eq 'LW_HOST_PORT=18000' "$(sed -n '1p' "$FAKE_DOCKER_LOG.env")" "the seeded port is handed to compose"
assert_match "$(cat "$work/up2b.out")" 'host port 18000 collision' "the collision log names the colliding port"
if [ "$(tr -dc '0-9' <"$state3")" = "18000" ]; then
  fail "the re-picked port replaces the stale one in the state file"
else
  pass "the re-picked port replaces the stale one in the state file"
fi
last_port="$(tail -n1 "$FAKE_DOCKER_LOG.env")"
if [ "$last_port" = "LW_HOST_PORT=18000" ]; then
  fail "the retry stops using the stale port"
else
  assert_match "$last_port" '^LW_HOST_PORT=[0-9]+$' "the retry stops using the stale port"
fi

# --- up: a second collision gives up (no unbounded retry loop) ---------------
reset_fake
printf 'fail\nfail\nok\n' >"$FAKE_DOCKER_FAILS"
bash "$helper" up "$compose" lwproj >"$work/up3.out" 2>&1
assert_eq "1" "$?" "up fails after a repeated collision"
assert_eq "2" "$(grep -c ' up ' "$FAKE_DOCKER_LOG")" "retries are bounded to one"

# --- up: non-bind failures are not retried -----------------------------------
reset_fake
cat >"$fake_bin/docker" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_DOCKER_LOG"
exit 1
FAKE
bash "$helper" up "$compose" lwproj >"$work/up4.out" 2>&1
assert_eq "1" "$?" "a non-bind failure still fails"
assert_eq "1" "$(grep -c ' up ' "$FAKE_DOCKER_LOG")" "a non-bind failure is not retried"

# --- argument validation -----------------------------------------------------
bash "$helper" port >/dev/null 2>&1
assert_eq "1" "$?" "port without a state file is rejected"
bash "$helper" up "$compose" >/dev/null 2>&1
assert_eq "1" "$?" "up without a project is rejected"
bash "$helper" bogus >/dev/null 2>&1
assert_eq "1" "$?" "an unknown subcommand is rejected"

printf '\n%d checks, %d failure(s)\n' "$case_no" "$failures"
[ "$failures" -eq 0 ]
