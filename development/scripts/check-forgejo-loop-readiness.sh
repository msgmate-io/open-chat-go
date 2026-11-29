#!/bin/sh
# check-forgejo-loop-readiness.sh - verify that the ci.msgmate.io development
# loop can actually work against the self-hosted Forgejo tracker (ci#1207).
#
# The loop files its tickets AND its pull requests in
# https://git.msgmate.io/msgmate-io/open-chat-go-ci, so the deployment needs the
# tracker base, a bot identity that may comment there, and a sandbox egress
# boundary that lets a sandbox reach the Forgejo. This script checks exactly
# those three things and never prints a token.
#
# Usage:
#   development/scripts/check-forgejo-loop-readiness.sh [--repo owner/name]
#
# Exit codes: 0 ready, 1 a check failed, 2 usage error.
set -u

TRACKER_BASE_DEFAULT="https://git.msgmate.io"
REPO="msgmate-io/open-chat-go-ci"
TIMEOUT="${LOOP_READINESS_TIMEOUT:-15}"

usage() {
	sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	--repo)
		[ "$#" -ge 2 ] || usage
		REPO="$2"
		shift 2
		;;
	-h | --help) usage ;;
	*) usage ;;
	esac
done

failures=0
pass() { printf 'ok    %s\n' "$1"; }
warn() { printf 'warn  %s\n' "$1"; }
fail() {
	printf 'FAIL  %s\n' "$1"
	failures=$((failures + 1))
}

# api_root derives the REST root from the configured tracker base the same way
# the Go code does: OPEN_CHAT_TRACKER_API_BASE wins, otherwise the Forgejo
# default https://<host>/api/v1.
api_root() {
	if [ -n "${OPEN_CHAT_TRACKER_API_BASE:-}" ]; then
		printf '%s' "${OPEN_CHAT_TRACKER_API_BASE%/}"
		return
	fi
	printf '%s/api/v1' "${TRACKER_BASE_DEFAULT%/}"
}

# token_present reports whether a tracker identity is configured without ever
# echoing the value.
token_present() {
	for name in OPEN_CHAT_TRACKER_TOKEN FORGEJO_TOKEN GITEA_TOKEN OPEN_CHAT_GITHUB_POST_TOKEN; do
		eval "value=\${$name:-}"
		if [ -n "$value" ]; then
			printf '%s' "$name"
			return 0
		fi
	done
	return 1
}

API_ROOT="$(api_root)"
TRACKER_ORIGIN="$(printf '%s' "$API_ROOT" | sed 's#\(https\{0,1\}://[^/]*\).*#\1#')"

printf 'tracker loop readiness (ci#1207)\n'
printf '  api root: %s\n  repo:     %s\n\n' "$API_ROOT" "$REPO"

# 1. Tracker build endpoint: proves the host is the Forgejo we expect.
if command -v curl >/dev/null 2>&1; then
	if version="$(curl -fsS -m "$TIMEOUT" "$API_ROOT/version" 2>/dev/null)"; then
		pass "tracker reachable: $API_ROOT/version -> $version"
	else
		fail "tracker not reachable at $API_ROOT/version (check DNS/egress or set OPEN_CHAT_TRACKER_API_BASE)"
	fi
	if curl -fsS -m "$TIMEOUT" -o /dev/null "$API_ROOT/repos/$REPO" 2>/dev/null; then
		pass "repository api visible: /repos/$REPO"
	else
		warn "repository api not readable anonymously: /repos/$REPO (fine for a private repo with a token, fatal without one)"
	fi
else
	fail "curl is not installed, cannot probe the tracker"
fi

# 2. Identity: the post actions authenticate with a bearer token, so one of the
# tracker token variables has to be set.
if name="$(token_present)"; then
	pass "tracker identity configured via $name (value not shown)"
else
	fail "no tracker token configured (set OPEN_CHAT_TRACKER_TOKEN, or reuse OPEN_CHAT_GITHUB_POST_TOKEN)"
fi

# 3. Sandbox egress: a sandbox that cannot reach the tracker cannot clone, push
# or comment, which is what "the loop works" means in practice.
if [ -x development/scripts/sandbox-pool-egress-gate.sh ]; then
	TRACKER_HOSTPORT="$(printf '%s' "$TRACKER_ORIGIN" | sed 's#^https\{0,1\}://##'):443"
	if SANDBOX_POOL_EGRESS_TARGETS="tcp:$TRACKER_HOSTPORT" \
		development/scripts/sandbox-pool-egress-gate.sh >/dev/null 2>&1; then
		pass "egress boundary reaches $TRACKER_ORIGIN:443"
	else
		warn "egress gate could not confirm $TRACKER_ORIGIN:443 (expected outside a pooled sandbox; the gate probes from inside the netns)"
	fi
else
	warn "development/scripts/sandbox-pool-egress-gate.sh is not executable, skipped the egress probe"
fi

printf '\n'
if [ "$failures" -eq 0 ]; then
	printf 'READY: the development loop can work against %s\n' "$API_ROOT"
	exit 0
fi
printf 'NOT READY: %d check(s) failed\n' "$failures"
exit 1
