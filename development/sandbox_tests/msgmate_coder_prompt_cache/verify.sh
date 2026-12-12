#!/usr/bin/env bash
# Private sandbox test msgmate_coder_prompt_cache (ci#1365).
#
# Runs the same small coder task twice against the same workspace/chat context
# and asserts that the SECOND run reuses the provider prompt cache.
#
# The harness records per run (paths handed over as environment variables):
#   RUN1_REPLY / RUN2_REPLY  final bot reply JSON, containing the token usage
#   PREFIX1 / PREFIX2        the rendered request prefix (model + tools + system)
#
# All decision logic lives in the public repository next to its unit test, so
# this file stays a thin wrapper:
#   development/scripts/prompt_cache_gate.sh
#   development/scripts/tests/test_prompt_cache_gate.sh
set -euo pipefail

repo_root="${REPO_ROOT:-/workspace/open-chat-go}"
# shellcheck source=/dev/null
source "${repo_root}/development/scripts/prompt_cache_gate.sh"

prompt_cache_gate "${RUN1_REPLY:?missing RUN1_REPLY}" \
                   "${RUN2_REPLY:?missing RUN2_REPLY}" \
                   "${PREFIX1:-}" "${PREFIX2:-}"
