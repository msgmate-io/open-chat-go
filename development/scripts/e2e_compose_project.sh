#!/usr/bin/env bash
# ci#1322: per-run compose project + host-port reclamation for the E2E shards.
#
# Why this exists
# ---------------
# E2E shard 3/4 of consolidation run r112 (open-chat-go#85) never reached a
# test. The stack bring-up died with:
#
#   failed to bind host port 0.0.0.0:6380 for TCP: port is already allocated
#
# The job brought `docker-compose.ci.yaml` up under the *default* compose
# project name (the checkout directory, `open-chat-go`). A stack left over from
# an earlier run on the same runner pod still published host ports 1984
# (backend) and 6380 (redis), so the new shard could not bind them and the gate
# reported a plain test failure - a flaky gate, not a regression.
#
# Two guarantees, both cheap:
#   1. Every compose call of a shard addresses a project name that is unique per
#      run *and* per shard: `oc-e2e-<run_id>-<shard>`. Two shards (or two runs)
#      can never collide, and teardown addresses the stack it brought up.
#   2. Before bring-up the shard tears its own project down (`down -v
#      --remove-orphans`) and then reclaims the host ports the CI compose file
#      publishes by removing whatever container still holds them - from a
#      leftover run of any project. One E2E job per runner pod, so reclaiming
#      the port holders is safe.
#
# Reclamation is bounded (`E2E_PORT_RECLAIM_RETRIES`, default 3): a port that
# stays held is an explicit non-zero exit, never an endless loop and never a
# silent pass.
#
# Usage
#   e2e_compose_project.sh name      # print the per-run project name
#   e2e_compose_project.sh prepare   # own-project down + host-port reclaim
#   e2e_compose_project.sh down      # own-project down, best effort
#
# Environment
#   E2E_RUN_ID                 run identity (falls back to GITHUB_RUN_ID)
#   E2E_SHARD                  shard index   (falls back to SHARD_INDEX)
#   COMPOSE_PROJECT_NAME       if set, must already be a per-run name
#   E2E_COMPOSE_FILE           compose file (default docker-compose.ci.yaml)
#   E2E_ENV_FILE               optional --env-file, only used when it exists
#   E2E_PORTS                  host ports to reclaim (default "1984 6380")
#   E2E_PORT_RECLAIM_RETRIES   bounded reclaim attempts (default 3)
#   E2E_PORT_RECLAIM_BACKOFF   seconds between attempts (default 1)
#
# Exit codes: 0 ok, 1 ports still held, 2 usage, 3 unusable environment
# (no run identity, non per-run project name, docker CLI missing).
set -euo pipefail

readonly PROJECT_PREFIX="oc-e2e"

log() { printf 'e2e-compose: %s\n' "$*" >&2; }

die() {
  local code="$1"
  shift
  printf 'e2e-compose: %s\n' "$*" >&2
  exit "$code"
}

usage() {
  cat >&2 <<'USAGE'
usage: e2e_compose_project.sh <name|prepare|down>

  name     print the per-run, per-shard compose project name (oc-e2e-<run>-<shard>)
  prepare  tear down this shard's project, then reclaim the E2E host ports
  down     tear down this shard's project (best effort) and reclaim its ports
USAGE
}

# --- naming -----------------------------------------------------------------

project_name() {
  local run_id="${E2E_RUN_ID:-${GITHUB_RUN_ID:-}}"
  local shard="${E2E_SHARD:-${SHARD_INDEX:-}}"
  local sanitised

  [ -n "$run_id" ] || die 3 \
    "cannot derive a compose project name: no run identity (set E2E_RUN_ID or GITHUB_RUN_ID)"
  [ -n "$shard" ] || die 3 \
    "cannot derive a compose project name: no shard index (set E2E_SHARD)"

  # Compose project names are [a-z0-9][a-z0-9_-]*; map anything else to '-'
  # so a `3/4` shard or a dotted run id cannot produce an invalid name.
  sanitised="$(printf '%s-%s-%s' "$PROJECT_PREFIX" "$run_id" "$shard" \
    | tr '[:upper:]' '[:lower:]' \
    | sed -E 's/[^a-z0-9_-]+/-/g; s/^[^a-z0-9]+//; s/-+$//')"
  [ -n "$sanitised" ] || die 3 "compose project name sanitised to empty"
  printf '%s\n' "$sanitised"
}

# The project the shard must address. A caller-supplied COMPOSE_PROJECT_NAME is
# honoured only when it is already per-run scoped: the whole bug was operating
# on the checkout-derived default project, so anything that does not carry the
# `oc-e2e-<run>-<shard>` shape is refused instead of silently shared.
resolve_project() {
  local project="${COMPOSE_PROJECT_NAME:-}"

  if [ -n "$project" ]; then
    case "$project" in
      "${PROJECT_PREFIX}"-*)
        printf '%s\n' "$project"
        return 0
        ;;
      *)
        die 3 "refusing to operate on compose project '${project}': not per-run scoped (expected ${PROJECT_PREFIX}-<run_id>-<shard>)"
        ;;
    esac
  fi

  project_name
}

