#!/usr/bin/env bash
# Verify that the release assets pinned in nix/package.nix are published on
# git.msgmate.io (the canonical release host) and that their SHA-256 SRI hashes
# match the pin. No `gh` and no GitHub access are involved.
#
# Usage: ./nix/verify-pin.sh [--strict]
#   exit 0: pin verified, or the pinned release is not published yet / not yet
#           hashed (reported through the `published` / `buildable` outputs)
#   exit 1: hash mismatch or an unexpected HTTP status
#   --strict (or REQUIRE_PINNED_RELEASE=1): an unpublished / unhashed pin is a
#           hard failure instead of a warning
#
# When $GITHUB_OUTPUT is set (Forgejo Actions compatible), `published=<bool>`
# and `buildable=<bool>` are appended so the workflow can skip `nix build` while
# the core release job (ci#1620) has not produced assets yet.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PKG="${PKG_FILE:-${HERE}/package.nix}"
DEFAULT_BASE="https://git.msgmate.io/open-chat/open-chat-go/releases/download"

STRICT=0
if [[ "${1:-}" == "--strict" || "${REQUIRE_PINNED_RELEASE:-0}" == "1" ]]; then STRICT=1; fi

for tool in curl sed base64; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: required tool '$tool' not found" >&2; exit 1; }
done

# Print the SRI SHA-256 of a file. Uses openssl when available and falls back
# to python3 so the check also runs on hosts without openssl.
sri_hash() {
  local file="$1"
  if command -v openssl >/dev/null 2>&1; then
    echo "sha256-$(openssl dgst -sha256 -binary "$file" | base64 -w0)"
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$file" <<'PY'
import base64, hashlib, sys
with open(sys.argv[1], "rb") as fh:
    print("sha256-" + base64.b64encode(hashlib.sha256(fh.read()).digest()).decode())
PY
  else
    echo "error: need either 'openssl' or 'python3' to compute hashes" >&2
    exit 1
  fi
}

pin() { sed -nE "s/^[[:space:]]*$1 \? \"([^\"]*)\",$/\1/p" "$PKG" | head -1; }
VERSION="$(pin version)"
TAG="$(pin releaseTag)"
BASE="$(pin releaseBaseUrl)"
BASE="${BASE:-$DEFAULT_BASE}"

if [[ -z "$VERSION" || -z "$TAG" ]]; then
  echo "error: cannot read version/releaseTag from ${PKG}" >&2
  exit 1
fi

AUTH=()
[[ -n "${FORGEJO_TOKEN:-}" ]] && AUTH=(-H "Authorization: token ${FORGEJO_TOKEN}")

declare -A PLATFORM=(
  [x86_64-linux]=linux-amd64
  [aarch64-linux]=linux-arm64
  [x86_64-darwin]=darwin-amd64
  [aarch64-darwin]=darwin-arm64
)

echo "pinned release: ${TAG} (asset version ${VERSION}) from ${BASE}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

published=true
buildable=true
failed=0

for system in "${!PLATFORM[@]}"; do
  asset="open-chat-${VERSION}-${PLATFORM[$system]}"
  url="${BASE}/${TAG}/${asset}"
  pinned="$(sed -nE "s/^[[:space:]]*${system} = \"([^\"]*)\",$/\1/p" "$PKG" | head -1)"

  code="$(curl -sSL --retry 2 -o "${tmp}/${asset}" -w '%{http_code}' "${AUTH[@]}" "$url" 2>/dev/null || true)"

  if [[ "$code" == "404" ]]; then
    echo "  ${system}: NOT PUBLISHED (${url})"
    published=false
    buildable=false
    continue
  fi
  if [[ "$code" != "200" ]]; then
    echo "  ${system}: unexpected HTTP ${code} for ${url}"
    failed=1
    continue
  fi

  actual="$(sri_hash "${tmp}/${asset}")"
  if [[ "$pinned" != sha256-* ]]; then
    echo "  ${system}: UNPINNED (placeholder ${pinned:-<missing>}); run ./nix/update.sh"
    buildable=false
  elif [[ "$pinned" != "$actual" ]]; then
    echo "  ${system}: HASH MISMATCH pinned=${pinned} actual=${actual}"
    failed=1
  else
    echo "  ${system}: ok (${actual})"
  fi
done

if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  {
    echo "published=${published}"
    echo "buildable=${buildable}"
  } >> "$GITHUB_OUTPUT"
fi

if [[ "$failed" == "1" ]]; then
  echo "error: the pinned hashes do not match the published git.msgmate.io assets; run ./nix/update.sh" >&2
  exit 1
fi

if [[ "$buildable" != "true" ]]; then
  if [[ "$published" == "true" ]]; then
    echo "warning: ${TAG} assets are published but the pin still holds placeholder hashes; run ./nix/update.sh" >&2
  else
    echo "warning: ${TAG} has no published assets on git.msgmate.io yet (core release job tracked in ci#1620); skipping the asset hash check" >&2
  fi
  if [[ "$STRICT" == "1" ]]; then
    exit 1
  fi
fi

exit 0
