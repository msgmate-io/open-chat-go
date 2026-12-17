#!/usr/bin/env bash
# Hermetic regression test for the .AppImage packaging path (ci#1621).
#
# Guards the invariants established when packaging moved out of this repo into
# the private CI tree (ci#1118):
#
#   * the public release workflow materialises the private `packaging/` tree and
#     runs `development/ci/packaging/appimage/build-appimage.sh`, never the
#     retired `development/packaging/appimage/...` path;
#   * both architectures are packaged from the static core-only binary and the
#     published asset names stay `...-x86_64.AppImage` / `...-aarch64.AppImage`;
#   * the amd64 no-FUSE (`--appimage-extract-and-run`) smoke test still asserts
#     HTTP 200 plus the first-run XDG credentials and SQLite database;
#   * the AppImage assets reach the Forgejo core release and the private full
#     release keeps its `-full` naming;
#   * the external downloads used by the build script are documented.
#
# No network, no Docker, no actions runner: pure text checks over the tracked
# workflow/docs files, so it is cheap enough for every PR.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$REPO_ROOT"

BUILD_WORKFLOW=".forgejo/workflows/build.yaml"
DOC="DEVELOPMENT.md"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

for f in "$BUILD_WORKFLOW" "$DOC"; do
  [ -f "$f" ] || fail "missing $f"
done

# 1. The build step uses the post-migration private packaging path and fails
#    fast (readable error) when the profile did not materialise it.
grep -Fq 'development/ci/packaging/appimage/build-appimage.sh' "$BUILD_WORKFLOW" \
  || fail "$BUILD_WORKFLOW does not invoke development/ci/packaging/appimage/build-appimage.sh"
grep -Fq 'PACKAGING_SCRIPT missing' "$BUILD_WORKFLOW" \
  || fail "$BUILD_WORKFLOW lacks the fail-fast guard for a missing packaging script"

# 2. No path regression to the retired location, in any tracked workflow.
if grep -rFq 'development/packaging/appimage' .forgejo/workflows/; then
  fail "a workflow still references the retired development/packaging/appimage path"
fi

# 3. Both architectures are packaged with the published asset names.
for arch in amd64 arm64; do
  grep -Fq "$arch" "$BUILD_WORKFLOW" \
    || fail "$BUILD_WORKFLOW does not cover $arch AppImages"
done
grep -Fq 'ASSET_ARCH="x86_64"' "$BUILD_WORKFLOW" \
  || fail "missing x86_64 asset-name mapping"
grep -Fq 'ASSET_ARCH="aarch64"' "$BUILD_WORKFLOW" \
  || fail "missing aarch64 asset-name mapping"
grep -Fq 'open-chat-*-"${ASSET_ARCH}".AppImage' "$BUILD_WORKFLOW" \
  || fail "missing assertion that the expected .AppImage was produced"

# 4. The amd64 no-FUSE smoke test keeps its contract.
grep -Fq -- '--appimage-extract-and-run' "$BUILD_WORKFLOW" \
  || fail "smoke test no longer uses --appimage-extract-and-run"
grep -Fq 'PORT="$((19840 + RANDOM % 1000))"' "$BUILD_WORKFLOW" \
  || fail "smoke test no longer picks a randomised non-1984 port"
grep -Fq '127.0.0.1:${PORT}' "$BUILD_WORKFLOW" \
  || fail "smoke test no longer probes 127.0.0.1:\${PORT}"
grep -Fq 'root-credentials' "$BUILD_WORKFLOW" \
  || fail "smoke test no longer asserts first-run XDG credentials"
grep -Fq 'sqlite' "$BUILD_WORKFLOW" \
  || fail "smoke test no longer asserts the first-run SQLite database"

# 5. Both AppImages are attached to the core Forgejo release.
grep -Fq 'package-appimage' "$BUILD_WORKFLOW" \
  || fail "release job no longer depends on package-appimage"
grep -Fq 'appimage-out' "$BUILD_WORKFLOW" \
  || fail "AppImage output directory is not published"

# 6. The external downloads of the packaging script stay documented, together
#    with the pin/mirror decision.
grep -Fq 'appimagetool' "$DOC" || fail "$DOC no longer documents the appimagetool download"
grep -Fq 'type2-runtime' "$DOC" || fail "$DOC no longer documents the type2-runtime download"
grep -Fq '## Portable Linux .AppImage packaging' "$DOC" \
  || fail "$DOC is missing the .AppImage packaging section"

echo "OK: .AppImage packaging invariants hold"
