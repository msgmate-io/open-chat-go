#!/usr/bin/env bash
# ci#1671: keep every published sandbox image on git.msgmate.io.
#
# `Build Sandbox Images` (.forgejo/workflows/build-sandbox-images.yaml) is the
# only producer of the per-variant coding sandbox images
# (git.msgmate.io/<repo>:sandbox-<variant>-latest). Historically the workflow was
# still labelled GHCR and the install docs pulled the server image from
# ghcr.io/msgmate-io/open-chat-go, so operators kept fetching sandboxes from
# GitHub even though the push already targeted the Forgejo package registry.
#
# This gate fails when:
#   1. a tracked file still points a *project* image at a GitHub-hosted registry
#      (ghcr.io / docker.pkg.github.com),
#   2. the publish workflow no longer resolves its image URL to git.msgmate.io,
#   3. the publish workflow lost its Forgejo package registry login step, or
#   4. the publish workflow stopped pushing the movable
#      `sandbox-<variant>-latest` tag operators pull from.
#
# Usage: development/scripts/check_sandbox_image_registry.sh [--root DIR]
set -euo pipefail

ROOT="."
while [ "$#" -gt 0 ]; do
  case "$1" in
    --root)
      [ "$#" -ge 2 ] || { echo "check_sandbox_image_registry: --root needs a directory" >&2; exit 2; }
      ROOT="$2"
      shift 2
      ;;
    *)
      echo "check_sandbox_image_registry: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[ -d "$ROOT" ] || { echo "check_sandbox_image_registry: no such directory: $ROOT" >&2; exit 2; }

WORKFLOW=".forgejo/workflows/build-sandbox-images.yaml"
REGISTRY_HOST="git.msgmate.io"

# The guard and its self-test necessarily spell out the forbidden references
# (they are the fixtures/patterns), so they are excluded from the scan.
SELF_PATHS=(
  "development/scripts/check_sandbox_image_registry.sh"
  "development/scripts/tests/test_sandbox_image_registry.sh"
)

failures=0
fail() {
  echo "::error::check_sandbox_image_registry: $*" >&2
  failures=$((failures + 1))
}

# Only project-scoped references are rejected so unrelated upstream base images
# that legitimately live on ghcr.io stay usable.
GITHUB_IMAGE_RE='(ghcr\.io|docker\.pkg\.github\.com)/(msgmate-io|open-chat)'

# 1. No project image may be resolved from a GitHub-hosted registry.
github_refs=""
if git -C "$ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  # Tracked-file scan: insulated from build output, node_modules and submodules.
  excludes=()
  for path in "${SELF_PATHS[@]}"; do
    excludes+=(":(exclude)${path}")
  done
  github_refs="$(git -C "$ROOT" grep -nE "$GITHUB_IMAGE_RE" -- . "${excludes[@]}" 2>/dev/null || true)"
else
  # Fallback for fixture roots (self-test, ad-hoc reproductions).
  github_refs="$(cd "$ROOT" && grep -rnE "$GITHUB_IMAGE_RE" . 2>/dev/null || true)"
fi
if [ -n "$github_refs" ]; then
  fail "project images are still resolved from GitHub; publish and consume them on ${REGISTRY_HOST} instead"
  printf '%s\n' "$github_refs" >&2
fi

# 2./3./4. The publish workflow must target, authenticate against and tag into
# the Forgejo package registry. The URL, the credentials and the movable tag are
# pinned individually because a workflow can keep one and silently lose another.
if [ ! -f "$ROOT/$WORKFLOW" ]; then
  fail "missing publish workflow ${WORKFLOW}"
else
  workflow="$ROOT/$WORKFLOW"
  if ! grep -qF "image_url=${REGISTRY_HOST}/" "$workflow"; then
    fail "${WORKFLOW} does not resolve image_url to ${REGISTRY_HOST}/<repo>:sandbox-<variant>-..."
  fi
  if ! grep -qF "latest_url=${REGISTRY_HOST}/" "$workflow"; then
    fail "${WORKFLOW} does not resolve latest_url to ${REGISTRY_HOST}/<repo>:sandbox-<variant>-latest"
  fi
  if ! grep -qiF 'Login to Forgejo package registry' "$workflow"; then
    fail "${WORKFLOW} lost its Forgejo package registry login step"
  fi
  if ! grep -qE ':sandbox-[A-Za-z0-9_${}-]+-latest' "$workflow"; then
    fail "${WORKFLOW} no longer publishes the movable sandbox-<variant>-latest tag"
  fi
  # ci#1803: the public community coding image lives in the community_sandboxes
  # integration and must be built from that checkout (not the private
  # msgmate_sandboxes integration) and
  # published under its own community-coding-sandbox tag on git.msgmate.io.
  if ! grep -qF "community_sandboxes_integration/sandboxes/coding" "$workflow"; then
    fail "${WORKFLOW} no longer builds the community coding sandbox from clients/integrations/community_sandboxes_integration/sandboxes/coding"
  fi
  if ! grep -qF "community-coding-sandbox" "$workflow"; then
    fail "${WORKFLOW} no longer publishes the community-coding-sandbox image"
  fi
  if ! grep -qF "OCI_COMMUNITY_SANDBOXES_IMAGE" "$workflow" && ! grep -qF "community_sandboxes" "$workflow"; then
    fail "${WORKFLOW} lost the community sandboxes image wiring reference"
  fi
  # ci#1914: the published image must warm its Go module cache from the
  # revision being built, so the buildx invocation has to pass GO_REF.
  if ! grep -qE -- '--build-arg[[:space:]]+"?GO_REF=' "$workflow"; then
    fail "${WORKFLOW} no longer passes the GO_REF build-arg to docker buildx build (ci#1914)"
  fi
fi

if [ "$failures" -ne 0 ]; then
  echo "check_sandbox_image_registry: ${failures} problem(s) found" >&2
  exit 1
fi

echo "check_sandbox_image_registry: OK - sandbox images are published and consumed on ${REGISTRY_HOST}"
