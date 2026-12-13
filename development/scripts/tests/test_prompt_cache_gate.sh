#!/usr/bin/env bash
# Unit tests for development/scripts/prompt_cache_gate.sh (ci#1365).
#
# The gate itself is expensive (two real coder runs in the private sandbox suite),
# so the decision logic - threshold resolution, usage parsing, prefix
# fingerprinting and the failure message - is pinned here with recorded reply
# fixtures. What must not regress:
#
#   * a warm run that reuses the cache passes, a cold one fails;
#   * a *deliberately mutated* prompt prefix fails with a message that names the
#     cause and shows the diff (this is the acceptance criterion of the ticket);
#   * a miss with a byte-identical prefix does NOT blame the prefix;
#   * the threshold is configurable, an unusable value never silently disables
#     the gate, and the observed ratio is published in the report line.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
gate_script="${script_dir}/../prompt_cache_gate.sh"
[ -f "$gate_script" ] || { echo "missing ${gate_script}" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
case_no=0

# run_gate <run1-reply> <run2-reply> [prefix-1] [prefix-2]
#
# Calls prompt_cache_gate in a clean subshell so the threshold environment of a
# case cannot leak into the next one; prints the gate's combined output and
# returns its exit code (0 pass, 1 fail, 2 unmeasurable).
run_gate() {
  # A subshell keeps the threshold environment of one case out of the next.
  ( set -uo pipefail
    source "$gate_script" >/dev/null
    prompt_cache_gate "$@" ) 2>&1
}

# run_verdict <run1-reply> <run2-reply> [prefix-1] [prefix-2]
#
# Prints the one-line report JSON for the case.
run_verdict() {
  ( set -uo pipefail
    source "$gate_script" >/dev/null
    prompt_cache_verdict_json "$@" ) 2>&1
}

# assert_gate <expected-exit> <expected-substring|-> <description> <run1> <run2> [prefix-1] [prefix-2]
assert_gate() {
  local expected="$1" needle="$2" description="$3"
  shift 3
  case_no=$(( case_no + 1 ))
  local actual out
  set +e
  out="$(run_gate "$@")"
  actual=$?
  set -e
  if [ "$actual" -ne "$expected" ]; then
    printf 'not ok %d - %s (exit expected=%s actual=%s)\n%s\n' \
      "$case_no" "$description" "$expected" "$actual" "$out"
    failures=$(( failures + 1 ))
    return
  fi
  if [ "$needle" != '-' ] && ! printf '%s' "$out" | grep -qF -- "$needle"; then
    printf 'not ok %d - %s (missing %q)\n%s\n' "$case_no" "$description" "$needle" "$out"
    failures=$(( failures + 1 ))
    return
  fi
  printf 'ok %d - %s\n' "$case_no" "$description"
}

# make_reply <file> <cached> <prompt> [dialect]
# OpenAI-shaped bot reply: the usage of the last tool round is the sample.
make_reply() {
  local file="$1" cached="$2" prompt="$3" dialect="${4:-openai}"
  if [ "$dialect" = 'anthropic' ]; then
    cat >"$file" <<EOF
{"messages":[
  {"role":"assistant","tool_calls":[{"id":"c1","function":{"name":"coder_read"}}]},
  {"role":"assistant","usage":{"prompt_tokens":${prompt},"output_tokens":42,"cache_read_input_tokens":${cached}}}
]}
EOF
    return
  fi
  cat >"$file" <<EOF
{"messages":[
  {"role":"assistant","usage":{"prompt_tokens":900,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens":10}},
  {"role":"assistant","tool_calls":[{"id":"c1","function":{"name":"coder_read"}}]},
  {"role":"assistant","usage":{"prompt_tokens":${prompt},"completion_tokens":42,
    "prompt_tokens_details":{"cached_tokens":${cached}}}}
]}
EOF
}

# make_prefix <out> <system-text> [tool-order]
# The rendered request prefix: model id + tool schema list + system prompt.
make_prefix() {
  local out="$1" system="$2" order="${3:-read,edit}"
  local tools
  case "$order" in
    read,edit) tools='[{"name":"coder_read"},{"name":"coder_edit"}]' ;;
    edit,read) tools='[{"name":"coder_edit"},{"name":"coder_read"}]' ;;
    *) tools='[]' ;;
  esac
  printf '%s' "$(jq -cn \
    --arg model 'deepseek/deepseek-v4-flash-0731' \
    --argjson tools "$tools" \
    --arg system "$system" \
    '{model:$model, tools:$tools, system:"\($system)"}')" >"$out"
}

