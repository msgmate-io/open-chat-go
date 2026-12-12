#!/usr/bin/env bash
# Private sandbox test msgmate_coder_prompt_cache (ci#1365).
#
# Runs the same small coder task twice against the same workspace/chat context
# and asserts that the SECOND run reuses the provider prompt cache.
#
# The harness hands the recorded per-run evidence over as environment variables:
#   RUN1_REPLY / RUN2_REPLY  final bot reply JSON, containing the token usage
#   PREFIX1 / PREFIX2        the rendered request prefix (model + tools + system)
#
# Those captures are the contract with the harness, so a harness that changed
# its evidence paths must fail loudly here instead of dying inside `set -u` with
# an unreadable "missing RUN1_REPLY" (which looks like a cache regression when it
# is a plumbing regression).
#
# All decision logic lives in the public repository next to its unit test, so
# this file stays a thin wrapper:
#   development/scripts/prompt_cache_gate.sh
#   development/scripts/tests/test_prompt_cache_gate.sh
set -uo pipefail

repo_root="${REPO_ROOT:-/workspace/open-chat-go}"

missing=""
for var in RUN1_REPLY RUN2_REPLY; do
  if [ -z "${!var:-}" ]; then
    missing="$missing $var"
  elif [ ! -f "${!var}" ]; then
    echo "[verify] x ${var}=${!var} does not exist - the harness did not record the reply" >&2
    missing="$missing $var(file-missing)"
  fi
done
if [ -n "$missing" ]; then
  echo "[verify] x prompt-cache gate cannot run: harness evidence missing:${missing}" >&2
  echo "[verify]   expected RUN1_REPLY and RUN2_REPLY to point at the finished" >&2
  echo "[verify]   bot reply JSON of the first and second identical coder run," >&2
  echo "[verify]   plus optional PREFIX1/PREFIX2 (rendered request prefix)." >&2
  echo "[verify]   This is a harness plumbing failure, NOT a prompt-cache regression." >&2
  exit 2
fi

# shellcheck source=/dev/null
source "${repo_root}/development/scripts/prompt_cache_gate.sh"

prompt_cache_gate "$RUN1_REPLY" "$RUN2_REPLY" "${PREFIX1:-}" "${PREFIX2:-}"
