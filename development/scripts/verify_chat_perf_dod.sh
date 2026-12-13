#!/usr/bin/env bash
# ci#1275: definition-of-done acceptance harness for the chat streaming /
# transcript-rendering / reload performance umbrella.
#
# The umbrella is only done when all five children land, and each child ships its
# own acceptance test. This script runs those tests by name so the umbrella's DoD
# can be checked in one command instead of five, and it distinguishes the states
# that matter for an umbrella:
#
#   ok       the child's acceptance test ran and passed
#   PENDING  the child has not landed yet (its acceptance test file is absent);
#            this never fails the run, it just means the umbrella is not done
#   SKIP     the check could not run here (no Go toolchain / frontend deps not
#            installed); also never a failure, but it cannot count as done
#   FAIL     the child landed but its acceptance test fails; this fails the run
#
# Only ok counts as done, so a missing toolchain can never fake a green umbrella.
# "Landed" is decided by the acceptance test file the child is expected to add,
# not by a package that may predate the child.
#
# Child mapping (umbrella DoD item -> child -> acceptance test):
#   (a) action-tasks p95 <= 150 ms at 300 chats/50k messages   -> ci#1270
#       backend/api/chats/action_tasks_poll_test.go
#   (b) a delta burst renders only the live bubble             -> ci#1271
#       frontend/packages/ui/.../chat/transcript-memo.test.ts
#   (c) reload while streaming shows in-flight text, resumes   -> ci#1272
#       backend/api/chats/StreamingMessage_test.go
#   (d) 5k-message chat loads newest 40 in <= 250 KB, pages    -> ci#1273
#       backend/api/chats/ListMessagesCursor_test.go
#   (e) nightly perf + render budgets gate regressions         -> ci#1274
#       backend/perf/budget_test.go, backend/api/metrics/latency_test.go,
#       frontend/packages/ui/.../chat/transcriptRenderProfiler.test.ts
#
# The nightly workflow itself (`.forgejo/workflows/perf-budgets-nightly.yaml`) is
# no longer part of this repository's evidence: it is an integration concern and
# now lives in the private CI repository (msgmate-io/open-chat-go-ci), which
# checks this tree out and runs the same fixtures. This harness therefore only
# asserts the public unit-level acceptance evidence, which is what public PR CI
# can actually observe.
#
# Usage: development/scripts/verify_chat_perf_dod.sh [--json] [--no-js]
# Env:   GO_BIN (default: go), NPM_BIN (default: npx),
#        FORCE_JS=1 to run the frontend legs even when node_modules is absent.
#
# Exit codes: 0 = complete or still pending, 1 = a landed child regressed,
#             2 = harness error (not a repo checkout).
set -uo pipefail

json=0
no_js=0
for arg in "$@"; do
    case "$arg" in
        --json) json=1 ;;
        --no-js) no_js=1 ;;
        *)
            echo "harness error: unknown argument '$arg'" >&2
            exit 2
            ;;
    esac
done

root=$(cd "$(dirname "$0")/../.." && pwd) || exit 2
[ -d "$root/backend" ] || { echo "harness error: $root is not the repo root" >&2; exit 2; }
cd "$root" || exit 2

GO_BIN=${GO_BIN:-go}
NPM_BIN=${NPM_BIN:-npx}
UI_DIR=frontend/packages/ui
log_file=${TMPDIR:-/tmp}/ci1275-verify.log

failures=0
pending=0
skipped=0
ok=0
lines=()

report() { # item, label, status
    lines+=("$1|$2|$3")
    case "$3" in
        ok) ok=$((ok + 1)) ;;
        FAIL) failures=$((failures + 1)) ;;
        PENDING*) pending=$((pending + 1)) ;;
        SKIP*) skipped=$((skipped + 1)) ;;
    esac
}

# run_go <item> <label> <-run regex> <package> <acceptance-test-file> [<package> <file> ...]
#
# A child may land its acceptance test in more than one place: the children were
# implemented in parallel and the perf instrumentation moved from `backend/perf`
# + `backend/api/metrics` to `backend/obs` during review. Every candidate is
# listed, the first file that exists is authoritative, and only when none exists
# is the check PENDING - so a child that lands under the newer package still
# flips the umbrella to done, and a child that has not landed at all can never be
# counted as green.
run_go() {
    local item=$1 label=$2 regex=$3
    shift 3
    local pkg file
    while [ "$#" -ge 2 ]; do
        pkg=$1
        file=$2
        shift 2
        if [ -f "$file" ]; then
            run_go_file "$item" "$label" "$pkg" "$file" "$regex"
            return
        fi
    done
    report "$item" "$label" 'PENDING (acceptance test not landed yet)'
}

# run_go_file <item> <label> <package> <existing acceptance-test file> <-run regex>
run_go_file() {
    local item=$1 label=$2 pkg=$3 file=$4 regex=$5 out rc
    if ! command -v "$GO_BIN" >/dev/null 2>&1; then
        report "$item" "$label" 'SKIP (no go toolchain on PATH)'
        return
    fi
    out=$( cd backend && "$GO_BIN" test "./$pkg" -run "$regex" -count=1 2>&1 )
    rc=$?
    # `go test` exits 0 when the regex simply matches nothing, so "no tests to
    # run" has to be checked before the exit code: a file that exists but no
    # longer contains the named acceptance test is still "not landed", never "ok".
    if printf '%s' "$out" | grep -q 'no tests to run'; then
        report "$item" "$label" 'PENDING (acceptance test not landed yet)'
        return
    fi
    if [ "$rc" -eq 0 ]; then
        report "$item" "$label" 'ok'
        return
    fi
    report "$item" "$label" 'FAIL'
    printf '%s\n' "$out" | tail -20 >&2
}

