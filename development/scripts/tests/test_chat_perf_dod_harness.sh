#!/usr/bin/env bash
# Unit tests for development/scripts/verify_chat_perf_dod.sh (ci#1275).
#
# The harness is the umbrella's acceptance report, so its own verdict logic is
# what has to be pinned:
#   * a child that has not landed yet must be reported as PENDING and must NOT
#     fail the run (the umbrella is simply incomplete),
#   * a child that landed but whose acceptance test regressed must fail the run,
#   * a missing toolchain must degrade to SKIP, and a SKIP must never be able to
#     report the umbrella as complete.
# The Go and vitest legs are stubbed, so this test is hermetic: it needs neither a
# Go toolchain nor installed frontend dependencies.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
harness_src="${script_dir}/../verify_chat_perf_dod.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
case_no=0
case_out=""
repo=""

# Every file the harness treats as evidence that a child landed. new_repo creates
# them all, so a case starts from "all children landed and green".
landed_files=(
    backend/api/chats/action_tasks_poll_test.go
    backend/api/chats/StreamingMessage_test.go
    backend/api/chats/ListMessagesCursor_test.go
    backend/perf/budget_test.go
    backend/api/metrics/latency_test.go
    frontend/packages/ui/src/integration/components/chat/transcript-memo.test.ts
    frontend/packages/ui/src/integration/components/chat/transcriptRenderProfiler.test.ts
)

new_repo() { # builds a throwaway repo root with stubbed toolchains
    repo="$work/repo-$case_no"
    rm -rf "$repo"
    mkdir -p "$repo/development/scripts" "$repo/backend/api/chats" "$repo/backend/perf" \
        "$repo/backend/api/metrics" "$repo/bin"
    cp "$harness_src" "$repo/development/scripts/verify_chat_perf_dod.sh"
    for f in "${landed_files[@]}"; do
        mkdir -p "$repo/$(dirname "$f")"
        printf '// placeholder for the child acceptance test\n' > "$repo/$f"
    done

    # Stub Go toolchain: behaviour is driven by GO_STUB_MODE.
    cat > "$repo/bin/go" <<'STUB'
#!/usr/bin/env bash
case "${GO_STUB_MODE:-pass}" in
    pass) exit 0 ;;
    pending) echo "testing: warning: no tests to run"; exit 1 ;;
    fail) echo "--- FAIL: TestActionTasksPollBudget"; exit 1 ;;
    *) echo "unknown GO_STUB_MODE"; exit 2 ;;
esac
STUB
    # Stub vitest runner. JS_STUB_MODE:
    #   pass    the filtered run passes
    #   fail    the filtered run fails
    #   noflag  the runner does not know --passWithNoTests (fails with an
    #           "unknown option" message) but passes without it
    #   notests the filter matches nothing: vitest prints "No test files found"
    #           and exits non-zero even with --passWithNoTests
    cat > "$repo/bin/npx" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "${JS_STUB_ARGS:-/dev/null}"
case "${JS_STUB_MODE:-pass}" in
    pass) exit 0 ;;
    fail) echo "FAIL transcript-memo.test.ts"; exit 1 ;;
    noflag)
        case "$*" in
            *--passWithNoTests*) echo "error: unknown option '--passWithNoTests'"; exit 1 ;;
            *) exit 0 ;;
        esac
        ;;
    notests) echo "No test files found, exiting with code 1"; exit 1 ;;
    *) echo "unknown JS_STUB_MODE"; exit 2 ;;
esac
STUB
    chmod +x "$repo/bin/go" "$repo/bin/npx"
}

run_harness() { # env assignments...; FORCE_JS is on so the frontend legs run
    ( cd "$repo" && env PATH="$repo/bin:$PATH" GO_BIN="$repo/bin/go" NPM_BIN="$repo/bin/npx" \
        FORCE_JS=1 "$@" ./development/scripts/verify_chat_perf_dod.sh 2>&1 )
}

