#!/usr/bin/env bash
# Prompt-cache efficiency gate for the private sandbox suite (ci#1365).
#
# Prompt caching only pays off while the *prefix* of the rendered request stays
# byte-identical: the model identifier, the tool schema list (in order) and the
# system prompt. A "silent" regression - a timestamp or a chat uuid interpolated
# into the system prompt, tools emitted from a map (random order), a reworded
# system prompt on every release - keeps every test green while every request
# pays full prompt price, and the only place it shows up is the provider bill.
#
# This script turns that into a red gate:
#
#   Two identical coder runs against the same workspace/chat context. The first
#   run legitimately misses the cache (cold prefix); the *second* run must show
#   `cached_tokens / prompt_tokens` at or above a configurable threshold.
#
# Public API (source this file; it has no side effects on source):
#
#   prompt_cache_threshold                  resolved+validated threshold
#   prompt_cache_usage <reply-json>         prints "<cached> <prompt>"
#   prompt_cache_prefix_blob <model> <tools-file> <system-file>
#                                           canonical rendered-prefix blob
#   prompt_cache_prefix_fingerprint <blob>  sha256 of the canonical blob
#   prompt_cache_prefix_diff <blob-a> <blob-b>
#                                           unified diff of the two prefixes
#   prompt_cache_gate <run1-reply> <run2-reply> [prefix-1] [prefix-2]
#                                           verdict; exit 0 pass, 1 fail, 2 unmeasurable
#   prompt_cache_verdict_json ...           machine-readable verdict line for the report
#
# The threshold is a *repository variable* so it can be tightened as the prefix
# optimisation lands, without touching code:
#
#   vars.PROMPT_CACHE_MIN_HIT_RATIO   (canonical, e.g. "0.30")
#   OCI_PROMPT_CACHE_MIN_HIT_RATIO    (runtime spelling the workflow uses)
#   PROMPT_CACHE_MIN_HIT_RATIO        (bare spelling, convenient locally)
#
# Precedence: OCI_PROMPT_CACHE_MIN_HIT_RATIO, then PROMPT_CACHE_MIN_HIT_RATIO,
# then the compiled-in default below. A value that is not a number in [0,1] is
# rejected with a `::warning::` and the default is used: a typo must never
# silently disable the gate (a threshold of 0 would pass on a total cache miss).

# Default threshold. Deliberately loose on the first landing: prompt caches
# need a minimum prefix length (OpenAI: 1024 tokens) and a provider that reports
# cache usage at all, so this is a floor that a working cache clears easily and
# a broken prefix misses outright. Tighten it against observed ratios in the
# report as the token-efficiency work (umbrella ci#1357) lands.
prompt_cache_default_threshold='0.30'

# prompt_cache_threshold
#
# Prints the effective threshold (decimal, 4 places) and never fails the shell;
# an unusable value falls back to the default with an annotation so the typo is
# visible in the log instead of turning the gate into a no-op.
prompt_cache_threshold() {
  local raw fallback='0.30'
  raw="${OCI_PROMPT_CACHE_MIN_HIT_RATIO:-${PROMPT_CACHE_MIN_HIT_RATIO:-$prompt_cache_default_threshold}}"

  # Trim surrounding whitespace so a YAML variable with a trailing newline is
  # not read as "not a number".
  raw="$(printf '%s' "$raw" | tr -d '[:space:]')"

  if ! printf '%s' "$raw" | grep -qE '^(0(\.[0-9]+)?|1(\.0*)?)$'; then
    printf '::warning::prompt cache gate: threshold %q is not a number in [0,1]; falling back to %s\n' \
      "$raw" "$prompt_cache_default_threshold" >&2
    raw="$prompt_cache_default_threshold"
  fi

  awk -v t="$raw" 'BEGIN { printf "%.4f\n", t }'
}

