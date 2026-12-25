#!/usr/bin/env bash
# Build one integration module inside the open-chat Go workspace (ci#600 item 1).
#
# Integration repos are not standalone Go modules: their `go.mod` uses relative
# `replace` directives into the monorepo layout
#
#     replace backend => ../../../backend
#     replace git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface
#
# so the module only compiles with the open-chat checkout around it. That is why
# the integration repos had no PR CI for years: a plain `go build ./...` in the
# integration checkout fails on the very first import. The result was the ci#514
# merge train landing a non-compiling `main` (`undefined: toolNameEnv`) that only
# a by-hand consumer build caught.
#
# This script is the missing safety net. Run from an open-chat-go checkout with
# the pull-request checkout of the integration next to it:
#
#     INTEGRATION_SRC=/path/to/pr-checkout \
#     WORKSPACE_PATH=clients/integrations/msgmate_coder_integration \
#     INTEGRATION_PROFILE=core-only \
#     bash development/scripts/integration_module_ci.sh
#
# Steps:
#   1. materialize the profile (public submodules + profile repos, then the
#      integration closure via `openchat-integrations prepare`);
#   2. replace the materialized integration checkout with the pull-request
#      checkout (so the PR head is what gets compiled, not the pinned ref);
#   3. report any relative `replace` target that does not resolve at
#      WORKSPACE_PATH (ci#1075: the build depth must be the full
#      `clients/integrations/<name>`, otherwise every target misses);
#   4. gofmt check, `go vet ./...`, `go build ./...` and (optionally)
#      `go test ./...` in the integration module;
#   5. report whether the module is still coupled to `backend/...` (ci#423).
#
# The module is built in ordinary module mode (`GOWORK=off`): the integration
# `go.mod` relative replacements are the mechanism, exactly as a consumer builds
# it. A missing go.sum entry therefore fails the job instead of being papered
# over by a workspace-wide `-mod=mod`.
#
# Environment:
#   INTEGRATION_SRC      pull-request checkout to test (required)
#   WORKSPACE_PATH       workspace-relative path the integration is built at (required)
#   INTEGRATION_PROFILE  manifest profile to materialize (default: core-only)
#   RUN_TESTS            "true"/"false" - run `go test ./...` (default: true)
#   REQUIRE_DECOUPLED    "true"/"false" - fail when the module still imports
#                        backend/... in its shipped packages (defaults to
#                        DECOUPLED: a decoupled build enforces the decoupling
#                        guard as a hard gate; a non-decoupled build stays
#                        report-only while the ci#423 migration is incremental)
#   DECOUPLED            "true"/"false" - skip profile materialization and build
#                        the module against its minimal compile inputs, i.e. the
#                        per-integration prebuild precondition (ci#423)
#   FROZEN               "true"/"false" - use the pinned lock (default: true)
#   GO_TEST_TIMEOUT      per-package test timeout (default: 10m)
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT"

