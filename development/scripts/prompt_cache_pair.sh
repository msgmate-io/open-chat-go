#!/usr/bin/env bash
# Two-run prompt-cache pair driver (ci#1365, umbrella ci#1357).
#
# `prompt_cache_gate.sh` (sibling file) owns the *verdict*: it reads two reply
# artefacts, computes `cached_tokens / prompt_tokens` for the second run and
# compares it against the configurable repo-variable threshold, emitting the
# rendered-prefix diff when the cache did not hit.
#
# This file owns the *plumbing* the private sandbox harness was missing: it runs
# the same small coder task twice in the same workspace/chat and writes the
# run-1/run-2 artefacts the gate and the report need, under stable names:
#
#   ${RESULTS_DIR}/${TEST_NAME}.prompt_cache.run1.json   reply of run 1
#   ${RESULTS_DIR}/${TEST_NAME}.prompt_cache.run2.json   reply of run 2
#   ${RESULTS_DIR}/${TEST_NAME}.prompt_cache.prefix1.txt rendered prefix, run 1
#   ${RESULTS_DIR}/${TEST_NAME}.prompt_cache.prefix2.txt rendered prefix, run 2
#   ${RESULTS_DIR}/${TEST_NAME}.prompt_cache.json        observed ratio record
#   ${RESULTS_DIR}/${TEST_NAME}.report.md                published ratio line
#
# Usage (from a private-suite `verify.sh`, which only sources public fragments):
#
#   source development/scripts/prompt_cache_pair.sh
#   prompt_cache_pair_run  "$TEST_NAME" "$RESULTS_DIR" ./run_once.sh
#   prompt_cache_pair_gate "$TEST_NAME" "$RESULTS_DIR"
#
# `run_once.sh` is invoked with RUN=1 / RUN=2 plus RUN_DIR (a fresh dir per run)
# and RUN_REPLY (the path it must write its API reply JSON to). It may also write
# RUN_PREFIX (the exact rendered request prefix) — without it the gate cannot
# name the cause, so the run is treated as a harness failure, not a pass.
#
# The threshold is never hard-coded here: `prompt_cache_gate` resolves it from
# the repository variable, so it can be tightened without touching code.

# shellcheck shell=bash

_pcp_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=prompt_cache_gate.sh
. "${_pcp_dir}/prompt_cache_gate.sh"

_pcp_art() { # <test> <results-dir> <suffix> -> path
  printf '%s/%s.prompt_cache.%s\n' "${2%/}" "$1" "$3"
}

# prompt_cache_pair_run <test-name> <results-dir> <runner>
#
# Drives both runs. Returns non-zero when a run did not produce its artefacts
# (upstream breakage), which must never be reported as a cache pass.
prompt_cache_pair_run() {
  local test="${1:?test name}" results="${2:?results dir}" runner="${3:?runner}"
  mkdir -p "$results" || return 1

  local run reply prefix
  for run in 1 2; do
    reply="$(_pcp_art "$test" "$results" "run${run}.json")"
    prefix="$(_pcp_art "$test" "$results" "prefix${run}.txt")"
    local run_dir
    run_dir="$(mktemp -d)"
    rm -f "$reply" "$prefix"

    RUN="$run" RUN_DIR="$run_dir" RUN_REPLY="$reply" RUN_PREFIX="$prefix" \
      "$runner" >"$run_dir/stdout.log" 2>&1
    local rc=$?

    if [ ! -s "$reply" ]; then
      printf 'prompt-cache gate: harness plumbing error - run %s wrote no reply to %s (rc=%s)\n' \
        "$run" "$reply" "$rc" >&2
      [ "$rc" -ne 0 ] || rc=1
      rm -rf "$run_dir"
      return "$rc"
    fi
    if [ ! -s "$prefix" ]; then
      printf 'prompt-cache gate: harness plumbing error - run %s wrote no rendered prefix to %s\n' \
        "$run" "$prefix" >&2
      rm -rf "$run_dir"
      return 1
    fi
    rm -rf "$run_dir"
  done
  return 0
}

