#!/usr/bin/env bash
# ci#1207: pin the contract of the Forgejo dev-loop wiring gate.
#
# check_forgejo_dev_loop.sh is the offline safety net that keeps the automatic
# development loop working against a self-hosted tracker (git.msgmate.io): it
# fails when a writer path stops deriving its git host from the shared resolver.
# These tests run it against throwaway fixtures (never against this repo) so a
# regression in the checks themselves is caught in CI.
#
# The live loop and the Go unit tests are deliberately not exercised here; the
# fixture run always passes SKIP_GO_TESTS=1 and stays offline.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
SCRIPT="$ROOT/development/scripts/check_forgejo_dev_loop.sh"

failures=0
fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

[ -f "$SCRIPT" ] || {
  fail "check_forgejo_dev_loop.sh must exist"
  printf '\n%d failure(s)\n' "$failures" >&2
  exit 1
}

command -v bash >/dev/null 2>&1 || {
  fail "bash is required"
  printf '\n%d failure(s)\n' "$failures" >&2
  exit 1
}

if ! bash -n "$SCRIPT"; then
  fail "check_forgejo_dev_loop.sh must be syntactically valid"
fi

# Build a fixture repo root containing a copy of the script and the given files.
# Usage: make_fixture <dir> [complete|partial]
make_fixture() {
  local root="$1" mode="${2:-complete}"
  mkdir -p "$root/development/scripts" "$root/backend/githublinks" \
    "$root/backend/githubpr" "$root/backend/sandboxpool" \
    "$root/backend/sandboxsession" "$root/backend/api/bots" \
    "$root/backend/agentdefaults" \
    "$root/backend/api/msgmate/tools" \
    "$root/backend/uxtesting"
  cp "$SCRIPT" "$root/development/scripts/check_forgejo_dev_loop.sh"

  cat >"$root/backend/githublinks/githublinks.go" <<'GO'
package githublinks

const apiBaseEnv = "OPEN_CHAT_GIT_API_BASE"
const webBaseEnv = "OPEN_CHAT_GIT_WEB_BASE"

func APIBase() string  { return "" }
func WebBase() string  { return "" }
func GitHosts() []string { return nil }
GO

  local resolver='githublinks.APIBase()'
  if [ "$mode" = "partial" ]; then
    # A hardcoded GitHub API base is exactly the regression the gate must catch.
    resolver='https://api.github.com'
  fi

  cat >"$root/backend/api/bots/post_interaction.go" <<GO
package bots

var _ = $resolver
GO
  cat >"$root/backend/api/bots/post_interaction_review.go" <<GO
package bots

var _ = $resolver
GO
  cat >"$root/backend/githubpr/update_branch.go" <<GO
package githubpr

var _ = $resolver
GO
  cat >"$root/backend/api/msgmate/tools/github_pr_edit_tool.go" <<GO
package tools

var _ = $resolver
GO

  if [ "$mode" = "complete" ]; then
    cat >"$root/backend/sandboxpool/egress.go" <<'GO'
package sandboxpool

var _ = githublinks.GitHosts()
GO
    cat >"$root/backend/sandboxsession/netns.go" <<'GO'
package sandboxsession

var _ = githublinks.GitHosts()
GO
  else
    echo 'package sandboxpool' >"$root/backend/sandboxpool/egress.go"
    echo 'package sandboxsession' >"$root/backend/sandboxsession/netns.go"
  fi

  if [ "$mode" = "complete" ]; then
    cat >"$root/DEVELOPMENT.md" <<'MD'
# Development

`OPEN_CHAT_GIT_API_BASE` and `OPEN_CHAT_GIT_WEB_BASE` point the bot at a
self-hosted tracker such as https://git.msgmate.io.
MD
    cat >"$root/backend/agentdefaults/taskrepo.go" <<'GO'
package agentdefaults

var _ = githublinks.WebBase()
GO
    cat >"$root/backend/uxtesting/uxtesting.go" <<'GO'
package uxtesting

var _ = githublinks.WebBase()
GO
    cat >"$root/docker-compose.ci.yaml" <<'YAML'
services:
  backend:
    environment:
      OPEN_CHAT_GIT_API_BASE: ${OPEN_CHAT_GIT_API_BASE:-}
      OPEN_CHAT_GIT_WEB_BASE: ${OPEN_CHAT_GIT_WEB_BASE:-}
YAML
    cp "$root/docker-compose.ci.yaml" "$root/docker-compose.yaml"
  else
    printf '# Development\n\nNo tracker overrides documented.\n' >"$root/DEVELOPMENT.md"
    echo 'package agentdefaults' >"$root/backend/agentdefaults/taskrepo.go"
    echo 'package uxtesting' >"$root/backend/uxtesting/uxtesting.go"
    printf 'services:\n  backend:\n    environment:\n      OPEN_CHAT_CONFIG: x\n' \
      >"$root/docker-compose.ci.yaml"
    cp "$root/docker-compose.ci.yaml" "$root/docker-compose.yaml"
  fi
}

workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT

# 1. A fully wired fixture passes, without needing a Go toolchain.
make_fixture "$workdir/good" complete
if out="$(SKIP_GO_TESTS=1 bash "$workdir/good/development/scripts/check_forgejo_dev_loop.sh" 2>&1)"; then
  case "$out" in
    *'Forgejo dev loop check: OK'*) ;;
    *) fail "a wired fixture must report OK (got: $out)" ;;
  esac
else
  fail "a wired fixture must exit 0, got: $(printf '%s' "$out" | tail -5)"
fi

# 2. Hardcoded github.com API bases in the writer paths must fail the gate.
make_fixture "$workdir/hardcoded" partial
if out="$(SKIP_GO_TESTS=1 bash "$workdir/hardcoded/development/scripts/check_forgejo_dev_loop.sh" 2>&1)"; then
  fail "a hardcoded api.github.com writer path must fail the gate"
else
  case "$out" in
    *'FAIL  bot comments post to the resolved API base'*) ;;
    *) fail "the gate must name the offending writer path (got: $(printf '%s' "$out" | tail -5))" ;;
  esac
fi

# 3. A fixture missing the sandbox allow list wiring must fail the gate.
make_fixture "$workdir/noegress" complete
echo 'package sandboxpool' >"$workdir/noegress/backend/sandboxpool/egress.go"
if out="$(SKIP_GO_TESTS=1 bash "$workdir/noegress/development/scripts/check_forgejo_dev_loop.sh" 2>&1)"; then
  fail "a sandbox egress allow list without the resolved git host must fail the gate"
else
  case "$out" in
    *'FAIL  egress gate allows the configured git host'*) ;;
    *) fail "the gate must name the egress allow list (got: $(printf '%s' "$out" | tail -5))" ;;
  esac
fi

# 4. Missing operator documentation must fail the gate.
make_fixture "$workdir/nodocs" complete
printf '# Development\n\nUndocumented.\n' >"$workdir/nodocs/DEVELOPMENT.md"
if SKIP_GO_TESTS=1 bash "$workdir/nodocs/development/scripts/check_forgejo_dev_loop.sh" >/dev/null 2>&1; then
  fail "undocumented tracker overrides must fail the gate"
fi

# 5. A task-repo pin default that ignores the configured host must fail the gate.
make_fixture "$workdir/nopin" complete
echo 'package agentdefaults' >"$workdir/nopin/backend/agentdefaults/taskrepo.go"
if out="$(SKIP_GO_TESTS=1 bash "$workdir/nopin/development/scripts/check_forgejo_dev_loop.sh" 2>&1)"; then
  fail "a bare-slug pin default that hardcodes github.com must fail the gate"
else
  case "$out" in
    *'FAIL  bare-spec pin default uses the configured git host'*) ;;
    *) fail "the gate must name the task-repo pin default (got: $(printf '%s' "$out" | tail -5))" ;;
  esac
fi

# 6. A deployment that does not forward the host levers must fail the gate.
make_fixture "$workdir/noenv" complete
printf 'services:\n  backend:\n    environment:\n      OPEN_CHAT_CONFIG: x\n' \
  >"$workdir/noenv/docker-compose.ci.yaml"
if SKIP_GO_TESTS=1 bash "$workdir/noenv/development/scripts/check_forgejo_dev_loop.sh" >/dev/null 2>&1; then
  fail "a deployment that drops OPEN_CHAT_GIT_API_BASE must fail the gate"
fi

# 7. A UX testing agent that hardcodes github.com in its thread URL must fail.
make_fixture "$workdir/noux" complete
echo 'package uxtesting' >"$workdir/noux/backend/uxtesting/uxtesting.go"
if out="$(SKIP_GO_TESTS=1 bash "$workdir/noux/development/scripts/check_forgejo_dev_loop.sh" 2>&1)"; then
  fail "a UX testing thread URL that hardcodes github.com must fail the gate"
else
  case "$out" in
    *'FAIL  UX testing thread URL uses the configured git host'*) ;;
    *) fail "the gate must name the UX testing thread URL (got: $(printf '%s' "$out" | tail -5))" ;;
  esac
fi

# 8. The gate itself must pass on this repository (documentation + wiring).
if ! out="$(SKIP_GO_TESTS=1 bash "$SCRIPT" 2>&1)"; then
  fail "the gate must pass on this repository: $(printf '%s' "$out" | grep '^FAIL' | head -5)"
fi

if [ "$failures" -ne 0 ]; then
  printf '\n%d failure(s)\n' "$failures" >&2
  exit 1
fi
echo 'test_check_forgejo_dev_loop.sh: OK'