# prompt_cache_usage <reply-json>
#
# Extracts the token accounting of the *last* usage object in a recorded bot
# reply and prints "<cached> <prompt>". Both dialects seen in this repo are
# handled:
#
#   OpenAI / OpenRouter  usage.prompt_tokens_details.cached_tokens
#   Anthropic-style      usage.cache_read_input_tokens
#
# Nothing is printed when the reply carries no usage at all: that is a distinct
# outcome from "usage present but nothing cached", and the gate reports it as
# unmeasurable rather than as a miss.
prompt_cache_usage() {
  local file="${1:-}"
  [ -n "$file" ] && [ -f "$file" ] || return 0

  local out
  out="$(jq -r '
    [ .. | objects | select(((.prompt_tokens? // null) | type) == "number") ] | last as $u
    | if $u == null then empty
      else
        ( ($u.prompt_tokens_details.cached_tokens? // $u.cache_read_input_tokens? // 0)
          | if type == "number" and . > 0 then . else 0 end ) as $c
        | "\($c) \($u.prompt_tokens)"
      end
  ' "$file" 2>/dev/null)" || return 0

  [ -n "$out" ] || return 0
  printf '%s\n' "$out"
}

# prompt_cache_ratio <cached> <prompt>
#
# cached/prompt as a 4-place decimal (0 when the prompt is empty/unknown).
prompt_cache_ratio() {
  local cached="${1:-0}" prompt="${2:-0}"
  awk -v c="$cached" -v p="$prompt" 'BEGIN {
    if (p <= 0) { printf "0.0000\n"; exit }
    printf "%.4f\n", c / p
  }'
}

# prompt_cache_prefix_blob <model> <tools-file> <system-file>
#
# The part of the request a provider can cache: model id + tool schema list (in
# order: order is part of the prefix) + system prompt. Serialised canonically
# (sorted object keys, compact) so that whitespace or key order in the harness
# fixtures never looks like a prefix change, while a reordered tool list, an
# edited system prompt or a different model all do.
prompt_cache_prefix_blob() {
  local model="${1:-}" tools_file="${2:-}" system_file="${3:-}"
  local tools_json='[]' system_text=''

  if [ -n "$tools_file" ] && [ "$tools_file" != '-' ] && [ -f "$tools_file" ]; then
    tools_json="$(cat "$tools_file")"
  fi
  if [ -n "$system_file" ] && [ "$system_file" != '-' ] && [ -f "$system_file" ]; then
    system_text="$(cat "$system_file")"
  fi

  jq -cn \
    --arg model "$model" \
    --arg tools "$tools_json" \
    --arg system "$system_text" \
    '{
       model: $model,
       tools: (try ($tools | fromjson) catch $tools),
       system: $system
     }' 2>/dev/null \
    | jq -cS '.'
}

# prompt_cache_prefix_read <arg>
#
# Accepts either a path to a recorded prefix file or the prefix blob itself, so
# callers can pass what the harness wrote straight through.
prompt_cache_prefix_read() {
  local arg="${1:-}"
  if [ -n "$arg" ] && [ -f "$arg" ]; then
    cat "$arg"
    return
  fi
  printf '%s' "$arg"
}

# prompt_cache_prefix_fingerprint <blob>
#
# Stable short hash of a canonical prefix blob; printed in the report so two
# runs of the same tip can be compared without dumping the whole prefix.
prompt_cache_prefix_fingerprint() {
  local blob canonical
  blob="$(prompt_cache_prefix_read "${1:-}")"
  canonical="$(printf '%s' "$blob" | jq -cS '.' 2>/dev/null || true)"
  [ -n "$canonical" ] || canonical="$blob"
  printf '%s' "$canonical" | sha256sum | awk '{ print $1 }'
}

# prompt_cache_prefix_diff <blob-a> <blob-b>
#
# Pretty-printed unified diff of the two prefixes, truncated so a huge tool
# schema cannot flood the CI log. Empty when the prefixes are identical.
prompt_cache_prefix_diff() {
  local blob_a blob_b work out
  blob_a="$(prompt_cache_prefix_read "${1:-}")"
  blob_b="$(prompt_cache_prefix_read "${2:-}")"
  work="$(mktemp -d)"

  printf '%s' "$blob_a" | jq -S '.' >"$work/a.json" 2>/dev/null || printf '%s\n' "$blob_a" >"$work/a.json"
  printf '%s' "$blob_b" | jq -S '.' >"$work/b.json" 2>/dev/null || printf '%s\n' "$blob_b" >"$work/b.json"

  out="$(diff -u --label 'prefix:run1' --label 'prefix:run2' "$work/a.json" "$work/b.json" 2>/dev/null | head -40 || true)"
  rm -rf "$work"
  printf '%s\n' "$out"
}

# prompt_cache_samples <first-reply> <second-reply>
#
# Shared sample reader: prints "<first-cached> <first-prompt> <second-cached>
# <second-prompt>" or nothing when either run has no usage at all.
prompt_cache_samples() {
  local first second
  first="$(prompt_cache_usage "${1:-}")"
  second="$(prompt_cache_usage "${2:-}")"
  [ -n "$first" ] && [ -n "$second" ] || return 0
  printf '%s %s\n' "$first" "$second"
}

# prompt_cache_gate <run1-reply> <run2-reply> [prefix-1] [prefix-2]
#
# Exit 0: the second (warm) run hit the cache at or above the threshold.
# Exit 1: it did not - or the observed ratio says the measured sample cannot
#         support a verdict. The message names the likely cause and, when both
#         rendered prefixes are supplied, prints their diff.
# Exit 2: no token usage on one of the replies, so the gate cannot assert
#         anything. Fail-closed on purpose: "caching became unobservable" is
#         itself the regression this gate exists for.
prompt_cache_gate() {
  local first="${1:-}" second="${2:-}" prefix_a="${3:-}" prefix_b="${4:-}"
  local threshold samples
  threshold="$(prompt_cache_threshold)"
  samples="$(prompt_cache_samples "$first" "$second")"

  if [ -z "$samples" ]; then
    printf 'prompt_cache_gate: no token usage in the recorded replies (run1=%s run2=%s)\n' \
      "${first:-missing}" "${second:-missing}" >&2
    printf '::error::prompt cache gate UNMEASURABLE: the second coder run reported no token usage, so cached_tokens/prompt_tokens cannot be asserted. Either the provider stopped reporting usage or the reply recorder dropped it; both hide a cache regression.\n'
    return 2
  fi

  local c1 p1 c2 p2 r1 r2
  read -r c1 p1 c2 p2 <<<"$samples"
  r1="$(prompt_cache_ratio "$c1" "$p1")"
  r2="$(prompt_cache_ratio "$c2" "$p2")"

  printf 'prompt_cache_gate: threshold=%s run1=cached-%s/prompt-%s=ratio-%s run2=cached-%s/prompt-%s=ratio-%s\n' \
    "$threshold" "$c1" "$p1" "$r1" "$c2" "$p2" "$r2"

  if [ "$p2" -le 0 ] 2>/dev/null; then
    printf '::error::prompt cache gate UNMEASURABLE: the second run reported prompt_tokens=%s, so there is no prompt to cache against.\n' "$p2"
    return 2
  fi

  if awk -v r="$r2" -v t="$threshold" 'BEGIN { exit (r + 0 >= t + 0) ? 0 : 1 }'; then
    printf 'prompt_cache_gate: PASS - the warm run reused %s of %s prompt tokens (ratio %s >= threshold %s)\n' \
      "$c2" "$p2" "$r2" "$threshold"
    return 0
  fi

  printf '::error::prompt cache gate FAILED: the second of two identical coder runs hit the prompt cache for only %s of %s prompt tokens (ratio %s < threshold %s).\n' \
    "$c2" "$p2" "$r2" "$threshold"
  printf '::error::likely cause: the rendered request prefix changed between the runs (dynamic/system-prompt interpolation, reordered or re-serialised tools, model-id change), so the provider could not reuse the cached prefix. The coder output can still be correct; the cost is not.\n'

  if [ -z "$prefix_a" ] && [ -z "$prefix_b" ]; then
    printf '::error::no rendered prefixes were recorded for this run, so the changed segment cannot be shown; record tool schema + system prompt per run to get the diff.\n'
    return 1
  fi

  local fp_a fp_b diff
  fp_a="$(prompt_cache_prefix_fingerprint "$prefix_a")"
  fp_b="$(prompt_cache_prefix_fingerprint "$prefix_b")"
  printf 'prompt_cache_gate: prefix run1=%s run2=%s\n' "${fp_a:0:12}" "${fp_b:0:12}"

  if [ "$fp_a" = "$fp_b" ]; then
    printf '::error::the rendered prefix is byte-identical across both runs, so the miss is NOT a prefix change: a shared-prefix eviction, a provider cache outage or a cold cache on the same short prefix explains it. Do not chase the system prompt for this one.\n'
    return 1
  fi

  diff="$(prompt_cache_prefix_diff "$prefix_a" "$prefix_b")"
  printf '::error::the rendered prefix differs between the two runs (prefix changed) - diff of prefix:run1 vs prefix:run2:\n'
  printf '%s\n' "$diff"
  return 1
}

# prompt_cache_verdict_json <run1-reply> <run2-reply> [prefix-1] [prefix-2]
#
# One-line JSON for the benchmark artifact / report, so the observed ratio is
# published next to the verdict instead of only living in the job log.
prompt_cache_verdict_json() {
  local first="${1:-}" second="${2:-}" prefix_a="${3:-}" prefix_b="${4:-}"
  local threshold samples c1='' p1='' c2='' p2='' r2='' verdict='fail' prefix_changed='null'

  threshold="$(prompt_cache_threshold)"
  samples="$(prompt_cache_samples "$first" "$second")"
  if [ -n "$samples" ]; then
    read -r c1 p1 c2 p2 <<<"$samples"
    r2="$(prompt_cache_ratio "$c2" "$p2")"
    if awk -v r="$r2" -v t="$threshold" 'BEGIN { exit (r + 0 >= t + 0) ? 0 : 1 }'; then
      verdict='pass'
    fi
    if [ -n "$prefix_a" ] && [ -n "$prefix_b" ]; then
      if [ "$(prompt_cache_prefix_fingerprint "$prefix_a")" = "$(prompt_cache_prefix_fingerprint "$prefix_b")" ]; then
        prefix_changed='false'
      else
        prefix_changed='true'
      fi
    fi
  else
    verdict='unmeasurable'
  fi

  jq -cn \
    --arg test "prompt_cache_gate" \
    --arg threshold "$threshold" \
    --arg first_cached "${c1:-0}" \
    --arg first_prompt "${p1:-0}" \
    --arg second_cached "${c2:-0}" \
    --arg second_prompt "${p2:-0}" \
    --arg observed_ratio "$r2" \
    --arg verdict "$verdict" \
    --argjson prefix_changed "$prefix_changed" \
    '{
       test: $test,
       tier: "private",
       threshold: ($threshold | tonumber),
       observed_ratio: (if $observed_ratio == "" then null else ($observed_ratio | tonumber) end),
       run1: { cached_tokens: ($first_cached | tonumber), prompt_tokens: ($first_prompt | tonumber) },
       run2: { cached_tokens: ($second_cached | tonumber), prompt_tokens: ($second_prompt | tonumber) },
       prefix_changed: $prefix_changed,
       verdict: $verdict
     }'
}
