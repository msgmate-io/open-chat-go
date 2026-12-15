#!/usr/bin/env bash
# Verify that the release pin in nix/package.nix is self-consistent and that
# the pinned assets actually exist on git.msgmate.io (Forgejo) with the
# recorded SHA-256 SRI hashes.
#
# Usage: ./nix/verify-pin.sh [system ...]
#
# Exit codes:
#   0  pin is verifiable (assets resolve and every recorded hash matches), or
#      the pinned release is not published yet while the hashes are still
#      `lib.fakeHash` placeholders (upstream publication pending, see ci#1620)
#   1  asset exists but its hash differs from the recorded one, the pinned
#      release tag is missing while real hashes are recorded, or the pin
#      itself cannot be parsed
#
# No GitHub CLI and no GitHub access is required: only the Forgejo release
# API/download endpoints on git.msgmate.io are used. A token is optional for
# public repositories; export FORGEJO_TOKEN to verify private assets.
set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PKG_FILE="${PKG_FILE:-${script_dir}/package.nix}"

HOST="${FORGEJO_HOST:-git.msgmate.io}"
REPO="${OPENCHAT_REPO:-open-chat/open-chat-go}"
TOKEN="${FORGEJO_TOKEN:-}"

die() {
  echo "verify-pin: $*" >&2
  exit 1
}

warn() {
  echo "verify-pin: warning: $*" >&2
}

[[ -f "$PKG_FILE" ]] || die "package file not found: $PKG_FILE"

# --- read the pin out of nix/package.nix -------------------------------------
pin_attr() {
  local name="$1" value
  value="$(sed -n "s/^[[:space:]]*${name}[[:space:]]*?[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p" "$PKG_FILE" | head -n 1)"
  printf '%s' "$value"
}

VERSION="$(pin_attr version)"
[[ -n "$VERSION" ]] || die "could not read 'version' from ${PKG_FILE} (expected 'version ? \"x.y.z\"')"
# The obsolete placeholder pin must never come back (ci#1622).
[[ "$VERSION" != "0.0.611" ]] || die "refusing placeholder pin 0.0.611 in ${PKG_FILE}"

TAG="$(pin_attr releaseTag)"
if [[ -z "$TAG" ]]; then
  TAG="open-chat-${VERSION}"
elif [[ "$TAG" == *'${version}'* ]]; then
  TAG="${TAG//\$\{version\}/$VERSION}"
fi

# Recorded SRI hash for one system, empty when the entry is missing.
recorded_hash() {
  local system="$1" value
  value="$(sed -n "s/^[[:space:]]*${system}[[:space:]]*=[[:space:]]*\"\\(sha256-[^\"]*\\)\".*/\\1/p" "$PKG_FILE" | head -n 1)"
  printf '%s' "$value"
}

hash_is_placeholder() {
  local system="$1"
  [[ -z "$(recorded_hash "$system")" ]]
}

asset_name() {
  local system="$1"
  case "$system" in
  x86_64-linux) printf 'open-chat-%s-linux-amd64' "$VERSION" ;;
  aarch64-linux) printf 'open-chat-%s-linux-arm64' "$VERSION" ;;
  x86_64-darwin) printf 'open-chat-%s-darwin-amd64' "$VERSION" ;;
  aarch64-darwin) printf 'open-chat-%s-darwin-arm64' "$VERSION" ;;
  *) die "unsupported system: $system" ;;
  esac
}

asset_url() {
  printf 'https://%s/%s/releases/download/%s/%s' "$HOST" "$REPO" "$TAG" "$(asset_name "$1")"
}

# --- helpers -----------------------------------------------------------------
sri_of_file() {
  local file="$1"
  python3 - "$file" <<'PY'
import base64, hashlib, sys

digest = hashlib.sha256()
with open(sys.argv[1], "rb") as handle:
    for chunk in iter(lambda: handle.read(1024 * 1024), b""):
        digest.update(chunk)
print("sha256-" + base64.b64encode(digest.digest()).decode())
PY
}

auth_args=()
if [[ -n "$TOKEN" ]]; then
  auth_args=(-H "Authorization: token ${TOKEN}")
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# Does the release itself exist? 404 means "not published yet" (ci#1620).
release_http="$(curl -sS -o "$work/release.json" -w '%{http_code}' \
  "${auth_args[@]}" "https://${HOST}/api/v1/repos/${REPO}/releases/tags/${TAG}")"

case "$release_http" in
200) ;;
401 | 403)
  die "authentication failed for ${HOST}/${REPO} (HTTP ${release_http}); export FORGEJO_TOKEN with read access to releases."
  ;;
404)
  echo "verify-pin: release ${REPO}:${TAG} is not published on ${HOST} yet."
  placeholders=0
  for system in x86_64-linux aarch64-linux x86_64-darwin aarch64-darwin; do
    hash_is_placeholder "$system" && placeholders=$((placeholders + 1))
  done
  if [[ "$placeholders" -eq 4 ]]; then
    warn "all hashes are still lib.fakeHash placeholders - upstream publication is pending (ci#1620); skipping asset verification."
    exit 0
  fi
  die "release ${TAG} is missing on ${HOST} but ${PKG_FILE} records real hashes; re-run ./nix/update.sh once the release is published."
  ;;
*)
  die "unexpected HTTP ${release_http} while resolving release ${TAG} on ${HOST}"
  ;;
esac

systems=("$@")
if [[ "${#systems[@]}" -eq 0 ]]; then
  systems=(x86_64-linux aarch64-linux x86_64-darwin aarch64-darwin)
fi

failed=0
for system in "${systems[@]}"; do
  asset="$(asset_name "$system")"
  url="$(asset_url "$system")"
  http="$(curl -sS -L -o "$work/${asset}" -w '%{http_code}' "${auth_args[@]}" "$url")"
  if [[ "$http" != "200" ]]; then
    echo "verify-pin: FAIL ${system}: ${url} -> HTTP ${http}" >&2
    failed=1
    continue
  fi

  actual="$(sri_of_file "$work/${asset}")"
  expected="$(recorded_hash "$system")"
  if hash_is_placeholder "$system"; then
    echo "verify-pin: FAIL ${system}: ${asset} exists on ${HOST} but ${PKG_FILE} still holds lib.fakeHash; run ./nix/update.sh to record ${actual}" >&2
    failed=1
    continue
  fi
  if [[ "$actual" != "$expected" ]]; then
    echo "verify-pin: FAIL ${system}: hash mismatch for ${asset}" >&2
    echo "  recorded: ${expected}" >&2
    echo "  actual:   ${actual}" >&2
    failed=1
    continue
  fi
  echo "verify-pin: OK${system:+ ${system}}: ${url} (${actual})"
done

if [[ "$failed" -ne 0 ]]; then
  die "pinned release assets do not match ${PKG_FILE}"
fi

echo "verify-pin: pin ${VERSION} (tag ${TAG}) verified against ${HOST}/${REPO}"
