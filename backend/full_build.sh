#!/bin/bash

set -e  # Exit on any error

# Parse command line arguments
FRONTEND=true
for arg in "$@"; do
    case $arg in
        --no-frontend)
            FRONTEND=false
            shift
            ;;
        -h|--help)
            echo "Usage: $0 [OPTIONS]"
            echo "Options:"
            echo "  --no-frontend        Skip frontend build (useful for backend-only builds)"
            echo "  -h, --help           Show this help message"
            echo ""
            echo "Environment Variables for Build-time Defaults:"
            echo "  BUILD_DEFAULT_BOT                    Default bot credentials (format: username:password)"
            echo ""
            echo "Examples:"
            echo "  $0                                    # Build with frontend (default)"
            echo "  $0 --no-frontend                     # Build backend only (skip frontend)"
            echo "  BUILD_DEFAULT_BOT=mybot:mypass $0    # Build with custom bot credentials"
            exit 0
            ;;
        *)
            echo "Unknown option: $arg"
            echo "Use -h or --help for usage information"
            exit 1
            ;;
    esac
done

# Get the directory where this script is located
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# Get the repo root (parent of backend directory)
REPO_ROOT="$(dirname "$SCRIPT_DIR")"

echo "Starting full build process..."
echo "Script directory: $SCRIPT_DIR"
echo "Repo root: $REPO_ROOT"
if [ "$FRONTEND" = false ]; then
    echo "Frontend build: Skipped (--no-frontend flag)"
fi

# Change to repo root
cd "$REPO_ROOT"

# Resolve the integration-manager CLI early: the frontend build and version
# bump are provided by its bundled dev scripts.
resolve_build_tools_cli() {
    if [ -n "${OPENCHAT_INTEGRATIONS_CLI:-}" ] && [ -x "${OPENCHAT_INTEGRATIONS_CLI}" ]; then
        printf '%s\n' "${OPENCHAT_INTEGRATIONS_CLI}"
    elif command -v openchat-integrations >/dev/null 2>&1; then
        printf '%s\n' "openchat-integrations"
    elif [ -f "$REPO_ROOT/development/scripts/build_tools.sh" ]; then
        bash "$REPO_ROOT/development/scripts/build_tools.sh"
    else
        return 1
    fi
}
BUILD_TOOLS_CLI="$(resolve_build_tools_cli || true)"
if [ -z "$BUILD_TOOLS_CLI" ]; then
    echo "error: openchat-integrations not found (install development/build-tools)" >&2
    exit 1
fi

# Step 1: Build the static frontend (if not skipped)
if [ "$FRONTEND" = true ]; then
    echo "Step 1: Building static frontend..."
    "$BUILD_TOOLS_CLI" build-static-frontend --repo-root "$REPO_ROOT"
else
    echo "Step 1: Skipping frontend build (--no-frontend flag)"
fi

# Step 2: Increment minor version in metrics handler
#
# ci#1771: VERSION is a release number, not a deployment marker. A
# deployment-only build (an image built straight from a source tree to roll
# ci.msgmate.io) must NOT invent a new VERSION in its build workspace, because
# that publishes a version number on the live endpoint with no release behind
# it. Such builds pass OPEN_CHAT_SKIP_VERSION_BUMP=1 and keep the VERSION
# committed in the tree; the release workflow keeps the historical bump.
if [ "${OPEN_CHAT_SKIP_VERSION_BUMP:-0}" = "1" ]; then
    echo "Step 2: Skipping version bump (OPEN_CHAT_SKIP_VERSION_BUMP=1, deployment-only build)"
elif [ "$FRONTEND" = true ]; then
    echo "Step 2: Incrementing version in metrics handler..."
else
    echo "Step 1: Incrementing version in metrics handler..."
fi

if [ "${OPEN_CHAT_SKIP_VERSION_BUMP:-0}" = "1" ]; then
    : # deployment-only build: keep the committed VERSION
elif [ -n "${BUILD_TOOLS_CLI:-}" ]; then
    "$BUILD_TOOLS_CLI" bump-backend-version --repo-root "$REPO_ROOT"