run_harness_args() { # script arguments... (no env overrides)
    ( cd "$repo" && env PATH="$repo/bin:$PATH" GO_BIN="$repo/bin/go" NPM_BIN="$repo/bin/npx" \
        FORCE_JS=1 ./development/scripts/verify_chat_perf_dod.sh "$@" 2>&1 )
}

record() { # ok|not-ok, description, detail
    case_no=$(( case_no + 1 ))
    if [ "$1" = ok ]; then
        printf 'ok %d - %s\n' "$case_no" "$2"
    else
        printf 'not ok %d - %s\n%s\n' "$case_no" "$2" "$3"
        failures=$(( failures + 1 ))
    fi
}

expect_exit() { # expected, description, env...
    local expected="$1" description="$2"
    shift 2
    new_repo
    local rc
    set +e
    case_out=$(run_harness "$@")
    rc=$?
    set -e
    if [ "$rc" -eq "$expected" ]; then
        record ok "$description"
    else
        record "not ok" "$description (exit $rc, expected $expected)" "$case_out"
    fi
}

expect_contains() { # needle, description
    if printf '%s' "$case_out" | grep -qF -- "$1"; then
        record ok "$2"
    else
        record "not ok" "$2 (missing $1)" "$case_out"
    fi
}

expect_absent() { # needle, description
    if printf '%s' "$case_out" | grep -qF -- "$1"; then
        record "not ok" "$2 (unexpected $1)" "$case_out"
    else
        record ok "$2"
    fi
}

# --- every child landed and green -> complete, exit 0 -----------------------
expect_exit 0 "all children green is a complete DoD" GO_STUB_MODE=pass JS_STUB_MODE=pass
expect_contains 'ci#1275 DoD: complete' 'complete verdict is printed'
expect_contains 'ok=7 pending=0 failed=0 skipped=0' 'all seven checks counted as ok'
expect_absent 'PENDING' 'no check is reported pending when everything landed'
expect_absent 'SKIP' 'no check is skipped when the toolchains are present'

# --- a child that has not landed is pending, not a failure -------------------
expect_exit 0 "a not-yet-landed child is pending, not a failure" GO_STUB_MODE=pending JS_STUB_MODE=pass
expect_contains 'PENDING (acceptance test not landed yet)' 'pending child is labelled PENDING'
expect_contains 'ci#1275 DoD: incomplete' 'pending child makes the umbrella incomplete'
expect_absent 'ci#1275 DoD: complete' 'a pending child never reports the umbrella as done'

# --- a landed child that regressed fails the run ----------------------------
expect_exit 1 "a landed child that regressed fails the run" GO_STUB_MODE=fail JS_STUB_MODE=pass
expect_contains 'ci#1275 DoD: FAIL' 'regression verdict is printed'
expect_contains 'TestActionTasksPollBudget' 'failing test output is surfaced'

# --- a failing frontend render budget also fails the run --------------------
expect_exit 1 "a failing frontend render budget fails the run" GO_STUB_MODE=pass JS_STUB_MODE=fail
expect_contains 'ci#1275 DoD: FAIL' 'frontend regression also fails the umbrella'
expect_contains 'transcript-memo.test.ts' 'failing frontend test is surfaced'

# --- a missing toolchain degrades to SKIP, never to FAIL, never to done -----
expect_exit 0 "a missing Go toolchain skips instead of failing" GO_BIN="$work/nope/go" JS_STUB_MODE=pass
expect_contains 'SKIP (no go toolchain on PATH)' 'missing toolchain is reported as SKIP'
expect_contains 'ci#1275 DoD: incomplete' 'a skipped check cannot count as done'
expect_absent 'ci#1275 DoD: complete' 'a skipped check never reports the umbrella as done'

# --- the harness reports one row per DoD item, labelled a-e ----------------
expect_exit 0 "one row per DoD item" GO_STUB_MODE=pass JS_STUB_MODE=pass
for item in a b c d e; do
    if printf '%s' "$case_out" | grep -qE "^${item} +[a-z]"; then
        record ok "DoD item ${item} has a row"
    else
        record "not ok" "DoD item ${item} has a row" "$case_out"
    fi
done

