#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO_ROOT="$(cd "$ROOT_DIR/.." && pwd)"
cd "$ROOT_DIR"

INTEGRATION_PROFILE="${INTEGRATION_PROFILE:-}"

log() {
  printf '[dev-rebuild %(%H:%M:%S)T] %s\n' -1 "$1"
}

run_step() {
  local label="$1"
  shift
  local start=$SECONDS
  log "start: ${label}"
  "$@"
  log "done: ${label} (${SECONDS-start}s)"
}

# Regenerate the Go workspace + side-effect imports + build tags for the
# selected integration profile from integrations.yaml.
resolve_integrations() {
  local cli
  if command -v openchat-integrations >/dev/null 2>&1; then
    cli="openchat-integrations"
  else
    cli="$(bash "$REPO_ROOT/development/scripts/build_tools.sh")"
  fi
  "$cli" resolve ${INTEGRATION_PROFILE:+--profile "$INTEGRATION_PROFILE"}
}

generate_swagger() {
  if [[ -x /dev_bin/swag ]]; then
    /dev_bin/swag init --parseDependency --parseDependencyLevel 3 --parseInternal --output ./docs --generalInfo ./main.go
  elif command -v swag >/dev/null 2>&1; then
    swag init --parseDependency --parseDependencyLevel 3 --parseInternal --output ./docs --generalInfo ./main.go
  else
    go run github.com/swaggo/swag/v2/cmd/swag@latest init --parseDependency --parseDependencyLevel 3 --parseInternal --output ./docs --generalInfo ./main.go
  fi
}

run_step "resolve integrations" resolve_integrations

# Compile the integration source-repository registry from the lockfiles so the
# /integrations overview can deep-link models and API routes back to their
# implementation. Best-effort and idempotent (only rewrites on content change,
# so it cannot loop the file watcher).
if command -v python3 >/dev/null 2>&1 && [ -f "$ROOT_DIR/scripts/generate_integration_source_registry.py" ]; then
  run_step "generate integration source registry" \
    python3 "$ROOT_DIR/scripts/generate_integration_source_registry.py" || \
    log "warning: failed to generate integration source registry"
fi

# Build in Go workspace mode; the generated workspace selects the profile's
# modules and replaces all msgmate module paths.
export GOWORK="$ROOT_DIR/go.work"

BUILD_TAGS_FILE="$ROOT_DIR/.generated/build_tags"
if [[ -f "$BUILD_TAGS_FILE" ]]; then
  GO_TAGS="$(cat "$BUILD_TAGS_FILE")"
  if [[ -n "$GO_TAGS" ]]; then
    export GOFLAGS="${GOFLAGS:+$GOFLAGS }-tags=${GO_TAGS}"
  fi
fi

log "using GOWORK=${GOWORK} GOFLAGS=${GOFLAGS:-<unset>}"

# ci#756: the tracked server/swagger.json is regenerated and copied over on every
# build, which leaves it dirty and blocks `git switch` in a dev checkout. Keep a
# copy so the worktree snapshot is restored after the build (the compiled binary
# still embeds the freshly generated swagger).
SWAGGER_SNAPSHOT=""
if [[ -f ./server/swagger.json ]]; then
  SWAGGER_SNAPSHOT="$(mktemp)"
  cp -a ./server/swagger.json "$SWAGGER_SNAPSHOT"
fi

run_step "module download" go mod download
run_step "swagger generation" generate_swagger

if [[ -f ./docs/swagger.json ]]; then
  if [[ ! -f ./server/swagger.json ]] || ! cmp -s ./docs/swagger.json ./server/swagger.json; then
    log "syncing swagger into embedded server file"
    cp ./docs/swagger.json ./server/swagger.json
  fi
fi

mkdir -p ./.devbin
run_step "backend build" go build -o ./.devbin/backend ./cmd/server/...

# Initialize the cross-context development documentation now that the first
# `open-chat` build exists. The integration-sync prepare step has already
# written the profile-specific context with the manager; this keeps the files
# current after the Go binary (and its compiled ExtendDefaultConfig defaults)
# changes. Best-effort: a missing workspace root or older binary must not break
# the dev rebuild.
if [[ "${OPENCHAT_SKIP_CROSS_CONTEXT:-0}" != "1" && -x ./.devbin/backend ]]; then
  run_step "cross-context init"     ./.devbin/backend cross-context init --root "${OPENCHAT_WORKSPACE:-$REPO_ROOT}" || \
    log "warning: cross-context initialization failed"
fi

# ci#756: restore the tracked snapshot (see above) so the build does not leave
# server/swagger.json modified in the developer's worktree.
if [[ -n "$SWAGGER_SNAPSHOT" && -f "$SWAGGER_SNAPSHOT" ]]; then
  cp -a "$SWAGGER_SNAPSHOT" ./server/swagger.json
  rm -f "$SWAGGER_SNAPSHOT"
fi
log "done"