else
    echo "Warning: openchat-integrations not found; bumping backend version inline."
    VERSION_FILE="backend/api/metrics/handler.go"
    CURRENT_VERSION=$(grep 'var VERSION =' "$VERSION_FILE" | sed 's/.*"\(.*\)".*/\1/')
    IFS='.' read -r MAJOR MINOR PATCH <<< "$CURRENT_VERSION"
    if [ -z "$MAJOR" ] || [ -z "$MINOR" ] || [ -z "$PATCH" ]; then
        echo "Error: unexpected version format '$CURRENT_VERSION' in $VERSION_FILE"
        exit 1
    fi
    if ! [[ "$PATCH" =~ ^[0-9]+$ ]]; then
        echo "Error: patch segment is not numeric in version '$CURRENT_VERSION'"
        exit 1
    fi
    NEW_PATCH=$((PATCH + 1))
    NEW_VERSION_INLINE="${MAJOR}.${MINOR}.${NEW_PATCH}"
    TMP_FILE=$(mktemp)
    sed "s|var VERSION = \"${CURRENT_VERSION}\"|var VERSION = \"${NEW_VERSION_INLINE}\"|" "$VERSION_FILE" > "$TMP_FILE"
    mv "$TMP_FILE" "$VERSION_FILE"
    echo "Current version: $CURRENT_VERSION"
    echo "New version: $NEW_VERSION_INLINE"
fi
NEW_VERSION=$(grep 'var VERSION =' backend/api/metrics/handler.go | sed 's/.*"\(.*\)".*/\1/')
echo "Version updated to: $NEW_VERSION"

# Step 3: Generate Swagger documentation
if [ "$FRONTEND" = true ]; then
    echo "Step 3: Generating Swagger documentation..."
else
    echo "Step 2: Generating Swagger documentation..."
fi
cd backend

# Resolve the integration profile into a Go workspace. `prepare` materializes
# any missing checkouts (a no-op when they are already present, e.g. in the
# Docker build context), then regenerates backend/go.work,
# backend/integrations/externalintegrations/imports_gen.go and
# backend/.generated/build_tags from integrations.yaml.
#
# Set OPENCHAT_SKIP_INTEGRATION_PREPARE=1 when the workspace was already
# generated by an outer build (e.g. a nested sandbox container that does not
# ship PyYAML) and the checkouts are mounted read-only.
INTEGRATION_PROFILE="${INTEGRATION_PROFILE:-}"
if [ "${OPENCHAT_SKIP_INTEGRATION_PREPARE:-0}" = "1" ]; then
  echo "Skipping integration prepare (OPENCHAT_SKIP_INTEGRATION_PREPARE=1); using pre-generated workspace"
else
  echo "Preparing integrations (profile=${INTEGRATION_PROFILE:-manifest default})..."
  if command -v openchat-integrations >/dev/null 2>&1; then
    BUILD_TOOLS="openchat-integrations"
  elif [ -f "$REPO_ROOT/development/scripts/build_tools.sh" ]; then
    BUILD_TOOLS="$(bash "$REPO_ROOT/development/scripts/build_tools.sh")"
  else
    echo "error: openchat-integrations not found (install development/build-tools)" >&2
    exit 1
  fi
  "$BUILD_TOOLS" prepare ${INTEGRATION_PROFILE:+--profile "$INTEGRATION_PROFILE"}
fi

# ci#1317: a materialized integration may ship a go.mod that only resolves
# inside backend/go.work (a private `require` with no sibling `replace` and no
# go.sum entry). The workspace build papered over it; the first standalone
# compile of that module failed with `missing go.sum entry for module providing
# package ...`, which blames this checkout instead of the private repository.
# Append the missing sibling replacement to the materialized (generated,
# gitignored) checkouts so the deploy can finish, and name whatever still does
# not resolve. Best-effort: this must never turn a green build red.
METADATA_GUARD="$REPO_ROOT/development/scripts/integration_module_metadata_guard.sh"
if [ -f "$METADATA_GUARD" ] && [ "${OPENCHAT_INTEGRATION_METADATA_REPAIR:-1}" != "0" ]; then
  # shellcheck source=development/scripts/integration_module_metadata_guard.sh disable=SC1091
  . "$METADATA_GUARD"
  integration_module_metadata_repair_all "$REPO_ROOT" || true