# --- the frontend leg passes the no-tests flag and falls back cleanly -------
# vitest exits non-zero with "No test files found" when the filter matches
# nothing; without --passWithNoTests a *pending* child would be reported as FAIL.
case_no=$(( case_no + 1 ))
new_repo
args_file="$work/vitest-args-$case_no"
: > "$args_file"
set +e
case_out=$(JS_STUB_ARGS="$args_file" run_harness GO_STUB_MODE=pass JS_STUB_MODE=pass)
rc=$?
set -e
if [ "$rc" -eq 0 ] && grep -q -- '--passWithNoTests' "$args_file"; then
    record ok "frontend legs pass --passWithNoTests to vitest"
else
    record "not ok" "frontend legs pass --passWithNoTests to vitest (exit $rc)" "$case_out"
fi

expect_exit 0 "a runner without --passWithNoTests still passes the frontend legs" \
    GO_STUB_MODE=pass JS_STUB_MODE=noflag
expect_contains 'ci#1275 DoD: complete' 'the flag fallback does not break the verdict'

# An empty-but-present suite is "not landed", never a red child: vitest exits
# non-zero for an empty filter match, and the Go leg treats `no tests to run` the
# same way.
expect_exit 0 "an empty frontend suite is pending, not a regression" \
    GO_STUB_MODE=pass JS_STUB_MODE=notests
expect_contains 'PENDING' 'the empty suite is reported as pending'
expect_contains 'ci#1275 DoD: incomplete' 'the empty suite keeps the DoD incomplete'

# --- --no-js skips the frontend legs, and unknown args are an error --------
new_repo
set +e
case_out=$(run_harness_args --no-js)
rc=$?
set -e
if [ "$rc" -eq 0 ] && printf '%s' "$case_out" | grep -q 'SKIP (--no-js)'; then
    record ok "--no-js skips the frontend legs"
else
    record "not ok" "--no-js skips the frontend legs (exit $rc)" "$case_out"
fi
expect_contains 'ci#1275 DoD: incomplete' 'a skipped frontend leg keeps the DoD incomplete'

new_repo
set +e
case_out=$(run_harness_args --nonsense)
rc=$?
set -e
if [ "$rc" -eq 2 ]; then
    record ok "an unknown argument is a harness error"
else
    record "not ok" "an unknown argument is a harness error (exit $rc)" "$case_out"
fi

# --- a missing child acceptance file is pending, not skipped ---------------
new_repo
rm -f "$repo/frontend/packages/ui/src/integration/components/chat/transcript-memo.test.ts"
set +e
case_out=$(run_harness GO_STUB_MODE=pass JS_STUB_MODE=pass)
set -e
expect_contains 'PENDING (acceptance test not landed yet)' 'missing render test file is reported as pending'
expect_contains 'ci#1275 DoD: incomplete' 'missing render test keeps the DoD incomplete'

# --- the nightly perf workflow is no longer this repository's evidence -------
# ci#1396 moved `.forgejo/workflows/perf-budgets-nightly.yaml` to the private CI
# repository, so the harness must NOT treat its absence here as a pending DoD
# child (that would pin the umbrella permanently incomplete).
new_repo
rm -f "$repo/.forgejo/workflows/perf-budgets-nightly.yaml"
set +e
case_out=$(run_harness GO_STUB_MODE=pass JS_STUB_MODE=pass)
set -e
if printf '%s' "$case_out" | grep -q 'nightly perf workflow'; then
    record "not ok" "the private nightly workflow is not a public DoD check" "$case_out"
else
    record ok "the private nightly workflow is not a public DoD check"
fi
expect_contains 'ci#1275 DoD: complete' 'all landed children plus no nightly workflow is complete'

# --- --json emits a machine-readable verdict -------------------------------
case_no=$(( case_no + 1 ))
new_repo
set +e
out=$( ( cd "$repo" && env PATH="$repo/bin:$PATH" GO_BIN="$repo/bin/go" NPM_BIN="$repo/bin/npx" \
    FORCE_JS=1 GO_STUB_MODE=pending JS_STUB_MODE=pass \
    ./development/scripts/verify_chat_perf_dod.sh --json ) 2>&1 )
