#!/usr/bin/env bash
# ci#1224: pin the tracker-label half of the ci#813 tracker-link rule.
#
# The gate used to validate only the *format* of a standalone
# `Closes msgmate-io/open-chat-go-ci#<n>` line, so a feature PR could name an
# umbrella tracker and mark a whole multi-PR effort complete on merge (all five
# ci#1207 candidates did). The helper under test resolves the referenced issue
# and refuses a `tracker` one - while degrading to the format-only verdict when
# the lookup cannot be resolved, so an API hiccup never becomes a CI blocker.
#
# Hermetic: a stub `curl` on PATH serves the fixtures, so no network and no token
# are needed. Table-driven over (body, fixture, expected exit, expected output).
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
SCRIPT="$ROOT/development/scripts/pr-gate-tracker-link.sh"

failures=0
fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

[ -x "$SCRIPT" ] || fail "pr-gate-tracker-link.sh must exist and be executable"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"

# Stub curl: answers the issues endpoint from $STUB_FIXTURE, or from
# $STUB_FIXTURE_DIR/<issue-number>.json when several issues are in play, or
# fails with the exit code in $STUB_EXIT (22 = the HTTP 404 that `curl -f`
# reports).
cat > "$work/bin/curl" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_CALLS"
if [ "${STUB_EXIT:-0}" -ne 0 ]; then
  exit "${STUB_EXIT}"
fi
if [ -n "${STUB_FIXTURE_DIR:-}" ]; then
  url="${*: -1}"
  cat "$STUB_FIXTURE_DIR/${url##*/}.json"
  exit $?
fi
cat "$STUB_FIXTURE"
STUB
chmod +x "$work/bin/curl"

fixture() { printf '%s' "$2" > "$work/$1.json"; printf '%s' "$work/$1.json"; }

tracker_fixture="$(fixture tracker '{"number":1207,"state":"open","labels":[{"name":"bug"},{"name":"tracker"}]}')"
umbrella_fixture="$(fixture umbrella '{"number":1207,"state":"open","labels":[{"name":"umbrella"}]}')"
normal_fixture="$(fixture normal '{"number":1224,"state":"open","labels":[{"name":"bug"},{"name":"ci"}]}')"
nolabels_fixture="$(fixture nolabels '{"number":1224,"state":"open"}')"

# A fixture directory keyed by issue number, for bodies naming more than one.
mkdir -p "$work/issues"
printf '%s' '{"number":1207,"state":"open","labels":[{"name":"tracker"}]}' > "$work/issues/1207.json"
printf '%s' '{"number":1224,"state":"open","labels":[{"name":"bug"}]}' > "$work/issues/1224.json"

# run_case <name> <body> <fixture|-> <stub-exit> <expected-exit> <expected-stdout-substring> [flags]
#   flags: no-lookup  - the helper must not touch the API at all
#          fixture-dir - serve per-issue fixtures from $work/issues
run_case() {
  local name="$1" body="$2" fix="$3" stub_exit="$4" want_rc="$5" want_out="$6" flags="${7:-}"
  printf '%s' "$body" > "$work/body.md"
  : > "$work/calls"
  local out rc
  local dir=""
  case " $flags " in
    *" fixture-dir "*) dir="$work/issues" ;;
  esac
  out="$(PATH="$work/bin:$PATH" \
    STUB_CALLS="$work/calls" STUB_FIXTURE="$fix" STUB_EXIT="$stub_exit" STUB_FIXTURE_DIR="$dir" \
    PR_GATE_TOKEN="stub-token" PR_GATE_API_BASE="https://api.example.test" \
    bash "$SCRIPT" "$work/body.md" 2>&1)"
  rc=$?
  if [ "$rc" -ne "$want_rc" ]; then
    fail "$name: expected exit $want_rc, got $rc (output: $out)"
    return
  fi
  case "$out" in
    *"$want_out"*) ;;
    *) fail "$name: expected output to contain '$want_out', got: $out" ;;
  esac
  case " $flags " in
    *" no-lookup "*)
      if [ -s "$work/calls" ]; then
        fail "$name: must not call the API when the body carries no standalone Closes line"
      fi
      ;;
  esac
}

line='Closes msgmate-io/open-chat-go-ci#1207'

# 1. Closes on a `tracker` issue fails, naming the offending line verbatim.
run_case "tracker issue fails" \
  "## Tracker

${line}
" "$tracker_fixture" 0 1 "the line '${line}' names msgmate-io/open-chat-go-ci#1207"

# 2. The error tells the author to reference the leaf issue instead.
run_case "tracker error asks for the leaf" \
  "${line}
" "$tracker_fixture" 0 1 "Reference the leaf issue this PR implements instead"