fi
if [ -f "$METADATA_GUARD" ]; then
  if ! declare -f integration_module_metadata_report_all >/dev/null 2>&1; then
    # shellcheck source=development/scripts/integration_module_metadata_guard.sh disable=SC1091
    . "$METADATA_GUARD"
  fi
  integration_module_metadata_report_all "$REPO_ROOT" || true
fi

# Compile the integration source-repository registry from the lockfiles so the
# /integrations overview can deep-link models and API routes back to their
# implementation. Best-effort: a failure only drops the source links.
SOURCE_REGISTRY_SCRIPT="$REPO_ROOT/backend/scripts/generate_integration_source_registry.py"
if [ -f "$SOURCE_REGISTRY_SCRIPT" ] && command -v python3 >/dev/null 2>&1; then
  python3 "$SOURCE_REGISTRY_SCRIPT" || \
    echo "warning: failed to generate integration source registry" >&2
fi

# IMPORTANT: This script is used in CI with GOOS/GOARCH set for cross-compilation.
# Build-time tools (like `swag`) must be built for the *host* platform so they
# can run locally. Capture the host platform before overriding.
HOST_GOOS="$(go env GOHOSTOS)"
HOST_GOARCH="$(go env GOHOSTARCH)"

# Build in Go workspace mode; the workspace selects the profile's modules and
# replaces all msgmate module paths, so go.mod no longer hardcodes integrations.
export GOWORK="$PWD/go.work"

# Build tags for the selected profile are generated by the integration manager
# (`openchat-integrations resolve`) into .generated/build_tags.
BUILD_TAGS_FILE="$PWD/.generated/build_tags"
GO_TAGS=""
if [ -f "$BUILD_TAGS_FILE" ]; then
  GO_TAGS="$(cat "$BUILD_TAGS_FILE")"
fi
if [ -n "$GO_TAGS" ]; then
  export GOFLAGS="${GOFLAGS:+$GOFLAGS }-tags=${GO_TAGS}"
fi

echo "Using GOWORK=${GOWORK} GOFLAGS=${GOFLAGS:-<unset>}"

echo "Downloading module dependencies..."
# Network hiccups (eg module proxy stream errors mid-download) can abort the
# module fetch after minutes of transfer; retry instead of failing the build.
mod_attempts=0
until go mod download; do
  mod_attempts=$((mod_attempts + 1))
  if [ "$mod_attempts" -ge 3 ]; then
    echo "go mod download failed after ${mod_attempts} attempts" >&2
    exit 1
  fi
  echo "go mod download failed (attempt ${mod_attempts}/3); retrying in 15s..." >&2
  sleep 15
done

# Build-time tools (like `swag`) must be installed for the *host* platform so they can run.
TARGET_GOOS="${GOOS:-}"
TARGET_GOARCH="${GOARCH:-}"

# Install swag tool if not already installed (install into a repo-local bin dir)
TOOLS_BIN="$PWD/.tools/bin"
mkdir -p "$TOOLS_BIN"
export PATH="$TOOLS_BIN:$PATH"
SWAG_PATH="$TOOLS_BIN/swag"

# Check if swag exists and is actually executable (not just present in PATH)
SWAG_WORKS=false
if [ -f "$SWAG_PATH" ]; then
    if "$SWAG_PATH" --version &> /dev/null; then
        SWAG_WORKS=true
    else
        echo "Existing swag binary is not executable, removing..."
        rm -f "$SWAG_PATH"
    fi
fi

if [ "$SWAG_WORKS" = false ]; then
    echo "Installing swag tool for host platform (${HOST_GOOS}/${HOST_GOARCH})..."
    CGO_ENABLED=0 GOBIN="$TOOLS_BIN" GOOS="$HOST_GOOS" GOARCH="$HOST_GOARCH" go install github.com/swaggo/swag/v2/cmd/swag@latest
fi

if [ ! -f "$SWAG_PATH" ]; then
    echo "Error: swag tool not found after installation at: $SWAG_PATH"
    exit 1
fi

# Generate swagger documentation
echo "Generating swagger.json..."
mkdir -p ./docs
$SWAG_PATH init --parseDependency --parseDependencyLevel 3 --parseInternal --output ./docs --generalInfo ./main.go

