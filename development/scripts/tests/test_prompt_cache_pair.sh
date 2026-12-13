#!/usr/bin/env bash
# Unit test for development/scripts/prompt_cache_pair.sh (ci#1365).
#
# Covers the two-run *plumbing* layer on top of prompt_cache_gate.sh:
#   - both runs produce run1/run2 reply + rendered-prefix artefacts
#   - the observed cached/prompt ratio is recorded as json and published in the
#     report
#   - a mutated rendered prefix fails with an actionable message naming the
#     likely cause and showing the prefix diff
#   - a run that produces no artefacts is a harness error, never a cache pass
#
# Run: bash development/scripts/tests/test_prompt_cache_pair.sh
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../../.." && pwd)"

# shellcheck source=../prompt_cache_pair.sh
source "$repo/development/scripts/prompt_cache_pair.sh"

fails=0
checks=0
ok() { checks=$((checks + 1)); printf 'ok   - %s\n' "$1"; }
no() { checks=$((checks + 1)); fails=$((fails + 1)); printf 'FAIL - %s\n' "$1"; }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export PROMPT_CACHE_MIN_HIT_RATIO=0.80

# runner <path> <prefix-1> <prefix-2> <cached-run1> <cached-run2> <prompt>
# Writes a stand-in for the real single-run driver: it records the rendered
# prefix of its run and the API reply, exactly as the private harness does.
runner() {
  local path="$1" p1="$2" p2="$3" c1="$4" c2="$5" prompt="$6"
  cat >"$path" <<EOF
#!/usr/bin/env bash
set -uo pipefail
if [ "\$RUN" = "1" ]; then
  printf '%s' '${p1}' >"\$RUN_PREFIX"
  c=$c1
else
  printf '%s' '${p2}' >"\$RUN_PREFIX"
  c=$c2
fi
jq -n --argjson c "\$c" --argjson p $prompt \\
  '{meta: {token_usage: {prompt_tokens: \$p,
     prompt_tokens_details: {cached_tokens: \$c}}}}' >"\$RUN_REPLY"
EOF
  chmod +x "$path"
}

stable_prefix='You are a coder.
tools: [read, edit]'
mutated_prefix='You are a coder. started 2026-12-12T19:00:00Z
tools: [edit, read]'

# --- 1. two identical runs with a warm prefix: artefacts + published ratio
runner "$tmp/warm.sh" "$stable_prefix" "$stable_prefix" 0 900 1000
mkdir -p "$tmp/res_warm"

if prompt_cache_pair_run demo "$tmp/res_warm" "$tmp/warm.sh" >/dev/null 2>&1; then
  ok "both runs produced run1/run2 reply + prefix artefacts"
else
  no "pair run should succeed when both runs emit artefacts"
fi
for f in run1.json run2.json prefix1.txt prefix2.txt; do
  [ -s "$tmp/res_warm/demo.prompt_cache.$f" ] \
    && ok "artefact demo.prompt_cache.$f written" \
    || no "artefact demo.prompt_cache.$f missing"
done

if prompt_cache_pair_gate demo "$tmp/res_warm" >/dev/null 2>&1; then
  ok "identical prefix + warm cache passes the gate"
else
  no "identical prefix + warm cache must pass the gate"
fi
grep -q 'ratio \*\*0.9000\*\*' "$tmp/res_warm/demo.report.md" 2>/dev/null \
  && ok "observed ratio published in the report" \
  || no "report should publish the observed ratio"
jq -e '.run == 2 and .cached_tokens == 900 and .prompt_tokens == 1000
       and .ratio == 0.9' \
  "$tmp/res_warm/demo.prompt_cache.json" >/dev/null 2>&1 \
  && ok "observed ratio recorded as json next to the artefacts" \
  || no "ratio record json should carry cached/prompt/ratio"

# threshold is a repo variable: raising it above the observed ratio must fail
if PROMPT_CACHE_MIN_HIT_RATIO=0.95 prompt_cache_pair_gate demo "$tmp/res_warm" \
    >/dev/null 2>&1; then
  no "threshold above the observed ratio must fail the gate"
else
  ok "threshold is configurable (0.95 > 0.9 fails)"
fi

# --- 2. mutating the rendered prefix must fail with an actionable message
runner "$tmp/drift.sh" "$stable_prefix" "$mutated_prefix" 0 0 1000
mkdir -p "$tmp/res_drift"
prompt_cache_pair_run demo "$tmp/res_drift" "$tmp/drift.sh" >/dev/null 2>&1

msg="$(prompt_cache_pair_gate demo "$tmp/res_drift" 2>&1)"
rc=$?
[ "$rc" -ne 0 ] && ok "mutated prefix fails the gate" \
  || no "mutated prefix must fail the gate"
case "$msg" in
  *"Likely cause"*) ok "failure names the likely cause" ;;
  *) no "failure message should name the likely cause" ;;
esac
case "$msg" in
  *"started 2026-12-12T19:00:00Z"*) ok "failure shows the rendered prefix diff" ;;
  *) no "failure message should include the rendered prefix diff" ;;
esac
grep -q 'cache miss' "$tmp/res_drift/demo.report.md" 2>/dev/null \
  && ok "failing run is recorded as a cache miss in the report" \
  || no "failing run should be recorded as a cache miss"

# --- 3. a driver that writes nothing is a harness error, not a cache verdict
cat >"$tmp/empty.sh" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$tmp/empty.sh"
mkdir -p "$tmp/res_empty"
out="$(prompt_cache_pair_run demo "$tmp/res_empty" "$tmp/empty.sh" 2>&1)"
rc=$?
[ "$rc" -ne 0 ] && ok "missing artefacts fail loudly" \
  || no "missing artefacts must not be reported as a pass"
case "$out" in
  *"harness plumbing error"*) ok "missing artefacts reported as a harness error" ;;
  *) no "missing artefacts should be reported as a harness plumbing error" ;;
esac

echo
if [ "$fails" -eq 0 ]; then
  printf 'PASS: prompt_cache_pair.sh (%s checks)\n' "$checks"
  exit 0
fi
printf 'FAILED: %s of %s check(s)\n' "$fails" "$checks"
exit 1