# Normalize to absolute paths up front: the workspace is extracted at
# WORKSPACE_PATH (repo-relative) and the integration checkout at INTEGRATION_SRC.
# Working purely with absolute forms makes the `cd` below a no-op and keeps the
# "compile via the monorepo layout" contract independent of the caller's cwd.
#
# ci#1075: the repo-relative WORKSPACE_PATH must keep its *directory structure*.
# Resolving it as "$REPO_ROOT/$(basename ...)" placed the module one directory
# below the repo root instead of `clients/integrations/<name>`, i.e. three levels
# too high for its own `replace backend => ../../../backend` (and its
# `../<other>_integration` siblings) to resolve - every standalone integration
# build then failed with "replacement directory ../../../backend does not exist".
# The resolution lives in a sourced helper so it can be pinned hermetically
# (development/scripts/tests/test_integration_workspace_path.sh).
# shellcheck source=development/scripts/integration_workspace_path.sh disable=SC1091
. "$REPO_ROOT/development/scripts/integration_workspace_path.sh"
# shellcheck source=development/scripts/integration_module_path_guard.sh disable=SC1091
. "$REPO_ROOT/development/scripts/integration_module_path_guard.sh"
# ci#1317: name a module that only resolves inside backend/go.work (bare go.mod,
# no interface `replace`, no go.sum entry) instead of letting Go report it as a
# `missing go.sum entry` against the consuming checkout.
# shellcheck source=development/scripts/integration_module_go_sum_guard.sh disable=SC1091
. "$REPO_ROOT/development/scripts/integration_module_go_sum_guard.sh"
# shellcheck source=development/scripts/integration_module_metadata_guard.sh disable=SC1091
. "$REPO_ROOT/development/scripts/integration_module_metadata_guard.sh"
INTEGRATION_SRC="$(cd "$(dirname "${INTEGRATION_SRC:?INTEGRATION_SRC must point at the integration checkout}")" && pwd)/$(basename "${INTEGRATION_SRC}")"
WORKSPACE_PATH="$(integration_workspace_path "$REPO_ROOT" "${WORKSPACE_PATH:?WORKSPACE_PATH must be the workspace-relative build path}")"
INTEGRATION_PROFILE="${INTEGRATION_PROFILE:-core-only}"
RUN_TESTS="${RUN_TESTS:-true}"
FROZEN="${FROZEN:-true}"
# ci#423: once an integration's shipped packages are decoupled, its compile inputs
# no longer need the materialized profile - only the interface module next to it.
# DECOUPLED=true builds exactly those inputs and enforces the decoupling guard.
# A decoupled build must never silently re-couple: REQUIRE_DECOUPLED defaults to
# DECOUPLED, so the guard is a hard gate there, while non-decoupled builds stay
# report-only for the incremental migration.
DECOUPLED="${DECOUPLED:-false}"
REQUIRE_DECOUPLED="${REQUIRE_DECOUPLED:-$DECOUPLED}"
GO_TEST_TIMEOUT="${GO_TEST_TIMEOUT:-10m}"

step() { printf '\n=== %s\n' "$*"; }

if [ ! -d "$INTEGRATION_SRC" ]; then
  echo "error: INTEGRATION_SRC=$INTEGRATION_SRC is not a directory" >&2
  exit 1
fi
if [ ! -f "$INTEGRATION_SRC/go.mod" ]; then
  echo "error: INTEGRATION_SRC=$INTEGRATION_SRC has no go.mod" >&2
  exit 1
fi
if [ -e "$WORKSPACE_PATH" ] && [ ! -d "$WORKSPACE_PATH" ]; then
  echo "error: WORKSPACE_PATH=$WORKSPACE_PATH exists and is not a directory" >&2
  exit 1
fi

if [ "$DECOUPLED" = "true" ]; then
  # ci#423: nothing to materialize - a decoupled module compiles from the
  # interface module plus its own dependencies, so the profile repos (and their
  # transitive backend/... graph) stay out of the build entirely.
  step "Decoupled build: skipping profile materialization (ci#423)"
  echo "compile inputs: $WORKSPACE_PATH + the pinned interface module only"
else
  step "Materialize workspace (profile: $INTEGRATION_PROFILE, frozen: $FROZEN)"
  BUILD_TOOLS="$(bash "$REPO_ROOT/development/scripts/build_tools.sh")"
  PREPARE_ARGS=(prepare --profile "$INTEGRATION_PROFILE")
  if [ "$FROZEN" = "true" ]; then
    PREPARE_ARGS+=(--frozen)
  else
    PREPARE_ARGS+=(--update)
  fi
  "$BUILD_TOOLS" "${PREPARE_ARGS[@]}"
fi

step "Place the pull-request checkout at $WORKSPACE_PATH"
mkdir -p "$WORKSPACE_PATH"
# Replace only the source tree; keep any gitignored build leftovers harmless.
if command -v rsync >/dev/null 2>&1; then
  rsync -a --delete --exclude '.git' "$INTEGRATION_SRC"/ "$WORKSPACE_PATH"/
else
  find "$WORKSPACE_PATH" -mindepth 1 -maxdepth 1 -exec rm -rf {} +
  (cd "$INTEGRATION_SRC" && tar --exclude=.git -cf - .) | (cd "$WORKSPACE_PATH" && tar -xf -)
fi

