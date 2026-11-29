#!/usr/bin/env bash
# Self-test for development/scripts/check-forgejo-loop-readiness.sh (ci#1207).
#
# The readiness check is what tells an operator whether the automatic
# development loop can talk to the self-hosted Forgejo tracker. Two properties
# matter and are pinned hermetically here (no network, no real credentials):
#
#   1. the API root is derived from OPEN_CHAT_TRACKER_API_BASE exactly like the
#      Go code does, with the trailing slash trimmed, and falls back to
#      https://git.msgmate.io/api/v1;
#   2. a configured tracker identity is reported by *variable name only* - the
#      token value must never be printed.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
SCRIPT="$REPO_ROOT/development/scripts/check-forgejo-loop-readiness.sh"

fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

[ -x "$SCRIPT" ] || fail "readiness script is not executable: $SCRIPT"
sh -n "$SCRIPT" || fail "readiness script has a shell syntax error"

# Hermetic: every probe fails fast instead of hanging on DNS.
export LOOP_READINESS_TIMEOUT=1

# --- 1. API root derivation -------------------------------------------------
out="$(env -u OPEN_CHAT_TRACKER_API_BASE -u OPEN_CHAT_TRACKER_TOKEN \
	-u FORGEJO_TOKEN -u GITEA_TOKEN -u OPEN_CHAT_GITHUB_POST_TOKEN \
	"$SCRIPT" 2>&1 || true)"
printf '%s\n' "$out" | grep -q 'api root: https://git.msgmate.io/api/v1$' ||
	fail "default api root is not https://git.msgmate.io/api/v1: $out"

out="$(env -u OPEN_CHAT_TRACKER_TOKEN -u FORGEJO_TOKEN -u GITEA_TOKEN \
	-u OPEN_CHAT_GITHUB_POST_TOKEN \
	OPEN_CHAT_TRACKER_API_BASE='https://tracker.example.test/api/v1/' \
	"$SCRIPT" 2>&1 || true)"
printf '%s\n' "$out" | grep -q 'api root: https://tracker.example.test/api/v1$' ||
	fail "OPEN_CHAT_TRACKER_API_BASE was not honoured/trimmed: $out"

# --- 2. the identity is never echoed ---------------------------------------
secret="ci1207-do-not-print-me"
out="$(env -u FORGEJO_TOKEN -u GITEA_TOKEN -u OPEN_CHAT_GITHUB_POST_TOKEN \
	OPEN_CHAT_TRACKER_API_BASE='https://tracker.example.test/api/v1' \
	OPEN_CHAT_TRACKER_TOKEN="$secret" \
	"$SCRIPT" 2>&1 || true)"
printf '%s\n' "$out" | grep -q 'OPEN_CHAT_TRACKER_TOKEN' ||
	fail "configured tracker identity was not reported by name: $out"
if printf '%s' "$out" | grep -qF "$secret"; then
	fail "the readiness check printed the tracker token value"
fi

# Without any identity the check has to fail loudly (exit != 0).
set +e
env -u OPEN_CHAT_TRACKER_TOKEN -u FORGEJO_TOKEN -u GITEA_TOKEN \
	-u OPEN_CHAT_GITHUB_POST_TOKEN \
	OPEN_CHAT_TRACKER_API_BASE='https://tracker.example.test/api/v1' \
	"$SCRIPT" >/dev/null 2>&1
status=$?
set -e
[ "$status" -ne 0 ] || fail "readiness check exited 0 without a tracker identity"

# --- 3. the gate is wired into PR CI ---------------------------------------
# A self-test nobody runs proves nothing: the workflow has to invoke it, so a
# rollout cannot quietly lose the readiness signal again.
WORKFLOW="$REPO_ROOT/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"
[ -f "$WORKFLOW" ] || fail "PR CI workflow is missing: $WORKFLOW"
grep -q 'test_forgejo_loop_readiness.sh' "$WORKFLOW" ||
	fail "PR CI workflow does not run test_forgejo_loop_readiness.sh"

printf 'ok: check-forgejo-loop-readiness self-test passed\n'
