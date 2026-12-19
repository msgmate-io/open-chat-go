#!/usr/bin/env bash
# ci#1686: runner containers share a host, so every fixed published host port
# (redis 6380, backend 1984) collides as soon as two CI jobs run concurrently.
# Source this file and call `ci_alloc_compose_env VAR...` inside a step: it
# allocates a per-job compose project name plus free host ports and exports them
# through $GITHUB_ENV so every later step (and docker compose) sees them.

ci_port_free() {
  local port="$1"
  if (exec 3<>"/dev/tcp/127.0.0.1/${port}") 2>/dev/null; then
    exec 3<&- 2>/dev/null || true
    return 1
  fi
  return 0
}

ci_pick_port() {
  local base="$1" name="$2" start off port
  start=$(( RANDOM % 400 ))
  for off in $(seq 0 399); do
    port=$(( base + ((start + off) % 400) * 10 ))
    if ci_port_free "${port}"; then
      echo "${port}"
      return 0
    fi
  done
  echo "::error::ci#1686 pre-flight: no free host port left for ${name} on this runner. Another CI job or a stale container is holding them; inspect 'docker compose ls' and 'ss -ltn' on the runner and remove stale CI compose projects." >&2
  return 1
}

ci_alloc_compose_env() {
  local rc=0 name base port v
  if [ -z "${COMPOSE_PROJECT_NAME:-}" ]; then
    COMPOSE_PROJECT_NAME="occi-$(printf '%s' "${FORGEJO_RUN_ID:-${GITHUB_RUN_ID:-0}}-${GITHUB_JOB:-${FORGEJO_JOB:-job}}-$$-$(date +%s)" | cksum | cut -d' ' -f1)"
    export COMPOSE_PROJECT_NAME
  fi
  for name in "$@"; do
    case "${name}" in
      BACKEND_PORT) base=18800 ;;
      REDIS_PORT)   base=18801 ;;
      *) echo "::error::ci#1686: unknown CI port variable ${name}" >&2; rc=1; continue ;;
    esac
    if ! port="$(ci_pick_port "${base}" "${name}")"; then
      rc=1
      continue
    fi
    export "${name}=${port}"
  done
  {
    echo "COMPOSE_PROJECT_NAME=${COMPOSE_PROJECT_NAME}"
    for name in "$@"; do
      v="${!name:-}"
      [ -n "${v}" ] && echo "${name}=${v}"
    done
  } >> "${GITHUB_ENV:-/dev/null}"
  echo "ci#1686: compose project ${COMPOSE_PROJECT_NAME}; exported ports: ${*:-none}"
  return "${rc}"
}