prefix_warm="$work/prefix-warm.json"
prefix_warm_copy="$work/prefix-warm-copy.json"
prefix_mutated="$work/prefix-mutated.json"
prefix_reordered="$work/prefix-reordered.json"

make_prefix "$prefix_warm" 'You are the msgmate coder. Workspace: {{WORKDIR}}.'
# Same prefix, different key order and whitespace: canonicalisation must treat
# this as unchanged, otherwise the gate cries "prefix changed" on every run.
jq -S '.' "$prefix_warm" >"$prefix_warm_copy"
make_prefix "$prefix_mutated" 'You are the msgmate coder. Workspace: {{WORKDIR}}. Current time: 2026-02-03T04:05:06Z.'
make_prefix "$prefix_reordered" 'You are the msgmate coder. Workspace: {{WORKDIR}}.' 'edit,read'

# A warm run that reuses the cache: cold first run, cached second run.
reply_cold="$work/run1-cold.json"
reply_warm="$work/run2-warm.json"
reply_miss="$work/run2-miss.json"
reply_zero_prompt="$work/run2-zero-prompt.json"
reply_no_usage="$work/run1-no-usage.json"
reply_anthropic="$work/run2-anthropic.json"

make_reply "$reply_cold" 0 12000
make_reply "$reply_warm" 9000 12000            # ratio 0.75
make_reply "$reply_miss" 0 12000               # ratio 0.00
make_reply "$reply_zero_prompt" 0 0
make_reply "$reply_anthropic" 8000 12000 anthropic
printf '{"messages":[{"role":"assistant","content":"done"}]}' >"$reply_no_usage"

# --- the happy path -------------------------------------------------------
assert_gate 0 'prompt_cache_gate: PASS' \
  'a warm run above the threshold passes' \
  "$reply_cold" "$reply_warm" "$prefix_warm" "$prefix_warm_copy"

# --- threshold is configurable -------------------------------------------
OCI_PROMPT_CACHE_MIN_HIT_RATIO='0.80' assert_gate 1 'ratio 0.7500 < threshold 0.8000' \
  'a stricter repository variable makes the same run fail' \
  "$reply_cold" "$reply_warm" "$prefix_warm" "$prefix_warm_copy"

OCI_PROMPT_CACHE_MIN_HIT_RATIO='0.50' assert_gate 0 'threshold 0.5000' \
  'a looser repository variable makes the same run pass' \
  "$reply_cold" "$reply_warm" "$prefix_warm" "$prefix_warm_copy"

PROMPT_CACHE_MIN_HIT_RATIO='0.10' assert_gate 0 'threshold 0.1000' \
  'the bare variable spelling is honoured too' \
  "$reply_cold" "$reply_warm"

# A typo must not turn into "threshold 0 passes on a total miss": fall back to
# the default and say so in the log.
OCI_PROMPT_CACHE_MIN_HIT_RATIO='banana' assert_gate 1 '::warning::prompt cache gate' \
  'a non-numeric threshold warns and falls back to the default' \
  "$reply_cold" "$reply_miss"
OCI_PROMPT_CACHE_MIN_HIT_RATIO='banana' assert_gate 1 'ratio 0.0000 < threshold 0.3000' \
  'a non-numeric threshold still fails a total miss' \
  "$reply_cold" "$reply_miss"
OCI_PROMPT_CACHE_MIN_HIT_RATIO='1.50' assert_gate 1 'threshold 0.3000' \
  'an out-of-range threshold is rejected instead of disabling the gate' \
  "$reply_cold" "$reply_miss"

