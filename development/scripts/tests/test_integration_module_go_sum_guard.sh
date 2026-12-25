#!/usr/bin/env bash
# Self-test for development/scripts/integration_module_go_sum_guard.sh (ci#1317).
#
# The guard exists so a private integration that only builds inside
# backend/go.work reports *which* repository is missing module metadata instead
# of only
#
#   missing go.sum entry for module providing package
#   git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface
#    to add: go get git.msgmate.io/msgmate-io/open-chat-go-company-workspace
#
# This test pins the helper behaviour hermetically: no Go toolchain, no network,
# no monorepo materialization - just fixture modules and go.sum files.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
GUARD="$REPO_ROOT/development/scripts/integration_module_path_guard.sh"
SUM_GUARD="$REPO_ROOT/development/scripts/integration_module_go_sum_guard.sh"

fail() {
  printf 'test_integration_module_go_sum_guard: %s\n' "$*" >&2
  exit 1
}

[ -f "$SUM_GUARD" ] || fail "missing helper: $SUM_GUARD"
# shellcheck source=development/scripts/integration_module_path_guard.sh disable=SC1091
. "$GUARD"
# shellcheck source=development/scripts/integration_module_go_sum_guard.sh disable=SC1091
. "$SUM_GUARD"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# --- part 1: the ci#1317 defect ---------------------------------------------
# Exactly what msgmate-io/open-chat-go-company-workspace@main shipped: a
# `require` on the interface with neither a `replace` nor a go.sum entry.
mkdir -p "$TMP/bare"
cat > "$TMP/bare/go.mod" <<'MOD'
module git.msgmate.io/msgmate-io/open-chat-go-company-workspace

go 1.26.0

require git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
MOD
cat > "$TMP/bare/go.sum" <<'SUM'
github.com/stretchr/testify v1.9.0 h1:0000000000000000000000000000000000000000000=
SUM

issues="$(integration_module_go_sum_issues "$TMP/bare")"
[ "$issues" = "git.msgmate.io/open-chat/open-chat-go-integration-interface" ] ||
  fail "bare module did not report the unresolved interface require (got: '$issues')"

report="$(integration_module_go_sum_report "$TMP/bare")"
printf '%s\n' "$report" | grep -q 'open-chat-go-company-workspace' ||
  fail "report does not name the module: $report"
printf '%s\n' "$report" | grep -q 'ci#1317' ||
  fail "report does not reference the ticket: $report"
printf '%s\n' "$report" | grep -q 'go_integration_interface' ||
  fail "report does not name the missing replace target: $report"
printf '%s\n' "$report" | grep -qi 'go.sum' ||
  fail "report does not mention go.sum: $report"

# --- part 2: the monorepo layout satisfies the guard -------------------------
# Every other integration ships the sibling `replace`, so nothing is reported
# even without a matching go.sum line (the replacement pins the module).
mkdir -p "$TMP/replaced"
cat > "$TMP/replaced/go.mod" <<'MOD'
module git.msgmate.io/msgmate-io/open-chat-go-hive-mind

go 1.26.0

require (
	backend v0.0.0
	git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
	git.msgmate.io/open-chat/open-chat-go-golang-client v0.0.0
)

replace backend => ../../../backend

replace git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface

replace (
	git.msgmate.io/open-chat/open-chat-go-golang-client => ../go_client_integration
)
MOD
: > "$TMP/replaced/go.sum"

[ -z "$(integration_module_go_sum_issues "$TMP/replaced")" ] ||
  fail "a module with sibling replace directives was reported: $(integration_module_go_sum_issues "$TMP/replaced")"
[ -z "$(integration_module_go_sum_report "$TMP/replaced")" ] ||
  fail "a module with sibling replace directives produced a report"

# --- part 3: a complete go.sum also satisfies the guard ----------------------
# A module that pins versions (no sibling replace) must not be reported when it
# ships the checksums - that is a normal, standalone-resolvable integration.
mkdir -p "$TMP/pinned"
cat > "$TMP/pinned/go.mod" <<'MOD'
module github.com/msgmate-io/pinned-integration

go 1.26.0

require git.msgmate.io/open-chat/open-chat-go-integration-interface v1.2.3
MOD
printf '%s\n' \
  'git.msgmate.io/open-chat/open-chat-go-integration-interface v1.2.3 h1:1111111111111111111111111111111111111111111=' \
  > "$TMP/pinned/go.sum"

[ -z "$(integration_module_go_sum_issues "$TMP/pinned")" ] ||
  fail "a pinned module with a go.sum entry was reported"

# `/go.mod`-only entries count as well (that is what `go mod download` writes for
# a module that is required but not yet imported).
printf '%s\n' \
  'git.msgmate.io/open-chat/open-chat-go-integration-interface v1.2.3/go.mod h1:2222222222222222222222222222222222222222222=' \
  > "$TMP/pinned/go.sum"
[ -z "$(integration_module_go_sum_issues "$TMP/pinned")" ] ||
  fail "a module with a /go.mod go.sum entry was reported"

# ... and a go.sum without that module must still be reported.
printf '%s\n' \
  'github.com/other/dependency v1.0.0 h1:3333333333333333333333333333333333333333333=' \
  > "$TMP/pinned/go.sum"
[ "$(integration_module_go_sum_issues "$TMP/pinned")" = "git.msgmate.io/open-chat/open-chat-go-integration-interface" ] ||
  fail "a go.sum without the required module was not reported"

# --- part 4: malformed / absent input is never a hard error ------------------
# The preflight runs before anything is built, so it must stay silent (empty
# output, exit 0) when there is no go.mod: the later `go list` failure reports
# the missing module itself.
mkdir -p "$TMP/empty"
[ -z "$(integration_module_go_sum_issues "$TMP/empty")" ] ||
  fail "a directory without go.mod produced issues"
[ -z "$(integration_module_go_sum_report "$TMP/empty")" ] ||
  fail "a directory without go.mod produced a report"
integration_module_go_sum_report "$TMP/empty" > /dev/null ||
  fail "report on a directory without go.mod did not exit 0"

# A go.mod without any `require` (nothing to resolve) and a module without a
# go.sum file at all are both silent.
mkdir -p "$TMP/norequire"
printf 'module example.com/norequire\n\ngo 1.26.0\n' > "$TMP/norequire/go.mod"
[ -z "$(integration_module_go_sum_issues "$TMP/norequire")" ] ||
  fail "a module without requires produced issues"

mkdir -p "$TMP/nosum"
cp "$TMP/bare/go.mod" "$TMP/nosum/go.mod"
[ "$(integration_module_go_sum_issues "$TMP/nosum")" = "git.msgmate.io/open-chat/open-chat-go-integration-interface" ] ||
  fail "a module without go.sum did not report its require"

# `// indirect` rows are not imported by the module itself, so they must not be
# reported even without a replace/go.sum entry.
mkdir -p "$TMP/indirect"
cat > "$TMP/indirect/go.mod" <<'MOD'
module github.com/msgmate-io/indirect-integration

go 1.26.0

require (
	git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
	github.com/stretchr/testify v1.9.0 // indirect
)
MOD
: > "$TMP/indirect/go.sum"
[ "$(integration_module_go_sum_issues "$TMP/indirect")" = "git.msgmate.io/open-chat/open-chat-go-integration-interface" ] ||
  fail "indirect requires leaked into the report: $(integration_module_go_sum_issues "$TMP/indirect")"

echo "test_integration_module_go_sum_guard: ok"
