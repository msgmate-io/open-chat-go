#!/usr/bin/env bash
# Update nix/package.nix to a new open-chat release published on git.msgmate.io.
#
# The canonical source of truth for open-chat core releases is
# https://git.msgmate.io/open-chat/open-chat-go (the GitHub repository is a
# read-only mirror and carries no release assets), so this script talks to the
# Forgejo API only. `gh` / GitHub access are not needed.
#
# Usage:
#   ./nix/update.sh                          # newest published release
#   ./nix/update.sh <release-tag> [asset-version]
#
# The release tag and the version embedded in the binary asset names can
# differ (the build bumps the version before packaging), so the script accepts
# an explicit asset version as the second argument:
#   ./nix/update.sh open-chat-staging-0.0.846 0.0.847
#
# Authentication:
#   export FORGEJO_TOKEN=...        # or MSGMATE_TOKEN, or OPEN_CHAT_TOKEN
# The token is only needed for private repositories / rate limited setups. If
# the API rejects an anonymous request the script aborts with an explicit
# "unauthenticated" error instead of falling back to a stale pin.
#
# Overrides:
#   FORGEJO_HOST=https://git.msgmate.io   (API root, default https://git.msgmate.io)
#   OPEN_CHAT_REPO=open-chat/open-chat-go (default)
#   RELEASE_BASE_URL=...                  (asset download base, default
#                                          https://git.msgmate.io/open-chat/open-chat-go/releases/download)
set -euo pipefail

API_HOST="${FORGEJO_HOST:-https://git.msgmate.io}"
API_HOST="${API_HOST%/}"
REPO="${OPEN_CHAT_REPO:-open-chat/open-chat-go}"
RELEASE_BASE_URL="${RELEASE_BASE_URL:-${API_HOST}/${REPO}/releases/download}"
PKG_FILE="${PKG_FILE:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/package.nix}"

TOKEN="${FORGEJO_TOKEN:-${MSGMATE_TOKEN:-${OPEN_CHAT_TOKEN:-}}}"

SYSTEMS=(x86_64-linux aarch64-linux x86_64-darwin aarch64-darwin)

die() { echo "error: $*" >&2; exit 1; }
info() { echo ":: $*"; }

for tool in curl python3; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool '$tool' not found in PATH"
done

# sha256_sri <file> -> prints the SRI SHA-256 (`sha256-<base64>`) of the file.
# Uses `nix hash to-sri` when nix is available (identical output) and otherwise
# computes it with python3, so no openssl/nix installation is required.
sha256_sri() {
  local file="$1"
  if command -v nix >/dev/null 2>&1; then
    nix hash to-sri --type sha256 "$file"
  else
    python3 - "$file" <<'PY'
import base64, hashlib, sys
with open(sys.argv[1], "rb") as fh:
    print("sha256-" + base64.b64encode(hashlib.sha256(fh.read()).digest()).decode())
PY
  fi
}

# forgejo_get <api-path> -> prints the JSON body, dies on failure.
forgejo_get() {
  local path="$1" body code
  local -a auth=()
  [[ -n "$TOKEN" ]] && auth=(-H "Authorization: token ${TOKEN}")

  body="$(curl -sS -L -w '\n%{http_code}' "${auth[@]}" \
    -H 'Accept: application/json' "${API_HOST}/api/v1${path}")" || die "request to ${API_HOST}/api/v1${path} failed"
  code="${body##*$'\n'}"
  body="${body%$'\n'*}"

  case "$code" in
    200|201) printf '%s' "$body" ;;
    401|403)
      die "unauthenticated: ${API_HOST}/api/v1${path} returned HTTP ${code}. Set FORGEJO_TOKEN (a git.msgmate.io token with repository read access) and retry." ;;
    404)
      die "not found: ${API_HOST}/api/v1${path} returned HTTP 404. Check OPEN_CHAT_REPO (currently '${REPO}'); no Forgejo releases/asset is published for it yet." ;;
    *)
      die "unexpected HTTP ${code} from ${API_HOST}/api/v1${path}" ;;
  esac
}

# ---------------------------------------------------------------------------
# 1. Resolve the release tag.
# ---------------------------------------------------------------------------
TAG="${1:-}"
VERSION="${2:-}"

if [[ -z "$TAG" ]]; then
  info "querying ${API_HOST} for the newest published ${REPO} release"
  releases="$(forgejo_get "/repos/${REPO}/releases?limit=50")"
  TAG="$(python3 - "$releases" <<'PY'
import json, sys
try:
    releases = json.loads(sys.argv[1])
except json.JSONDecodeError:
    print("error: could not parse the Forgejo releases response", file=sys.stderr)
    raise SystemExit(2)
if not isinstance(releases, list):
    print("error: unexpected Forgejo releases payload", file=sys.stderr)
    raise SystemExit(2)