# prompt_cache_pair_ratio_record <test-name> <results-dir>
#
# Prints "cached prompt ratio" observed on run 2 and records it as JSON next to
# the artefacts so the report can publish it even when the gate passes.
prompt_cache_pair_ratio_record() {
  local test="${1:?}" results="${2:?}"
  local reply usage cached prompt ratio
  reply="$(_pcp_art "$test" "$results" 'run2.json')"
  usage="$(prompt_cache_usage "$reply")" || usage=""
  cached="${usage%% *}"; prompt="${usage##* }"
  cached="${cached:-0}"; prompt="${prompt:-0}"
  ratio="$(prompt_cache_ratio "$cached" "$prompt")"
  printf '%s %s %s\n' "$cached" "$prompt" "$ratio"

  jq -n --argjson cached "$cached" --argjson prompt "$prompt" \
    --arg ratio "$ratio" --arg test "$test" \
    '{test: $test, run: 2, cached_tokens: $cached, prompt_tokens: $prompt,
      ratio: ($ratio | tonumber)}' \
    >"$(_pcp_art "$test" "$results" 'json')" 2>/dev/null
}

# prompt_cache_pair_report <test-name> <results-dir> <cached> <prompt> <ratio> <verdict>
prompt_cache_pair_report() {
  local test="${1:?}" results="${2:?}"
  local cached="${3:-0}" prompt="${4:-0}" ratio="${5:-0}" verdict="${6:-unknown}"
  printf -- '- `%s` run 2: `cached_tokens=%s` / `prompt_tokens=%s` -> ratio **%s** (%s)\n' \
    "$test" "$cached" "$prompt" "$ratio" "$verdict" \
    >>"${results%/}/${test}.report.md"
}

# prompt_cache_pair_gate <test-name> <results-dir>
#
# Delegates the verdict to `prompt_cache_gate` (threshold = repo variable) and,
# on failure, names the likely cause with the diff of the rendered prefixes.
prompt_cache_pair_gate() {
  local test="${1:?}" results="${2:?}"
  local run1 run2 prefix1 prefix2
  run1="$(_pcp_art "$test" "$results" 'run1.json')"
  run2="$(_pcp_art "$test" "$results" 'run2.json')"
  prefix1="$(_pcp_art "$test" "$results" 'prefix1.txt')"
  prefix2="$(_pcp_art "$test" "$results" 'prefix2.txt')"

  local record cached prompt ratio verdict out rc
  record="$(prompt_cache_pair_ratio_record "$test" "$results")"
  cached="${record%% *}"; record="${record#* }"
  prompt="${record%% *}"; ratio="${record##* }"

  out="$(prompt_cache_gate "$run1" "$run2" "$prefix1" "$prefix2" 2>&1)"
  rc=$?
  if [ "$rc" -eq 2 ]; then
    # No token usage at all: a measurement/recorder problem, not a cache miss.
    prompt_cache_pair_report "$test" "$results" "$cached" "$prompt" "$ratio" \
      "unmeasurable"
    printf '%s\n' "$out" >&2
    return 2
  fi
  if [ "$rc" -eq 0 ]; then
    verdict="cache hit"
    prompt_cache_pair_report "$test" "$results" "$cached" "$prompt" "$ratio" "$verdict"
    printf '%s\n' "$out"
    return 0
  fi

  verdict="cache miss"
  prompt_cache_pair_report "$test" "$results" "$cached" "$prompt" "$ratio" "$verdict"
  cat >&2 <<EOF
prompt-cache gate FAILED for '${test}': run 2 reused only ${ratio} of ${prompt} prompt tokens (${cached} cached), below the configured threshold.
Likely cause: the rendered request prefix changed between the two runs, so the provider could not reuse the cached prefix. Common triggers: a dynamic value (timestamp, id, trace/span, retry counter) in the system prompt or tool descriptions, tool list order changing between runs, or a system prompt edited between runs.
Rendered request prefix diff (run 1 vs run 2) - expected to be empty:
$(diff -u "$prefix1" "$prefix2" 2>/dev/null || true)
EOF
  printf '%s\n' "$out" >&2
  return "$rc"
}
