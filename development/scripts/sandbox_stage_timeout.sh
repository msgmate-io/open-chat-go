#!/usr/bin/env bash
# Sourceable helper: run one sandbox-test stage with a hard, pipe-safe budget.
#
# Why this exists (ci#1293): the sandbox runner wrapped every attempt in
# `timeout --foreground --kill-after=30 <budget> bash .../run_test.sh | tee -a <log>`.
# `timeout --foreground` signals ONLY the direct child (no new process group), so a
# grandchild that `run_test.sh` spawned - a `docker exec`, `docker compose up`, a
# `curl` against a dev backend that accepts the socket but never answers - survives
# the SIGKILL and keeps the write end of the `tee` pipe open. `tee` then blocks
# forever, the step never returns, and the test hangs far past its budget with no
# stage named: `lw_rest_api_email_pin` sat there for 48m37s while the outer 1800s
# budget was never enforced.
#
# Two guarantees, both cheap:
#   1. The stage's stdout/stderr go to a FILE, never to the caller's CI log pipe, so
#      no long-lived descendant can hold the log pipe open. The captured output is
#      replayed after the stage ends (or after it is killed).
#   2. On budget exhaustion the whole process TREE is reaped (TERM, grace, KILL), so
#      the stage dies with its children instead of leaking a wedged docker client.
# Every failure is reported as `[stage: <name>]`, so a failure inside a test hook is
# attributable instead of surfacing as an anonymous job timeout.
#
# Usage (from a workflow `run:` block or from run_test.sh):
#   . development/scripts/sandbox_stage_timeout.sh
#   sandbox_stage_run <stage-name> <budget-seconds> -- <command> [args...]
#
# Returns the command's exit status, or 124 when the budget was exhausted.

sandbox_stage_children() {
  # Print every descendant of $1 (Linux /proc; the sandbox runners are Linux).
  local parent="$1" child
  [ -n "$parent" ] || return 0
  for child in $(cat /proc/"$parent"/task/*/children 2>/dev/null); do
    printf '%s\n' "$child"
    sandbox_stage_children "$child"
  done
}

sandbox_stage_reap() {
  # Kill the whole process tree rooted at $1: TERM, grace period, then KILL.
  local root="$1" grace="${2:-3}" pids pid waited=0
  [ -n "$root" ] || return 0
  pids="$(sandbox_stage_children "$root" | tac 2>/dev/null || sandbox_stage_children "$root")"
  for pid in $pids "$root"; do
    kill -TERM "$pid" 2>/dev/null || true
  done
  while [ "$waited" -lt "$grace" ]; do
    alive=0
    for pid in $pids "$root"; do
      kill -0 "$pid" 2>/dev/null && alive=1
    done
    [ "$alive" -eq 0 ] && return 0
    sleep 1
    waited=$(( waited + 1 ))
  done
  for pid in $pids "$root"; do
    kill -KILL "$pid" 2>/dev/null || true
  done
  return 0
}

sandbox_stage_run() {
  local stage="$1" budget="$2"
  shift 2 || return 2
  [ "${1:-}" = "--" ] && shift
  if [ -z "$stage" ] || [ -z "$budget" ] || [ "$#" -eq 0 ]; then
    echo "sandbox_stage_run: usage: sandbox_stage_run <stage> <budget-seconds> -- <command> [args...]" >&2
    return 2
  fi

  local tmpdir log rcfile pid rc=0 deadline
  tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/sandbox-stage-XXXXXX")" || return 2
  log="$tmpdir/output.log"
  rcfile="$tmpdir/exit_status"

  # Redirect the stage into a private file: the CI log pipe is never inherited by
  # the stage or its grandchildren (guarantee 1).
  ( "$@" >"$log" 2>&1; printf '%s\n' "$?" >"$rcfile" ) &
  pid=$!

  deadline=$(( $(date +%s) + budget ))
  while [ ! -s "$rcfile" ]; do
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "::error::[stage: ${stage}] exceeded its ${budget}s budget; reaping the process tree (ci#1293)" >&2
      sandbox_stage_reap "$pid"
      rc=124
      break
    fi
    sleep 1
  done

  # Replay whatever the stage managed to write (bounded) so the log stays useful.
  if [ -s "$log" ]; then
    tail -c "${SANDBOX_STAGE_LOG_BYTES:-200000}" "$log"
  fi

  if [ "$rc" -eq 0 ]; then
    rc="$(cat "$rcfile" 2>/dev/null || echo 1)"
    [ -n "$rc" ] || rc=1
  fi

  # Never leave leaked descendants behind, even on success (a backgrounded docker
  # client from a finished hook would otherwise outlive the whole test).
  sandbox_stage_reap "$pid" 1
  rm -rf "$tmpdir"
  return "$rc"
}