usable = [r for r in releases if not r.get("draft") and not r.get("prerelease")]
if not usable:
    print("error: no published (non-draft, non-prerelease) release found; "
          "core release assets are tracked in ci#1620", file=sys.stderr)
    raise SystemExit(3)
print(usable[0]["tag_name"])
PY
)" || die "no published release available on ${API_HOST}/${REPO} (see ci#1620)"
  info "using latest published release tag: ${TAG}"
fi

# ---------------------------------------------------------------------------
# 2. Resolve the asset version.
# ---------------------------------------------------------------------------
if [[ -z "$VERSION" ]]; then
  release_json="$(forgejo_get "/repos/${REPO}/releases/tags/${TAG}")"
  VERSION="$(python3 - "$release_json" "$TAG" <<'PY'
import json, re, sys
raw, tag = sys.argv[1], sys.argv[2]
data = json.loads(raw)
assets = [a.get("name", "") for a in data.get("assets", [])]
pattern = re.compile(r"^open-chat-(\d+\.\d+\.\d+)-linux-amd64$")
for name in assets:
    match = pattern.match(name)
    if match:
        print(match.group(1))
        raise SystemExit(0)
# Fall back to the tag suffix: open-chat-staging-0.0.846 -> 0.0.846
suffix = re.search(r"(\d+\.\d+\.\d+)$", tag)
if suffix:
    print(suffix.group(1))
    raise SystemExit(0)
print(f"error: cannot derive the asset version for release {tag}; "
      f"pass it as the second argument", file=sys.stderr)
raise SystemExit(2)
PY
)" || die "could not resolve the asset version for ${TAG}"
  info "resolved asset version: ${VERSION}"
fi

# ---------------------------------------------------------------------------
# 3. Download the release assets and compute their SRI hashes.
# ---------------------------------------------------------------------------
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

declare -A HASHES=()

asset_os() { case "$1" in *-linux) echo linux ;; *-darwin) echo darwin ;; esac; }
asset_arch() {
  case "$1" in x86_64-*) echo amd64 ;; aarch64-*) echo arm64 ;; esac
}

for system in "${SYSTEMS[@]}"; do
  asset="open-chat-${VERSION}-$(asset_os "$system")-$(asset_arch "$system")"
  url="${RELEASE_BASE_URL}/${TAG}/${asset}"
  info "fetching ${url}"
  curl -fsSL --retry 2 -o "${tmp}/${asset}" \
    ${TOKEN:+-H "Authorization: token ${TOKEN}"} "$url" \
    || die "could not download ${url} (is the release published? see ci#1620)"
  HASHES[$system]="$(sha256_sri "${tmp}/${asset}")"
  echo "   ${system}: ${HASHES[$system]}"
done

# ---------------------------------------------------------------------------
# 4. Rewrite the pin in package.nix.
# ---------------------------------------------------------------------------
python3 - "$PKG_FILE" "$VERSION" "$TAG" "$RELEASE_BASE_URL" \
  "${HASHES[x86_64-linux]}" "${HASHES[aarch64-linux]}" \
  "${HASHES[x86_64-darwin]}" "${HASHES[aarch64-darwin]}" <<'PY'
import re, sys

pkg_file, version, tag, base_url, *hashes = sys.argv[1:]
keys = ["x86_64-linux", "aarch64-linux", "x86_64-darwin", "aarch64-darwin"]
text = open(pkg_file, encoding="utf-8").read()

text, n1 = re.subn(r'^(\s*)version \? "[^"]*",$', lambda m: f'{m.group(1)}version ? "{version}",', text, count=1, flags=re.M)
text, n2 = re.subn(r'^(\s*)releaseTag \? "[^"]*",$', lambda m: f'{m.group(1)}releaseTag ? "{tag}",', text, count=1, flags=re.M)
text, n3 = re.subn(r'^(\s*)releaseBaseUrl \? "[^"]*",$', lambda m: f'{m.group(1)}releaseBaseUrl ? "{base_url}",', text, count=1, flags=re.M)

if not (n1 and n2):
    sys.exit(f"error: could not locate the version/releaseTag defaults in {pkg_file}")
if not n3:
    sys.exit(f"error: could not locate the releaseBaseUrl default in {pkg_file}")

for key, digest in zip(keys, hashes):
    pattern = re.compile(rf'^(\s*){re.escape(key)} = "sha256-[^"]*",$', re.M)
    text, count = pattern.subn(lambda m: f'{m.group(1)}{key} = "{digest}",', text, count=1)
    if not count:
        sys.exit(f"error: could not locate the {key} hash in {pkg_file}")

open(pkg_file, "w", encoding="utf-8").write(text)
print(f"updated {pkg_file}: version={version} releaseTag={tag}")
PY

info "done. Review the diff and run: nix build .#open-chat && nix flake check"