# 3. The sibling spelling `umbrella` (what the forge-side gate already blocks)
#    must block here too, or the two gates disagree.
run_case "umbrella issue fails" \
  "${line}
" "$umbrella_fixture" 0 1 "which is a 'umbrella' issue"

# 4. Closes on a normal issue passes.
run_case "normal issue passes" \
  "## Tracker

Closes msgmate-io/open-chat-go-ci#1224
" "$normal_fixture" 0 0 "is not a tracker"

# 5. An issue with no labels at all passes.
run_case "unlabelled issue passes" \
  "Closes msgmate-io/open-chat-go-ci#1224
" "$nolabels_fixture" 0 0 "is not a tracker"

# 6. Fail-safe: a 404 (non-existent issue) keeps the format-only pass.
run_case "missing issue is fail-safe" \
  "Closes msgmate-io/open-chat-go-ci#999999
" "$normal_fixture" 22 0 "keeping the format-only ci#813 verdict"

# 7. Fail-safe: a network/rate-limit style failure is not a CI blocker either.
run_case "lookup error is fail-safe" \
  "${line}
" "$tracker_fixture" 6 0 "keeping the format-only ci#813 verdict"

# 8. Unlabelled body: unchanged behaviour (no standalone line, no verdict here).
run_case "body without a Closes line is unchanged" \
  "## Summary

Fixes the thing. See ci#1224 for context.
" "$normal_fixture" 0 0 "the ci#813 format rule owns that verdict" no-lookup

# 8b. A body naming both a leaf and a tracker must still fail: ordering must not
#     be able to hide the tracker reference.
run_case "leaf then tracker still fails" \
  "Closes msgmate-io/open-chat-go-ci#1224
Closes msgmate-io/open-chat-go-ci#1207
" - 0 1 "names msgmate-io/open-chat-go-ci#1207" fixture-dir

# 8c. ... and the same body in the other order fails too.
run_case "tracker then leaf still fails" \
  "Closes msgmate-io/open-chat-go-ci#1207
Closes msgmate-io/open-chat-go-ci#1224
" - 0 1 "names msgmate-io/open-chat-go-ci#1207" fixture-dir

# 8d. Two leaf references both pass, and each is resolved once.
run_case "two leaves pass" \
  "Closes msgmate-io/open-chat-go-ci#1224
Closes msgmate-io/open-chat-go-ci#1224
" - 0 0 "is not a tracker" fixture-dir
calls="$(wc -l < "$work/calls")"
[ "$calls" -eq 1 ] || fail "a repeated reference must cost one lookup, got $calls"

# 9. Anchored-match semantics are untouched: a bulleted, bolded or backticked
#    reference is still not a standalone line, so it is neither matched nor
#    looked up (ci#813 keeps failing it on format, as before).
for variant in \
  '- Closes msgmate-io/open-chat-go-ci#1207' \
  '**Closes msgmate-io/open-chat-go-ci#1207**' \
  '`Closes msgmate-io/open-chat-go-ci#1207`' \
  'Closes msgmate-io/open-chat-go-ci#1207.' \
  'Closes msgmate-io/open-chat-go-ci#1207 and ci#1224'; do
  run_case "not standalone: $variant" \
    "${variant}
" "$tracker_fixture" 0 0 "the ci#813 format rule owns that verdict" no-lookup
done

# 10. Usage error: no body file is a programming error, not a PR verdict.
PATH="$work/bin:$PATH" STUB_CALLS="$work/calls" STUB_FIXTURE="$normal_fixture" \
  bash "$SCRIPT" "$work/does-not-exist.md" >/dev/null 2>&1
rc=$?
[ "$rc" -eq 2 ] || fail "a missing body file must exit 2, got $rc"

# 11. Wiring: the rule must actually be reachable from both gates. A helper
#     nothing invokes is the same silent-wrong-pass this issue is about.
github_gate="$ROOT/.github/workflows/pr-gate.yaml"
grep -q 'development/scripts/pr-gate-tracker-link.sh' "$github_gate" \
  || fail "the 'PR Gate' workflow must invoke pr-gate-tracker-link.sh"
grep -q 'ci#1224 tracker-label rule' "$github_gate" \
  || fail "the 'PR Gate' workflow must carry the ci#1224 step"

forge_gate="$ROOT/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"
grep -q 'select(.name == "umbrella" or .name == "tracker")' "$forge_gate" \
  || fail "the forge-side merge gate must block the 'tracker' label as well as 'umbrella'"

if [ "$failures" -ne 0 ]; then
  printf '%s check(s) failed\n' "$failures" >&2
  exit 1
fi
echo "pr-gate-tracker-link.sh: all checks passed"
