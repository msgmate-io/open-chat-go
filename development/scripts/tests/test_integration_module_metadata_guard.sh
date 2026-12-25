#!/usr/bin/env bash
# ci#1317: hermetic pin for development/scripts/integration_module_metadata_guard.sh.
#
# No Go toolchain and no network: the guard only parses go.mod/go.sum, so every
# fixture below is a hand-written file in a temporary directory. The cases are
# the ones that decided the deploy failure of run 13024:
#
#   - a bare go.mod (`require` without `replace`/go.sum) is detected AND
#     repaired by appending the sibling replacement, so the module builds
#     outside backend/go.work;
#   - a healthy integration (sibling replace present) is left untouched, byte
#     for byte, i.e. the repair is idempotent;
#   - indirect requirements and version-only replaces do not confuse the parser;
#   - a read-only checkout is never modified (the report pass names it instead);
#   - the pass over `clients/integrations/*` is silent when every module is
#     healthy and never fails a build.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
# shellcheck source=../integration_module_metadata_guard.sh
. "$REPO_ROOT/development/scripts/integration_module_metadata_guard.sh"

TMP_ROOT="$(mktemp -d)"
trap 'chmod -R u+w "$TMP_ROOT" 2>/dev/null || true; rm -rf "$TMP_ROOT"' EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

# make_layout <root> creates the monorepo sibling checkouts a relative replace
# points at, so the repair can verify them.
make_layout() {
  local root="$1"
  mkdir -p "$root/clients/integrations/company_workspace" \
    "$root/clients/integrations/healthy_integration" \
    "$root/clients/go_integration_interface" \
    "$root/clients/go_tool_interface" \
    "$root/backend"
  # The sibling checkouts declare their module path; the repair verifies a
  # candidate by its go.mod instead of guessing the directory name.
  printf 'module git.msgmate.io/open-chat/open-chat-go-integration-interface\n\ngo 1.26.0\n' \
    > "$root/clients/go_integration_interface/go.mod"
  printf 'module git.msgmate.io/open-chat/open-chat-go-tool-interface\n\ngo 1.26.0\n' \
    > "$root/clients/go_tool_interface/go.mod"
  printf 'module git.msgmate.io/open-chat/open-chat-go\n\ngo 1.26.0\n' \
    > "$root/backend/go.mod"
}

# company_workspace go.mod as shipped by the private repository: a require for
# a module that is not on the proxy, no replace, no go.sum entry (ci#1317).
write_bare_module() {
  local dir="$1"
  cat > "$dir/go.mod" <<'GO_MOD'
module git.msgmate.io/msgmate-io/open-chat-go-company-workspace

go 1.26.0

require git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
GO_MOD
  : > "$dir/go.sum"
}

# A healthy integration: sibling replaces for both private modules, plus a
# go.sum entry for the third-party dependency it really imports.
write_healthy_module() {
  local dir="$1"
  cat > "$dir/go.mod" <<'GO_MOD'
module git.msgmate.io/open-chat/open-chat-go-community-coder-integration

go 1.26.0

require (
	git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
	github.com/urfave/cli/v3 v3.11.0
)

require (
	git.msgmate.io/open-chat/open-chat-go-tool-interface v0.0.0 // indirect
	gorm.io/gorm v1.25.12 // indirect
)

replace git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface
GO_MOD
  cat > "$dir/go.sum" <<'GO_SUM'
github.com/urfave/cli/v3 v3.11.0 h1:0000000000000000000000000000000000000000000=
github.com/urfave/cli/v3 v3.11.0/go.mod h1:0000000000000000000000000000000000000000000=
GO_SUM
}

case_module() {
  local dir="$TMP_ROOT/bare/clients/integrations/company_workspace"
  [ "$(integration_module_metadata_module "$dir/go.mod")" = \
    "git.msgmate.io/msgmate-io/open-chat-go-company-workspace" ] ||
    fail "module path of the bare integration go.mod is not reported"
  [ "$(integration_module_metadata_requires "$dir/go.mod")" = \
    "git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0" ] ||
    fail "top-level require of the bare integration go.mod is not reported"
  [ -z "$(integration_module_metadata_replaces "$dir/go.mod")" ] ||
    fail "the bare integration go.mod has no replace, yet one was reported"
}

