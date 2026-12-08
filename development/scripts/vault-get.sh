#!/usr/bin/env bash
# Read one CI secret from Vaultwarden through SecretSpec.
#
# Tokens and API keys live in the Vaultwarden collection `CI` as items titled
# secretspec/<spec>/<profile>/<KEY>; this helper resolves one of them so
# workflows never carry the value as a repository secret.
#
# Prerequisites: BW_SESSION exported by the `vault-session` composite action
# (or a local `eval "$(scripts/bw-unlock.sh)"`), and `secretspec` on PATH.
#
# Usage:
#   development/scripts/vault-get.sh [--profile <profile>] [--spec <file>] KEY
#
# Environment fallbacks:
#   VAULT_SPEC           SecretSpec manifest (default: secretspecs/ci.toml)
#   VAULT_PROFILE        profile name (default: open-chat-go)
#   VAULT_REASON         audit reason recorded by SecretSpec
#
# The value is printed on stdout and masked in Forgejo/GitHub logs.
set -euo pipefail

spec="${VAULT_SPEC:-secretspecs/ci.toml}"
profile="${VAULT_PROFILE:-open-chat-go}"
reason="${VAULT_REASON:-resolve a CI credential}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --profile) profile="${2:?--profile needs a value}"; shift 2 ;;
    --spec) spec="${2:?--spec needs a value}"; shift 2 ;;
    --reason) reason="${2:?--reason needs a value}"; shift 2 ;;
    -h|--help) sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    --) shift; break ;;
    -*) echo "vault-get: unknown option $1" >&2; exit 2 ;;
    *) break ;;
  esac
done

key="${1:-}"
[ -n "$key" ] || { echo "vault-get: missing KEY" >&2; exit 2; }
: "${BW_SESSION:?vault-get: BW_SESSION is not set (run the vault-session action first)}"
command -v secretspec >/dev/null 2>&1 || {
  echo "vault-get: secretspec is not installed (run the vault-session action)" >&2
  exit 2
}
[ -f "$spec" ] || { echo "vault-get: no SecretSpec manifest at $spec" >&2; exit 2; }

value="$(
  SECRETSPEC_FILE="$spec" \
  SECRETSPEC_PROFILE="$profile" \
  SECRETSPEC_REASON="$reason" \
    secretspec get "$key"
)"
if [ -z "$value" ]; then
  echo "vault-get: '$key' is empty in $spec profile '$profile'" >&2
  exit 1
fi
# Mask before printing so a `run: |` that echoes it cannot leak the value.
printf '::add-mask::%s\n' "$value" >&2
printf '%s' "$value"
