#!/usr/bin/env bash
# Update nix/package.nix to a core release published on git.msgmate.io (Forgejo).
#
# No GitHub CLI and no GitHub access are required: releases, assets and asset
# hashes are resolved through the git.msgmate.io API.
#
# Usage:
#   ./nix/update.sh                   # newest published non-draft core release
#   ./nix/update.sh <tag>             # an explicit tag, e.g. open-chat-0.0.829
#   ./nix/update.sh <tag> <version>   # explicit asset version override
#
# Environment:
#   FORGEJO_TOKEN   token used for the git.msgmate.io API and asset downloads.
#                   Required for private repositories; the script exits with a
#                   clear error when access is rejected and no token is set.
#   FORGEJO_HOST    defaults to git.msgmate.io
#   OPENCHAT_REPO   defaults to open-chat/open-chat-go
#   PKG_FILE        defaults to nix/package.nix next to this script
set -euo pipefail

HOST="${FORGEJO_HOST:-git.msgmate.io}"
REPO="${OPENCHAT_REPO:-open-chat/open-chat-go}"
API="https://${HOST}/api/v1/repos/${REPO}"
PKG_FILE="${PKG_FILE:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/package.nix}"
TOKEN="${FORGEJO_TOKEN:-${GITEA_TOKEN:-}}"

die() {
  echo "error: $*" >&2
  exit 1
}

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v python3 >/dev/null 2>&1 || die "python3 is required"
[[ -f "$PKG_FILE" ]] || die "package file not found: $PKG_FILE"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# api_fetch <url> <dest>: download a Forgejo API/asset response, failing with a
# clear message when the request is unauthenticated or the resource is missing.
api_fetch() {
  local url="$1" dest="$2" http
  local args=(-sS -o "$dest" -w '%{http_code}')
  if [[ -n "$TOKEN" ]]; then
    args+=(-H "Authorization: token ${TOKEN}")
  fi
  http="$(curl "${args[@]}" "$url" || true)"
  case "$http" in
    200) return 0 ;;
    401 | 403)
      if [[ -z "$TOKEN" ]]; then
        die "authentication required for ${url} (HTTP ${http}).
git.msgmate.io releases are not readable without a token. Re-run with:
  export FORGEJO_TOKEN=<token>
  ./nix/update.sh"
      fi
      die "authentication failed for ${url} (HTTP ${http}); check FORGEJO_TOKEN."
      ;;
    404)
      if [[ -z "$TOKEN" ]]; then
        die "not found: ${url} (HTTP 404).
The repository may be private: export FORGEJO_TOKEN=<token> and re-run."
      fi
      die "not found: ${url} (HTTP 404); check OPENCHAT_REPO=${REPO} and the tag name."
      ;;
    *)
      die "unexpected HTTP ${http} from ${url}"
      ;;
  esac
}

TAG="${1:-}"
if [[ -n "$TAG" ]]; then
  api_fetch "${API}/releases/tags/${TAG}" "$work/release.json"
else
  api_fetch "${API}/releases?limit=50" "$work/releases.json"
fi

# Select the newest published (non-draft, non-prerelease) core release.
# Staging/pr-alpha tags are ignored on purpose: the flake pins released builds.
PICKED_TAG="$(
  python3 - "$work" <<'PY'
import json
import os
import re
import sys

work = sys.argv[1]
single = os.path.join(work, "release.json")
if os.path.exists(single):
    releases = [json.load(open(single))]
else:
    releases = json.load(open(os.path.join(work, "releases.json")))

core = re.compile(r"^open-chat-(\d+\.\d+\.\d+)$")
candidates = []
for rel in releases:
    if rel.get("draft") or rel.get("prerelease"):
        continue
    match = core.match(rel.get("tag_name") or "")
    if not match:
        continue
    candidates.append((tuple(int(p) for p in match.group(1).split(".")), rel))

if not candidates:
    sys.stderr.write(
        "error: no published non-draft core release found on the API.\n"
        "Core release binaries are tracked in msgmate-io/open-chat-go-ci#1620;\n"
        "publish a release (or pass an explicit tag) and re-run.\n"
    )
    sys.exit(3)