# --- docker plumbing --------------------------------------------------------

require_docker() {
  command -v docker >/dev/null 2>&1 \
    || die 3 "docker CLI not found on PATH; cannot manage the E2E compose stack"
}

# One place that builds the compose invocation, so the project name can never be
# dropped from a call and fall back to the default project.
compose() {
  local args=(compose --project-name "$PROJECT")

  if [ -n "${E2E_COMPOSE_FILE:-}" ]; then
    args+=(-f "$E2E_COMPOSE_FILE")
  fi
  if [ -n "${E2E_ENV_FILE:-}" ]; then
    if [ -f "$E2E_ENV_FILE" ]; then
      args+=(--env-file "$E2E_ENV_FILE")
    else
      log "env file ${E2E_ENV_FILE} does not exist yet; compose runs without --env-file"
    fi
  fi

  docker "${args[@]}" "$@"
}

# Container ids (of any compose project) currently publishing one of the E2E
# host ports.
port_holders() {
  local port id
  for port in ${E2E_PORTS}; do
    while IFS= read -r id; do
      [ -n "$id" ] && printf '%s\n' "$id"
    done < <(docker ps -q --filter "publish=${port}" 2>/dev/null || true)
  done | awk '!seen[$0]++'
}

# reclaim_ports <strict|best-effort>
#   strict      -> exit 1 when a host port stays held after the retry budget
#   best-effort -> report and continue (teardown must never fail a job)
reclaim_ports() {
  local mode="$1"
  local attempts="${E2E_PORT_RECLAIM_RETRIES:-3}"
  local backoff="${E2E_PORT_RECLAIM_BACKOFF:-1}"
  local attempt=1 holders

  case "$attempts" in
    ''|*[!0-9]*) die 3 "E2E_PORT_RECLAIM_RETRIES must be a positive integer (got '${attempts}')" ;;
  esac
  [ "$attempts" -ge 1 ] || die 3 "E2E_PORT_RECLAIM_RETRIES must be >= 1 (got '${attempts}')"

  while :; do
    holders="$(port_holders | tr '\n' ' ')"
    holders="${holders% }"
    if [ -z "$holders" ]; then
      return 0
    fi

    log "removing containers still publishing E2E host ports (${E2E_PORTS}): ${holders}"
    # shellcheck disable=SC2086  # word splitting is intended: one id per word
    docker rm -f ${holders} >/dev/null 2>&1 || true

    if [ "$(port_holders | wc -l)" -eq 0 ]; then
      return 0
    fi

    if [ "$attempt" -ge "$attempts" ]; then
      local still
      still="$(port_holders | tr '\n' ' ')"
      still="${still% }"
      if [ "$mode" = "strict" ]; then
        die 1 "host ports still held after ${attempts} reclaim attempt(s): ${still} (ports: ${E2E_PORTS})"
      fi
      log "warning: host ports still held after ${attempts} reclaim attempt(s): ${still}"
      return 0
    fi

    attempt=$((attempt + 1))
    [ "$backoff" = "0" ] || sleep "$backoff"
  done
}

# --- subcommands ------------------------------------------------------------

cmd_name() {
  resolve_project
}

cmd_prepare() {
  require_docker
  local project
  project="$(resolve_project)"
  export PROJECT="$project"

  log "preparing compose project ${project} for the E2E shard"
  # Our own project first (stale networks/volumes from a previous run on this
  # pod), then whatever foreign container still holds the host ports.
  compose down -v --remove-orphans >/dev/null 2>&1 \
    || log "project ${project} had nothing to tear down (or down failed); continuing"
  reclaim_ports strict
}

cmd_down() {
  require_docker
  local project
  project="$(resolve_project)"
  export PROJECT="$project"

  log "tearing down compose project ${project}"
  compose down -v --remove-orphans >/dev/null 2>&1 \
    || log "project ${project} had nothing to tear down (or down failed); continuing"
  reclaim_ports best-effort
}

# --- entrypoint -------------------------------------------------------------

main() {
  E2E_PORTS="${E2E_PORTS:-1984 6380}"
  E2E_COMPOSE_FILE="${E2E_COMPOSE_FILE-docker-compose.ci.yaml}"
  export E2E_PORTS E2E_COMPOSE_FILE

  [ "$#" -ge 1 ] || die 2 "missing subcommand; $(usage)"
  case "$1" in
    name) cmd_name ;;
    prepare) cmd_prepare ;;
    down) cmd_down ;;
    -h|--help|help) usage ;;
    *) die 2 "unknown subcommand '$1'; $(usage)" ;;
  esac
}

main "$@"
