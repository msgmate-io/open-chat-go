#!/usr/bin/env bash
# ci#1671: prove the sandbox-image registry guard both passes on the checkout
# and trips on every regression it is meant to catch.
#
# The guard (development/scripts/check_sandbox_image_registry.sh) has to fail
# when a project image is resolved from GitHub again, when the publish workflow
# stops targeting git.msgmate.io, and when its Forgejo registry login step
# disappears - otherwise the "re-publish under git.msgmate.io" fix rots silently.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
guard="$repo_root/development/scripts/check_sandbox_image_registry.sh"
workflow_rel=".forgejo/workflows/build-sandbox-images.yaml"

failures=0
pass() { printf 'ok - %s\n' "$1"; }
failed() { printf 'not ok - %s\n' "$1"; failures=$((failures + 1)); }

if [ ! -f "$guard" ]; then
  echo "not ok - guard script missing: $guard" >&2
  exit 1
fi

# 1. The real checkout must satisfy the guard.
if out="$(bash "$guard" --root "$repo_root" 2>&1)"; then
  pass "guard passes on the current checkout"
else
  failed "guard fails on the current checkout"
  printf '%s\n' "$out" | sed 's/^/    /'
fi

# Build a throwaway fixture checkout that copies only what the guard reads.
make_fixture() {
  local dir
  dir="$(mktemp -d)"
  mkdir -p "$dir/$(dirname "$workflow_rel")"
  cp "$repo_root/$workflow_rel" "$dir/$workflow_rel"
  printf '%s\n' "$dir"
}

# 2. A GitHub-hosted project image reference must trip the guard.
fixture="$(make_fixture)"
cat >"$fixture/install.mdx" <<'EOF'
  docker run ghcr.io/msgmate-io/open-chat-go:latest
EOF
if bash "$guard" --root "$fixture" >/dev/null 2>&1; then
  failed "guard accepts a ghcr.io/msgmate-io project image"
else
  pass "guard rejects a ghcr.io/msgmate-io project image"
fi
rm -rf "$fixture"

# 3. Dropping the Forgejo registry image URL must trip the guard.
fixture="$(make_fixture)"
sed -i 's#image_url=git\.msgmate\.io/#image_url=example.invalid/#' "$fixture/$workflow_rel"
if bash "$guard" --root "$fixture" >/dev/null 2>&1; then
  failed "guard accepts a workflow that publishes outside git.msgmate.io"
else
  pass "guard rejects a workflow that publishes outside git.msgmate.io"
fi
rm -rf "$fixture"

# 4. Dropping the Forgejo registry login must trip the guard.
fixture="$(make_fixture)"
sed -i 's#Login to Forgejo package registry (git\.msgmate\.io)#Login to the registry#' \
  "$fixture/$workflow_rel"
if bash "$guard" --root "$fixture" >/dev/null 2>&1; then
  failed "guard accepts a workflow without the Forgejo registry login"
else
  pass "guard rejects a workflow without the Forgejo registry login"
fi
rm -rf "$fixture"

# 5. Dropping the movable <variant>-latest tag must trip the guard.
fixture="$(make_fixture)"
sed -i -E 's#sandbox-[A-Za-z0-9_${}.-]*#sha-pinned-tag#g' "$fixture/$workflow_rel"
if bash "$guard" --root "$fixture" >/dev/null 2>&1; then
  failed "guard accepts a workflow without the movable sandbox-<variant>-latest tag"
else
  pass "guard rejects a workflow without the movable sandbox-<variant>-latest tag"
fi
rm -rf "$fixture"

# 6. Dropping the community coding sandbox build must trip the guard (ci#1803).
fixture="$(make_fixture)"
sed -i 's#community_sandboxes_integration/sandboxes/coding#missing/community-dir#g' "$fixture/$workflow_rel"
if bash "$guard" --root "$fixture" >/dev/null 2>&1; then
  failed "guard accepts a workflow without the community coding sandbox source"
else
  pass "guard rejects a workflow without the community coding sandbox source"
fi
rm -rf "$fixture"

# 7. Dropping the GO_REF build-arg must trip the guard (ci#1914).
fixture="$(make_fixture)"
sed -i -E 's#--build-arg "?GO_REF=[^"[:space:]]*"?##g' "$fixture/$workflow_rel"
if bash "$guard" --root "$fixture" >/dev/null 2>&1; then
  failed "guard accepts a workflow that warms the Go cache without a GO_REF build-arg"
else
  pass "guard rejects a workflow without the GO_REF build-arg"
fi
rm -rf "$fixture"

if [ "$failures" -ne 0 ]; then
  echo "FAILED: ${failures} assertion(s)" >&2
  exit 1
fi

echo "PASS: sandbox image registry guard (ci#1671)"
