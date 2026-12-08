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
# When invoked by git as a credential helper (`git-credentials.sh get`), it
# performs the protocol exchange on stdin.
set -euo pipefail

configure() {
  local forgejo="${1:-}" github="${2:-}" helper
  helper="${RUNNER_TEMP:-/tmp}/git-credentials-helper"
  cat > "$helper" <<'HELPER'
#!/usr/bin/env bash
set -euo pipefail
host=""
while IFS= read -r line; do
  case "$line" in
    host=*) host="${line#host=}" ;;
  esac
done
[ "${1:-}" = "get" ] || exit 0
case "$host" in
  git.msgmate.io)
    [ -n "${FORGEJO_TOKEN:-}" ] && printf 'username=oauth2\npassword=%s\n' "$FORGEJO_TOKEN"
    ;;
  github.com)
    [ -n "${GITHUB_TOKEN:-}" ] && printf 'username=x-access-token\npassword=%s\n' "$GITHUB_TOKEN"
    ;;
esac
HELPER
  chmod 700 "$helper"
  git config --global --unset-all credential.helper 2>/dev/null || true
  git config --global credential.helper "$helper"
  # Apply to the rest of the current step and to every later step.
  if [ -n "$forgejo" ]; then
    export FORGEJO_TOKEN="$forgejo"
    printf 'FORGEJO_TOKEN=%s\n' "$forgejo" >>"${GITHUB_ENV:?GITHUB_ENV is not set}"
  fi
  if [ -n "$github" ]; then
    export GITHUB_TOKEN="$github"
    printf 'GITHUB_TOKEN=%s\n' "$github" >>"${GITHUB_ENV:?GITHUB_ENV is not set}"
  fi
}

if [ "${1:-}" = "configure" ]; then
  shift || true
  configure "$@"
  # `return` when sourced; fall through to the successful exit when executed.
  return 0 2>/dev/null || exit 0
fi

# Credential-helper mode. `configure` has already run in the caller's shell;
# git persists the request on stdin.
host=""
while IFS= read -r line; do
  case "$line" in
    host=*) host="${line#host=}" ;;
  esac
done
[ "${1:-}" = "get" ] || exit 0
case "$host" in
  git.msgmate.io)
    [ -n "${FORGEJO_TOKEN:-}" ] && printf 'username=oauth2\npassword=%s\n' "$FORGEJO_TOKEN"
    ;;
  github.com)
    [ -n "${GITHUB_TOKEN:-}" ] && printf 'username=x-access-token\npassword=%s\n' "$GITHUB_TOKEN"
    ;;
esac
exit 0