# ci#1075: surface a depth mismatch as a layout problem *before* the Go toolchain
# reports it as `backend@v0.0.0: replacement directory ../../../backend does not
# exist`. The module's relative `replace` targets only resolve at
# `<workspace>/clients/integrations/<name>`; this reports which ones miss and
# names the expected path. Report-only: a stale entry may simply be unused, so
# this can never turn a passing module red.
step "Module layout preflight: relative replace targets (ci#1075)"
MISSING_REPLACES="$(integration_module_missing_replaces "$WORKSPACE_PATH")"
if [ -n "$MISSING_REPLACES" ]; then
  echo "::warning::the module's relative replace targets do not resolve at $WORKSPACE_PATH (ci#1075)"
  printf 'unresolved: %s\n' "$MISSING_REPLACES"
  integration_module_layout_hint "$WORKSPACE_PATH"
else
  echo "all relative replace targets resolve at $WORKSPACE_PATH"
fi

# ci#1317: a module that is `require`d without a sibling `replace` (or go.sum
# entry) only resolves while backend/go.work is in effect. Standalone builds -
# this job, a GOWORK=off compile, the deploy image walk - then fail with
# `missing go.sum entry for module providing package ...`, which points at the
# consumer checkout instead of at the private repository missing its metadata.
# Report-only and offline (no Go toolchain): it can never turn a passing module
# red, it just names the repository and the fix.
step "Module metadata preflight: standalone-resolvable requires (ci#1317)"
GO_SUM_REPORT="$(integration_module_go_sum_report "$WORKSPACE_PATH")"
if [ -n "$GO_SUM_REPORT" ]; then
  echo "::warning::the module's requirements only resolve inside backend/go.work (ci#1317)"
  printf '%s\n' "$GO_SUM_REPORT"
else
  echo "every requirement resolves standalone at $WORKSPACE_PATH"
fi

# ci#1317: the same module may require a private sibling module without a
# `replace` and without a go.sum entry, so it only resolves inside
# backend/go.work. `GOWORK=off` then fails with
# `missing go.sum entry for module providing package ... to add: go get <this
# module>`, blaming this checkout instead of the integration repository that
# shipped the bare go.mod. Name the repository to fix before the compile, and
# repair the materialized (generated) checkout when it is the deploy path.
step "Module metadata preflight: standalone go.mod resolution (ci#1317)"
UNRESOLVED_REQUIRES="$(integration_module_metadata_unresolved "$WORKSPACE_PATH")"
if [ -n "$UNRESOLVED_REQUIRES" ]; then
  if [ "${OPENCHAT_INTEGRATION_METADATA_REPAIR:-1}" = "0" ]; then
    echo "skipped repair (OPENCHAT_INTEGRATION_METADATA_REPAIR=0)"
  elif integration_module_metadata_repair "$WORKSPACE_PATH"; then
    UNRESOLVED_REQUIRES="$(integration_module_metadata_unresolved "$WORKSPACE_PATH")"
  fi
  if [ -n "$UNRESOLVED_REQUIRES" ]; then
    echo "::warning::$WORKSPACE_PATH does not resolve outside backend/go.work (ci#1317)"
    printf 'unresolved requirement: %s\n' "$UNRESOLVED_REQUIRES"
  else
    echo "standalone resolution restored by the sibling replace repair"
  fi
else
  echo "the module resolves standalone (no workspace-only requirement)"
fi

if [ "$DECOUPLED" = "true" ]; then
  # ci#423: fail fast and with a clear message when a module that still replaces
  # or imports backend/... is pushed down the decoupled path; otherwise the
  # missing materialized profile only surfaces as a confusing import error.
  step "Decoupled preflight: module must not import backend/... (ci#423)"
  PREFLIGHT_GUARD="$REPO_ROOT/development/scripts/check_integration_decoupling.py"
  if [ -f "$PREFLIGHT_GUARD" ] && command -v python3 >/dev/null 2>&1; then
    if ! python3 "$PREFLIGHT_GUARD" --module-dir "$WORKSPACE_PATH"; then
      echo "::error::decoupled build requires a module that no longer imports backend/... (ci#423)" >&2
      exit 1
    fi
  else
    echo "skipped: guard script or python3 unavailable"
  fi
