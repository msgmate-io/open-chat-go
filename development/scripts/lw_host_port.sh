#!/usr/bin/env bash
# ci#1605: per-run host port for the Little World (`lw_rest_api_*`) sim stacks.
#
# Why this exists
# ---------------
# The lw sim compose file publishes a *host* port
# (`127.0.0.1:${LW_HOST_PORT:-18000}:8000`). A fixed port aborts the whole
# private-composite round whenever two runs share one docker daemon - a
# concurrent shard, a pod with capacity > 1, or an orphaned container left by an
# interrupted earlier run:
#
#   Bind for 127.0.0.1:18000 failed: port is already allocated
#
# This helper holds the reusable logic so the gate stays reviewable and tested
# in the open (the private test definitions live in
# msgmate-io/open-chat-go-ci and source it):
#
#   port <state-file>              free 127.0.0.1 port, reused via <state-file>
#   resolve <project> <svc> [cport] host port actually published by compose
#   up <compose-file> <project> [state-file]
#                                  compose up; on a bind collision prune the
#                                  project's orphans, re-pick the port and
#                                  retry exactly once
#
# The port is persisted in a per-scenario state file (and exported as
# LW_HOST_PORT for the compose interpolation) because setup and verify run as
# separate hook processes: picking again in verify would probe a port nothing
# listens on.
set -euo pipefail

die() {
  printf 'lw_host_port: %s\n' "$*" >&2
  exit 1
}

# pick_port: print a free TCP port on 127.0.0.1.
pick_port() {
  if command -v python3 >/dev/null 2>&1; then
    python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
    return 0
  fi
  # No python3: fall back to a run-scoped offset on top of the historic base so
  # two concurrent runs rarely share a port.
  printf '%s\n' "$((18000 + ($$ % 1000)))"
}

# remember_port <state-file> <port>: persist so a later hook reuses the choice.
remember_port() {
  local state_file="${1:-}" port="${2:-}"
  [ -n "$state_file" ] || return 0
  mkdir -p "$(dirname "$state_file")" 2>/dev/null || true
  printf '%s\n' "$port" >"$state_file" 2>/dev/null || true
}

cmd_port() {
  local state_file="${1:-}"
  [ -n "$state_file" ] || die "port: state-file argument is required"

  local cached=""
  if [ -s "$state_file" ]; then
    cached="$(tr -dc '0-9' <"$state_file" || true)"
    if [ -n "$cached" ]; then
      printf '%s\n' "$cached"
      return 0
    fi
  fi

  local port
  port="$(pick_port)"
  remember_port "$state_file" "$port"
  printf '%s\n' "$port"
}

cmd_resolve() {
  local project="${1:-}" service="${2:-}" container_port="${3:-8000}"
  [ -n "$project" ] || die "resolve: compose project is required"
  [ -n "$service" ] || die "resolve: service name is required"

  # `docker compose port` prints e.g. "127.0.0.1:41237"; take the last field.
  docker compose -p "$project" port "$service" "$container_port" 2>/dev/null |
    awk -F: 'NF>1 {print $NF}' | tail -n1
}

cmd_up() {
  local compose_file="${1:-}" project="${2:-}" state_file="${3:-}"
  [ -n "$compose_file" ] || die "up: compose file is required"
  [ -n "$project" ] || die "up: compose project is required"
  [ -f "$compose_file" ] || die "up: compose file not found: $compose_file"

  # Always hand compose an explicitly picked port (never the historic default
  # 18000), reusing the state file when a previous hook already chose one.
  local port="${LW_HOST_PORT:-}"
  if [ -z "$port" ] && [ -n "$state_file" ]; then
    port="$(cmd_port "$state_file")"
  fi
  if [ -z "$port" ]; then
    port="$(pick_port)"
  fi
  export LW_HOST_PORT="$port"

  local attempt=1 out
  while :; do
    if out="$(docker compose -p "$project" -f "$compose_file" up -d --no-build 2>&1)"; then
      printf '%s\n' "$out"
      return 0
    fi
    printf '%s\n' "$out" >&2
    # A bind collision is the one failure worth a retry: an orphaned container
    # from an interrupted run still holds the port, or a concurrent run already
    # took ours. Prune this project's orphans, move to a fresh port and try
    # exactly once more - a second collision is a real error.
    if [ "$attempt" -eq 1 ] && grep -qi 'port is already allocated\|address already in use' <<<"$out"; then
      printf 'lw_host_port: host port %s collision, pruning orphans of %s and retrying once\n' \
        "${port:-?}" "$project" >&2
      docker compose -p "$project" -f "$compose_file" down --remove-orphans \
        >/dev/null 2>&1 || true
      port="$(pick_port)"
      export LW_HOST_PORT="$port"
      remember_port "$state_file" "$port"
      attempt=2
      sleep 1
      continue
    fi
    return 1
  done
}

main() {
  local sub="${1:-}"
  shift || true
  case "$sub" in
    port) cmd_port "$@" ;;
    resolve) cmd_resolve "$@" ;;
    up) cmd_up "$@" ;;
    -h | --help | help) sed -n '2,26p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "unknown subcommand: ${sub:-<none>} (want: port|resolve|up)" ;;
  esac
}

main "$@"