case_bare_is_unresolved() {
  local dir="$TMP_ROOT/bare/clients/integrations/company_workspace"
  [ "$(integration_module_metadata_unresolved "$dir")" = \
    "git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0" ] ||
    fail "the bare integration must be reported as not resolving standalone"
}

case_repair_fixes_bare() {
  local root="$TMP_ROOT/bare"
  local dir="$root/clients/integrations/company_workspace"
  integration_module_metadata_repair "$dir" > /dev/null ||
    fail "repair refused a writable checkout"
  grep -qxF 'replace git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface' \
    "$dir/go.mod" ||
    fail "repair did not append the sibling replace to the bare integration"
  [ -z "$(integration_module_metadata_unresolved "$dir")" ] ||
    fail "the repaired integration still does not resolve standalone"
  # Idempotent: a second pass must not append a second replace.
  integration_module_metadata_repair "$dir" > /dev/null ||
    fail "second repair pass failed"
  [ "$(grep -cF 'replace git.msgmate.io/open-chat/open-chat-go-integration-interface' "$dir/go.mod")" = "1" ] ||
    fail "repair is not idempotent (duplicate replace appended)"
  # The upstream `require` must survive verbatim.
  grep -qxF 'require git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0' "$dir/go.mod" ||
    fail "repair rewrote the upstream require line"
}

case_healthy_untouched() {
  local root="$TMP_ROOT/healthy"
  local dir="$root/clients/integrations/healthy_integration"
  local before
  before="$(cksum < "$dir/go.mod")"
  [ -z "$(integration_module_metadata_unresolved "$dir")" ] ||
    fail "a healthy integration was reported as unresolved"
  integration_module_metadata_repair "$dir" > /dev/null ||
    fail "repair on a healthy integration failed"
  [ "$(cksum < "$dir/go.mod")" = "$before" ] ||
    fail "repair modified a healthy integration go.mod"
}

case_indirect_and_version_replace() {
  local dir="$TMP_ROOT/edge/clients/integrations/edge_integration"
  mkdir -p "$dir"
  cat > "$dir/go.mod" <<'GO_MOD'
module github.com/msgmate-io/edge-integration

go 1.26.0

require (
	git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
	github.com/pkg/errors v0.9.1
)

require (
	git.msgmate.io/open-chat/open-chat-go-tool-interface v0.0.0 // indirect
)

replace github.com/pkg/errors => github.com/pkg/errors v0.9.1

replace (
	git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface
)
GO_MOD
  : > "$dir/go.sum"
  [ -z "$(integration_module_metadata_unresolved "$dir")" ] ||
    fail "version-only/block replaces or indirect rows confused the resolution check"
  [ "$(integration_module_metadata_replaces "$dir/go.mod" | wc -l | tr -d ' ')" = "2" ] ||
    fail "block/version-only replace parsing is wrong"
}

case_read_only_checkout() {
  local root="$TMP_ROOT/readonly"
  local dir="$root/clients/integrations/company_workspace"
  local before
  before="$(cksum < "$dir/go.mod")"
  # root bypasses the write permission bit, so the read-only refusal is only
  # observable as a non-root user (CI runs the guard as an ordinary user).
  if [ "$(id -u)" != "0" ]; then
    chmod a-w "$dir/go.mod"
    if integration_module_metadata_repair "$dir" > /dev/null 2>&1; then
      fail "repair claimed success on a read-only checkout"
    fi
    chmod u+w "$dir/go.mod"
    [ "$(cksum < "$dir/go.mod")" = "$before" ] ||
      fail "repair modified a read-only checkout"
  fi
  # The report still has to name the module so the failure is actionable.
  # Capture first: under `set -o pipefail` a `... | grep -q` probe makes grep
  # exit on the first match, SIGPIPE-kills the report and turns a match into a
  # spurious failure (observed as an intermittent red on ci#1317).
  local report
  report="$(integration_module_metadata_report_all "$root")"
  case "$report" in
    *company_workspace*)
      ;;
    *)
      fail "report did not name the read-only broken integration"
      ;;
  esac
  case "$report" in
    *go-integration-interface*)
      ;;
    *)
      fail "report did not name the unresolved requirement"
      ;;
  esac
}