rc=$?
set -e
if [ "$rc" -eq 0 ] && printf '%s' "$out" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
assert doc["complete"] is False, doc
assert doc["pending"] >= 1, doc
assert doc["failed"] == 0, doc
assert len(doc["checks"]) == 7, doc
assert {c["item"] for c in doc["checks"]} == {"a", "b", "c", "d", "e"}, doc
assert all(c["status"] for c in doc["checks"]), doc
' 2>/dev/null; then
    record ok "--json verdict is machine readable"
else
    record "not ok" "--json verdict is machine readable (exit $rc)" "$out"
fi

# --- --json flips complete=true only when nothing is pending/skipped/failed -
case_no=$(( case_no + 1 ))
new_repo
set +e
out=$( ( cd "$repo" && env PATH="$repo/bin:$PATH" GO_BIN="$repo/bin/go" NPM_BIN="$repo/bin/npx" \
    FORCE_JS=1 GO_STUB_MODE=pass JS_STUB_MODE=pass \
    ./development/scripts/verify_chat_perf_dod.sh --json ) 2>&1 )
set -e
if printf '%s' "$out" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
assert doc["complete"] is True, doc
assert doc["ok"] == 7, doc
' 2>/dev/null; then
    record ok "--json reports complete when every child is green"
else
    record "not ok" "--json reports complete when every child is green" "$out"
fi

# --- a child that landed under its alternate package is still recognised -----
# The children were implemented in parallel and the perf instrumentation moved
# `backend/perf` + `backend/api/metrics` -> `backend/obs`, while the reload child
# landed its acceptance test as `StreamingMessageSnapshot_test.go`. A candidate
# list that only knew the old location would report a landed child as pending.
new_repo
rm -f "$repo/backend/perf/budget_test.go" "$repo/backend/api/metrics/latency_test.go"
mkdir -p "$repo/backend/obs"
printf '// placeholder\n' > "$repo/backend/obs/budget_test.go"
printf '// placeholder\n' > "$repo/backend/obs/latency_test.go"
rm -f "$repo/backend/api/chats/StreamingMessage_test.go"
printf '// placeholder\n' > "$repo/backend/api/chats/StreamingMessageSnapshot_test.go"
set +e
case_out=$(run_harness GO_STUB_MODE=pass JS_STUB_MODE=pass)
set -e
expect_contains 'ci#1275 DoD: complete' 'a child landed under its alternate path still counts as landed'
expect_absent 'PENDING' 'no candidate mismatch produces a false PENDING'
expect_contains 'ok=7 pending=0 failed=0 skipped=0' 'alternate-location children are counted as ok'

# ... and when neither candidate exists the check is still PENDING, never ok.
new_repo
rm -f "$repo/backend/perf/budget_test.go" "$repo/backend/api/metrics/latency_test.go"
set +e
case_out=$(run_harness GO_STUB_MODE=pass JS_STUB_MODE=pass)
set -e
expect_contains 'PENDING (acceptance test not landed yet)' 'a child landed nowhere is pending'
expect_contains 'ci#1275 DoD: incomplete' 'a child landed nowhere keeps the DoD incomplete'
expect_absent 'ci#1275 DoD: complete' 'a child landed nowhere never reports the umbrella as done'

# --- a non-repo cwd is a harness error, not a false pass -------------------
case_no=$(( case_no + 1 ))
mkdir -p "$work/not-a-repo/development/scripts"
cp "$harness_src" "$work/not-a-repo/development/scripts/verify_chat_perf_dod.sh"
set +e
( cd "$work/not-a-repo" && ./development/scripts/verify_chat_perf_dod.sh ) >/dev/null 2>&1
rc=$?
set -e
if [ "$rc" -eq 2 ]; then
    record ok "a non-repo checkout exits 2"
else
    record "not ok" "a non-repo checkout exits 2 (exit $rc)" ""
fi

echo
if [ "$failures" -gt 0 ]; then
    echo "FAILED: $failures assertion(s)"
    exit 1
fi
echo "PASSED: $case_no case(s)"