# Copy swagger files to server directory for embedding
echo "Copying swagger files for embedding..."
cp ./docs/swagger.json ./server/

# Step 4: Build the Go backend
if [ "$FRONTEND" = true ]; then
    echo "Step 4: Building Go backend..."
else
    echo "Step 3: Building Go backend..."
fi

# Restore target platform env for the actual backend build (if they were set by the caller)
if [ -n "$TARGET_GOOS" ]; then export GOOS="$TARGET_GOOS"; else unset GOOS; fi
if [ -n "$TARGET_GOARCH" ]; then export GOARCH="$TARGET_GOARCH"; else unset GOARCH; fi

# Build ldflags for build-time defaults
LDFLAGS=""
TRIMPATH_FLAG=""

# Release builds strip symbol tables and record reproducible paths.
if [ "${OPEN_CHAT_RELEASE_BUILD:-0}" = "1" ]; then
    echo "Release build enabled (OPEN_CHAT_RELEASE_BUILD=1): adding -trimpath -s -w"
    TRIMPATH_FLAG="-trimpath"
    LDFLAGS="$LDFLAGS -s -w"
fi

# ci#1771: stamp the source revision the binary was built from, so a
# deployment acceptance check can compare the running image with the intended
# source revision instead of trusting VERSION alone. Both values are optional
# for consumers: they stay empty when the build runs outside a git checkout.
#
# The Docker build context excludes .git (.dockerignore), so container builds
# get these from build args (OPEN_CHAT_SOURCE_SHA / OPEN_CHAT_SOURCE_TREE) and
# local builds fall back to reading the checkout.
SOURCE_SHA_VALUE="${OPEN_CHAT_SOURCE_SHA:-}"
SOURCE_TREE_VALUE="${OPEN_CHAT_SOURCE_TREE:-}"
if [ -z "$SOURCE_SHA_VALUE" ]; then
    SOURCE_SHA_VALUE="$(git rev-parse HEAD 2>/dev/null || true)"
fi
if [ -z "$SOURCE_TREE_VALUE" ]; then
    SOURCE_TREE_VALUE="$(git rev-parse 'HEAD^{tree}' 2>/dev/null || true)"
fi
if [ -n "$SOURCE_SHA_VALUE" ]; then
    LDFLAGS="$LDFLAGS -X backend/api/metrics.SOURCE_SHA=$SOURCE_SHA_VALUE"
    echo "Stamping source sha: $SOURCE_SHA_VALUE"
fi
if [ -n "$SOURCE_TREE_VALUE" ]; then
    LDFLAGS="$LDFLAGS -X backend/api/metrics.SOURCE_TREE=$SOURCE_TREE_VALUE"
    echo "Stamping source tree: $SOURCE_TREE_VALUE"
fi

# Add build-time defaults if environment variables are set
if [ -n "$BUILD_DEFAULT_BOT" ]; then
    LDFLAGS="$LDFLAGS -X backend/cmd.buildTimeDefaultBot=$BUILD_DEFAULT_BOT"
    echo "Setting build-time default bot: $BUILD_DEFAULT_BOT"
fi

# Build with ldflags
if [ -n "$LDFLAGS" ]; then
    echo "Building with ldflags: $LDFLAGS"
    go build $TRIMPATH_FLAG -buildvcs=false -ldflags "$LDFLAGS" -o backend ./cmd/server/...
else
    echo "Building backend (no custom ldflags)"
    go build $TRIMPATH_FLAG -buildvcs=false -o backend ./cmd/server/...
fi

# Cross-context development documentation (best-effort; only when the base
# DEVELOPMENT.md is present in the checkout root, e.g. a local build).
if [ "${OPENCHAT_SKIP_CROSS_CONTEXT:-0}" != "1" ] && [ -f "$REPO_ROOT/development/README.md" ]; then
    echo "Initializing cross-context development documentation..."
    ./backend cross-context init --root "$REPO_ROOT" || echo "warning: cross-context initialization failed" >&2
fi

echo "Full build complete!"
if [ "$FRONTEND" = true ]; then
    echo "Frontend built and copied to backend/frontend/"
else
    echo "Frontend build skipped (--no-frontend flag)"
fi
echo "Version updated to: $NEW_VERSION"
echo "Backend binary built as: backend"
