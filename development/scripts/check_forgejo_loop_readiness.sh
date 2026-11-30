#!/usr/bin/env bash
# ci#1207: report whether the automatic development loop can reach the
# self-hosted Forgejo that hosts the open-chat-go-ci tickets.
#
# The ci.msgmate.io configuration drives the loop from git.msgmate.io: the
# tickets live in msgmate-io/open-chat-go-ci there, the coding agents push
# branches to the same forge and the "Closes ..." merge gate resolves the leaf
# issue on it. When the forge is unreachable (wrong base URL, missing egress
# allowlist entry, DNS gap in a pooled sandbox) the loop does not fail loudly -
# it just stops making progress, which is exactly the failure mode this probe
# turns into a single machine-readable verdict.
#
# The probe is deliberately unauthenticated: it only reads the public version
# endpoint, so it never needs (and never prints) a token. Anything that does need
# credentials is the caller's job, not this script's.
#
# Usage: development/scripts/check_forgejo_loop_readiness.sh [--base-url URL]
# Env:   FORGEJO_BASE_URL   default https://git.msgmate.io
#        FORGEJO_CI_REPO    default msgmate-io/open-chat-go-ci
#        FORGEJO_CI_TICKET  default 1207
# Exit code 0 when reachable, 1 when not, 2 on usage errors.
set -uo pipefail

base_url="${FORGEJO_BASE_URL:-https://git.msgmate.io}"
ci_repo="${FORGEJO_CI_REPO:-msgmate-io/open-chat-go-ci}"
ci_ticket="${FORGEJO_CI_TICKET:-1207}"

while [ $# -gt 0 ]; do
  case "$1" in
    --base-url)
      [ $# -ge 2 ] || { echo "--base-url needs a value" >&2; exit 2; }
      base_url="$2"
      shift 2
      ;;
    --base-url=*)
      base_url="${1#--base-url=}"
      shift
      ;;
    -h|--help)
      sed -n '2,20p' "$0"
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

base_url="${base_url%/}"
note() { printf '%s\n' "$*"; }

note "== forgejo development-loop readiness (ci#1207) =="

if ! command -v curl >/dev/null 2>&1; then
  note "missing_cli: curl"
  note "MISS curl is required to probe $base_url; install it before trusting a loop verdict."
  exit 1
fi

version_url="$base_url/api/v1/version"
# -sS: quiet but still report transport errors; --max-time keeps a black-holed
# route from stalling the whole agent turn.
code="$(curl -sS --max-time 15 -o /dev/null -w '%{http_code}' "$version_url" 2>/dev/null)"
curl_rc=$?

if [ "$curl_rc" -ne 0 ]; then
  note "MISS $version_url is unreachable (curl exit $curl_rc)."
  note "     The loop cannot read, comment on or close its tickets until the forge is reachable;"
  note "     check the sandbox egress allowlist (git.msgmate.io) and FORGEJO_BASE_URL."
  exit 1
fi

case "$code" in
  200) : ;;
  000)
    note "MISS $version_url did not answer (empty status)."
    note "     The forge host resolves but the TLS/TCP handshake failed; check egress and the certificate."
    exit 1
    ;;
  401|403)
    note "MISS $version_url answered $code: the forge is up but rejects the request."
    note "     A private forge needs a token for the API; the loop must supply it out of band."
    exit 1
    ;;
  *)
    note "MISS $version_url answered $code (expected 200)."
    note "     A non-200 version endpoint means the base URL does not point at a Forgejo instance."
    exit 1
    ;;
esac

note "ok   $base_url is reachable and serves the Forgejo REST API"

# The human-facing ticket URL is what agents and notifications quote; it is the
# /api/v1-free form of the API URL, which is the same rule
# backend/githublinks.HumanURL applies to relayed links.
ticket_api_url="$base_url/api/v1/repos/$ci_repo/issues/$ci_ticket"
ticket_url="$base_url/$ci_repo/issues/$ci_ticket"
note "ok   ci tracker: $ci_repo (ticket #$ci_ticket)"
note "ok   ticket url: $ticket_url"
note "     api url:    $ticket_api_url"

repo_code="$(curl -sS --max-time 15 -o /dev/null -w '%{http_code}' "$base_url/api/v1/repos/$ci_repo" 2>/dev/null)"
case "$repo_code" in
  200)
    note "ok   $ci_repo is readable unauthenticated"
    ;;
  404)
    note "WARN $ci_repo answered 404: it is either private or renamed."
    note "     The loop can still work, but every agent must carry a token for this forge."
    ;;
  *)
    note "WARN $ci_repo answered $repo_code; ticket access could not be confirmed."
    ;;
esac

note "READY the automatic development loop can reach its ticket tracker"
exit 0