fi

step "Go module checks in $WORKSPACE_PATH"
export GOWORK=off
export GOFLAGS="${GOFLAGS:-}"

if [ ! -f "$WORKSPACE_PATH/go.sum" ]; then
  echo "::error::$WORKSPACE_PATH/go.sum is missing; a module must ship complete checksums" >&2
  exit 1
fi

cd "$WORKSPACE_PATH"

UNFORMATTED="$(gofmt -l . || true)"
if [ -n "$UNFORMATTED" ]; then
  echo "::error::gofmt found unformatted files:" >&2
  printf '%s\n' "$UNFORMATTED" >&2
  exit 1
fi
echo "gofmt: clean"

# `go mod verify`-lite: fail early with a clear message when go.sum/`go.mod` are
# out of sync, which is otherwise reported as a confusing import error.
if ! go list -deps -test ./... >/dev/null 2>&1; then
  echo "--- dependency resolution failed; showing go list diagnostics" >&2
  go list -deps -test ./... >&2 || true
  # ci#1075: a relative `replace` that misses its target is reported by Go as
  # `replacement directory ... does not exist`, which looks like a go.mod bug.
  # Restate it as the layout problem it is (wrong build depth).
  MISSING_REPLACES="$(integration_module_missing_replaces "$WORKSPACE_PATH")"
  if [ -n "$MISSING_REPLACES" ]; then
    echo "::error::relative replace targets do not resolve at $WORKSPACE_PATH (ci#1075)" >&2
    printf 'unresolved: %s\n' "$MISSING_REPLACES" >&2
    integration_module_layout_hint "$WORKSPACE_PATH" >&2
  fi
  # ci#1317: `missing go.sum entry ... to add: go get <consumer>` names the
  # consuming checkout instead of the private repository that ships incomplete
  # metadata; restate it against the module that is actually missing the entry.
  GO_SUM_REPORT="$(integration_module_go_sum_report "$WORKSPACE_PATH")"
  if [ -n "$GO_SUM_REPORT" ]; then
    echo "::error::the module's requirements do not resolve standalone (ci#1317)" >&2
    printf '%s\n' "$GO_SUM_REPORT" >&2
  fi
  exit 1
fi

echo "--- go vet ./..."
go vet ./...

echo "--- go build ./..."
go build ./...

if [ "$RUN_TESTS" = "true" ]; then
  echo "--- go test ./..."
  go test -timeout "$GO_TEST_TIMEOUT" ./...
else
  echo "--- go test ./... skipped (RUN_TESTS=false)"
fi

# --- ci#423: integration decoupling report ---------------------------------
# An integration is *decoupled* once its shipped artifact stops importing
# backend/... (see development/scripts/check_integration_decoupling.py and the
# ci#345 design). The migration is incremental, so non-decoupled builds report
# by default; a decoupled build defaults REQUIRE_DECOUPLED to DECOUPLED, so
# remaining coupling there is a hard failure.
#
# DECOUPLED=true already enforced the guard before the build, so there is nothing
# left to report (and the guard must not run twice).
if [ "$DECOUPLED" != "true" ]; then
  step "Integration decoupling report (ci#423)"
  GUARD="$REPO_ROOT/development/scripts/check_integration_decoupling.py"
  if [ -f "$GUARD" ] && command -v python3 >/dev/null 2>&1; then
    # Measure the materialized workspace: that layout has the relative `replace`
    # targets next to it, so `go list -deps` resolves exactly like the build above.
    if ! python3 "$GUARD" --module-dir "$WORKSPACE_PATH"; then
      if [ "$REQUIRE_DECOUPLED" = "true" ]; then
        echo "::error::integration is still coupled to backend/... (ci#423)" >&2
        exit 1
      fi
      echo "note: coupling is reported, not enforced (on a non-decoupled build " \
        "REQUIRE_DECOUPLED defaults to DECOUPLED=false; enable the " \
        "decoupled prebuild to make the guard a hard gate)"
    fi
  else
    echo "skipped: guard script or python3 unavailable"
  fi
fi

echo
echo "Integration module CI passed for $WORKSPACE_PATH"
