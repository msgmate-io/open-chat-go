#!/usr/bin/env bash
# Unit test for development/scripts/sandbox_stage_timeout.sh (ci#1293).
#
# Regression target: a stage that leaves a grandchild holding stdout open must
# still be bounded, and the failure must name the stage. Before this helper the
# sandbox runner used `timeout --foreground ... | tee`, where a surviving
# grandchild kept the log pipe open forever: lw_rest_api_email_pin hung 48m37s
# past its 1800s budget with no stage reported.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=../sandbox_stage_timeout.sh
. "${here}/../sandbox_stage_timeout.sh"

failures=0
check() {
  local desc="$1"
  shift
  if "$@"; then
    echo "ok - $desc"
  else
    echo "not ok - $desc" >&2
    failures=$(( failures + 1 ))
  fi
}

# 1) Success path passes the exit status and the output through.
out="$(sandbox_stage_run fast 10 -- bash -c 'echo hello-stage; exit 0' 2>&1)" || rc=$?
rc="${rc:-0}"
check "successful stage exits 0" [ "$rc" -eq 0 ]
check "successful stage output is replayed" bash -c 'grep -q hello-stage <<< "$0"' "$out"

# 2) A failing stage reports its own exit status (not a timeout).
rc=0
sandbox_stage_run failing 10 -- bash -c 'echo boom; exit 7' >/dev/null 2>&1 || rc=$?
check "failing stage propagates exit 7" [ "$rc" -eq 7 ]

# 3) The regression: a stage whose grandchild keeps stdout open and outlives it.
#    Without the fix this blocks forever; with it the budget is honoured and the
#    stage is named in the error output. The fixture records its grandchild pid so
#    the leak check below is exact.
workdir="$(mktemp -d)"
start="$(date +%s)"
rc=0
err="$(sandbox_stage_run hang-fixture 3 -- bash -c \
  'sleep 300 & echo $! > "$1/grandchild.pid"; echo grandchild-started; wait' \
  _ "$workdir" 2>&1)" || rc=$?
elapsed=$(( $(date +%s) - start ))
check "grandchild stage is killed at its budget (rc=124)" [ "$rc" -eq 124 ]
check "grandchild stage returns promptly (elapsed=${elapsed}s < 40s)" [ "$elapsed" -lt 40 ]
check "budget exhaustion names the stage" bash -c 'grep -q "\[stage: hang-fixture\]" <<< "$0"' "$err"

# 4) The helper must not leak the fixture's grandchild into the process table.
gc_pid="$(cat "$workdir/grandchild.pid" 2>/dev/null || true)"
if [ -n "$gc_pid" ]; then
  kill -KILL "$gc_pid" 2>/dev/null || true
fi
check "fixture grandchild was recorded" [ -n "$gc_pid" ]
check "no fixture grandchild left behind (pid=${gc_pid:-none})" bash -c '! kill -0 "$0" 2>/dev/null' "${gc_pid:-0}"
rm -rf "$workdir"

if [ "$failures" -ne 0 ]; then
  echo "FAILED: ${failures} assertion(s) (ci#1293)" >&2
  exit 1
fi
echo "PASS: sandbox_stage_timeout.sh bounds pipe-holding grandchildren (ci#1293)"
