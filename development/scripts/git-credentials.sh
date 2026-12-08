#!/usr/bin/env bash
# Git HTTPS credentials for Forgejo and GitHub clones.
#
# Sourced by CI steps (so the exports apply to the rest of that shell):
#
#   source development/scripts/git-credentials.sh configure "$FORGEJO_TOKEN" "$GITHUB_TOKEN"
#
# It installs a git credential helper that answers `https://git.msgmate.io`
# with the Forgejo token and `https://github.com` with the GitHub token. This
# replaces the fragile `url.<...>.insteadOf` rewrites: tokens are never written
# into URLs or git config, and a missing token simply answers nothing instead
# of poisoning another host's credential.
#
# The tokens are stored in 0600 files under RUNNER_TEMP (and exported to the
# current step's environment) because a later step's git invocation must work
# even where GITHUB_ENV propagation is unreliable.
#
# When invoked by git as a credential helper (`git-credentials.sh get`), it
# performs the protocol exchange on stdin.
set -euo pipefail

configure() {
  local forgejo="${1:-}" github="${2:-}" helper
  helper="${RUNNER_TEMP:-/tmp}/git-credentials-helper"
  local forgejo_file="${RUNNER_TEMP:-/tmp}/git-credentials-forgejo"
  local github_file="${RUNNER_TEMP:-/tmp}/git-credentials-github"
  umask 077
  printf '%s' "$forgejo" >"$forgejo_file"
  printf '%s' "$github" >"$github_file"
  chmod 600 "$forgejo_file" "$github_file"
  cat > "$helper" <<HELPER
#!/usr/bin/env bash
set -euo pipefail
FORGEJO_TOKEN_FILE='${forgejo_file}'
GITHUB_TOKEN_FILE='${github_file}'
read_token() {
  local env_name="\$1" file="\$2" value=""
  value="\${!env_name:-}"
  if [ -z "\$value" ] && [ -r "\$file" ]; then value="\$(cat "\$file" 2>/dev/null || true)"; fi
  printf '%s' "\$value"
}
host=""
while IFS= read -r line; do
  case "\$line" in
    host=*) host="\${line#host=}" ;;
  esac
done
[ "\${1:-}" = "get" ] || exit 0
case "\$host" in
  git.msgmate.io)
    token="\$(read_token FORGEJO_TOKEN "\$FORGEJO_TOKEN_FILE")"
    [ -n "\$token" ] && printf 'username=oauth2\npassword=%s\n' "\$token"
    ;;
  github.com)
    token="\$(read_token GITHUB_TOKEN "\$GITHUB_TOKEN_FILE")"
    [ -n "\$token" ] && printf 'username=x-access-token\npassword=%s\n' "\$token"
    ;;
esac
exit 0
HELPER
  chmod 700 "$helper"
  git config --global --unset-all credential.helper 2>/dev/null || true
  git config --global credential.helper "$helper"
  # Apply to the rest of the current step and (best effort) to later steps.
  if [ -n "$forgejo" ]; then
    export FORGEJO_TOKEN="$forgejo"
    printf 'FORGEJO_TOKEN=%s\n' "$forgejo" >>"${GITHUB_ENV:-/dev/null}"
  fi
  if [ -n "$github" ]; then
    export GITHUB_TOKEN="$github"
    printf 'GITHUB_TOKEN=%s\n' "$github" >>"${GITHUB_ENV:-/dev/null}"
  fi
}

if [ "${1:-}" = "configure" ]; then
  shift || true
  configure "$@"
  # `return` when sourced; fall through to the successful exit when executed.
  return 0 2>/dev/null || exit 0
fi

# Credential-helper mode: `configure` has already installed this file, but the
# tokens live in the 0600 files so a later step's environment is not required.
host=""
while IFS= read -r line; do
  case "$line" in
    host=*) host="${line#host=}" ;;
  esac
done
[ "${1:-}" = "get" ] || exit 0
case "$host" in
  git.msgmate.io)
    token="$(cat "${FORGEJO_TOKEN_FILE:-/nonexistent}" 2>/dev/null || true)"
    [ -n "${FORGEJO_TOKEN:-}" ] && token="$FORGEJO_TOKEN"
    [ -n "$token" ] && printf 'username=oauth2\npassword=%s\n' "$token"
    ;;
  github.com)
    token="$(cat "${GITHUB_TOKEN_FILE:-/nonexistent}" 2>/dev/null || true)"
    [ -n "${GITHUB_TOKEN:-}" ] && token="$GITHUB_TOKEN"
    [ -n "$token" ] && printf 'username=x-access-token\npassword=%s\n' "$token"
    ;;
esac
exit 0