# run_js <item> <label> <test file relative to frontend/packages/ui> [<file> ...]
#
# Same multi-candidate rule as run_go: the first candidate that exists decides
# the verdict, so a child landing under either of its two acceptance tests is
# recognised and a child that landed nowhere stays PENDING.
run_js() {
    local item=$1 label=$2
    shift 2
    local file
    for file in "$@"; do
        if [ "$no_js" -eq 1 ]; then
            report "$item" "$label" 'SKIP (--no-js)'
            return
        fi
        if [ -f "$UI_DIR/$file" ]; then
            run_js_file "$item" "$label" "$file"
            return
        fi
    done
    report "$item" "$label" 'PENDING (acceptance test not landed yet)'
}

# run_js_file <item> <label> <existing test file relative to frontend/packages/ui>
run_js_file() {
    local item=$1 label=$2 file=$3
    if [ ! -d frontend/node_modules ] && [ ! -d "$UI_DIR/node_modules" ] \
        && [ "${FORCE_JS:-0}" != "1" ]; then
        report "$item" "$label" 'SKIP (frontend deps not installed)'
        return
    fi
    # The UI package runs vitest through its own project config:
    #   "test": "vitest --project unit run"
    #
    # `--passWithNoTests` is required: vitest exits non-zero with "No test files
    # found" when the filter matches nothing, which would report a *pending* child
    # as FAIL. The "no tests found" output is still checked below, so a file that
    # exists but no longer contains the child's suite is PENDING - exactly like the
    # Go leg, which treats `no tests to run` as not-landed.
    local rc
    _vitest() { ( cd "$UI_DIR" && "$NPM_BIN" vitest --project unit run "$@" >"$log_file" 2>&1 ); }
    if _vitest --passWithNoTests "$file"; then rc=0; else rc=$?; fi
    if [ "$rc" -ne 0 ] && grep -qE 'unknown option|Unknown argument|unexpected argument' "$log_file"; then
        # Older/stubbed runners do not know the flag; retry without it so the
        # harness never fails on a toolchain quirk.
        if _vitest "$file"; then rc=0; else rc=$?; fi
    fi
    if grep -qE 'No test files found|No tests found' "$log_file"; then
        report "$item" "$label" 'PENDING (acceptance test not landed yet)'
        return
    fi
    if [ "$rc" -eq 0 ]; then
        report "$item" "$label" 'ok'
    else
        report "$item" "$label" 'FAIL'
        tail -20 "$log_file" >&2
    fi
}

run_go  a 'action-tasks poll p95 budget' \
    'TestActionTasksPoll|TestCollectPendingActionTasksDedupedSharesOneScan' \
    api/chats backend/api/chats/action_tasks_poll_test.go
run_js  b 'delta burst renders only live bubble' \
    src/integration/components/chat/transcript-memo.test.ts \
    src/integration/components/chat/TranscriptHistory.test.ts
run_go  c 'reload while streaming resumes once' \
    'TestGetStreamingMessage|TestStreamingSnapshotIsStale|TestParseStreamingToolCalls' \
    api/chats backend/api/chats/StreamingMessage_test.go \
    api/chats backend/api/chats/StreamingMessageSnapshot_test.go
run_go  d 'cursor pagination + compact payload' \
    'TestListMessagesCursor|TestListMessagesCompactProjection' \
    api/chats backend/api/chats/ListMessagesCursor_test.go
run_go  e 'perf budget evaluation' \
    'TestEvaluate' \
    obs backend/obs/budget_test.go \
    perf backend/perf/budget_test.go
run_go  e 'route latency histograms' \
    'TestLatencyRegistry|TestRouteLatencyMiddleware' \
    obs backend/obs/latency_test.go \
    api/metrics backend/api/metrics/latency_test.go
run_js  e 'render-count CI budget' \
    src/integration/components/chat/transcriptRenderProfiler.test.ts

if [ "$json" -eq 1 ]; then
    complete=false
    [ "$pending" -eq 0 ] && [ "$skipped" -eq 0 ] && [ "$failures" -eq 0 ] && complete=true
    printf '{"ok":%d,"pending":%d,"failed":%d,"skipped":%d,"complete":%s,"checks":[' \
        "$ok" "$pending" "$failures" "$skipped" "$complete"
    sep=''
    for line in "${lines[@]}"; do
        IFS='|' read -r item label status <<<"$line"
        printf '%s{"item":"%s","check":"%s","status":"%s"}' "$sep" "$item" "$label" "$status"
        sep=','
    done
    printf ']}\n'
else
    echo 'ci#1275 chat performance definition of done'
    echo '-------------------------------------------------------------'
    for line in "${lines[@]}"; do
        IFS='|' read -r item label status <<<"$line"
        printf '%-4s %-44s %s\n' "$item" "$label" "$status"
    done
    echo '-------------------------------------------------------------'
    printf 'ok=%d pending=%d failed=%d skipped=%d\n' "$ok" "$pending" "$failures" "$skipped"
fi

if [ "$failures" -gt 0 ]; then
    [ "$json" -eq 1 ] || echo 'ci#1275 DoD: FAIL'
    exit 1
fi
if [ "$pending" -gt 0 ]; then
    [ "$json" -eq 1 ] || echo "ci#1275 DoD: incomplete - $pending child check(s) still pending"
    exit 0
fi
if [ "$skipped" -gt 0 ]; then
    [ "$json" -eq 1 ] || echo "ci#1275 DoD: incomplete - $skipped check(s) could not run here"
    exit 0
fi
[ "$json" -eq 1 ] || echo 'ci#1275 DoD: complete'
exit 0
