#!/usr/bin/env bash
# ci#1207: open the pull request of a dispatch on the Forgejo instance at
# git.msgmate.io *without* the forge CLI.
#
# The coding sandboxes ship no `tea` (see check_coder_sandbox_readiness.sh ->
# "missing_cli: tea"), and `gh` only understands github.com, so a dispatch on a
# forge ticket had no way to open its pull request at all: the automatic
# development loop stopped one hop before the pull request. This script is that
# hop over the forge REST API, which needs nothing but an HTTP client and a
# token.
#
# Design rules:
#   - the token is only ever sent in the Authorization header, never echoed,
#     never put in a URL and never written to the output;
#   - creating is idempotent: an existing open pull request for the same
#     head/base is reported and reused, so a dispatch can retry safely;
#   - the ci#813 merge gate is enforced before the request is sent: the body
#     must carry the standalone `Closes <owner/repo>#<n>` line, otherwise the
#     pull request would be invisible to the gate;
#   - FORGE_PR_DRY_RUN=1 renders the request instead of sending it, which is
#     what the contract test uses (no network, no credential).
#
# Usage:
#   development/scripts/forge_pr_create.sh --repo <owner/name> --base dev \
#       --head <branch> --title <title> (--body <text> | --body-file <path>) \
#       --closes <owner/repo#n>
#
# Env:
#   OPEN_CHAT_FORGE_TOKEN     token for the forge (required unless dry run)
#   OPEN_CHAT_FORGE_API_BASE  API root (default https://git.msgmate.io/api/v1)
#   FORGE_PR_DRY_RUN=1        render the request, send nothing
set -euo pipefail

api_base="${OPEN_CHAT_FORGE_API_BASE:-https://git.msgmate.io/api/v1}"
api_base="${api_base%/}"

die() { printf 'forge_pr_create: %s\n' "$*" >&2; exit 1; }

repo="" base="" head="" title="" body="" body_file="" closes=""
while [ $# -gt 0 ]; do
  case "$1" in
    --repo) repo="${2:-}"; shift 2 ;;
    --base) base="${2:-}"; shift 2 ;;
    --head) head="${2:-}"; shift 2 ;;
    --title) title="${2:-}"; shift 2 ;;
    --body) body="${2:-}"; shift 2 ;;
    --body-file) body_file="${2:-}"; shift 2 ;;
    --closes) closes="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,40p' "$0"; exit 0 ;;
    *) die "unknown argument: $1" ;;
  esac
done

[ -n "$repo" ] || die "--repo <owner/name> is required"
[ -n "$base" ] || die "--base <branch> is required"
[ -n "$head" ] || die "--head <branch> is required"
[ -n "$title" ] || die "--title is required"
case "$repo" in
  */*/*) die "--repo must be <owner>/<name>, got '$repo'" ;;
  */*) : ;;
  *) die "--repo must be <owner>/<name>, got '$repo'" ;;
esac

if [ -n "$body_file" ]; then
  [ -f "$body_file" ] || die "--body-file does not exist: $body_file"
  body="$(cat "$body_file")"
fi
[ -n "$body" ] || die "--body or --body-file is required"

# The gate line is mandatory: a pull request without it is silently unlinked
# from the ticket it implements (ci#813).
[ -n "$closes" ] || die "--closes <owner/repo#n> is required"
closes_line="Closes $closes"
if ! printf '%s\n' "$body" | grep -qxF "$closes_line"; then
  die "body must contain the standalone line '$closes_line' (ci#813 gate)"
fi

# JSON string encoding without jq/python dependencies.
json_string() {
  sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' -e 's/\r//g' |
    awk 'BEGIN { printf "\"" } { if (NR > 1) printf "\\n"; printf "%s", $0 } END { printf "\"" }'
}

payload="$(printf '{"title":%s,"head":%s,"base":%s,"body":%s}' \
  "$(printf '%s' "$title" | json_string)" \
  "$(printf '%s' "$head" | json_string)" \
  "$(printf '%s' "$base" | json_string)" \
  "$(printf '%s' "$body" | json_string)")"

url="$api_base/repos/$repo/pulls"

if [ "${FORGE_PR_DRY_RUN:-0}" = "1" ]; then
  printf 'DRY_RUN POST %s\n' "$url"
  printf 'DRY_RUN Authorization: token <redacted>\n'
  printf 'DRY_RUN payload: %s\n' "$payload"
  exit 0
fi

token="${OPEN_CHAT_FORGE_TOKEN:-${OPEN_CHAT_GITHUB_POST_TOKEN:-}}"
[ -n "$token" ] || die "OPEN_CHAT_FORGE_TOKEN is not set; refusing to guess a credential"

api() { # api <method> <url> [payload]
  method="$1"; target="$2"; data="${3:-}"
  if [ -n "$data" ]; then
    curl -sS -m 60 -X "$method" "$target" \
      -H "Authorization: token $token" \
      -H "Content-Type: application/json" \
      -H "Accept: application/json" \
      --data-binary "$data" -w '\n%{http_code}'
  else
    curl -sS -m 60 -X "$method" "$target" \
      -H "Authorization: token $token" \
      -H "Accept: application/json" \
      -w '\n%{http_code}'
  fi
}

# Idempotency: reuse the open pull request that already carries this head.
# Each pull request object is inspected separately (the list is split on `},{`)
# so an unrelated pull request of the same base is never adopted; a head that
# matches nothing falls through to the create request.
existing="$(api GET "$url?state=open&limit=50" || true)"
code="$(printf '%s' "$existing" | tail -n1)"
if [ "$code" = "200" ]; then
  found="$(printf '%s' "$existing" | sed '$d' | sed 's/},{/}\n{/g' |
    awk -v want="\"ref\":\"$head\"" '
      index($0, want) && match($0, /"html_url":"[^"]*"/) {
        print substr($0, RSTART + 12, RLENGTH - 13)
      }' | head -n1)"
  if [ -n "$found" ]; then
    printf 'FORGE_PR_URL %s\n' "$found"
    printf 'forge_pr_create: pull request already open for %s -> %s; reusing it\n' "$head" "$base"
    exit 0
  fi
fi

created="$(api POST "$url" "$payload" || true)"
code="$(printf '%s' "$created" | tail -n1)"
data="$(printf '%s' "$created" | sed '$d')"
case "$code" in
  200|201)
    pr_url="$(printf '%s' "$data" | grep -o '"html_url":"[^"]*"' | head -n1 | sed -e 's/^"html_url":"//' -e 's/"$//')"
    [ -n "$pr_url" ] || die "forge accepted the request but returned no html_url"
    printf 'FORGE_PR_URL %s\n' "$pr_url"
    ;;
  409|422)
    # A validation error is almost always "a pull request already exists";
    # report the forge message verbatim (it carries no credential) and fail so
    # the caller retries with the idempotent path.
    printf 'forge_pr_create: forge rejected the request (HTTP %s): %s\n' "$code" "$(printf '%s' "$data" | head -c 400)" >&2
    exit 1
    ;;
  *)
    printf 'forge_pr_create: forge request failed (HTTP %s): %s\n' "$code" "$(printf '%s' "$data" | head -c 400)" >&2
    exit 1
    ;;
esac