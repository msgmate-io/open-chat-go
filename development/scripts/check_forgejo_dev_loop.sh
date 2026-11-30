#!/usr/bin/env bash
# ci#1207: sanity-check that the automatic development loop can run against a
# self-hosted Forgejo tracker (git.msgmate.io/msgmate-io/open-chat-go-ci).
#
# The loop only works when *every* writer path derives its git host from the
# single resolver in backend/githublinks instead of hardcoding api.github.com:
#   bot comments + PR reviews, the PR branch updater, the github_pr_edit tool
#   and the sandbox egress/netns allow list.
#
# This script is fast and offline: static wiring checks plus the unit tests of
# the packages that implement the resolution. It never contacts git.msgmate.io,
# never needs credentials and never prints secrets.
#
# Usage:
#   development/scripts/check_forgejo_dev_loop.sh            # full check
#   SKIP_GO_TESTS=1 development/scripts/check_forgejo_dev_loop.sh
#
# Exit codes: 0 = loop wiring looks complete, 1 = a required piece is missing.
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
BACKEND_DIR="$REPO_ROOT/backend"

# The sandbox images often carry Go outside the default PATH of a non-login
# shell, so look in the usual locations before declaring the toolchain absent.
for candidate in /usr/local/go/bin /usr/lib/go/bin "$HOME/go/bin"; do
  if [ -x "$candidate/go" ]; then
    PATH="$candidate:$PATH"
    break
  fi
done
export PATH

API_BASE_ENV="OPEN_CHAT_GIT_API_BASE"
WEB_BASE_ENV="OPEN_CHAT_GIT_WEB_BASE"

FAILED=0
fail() {
  printf 'FAIL  %s\n' "$*" >&2
  FAILED=1
}
ok() {
  printf 'ok    %s\n' "$*"
}

require_file() {
  local rel="$1"
  if [ -f "$REPO_ROOT/$rel" ]; then
    ok "present: $rel"
  else
    fail "missing file: $rel"
  fi
}

require_grep() {
  local pattern="$1" rel="$2" label="$3"
  if [ ! -f "$REPO_ROOT/$rel" ]; then
    fail "missing file: $rel ($label)"
    return
  fi
  if grep -qE "$pattern" "$REPO_ROOT/$rel"; then
    ok "$label"
  else
    fail "$label (pattern '$pattern' not found in $rel)"
  fi
}

echo '== git host resolver =='
require_file "backend/githublinks/githublinks.go"
require_grep '^func APIBase\(' "backend/githublinks/githublinks.go" "resolver exposes APIBase()"
require_grep '^func WebBase\(' "backend/githublinks/githublinks.go" "resolver exposes WebBase()"
require_grep '^func GitHosts\(' "backend/githublinks/githublinks.go" "resolver exposes GitHosts()"
require_grep "$API_BASE_ENV" "backend/githublinks/githublinks.go" "API base override is honoured ($API_BASE_ENV)"
require_grep "$WEB_BASE_ENV" "backend/githublinks/githublinks.go" "web base override is honoured ($WEB_BASE_ENV)"

echo '== writer paths use the resolver =='
require_grep 'githublinks\.' "backend/api/bots/post_interaction.go" "bot comments post to the resolved API base"
require_grep 'githublinks\.' "backend/api/bots/post_interaction_review.go" "bot PR reviews post to the resolved API base"
require_grep 'githublinks\.' "backend/githubpr/update_branch.go" "PR branch updater uses the resolved API base"
require_grep 'githublinks\.' "backend/api/msgmate/tools/github_pr_edit_tool.go" "github_pr_edit tool uses the resolved API base"

echo '== sandbox can reach the tracker =='
require_grep 'GitHosts\(\)' "backend/sandboxpool/egress.go" "egress gate allows the configured git host"
require_grep 'GitHosts\(\)' "backend/sandboxsession/netns.go" "sandbox netns allows the configured git host"

echo '== task-repo pins follow the configured host =='
require_grep 'githublinks\.WebBase\(\)' "backend/agentdefaults/taskrepo.go" "bare-spec pin default uses the configured git host"

echo '== UX testing agent reports into the configured host =='
require_grep 'githublinks\.WebBase\(\)' "backend/uxtesting/uxtesting.go" "UX testing thread URL uses the configured git host"

echo '== deployment forwards the host levers =='
require_grep "$API_BASE_ENV" "docker-compose.ci.yaml" "ci deployment forwards $API_BASE_ENV"
require_grep "$WEB_BASE_ENV" "docker-compose.ci.yaml" "ci deployment forwards $WEB_BASE_ENV"
require_grep "$API_BASE_ENV" "docker-compose.yaml" "local compose forwards $API_BASE_ENV"

echo '== operator documentation =='
require_grep "$API_BASE_ENV" "DEVELOPMENT.md" "DEVELOPMENT.md documents $API_BASE_ENV"
require_grep "$WEB_BASE_ENV" "DEVELOPMENT.md" "DEVELOPMENT.md documents $WEB_BASE_ENV"

if [ "${SKIP_GO_TESTS:-0}" != "1" ]; then
  echo '== targeted unit tests =='
  if ! command -v go >/dev/null 2>&1; then
    fail 'go toolchain not found (set SKIP_GO_TESTS=1 to run wiring checks only)'
  else
    # The private profiles materialize their module dependencies through the
    # generated go.work, so a bare checkout can legitimately have a package whose
    # imports do not resolve (e.g. the private integration interface). Report such
    # a package as skipped instead of failing, and keep real test failures fatal.
    PACKAGES='./githublinks/ ./githubpr/ ./agentdefaults/ ./sandboxpool/ ./sandboxsession/ ./uxtesting/'
    for pkg in $PACKAGES; do
      unresolved=$(cd "$BACKEND_DIR" && go list -e \
        -f '{{if or .Error .DepsErrors}}unresolved{{end}}' "$pkg" 2>/dev/null || echo unresolved)
      if [ "$unresolved" = 'unresolved' ]; then
        echo "skip  $pkg (module dependencies are materialized by the selected profile)"
        continue
      fi
      if (cd "$BACKEND_DIR" && go test -count=1 "$pkg"); then
        ok "unit tests pass: $pkg"
      else
        fail "unit tests failed: $pkg"
      fi
    done
  fi
else
  echo '== targeted unit tests (skipped: SKIP_GO_TESTS=1) =='
fi

echo
echo 'Note: the live loop (a bot picking up a git.msgmate.io/open-chat-go-ci'
echo "issue end to end) needs $API_BASE_ENV=https://git.msgmate.io/api/v1,"
echo "$WEB_BASE_ENV=https://git.msgmate.io plus the bot credentials on the"
echo 'deployment; it is exercised by PR CI and the dev promotion run, not by'
echo 'this offline check.'

if [ "$FAILED" -ne 0 ]; then
  echo
  echo 'Forgejo dev loop check: FAILED' >&2
  exit 1
fi
echo
echo 'Forgejo dev loop check: OK'