candidates.sort(key=lambda item: item[0])
chosen = candidates[-1][1]
json.dump(chosen, open(os.path.join(work, "chosen.json"), "w"))
print(chosen["tag_name"])
PY
)"

VERSION="${2:-${PICKED_TAG#open-chat-}}"
if [[ -z "$PICKED_TAG" || -z "$VERSION" ]]; then
  die "could not determine the release tag/asset version; pass them as arguments"
fi

declare -A PLATFORMS=(
  [x86_64-linux]="linux-amd64"
  [aarch64-linux]="linux-arm64"
  [x86_64-darwin]="darwin-amd64"
  [aarch64-darwin]="darwin-arm64"
)
SYSTEMS=(x86_64-linux aarch64-linux x86_64-darwin aarch64-darwin)

# The release must actually carry every asset the flake references.
python3 - "$work/chosen.json" "$PICKED_TAG" "$VERSION" "${PLATFORMS[@]}" <<'PY'
import json
import sys

chosen, tag, version = sys.argv[1], sys.argv[2], sys.argv[3]
platforms = sys.argv[4:]
names = {asset["name"] for asset in json.load(open(chosen)).get("assets", [])}
missing = [
    "open-chat-%s-%s" % (version, platform)
    for platform in platforms
    if "open-chat-%s-%s" % (version, platform) not in names
]
if missing:
    sys.stderr.write(
        "error: release %s does not publish: %s\n"
        "available assets: %s\n" % (tag, ", ".join(missing), ", ".join(sorted(names)) or "(none)")
    )
    sys.exit(4)
PY

echo "updating ${PKG_FILE} to ${PICKED_TAG} (asset version ${VERSION})"

declare -A HASHES=()
for system in "${SYSTEMS[@]}"; do
  asset="open-chat-${VERSION}-${PLATFORMS[${system}]}"
  url="https://${HOST}/${REPO}/releases/download/${PICKED_TAG}/${asset}"
  api_fetch "$url" "$work/${asset}"
  # SRI (sha256-<base64>) of the downloaded asset; no nix binary needed.
  HASHES[${system}]="$(
    python3 - "$work/${asset}" <<'PY'
import base64
import hashlib
import sys

digest = hashlib.sha256()
with open(sys.argv[1], "rb") as handle:
    for chunk in iter(lambda: handle.read(1024 * 1024), b""):
        digest.update(chunk)
print("sha256-" + base64.b64encode(digest.digest()).decode())
PY
  )"
  echo "  ${system} -> ${asset} (${HASHES[${system}]})"
done

python3 - "$PKG_FILE" "$VERSION" "${HASHES[x86_64-linux]}" "${HASHES[aarch64-linux]}" \
  "${HASHES[x86_64-darwin]}" "${HASHES[aarch64-darwin]}" <<'PY'
import re
import sys

path, version = sys.argv[1], sys.argv[2]
new_hashes = dict(
    zip(
        ("x86_64-linux", "aarch64-linux", "x86_64-darwin", "aarch64-darwin"),
        sys.argv[3:7],
    )
)

text = open(path).read()
updated, count = re.subn(
    r'(\bversion \? ")[^"]*(")',
    lambda m: m.group(1) + version + m.group(2),
    text,
)
if count != 1:
    sys.stderr.write("error: could not update the version pin in %s\n" % path)
    sys.exit(5)
text = updated

for system, value in new_hashes.items():
    # Accept both a recorded SRI string and a `lib.fakeHash` placeholder, so the
    # first run after a release is published can fill in the real hashes.
    updated, count = re.subn(
        r'(\b%s\s*=\s*)(?:"[^"]*"|lib\.fakeHash)' % re.escape(system),
        lambda m, v=value: m.group(1) + '"' + v + '"',
        text,
    )
    if count != 1:
        sys.stderr.write("error: could not update the %s hash in %s\n" % (system, path))
        sys.exit(5)
    text = updated

open(path, "w").write(text)
PY

echo "done. verify with: nix build .#open-chat && nix flake check"
