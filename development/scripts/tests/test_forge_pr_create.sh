#!/usr/bin/env bash
# ci#1207: pin the contract of development/scripts/forge_pr_create.sh.
#
# The script is the only way a coding sandbox can open a pull request on the
# forge (no `tea` in the image, and `gh` would address the github.com mirror),
# so its contract is worth pinning: it must enforce the ci#813 gate line before
# sending anything, it must never put the token into the request URL, the
# payload or the output, and it must be idempotent so a dispatch can retry.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
SCRIPT="$ROOT/development/scripts/forge_pr_create.sh"

fails=0
fail() { printf 'FAIL: %s\n' "$*" >&2; fails=$((fails + 1)); }

[ -x "$SCRIPT" ] || [ -f "$SCRIPT" ] || {
  printf 'FAIL: %s is missing\n' "$SCRIPT" >&2
  exit 1
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

body_ok="$tmp/body.md"
cat >"$body_ok" <<'EOF'
## What this does

Marks the ticket.

Closes msgmate-io/open-chat-go-ci#1207
EOF

# 1. The ci#813 gate line is enforced before any request is made: a body that
#    only *mentions* the ticket (bullet, bold, backticks) is rejected.
body_unlinked="$tmp/body-bad.md"
printf -- '- **`Closes msgmate-io/open-chat-go-ci#1207`**\n' >"$body_unlinked"
out="$(FORGE_PR_DRY_RUN=1 bash "$SCRIPT" --repo msgmate-io/open-chat-go \
  --base dev --head work/x --title t --body-file "$body_unlinked" \
  --closes msgmate-io/open-chat-go-ci#1207 2>&1)"
case "$out" in
  *"standalone line 'Closes msgmate-io/open-chat-go-ci#1207'"*) : ;;
  *) fail "an unlinked body must be rejected by the ci#813 gate: $out" ;;
esac

# 2. --closes is not optional.
out="$(FORGE_PR_DRY_RUN=1 bash "$SCRIPT" --repo msgmate-io/open-chat-go \
  --base dev --head work/x --title t --body-file "$body_ok" 2>&1)"
case "$out" in
  *"--closes <owner/repo#n> is required"*) : ;;
  *) fail "--closes must be required: $out" ;;
esac

# 3. Dry run renders the forge request and redacts the credential.
out="$(OPEN_CHAT_FORGE_TOKEN=super-secret-value FORGE_PR_DRY_RUN=1 bash "$SCRIPT" \
  --repo msgmate-io/open-chat-go --base dev --head work/dev-loop \
  --title 'ci#1207: forge pull request' --body-file "$body_ok" \
  --closes msgmate-io/open-chat-go-ci#1207 2>&1)"
case "$out" in
  *"DRY_RUN POST https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls"*) : ;;
  *) fail "dry run must render the forge API url: $out" ;;
esac
case "$out" in
  *'"head":"work/dev-loop"'*'"base":"dev"'*) : ;;
  *) fail "dry run payload must carry head/base: $out" ;;
esac
case "$out" in
  *'\nCloses msgmate-io/open-chat-go-ci#1207'*) : ;;
  *) fail "the payload must carry the gate line as a real line break: $out" ;;
esac
case "$out" in
  *super-secret-value*) fail "the dry run leaked the token" ;;
esac

# 4. Without a token the script refuses instead of sending an anonymous write.
out="$(env -u OPEN_CHAT_FORGE_TOKEN -u OPEN_CHAT_GITHUB_POST_TOKEN \
  bash "$SCRIPT" --repo msgmate-io/open-chat-go --base dev --head work/x \
  --title t --body-file "$body_ok" \
  --closes msgmate-io/open-chat-go-ci#1207 2>&1)"
case "$out" in
  *"OPEN_CHAT_FORGE_TOKEN is not set"*) : ;;
  *) fail "a missing token must be reported, not guessed: $out" ;;
esac

# 5. Idempotency + no token leakage on the wire: a fake curl records argv and
#    answers the lookup with an existing pull request, so no POST is made.
fake_bin="$tmp/bin"
mkdir -p "$fake_bin"
cat >"$fake_bin/curl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$CURL_LOG"
case "$*" in
  *--data-binary*) printf '%s\n%s\n' '{"number":12,"html_url":"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/12"}' 201 ;;
  *) printf '%s\n%s\n' '[{"number":9,"head":{"ref":"work/dev-loop"},"html_url":"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/9"},{"number":10,"head":{"ref":"work/other"},"html_url":"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/10"}]' 200 ;;
esac
EOF
chmod +x "$fake_bin/curl"
export CURL_LOG="$tmp/curl.log"
out="$(PATH="$fake_bin:$PATH" OPEN_CHAT_FORGE_TOKEN=super-secret-value \
  bash "$SCRIPT" --repo msgmate-io/open-chat-go --base dev --head work/dev-loop \
  --title t --body-file "$body_ok" \
  --closes msgmate-io/open-chat-go-ci#1207 2>&1)"
case "$out" in
  *"FORGE_PR_URL https://git.msgmate.io/msgmate-io/open-chat-go/pulls/9"*) : ;;
  *) fail "an already open pull request must be reported: $out" ;;
esac
case "$out" in
  *super-secret-value*) fail "the token leaked into the output" ;;
esac
if grep -q -- '--data-binary' "$CURL_LOG"; then
  fail "an existing pull request must be reused instead of creating a second one"
fi
# The token is only acceptable in the Authorization header.
if grep -v 'Authorization: token ' "$CURL_LOG" | grep -q 'super-secret-value'; then
  fail "the token must only ever travel in the Authorization header"
fi
if grep -q 'super-secret-value' "$tmp/curl.log" && \
   ! grep 'Authorization: token super-secret-value' "$tmp/curl.log" >/dev/null; then
  fail "the Authorization header is the only place the token may appear"
fi

# 6. A head that matches nothing creates the pull request and prints its URL.
out="$(PATH="$fake_bin:$PATH" OPEN_CHAT_FORGE_TOKEN=x \
  bash "$SCRIPT" --repo msgmate-io/open-chat-go --base dev --head work/new \
  --title t --body-file "$body_ok" \
  --closes msgmate-io/open-chat-go-ci#1207 2>&1)"
case "$out" in
  *"FORGE_PR_URL https://git.msgmate.io/msgmate-io/open-chat-go/pulls/12"*) : ;;
  *) fail "a created pull request must print its url: $out" ;;
esac
case "$out" in
  *pulls/9*|*pulls/10*) fail "an unrelated open pull request must not be adopted: $out" ;;
esac

if [ "$fails" -ne 0 ]; then
  printf 'FAIL: forge_pr_create contract (%s failure(s))\n' "$fails" >&2
  exit 1
fi
printf 'ok: forge_pr_create contract (ci#1207)\n'