case_filesystem_repair_pass() {
  local root="$TMP_ROOT/bare"
  local dir="$root/clients/integrations/company_workspace"
  # Undo the earlier repair so the pass has work to do.
  printf '%s\n' \
    'module git.msgmate.io/msgmate-io/open-chat-go-company-workspace' \
    '' \
    'go 1.26.0' \
    '' \
    'require git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0' > "$dir/go.mod"
  : > "$dir/go.sum"
  [ -n "$(integration_module_metadata_report_all "$root")" ] ||
    fail "report is silent about a broken integration"
  integration_module_metadata_repair_all "$root" > /dev/null ||
    fail "filesystem repair pass failed"
  [ -z "$(integration_module_metadata_report_all "$root")" ] ||
    fail "report still complains after the repair pass"
}

case_no_integrations_is_quiet() {
  local root="$TMP_ROOT/empty"
  mkdir -p "$root"
  [ -z "$(integration_module_metadata_report_all "$root")" ] ||
    fail "report is noisy for a checkout without materialized integrations"
  integration_module_metadata_repair_all "$root" ||
    fail "repair pass failed for a checkout without materialized integrations"
}

case_missing_files_are_quiet() {
  [ -z "$(integration_module_metadata_module "$TMP_ROOT/nope/go.mod")" ] ||
    fail "module path reported for a missing go.mod"
  [ -z "$(integration_module_metadata_unresolved "$TMP_ROOT/nope")" ] ||
    fail "unresolved reported for a missing module"
  integration_module_metadata_repair "$TMP_ROOT/nope" ||
    fail "repair failed for a missing module"
}

case_unknown_sibling_left_for_upstream() {
  # A private requirement with no sibling checkout providing it cannot be
  # repaired here: the go.mod must stay untouched and the report must name the
  # requirement, so the integration repository gets the fix.
  local root="$TMP_ROOT/unknown"
  local dir="$root/clients/integrations/unknown_integration"
  mkdir -p "$dir"
  printf '%s\n' \
    'module github.com/msgmate-io/unknown-integration' \
    '' \
    'go 1.26.0' \
    '' \
    'require github.com/msgmate-io/go-private-sdk v1.2.3' > "$dir/go.mod"
  : > "$dir/go.sum"
  local before
  before="$(cksum < "$dir/go.mod")"
  integration_module_metadata_repair "$dir" > /dev/null ||
    fail "repair failed on an unrepairable module"
  [ "$(cksum < "$dir/go.mod")" = "$before" ] ||
    fail "repair invented a replace target for a module with no sibling checkout"
  local report
  report="$(integration_module_metadata_report_all "$root")"
  case "$report" in
    *go-private-sdk*)
      ;;
    *)
      fail "report did not name the unrepairable requirement"
      ;;
  esac
}

make_layout "$TMP_ROOT/bare"
make_layout "$TMP_ROOT/healthy"
write_bare_module "$TMP_ROOT/bare/clients/integrations/company_workspace"
write_healthy_module "$TMP_ROOT/healthy/clients/integrations/healthy_integration"

case_module
case_bare_is_unresolved
case_repair_fixes_bare
case_healthy_untouched
case_indirect_and_version_replace
# The read-only and filesystem cases both need a fresh bare module.
make_layout "$TMP_ROOT/readonly"
write_bare_module "$TMP_ROOT/readonly/clients/integrations/company_workspace"
case_read_only_checkout
case_filesystem_repair_pass
case_no_integrations_is_quiet
case_missing_files_are_quiet
case_unknown_sibling_left_for_upstream

printf 'ok - integration module metadata guard (ci#1317)\n'