# --- the failing warm run names the cause --------------------------------
assert_gate 1 'prompt cache gate FAILED' \
  'a cold warm-run fails the gate' \
  "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_warm_copy"

assert_gate 1 'likely cause: the rendered request prefix changed' \
  'the failure message names the prefix as the likely cause' \
  "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_warm_copy"

# Unchanged prefix: the gate must not send the reader chasing the system prompt.
assert_gate 1 'byte-identical across both runs' \
  'a miss with an identical prefix does not blame the prefix' \
  "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_warm_copy"

# Deliberately mutated prefix (this is the acceptance criterion): a dynamic
# value interpolated into the system prompt must fail AND show the diff.
assert_gate 1 'the rendered prefix differs between the two runs' \
  'a mutated system prompt fails the gate' \
  "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_mutated"

assert_gate 1 '+  "system": "You are the msgmate coder. Workspace: {{WORKDIR}}. Current time:' \
  'the failure shows the changed segment of the prefix' \
  "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_mutated"

# Reordered tool schemas change the prefix just as effectively as text.
assert_gate 1 '"name": "coder_edit"' \
  'a reordered tool list is reported as a prefix change' \
  "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_reordered"

# Without recorded prefixes the gate still fails, and says what is missing.
assert_gate 1 'no rendered prefixes were recorded' \
  'a miss without recorded prefixes says the diff is unavailable' \
  "$reply_cold" "$reply_miss"

# --- unmeasurable samples fail closed ------------------------------------
assert_gate 2 'UNMEASURABLE' \
  'a reply without any token usage is unmeasurable, not a pass' \
  "$reply_no_usage" "$reply_warm"

assert_gate 2 'UNMEASURABLE' \
  'a zero prompt in the warm run is unmeasurable' \
  "$reply_cold" "$reply_zero_prompt"

# --- usage dialects -------------------------------------------------------
assert_gate 0 'ratio 0.6667' \
  'Anthropic-style cache_read_input_tokens is understood' \
  "$reply_cold" "$reply_anthropic"

# --- published report line ------------------------------------------------
case_no=$(( case_no + 1 ))
report="$(run_verdict "$reply_cold" "$reply_warm" "$prefix_warm" "$prefix_warm_copy")"
if printf '%s' "$report" | jq -e '
     .test == "prompt_cache_gate"
     and .tier == "private"
     and .threshold == 0.3
     and .observed_ratio == 0.75
     and .run2.cached_tokens == 9000
     and .run2.prompt_tokens == 12000
     and .prefix_changed == false
     and .verdict == "pass"
   ' >/dev/null 2>&1; then
  printf 'ok %d - the report line publishes the observed ratio and verdict\n' "$case_no"
else
  printf 'not ok %d - the report line publishes the observed ratio and verdict\n%s\n' "$case_no" "$report"
  failures=$(( failures + 1 ))
fi

case_no=$(( case_no + 1 ))
report="$(run_verdict "$reply_cold" "$reply_miss" "$prefix_warm" "$prefix_mutated")"
if printf '%s' "$report" | jq -e '
     .observed_ratio == 0
     and .prefix_changed == true
     and .verdict == "fail"
   ' >/dev/null 2>&1; then
  printf 'ok %d - a prefix change is flagged in the report line\n' "$case_no"
else
  printf 'not ok %d - a prefix change is flagged in the report line\n%s\n' "$case_no" "$report"
  failures=$(( failures + 1 ))
fi

case_no=$(( case_no + 1 ))
report="$(run_verdict "$reply_no_usage" "$reply_warm")"
if printf '%s' "$report" | jq -e '.verdict == "unmeasurable" and .observed_ratio == null' >/dev/null 2>&1; then
  printf 'ok %d - an unmeasurable sample is published as unmeasurable\n' "$case_no"
else
  printf 'not ok %d - an unmeasurable sample is published as unmeasurable\n%s\n' "$case_no" "$report"
  failures=$(( failures + 1 ))
fi

if [ "$failures" -ne 0 ]; then
  printf 'test_prompt_cache_gate: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf 'test_prompt_cache_gate: OK (%d checks)\n' "$case_no"
