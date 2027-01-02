#!/usr/bin/env bash
# Provision a complete open-chat-go workspace, private integrations included.
#
# A coding sandbox that only clones the public repository must still see the
# private integrations, because those are the *source of truth* for their
# features (e.g. hive retrieval lives in the private `hive_mind` integration,
# never in `backend/`). Without them an agent re-implements a private feature in
# the public tree, which is exactly the defect this script prevents.
#
# The script is idempotent and never touches tracked files: every checkout it
# materialises lives in a gitignored path (`development/ci`, `development/helm`,
# `clients/integrations/`, `.integrations/`, `backend/go.work`).
#
# Steps:
#   1. discover a Forgejo credential (hard error when none exists);
#   2. initialise the pinned submodules (build tooling, client libraries);
#   3. materialise/update `development/ci` from the private CI repository with a
#      shallow checkout;
#   4. build the pinned `openchat-integrations` CLI and materialize the
#      repositories of the requested profile (default `full-development`:
#      complete private CI tooling, Helm chart, mobile/desktop clients and LLM
#      coding context, plus the merged private manifest fragment and lockfile);
#   5. `sync --profile full-development --frozen` so EVERY integration is checked out at the
#      commit pinned in the public/private lockfiles;
#   6. `resolve --profile full-development` so `backend/go.work`, the integration imports and
#      the build tags match that profile (`go build ./...` then works);
#   7. print `present <name> <sha>` / `missing <name>` / `wrong-sha ...` for every
#      entry of the private lock and exit non-zero if anything is not pinned.
#
# Usage:
#   development/scripts/setup_workspace.sh [--profile <integration-profile>]
#                                          [--ci-ref <ref>]
#
# Environment:
#   OPEN_CHAT_FORGEJO_POST_TOKEN / FORGEJO_TOKEN  Forgejo token (preferred)
#   OPENCHAT_FORGEJO_TOKEN_FILE                   file holding the token
#   OPENCHAT_WORKSPACE_ROOT                       repository root to provision
#                                                 (defaults to this checkout)
#   OPENCHAT_WORKSPACE_PROFILE                    integration profile
#                                                 (default full-development)
#   $HOME/.config/openchat/git-token              token written by the coder
#                                                 sandbox credential setup
#   $HOME/.git-credentials                        git credential store fallback
#
# Exit codes: 0 provisioned and verified, 2 no credential, 1 provisioning or
# verification failed.
set -euo pipefail

# The repository root this script provisions. It defaults to the checkout that
# contains this file; OPENCHAT_WORKSPACE_ROOT lets a caller run the script from a
# stream (e.g. `bash <(git show origin/dev:development/scripts/setup_workspace.sh)`
# while the workspace still tracks a `main` that predates this file).
REPO_ROOT="${OPENCHAT_WORKSPACE_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"
REPO_ROOT="$(cd "$REPO_ROOT" && pwd)"
CI_REPO_URL="${OPENCHAT_CI_REPO_URL:-https://git.msgmate.io/msgmate-io/open-chat-go-ci}"
CI_REF="main"
PROFILE="${OPENCHAT_WORKSPACE_PROFILE:-full-development}"
NETWORK_TIMEOUT="${OPENCHAT_GIT_NETWORK_TIMEOUT_SECONDS:-120}"

log() { printf '[workspace-setup] %s\n' "$*" >&2; }
die() { printf '[workspace-setup] error: %s\n' "$1" >&2; exit "${2:-1}"; }

run_with_timeout() {
  local seconds="$1"
  shift
  if command -v timeout >/dev/null 2>&1; then
    timeout -k 10 "$seconds" "$@"
  else
    "$@"
  fi
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --profile) PROFILE="${2:?--profile needs a value}"; shift 2 ;;
    --ci-ref) CI_REF="${2:?--ci-ref needs a value}"; shift 2 ;;
    -h|--help) sed -n '2,45p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown argument: $1" 2 ;;
  esac
done

# Serialise setup runs for the same checkout. A sandbox setup command that is
# retried while the first run is still alive used to race itself over
# .git/config.lock, .git/shallow and the shared .venv, turning a slow first
# attempt into a fatal second one. The lock lives inside .git so it never shows
# up as an untracked file and is released automatically if the process dies.
if [ -d "$REPO_ROOT/.git" ]; then
  LOCK_FILE="$REPO_ROOT/.git/openchat-workspace-setup.lock"
else
  LOCK_FILE="$REPO_ROOT/.openchat-workspace-setup.lock"
fi
if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK_FILE"
  flock 9
fi

retry() {
  local attempts="$1" attempt=1
  shift
  while ! "$@"; do
    if [ "$attempt" -ge "$attempts" ]; then
      return 1
    fi
    log "retrying ($attempt/$attempts): $*"
    sleep 3
    attempt=$((attempt + 1))
  done
}

# --- 1. credential discovery -------------------------------------------------
# The private repositories live on git.msgmate.io. A missing credential must be
# a loud failure: a silently skipped private checkout is the bug this script
# exists to fix.
forgejo_token=""
for var in OPEN_CHAT_FORGEJO_POST_TOKEN FORGEJO_TOKEN; do
  value="${!var:-}"
  if [ -n "$value" ]; then
    forgejo_token="$value"
    break
  fi
done
if [ -z "$forgejo_token" ] && [ -n "${OPENCHAT_FORGEJO_TOKEN_FILE:-}" ] && [ -r "${OPENCHAT_FORGEJO_TOKEN_FILE}" ]; then
  forgejo_token="$(tr -d '[:space:]' < "${OPENCHAT_FORGEJO_TOKEN_FILE}")"
fi
if [ -z "$forgejo_token" ] && [ -r "${HOME:-/root}/.config/openchat/git-token" ]; then
  forgejo_token="$(tr -d '[:space:]' < "${HOME:-/root}/.config/openchat/git-token")"
fi
if [ -z "$forgejo_token" ] && [ -r "${HOME:-/root}/.git-credentials" ]; then
  forgejo_token="$(sed -nE 's#^https://[^:/@]+:([^@]+)@git\.msgmate\.io/?$#\1#p' "${HOME:-/root}/.git-credentials" | head -n1)"
fi
if [ -z "$forgejo_token" ]; then
  die "no Forgejo credential found: set OPEN_CHAT_FORGEJO_POST_TOKEN (or FORGEJO_TOKEN, OPENCHAT_FORGEJO_TOKEN_FILE, ~/.config/openchat/git-token, ~/.git-credentials) so the private integrations can be cloned" 2
fi
# The integration manager reads these env names itself; exporting the resolved
# token keeps one credential source for every git subprocess it spawns.
export OPEN_CHAT_FORGEJO_POST_TOKEN="$forgejo_token"

# Inject the authenticated rewrite through git's GIT_CONFIG_* environment so no
# ~/.gitconfig is written and no token is stored in a checkout. Entries append
# to any the caller already exported.
add_git_config() {
  local index="${GIT_CONFIG_COUNT:-0}"
  declare -gx "GIT_CONFIG_KEY_${index}=$1"
  declare -gx "GIT_CONFIG_VALUE_${index}=$2"
  export GIT_CONFIG_COUNT=$((index + 1))
}
add_git_config "url.https://oauth2:${forgejo_token}@git.msgmate.io/.insteadOf" "https://git.msgmate.io/"
# Do not let a stalled HTTP/2 response hold the whole workspace setup until
# its outer timeout: abort a transfer that makes no progress for 30s so the
# callers below can retry it. This is inherited by the Python integration
# manager's git subprocesses as well.
add_git_config "http.lowSpeedLimit" "1000"
add_git_config "http.lowSpeedTime" "30"

# --- 2. pinned submodules ----------------------------------------------------
# `development/build-tools` and the client libraries are submodules; a plain
# `git clone` of the public repository leaves them empty, and the build-tools
# fallback would then install from the network instead of the pinned checkout.
if [ -f "$REPO_ROOT/.gitmodules" ]; then
  log "initialising pinned submodules"
  retry 2 git -C "$REPO_ROOT" submodule update --init --recursive >/dev/null
fi

# --- 3. private CI checkout --------------------------------------------------
CI_DIR="$REPO_ROOT/development/ci"
if [ -d "$CI_DIR/.git" ]; then
  log "updating the private CI checkout ($CI_DIR @ $CI_REF)"
  retry 2 git -C "$CI_DIR" fetch --depth 1 origin "$CI_REF" >/dev/null
  git -C "$CI_DIR" checkout -q -f FETCH_HEAD
  # A previous `ci_fragment` (sparse) checkout only has openchat/; full-ci needs
  # the complete CI tooling tree.
  if [ "$(git -C "$CI_DIR" config --bool core.sparseCheckout 2>/dev/null || echo false)" = "true" ]; then
    git -C "$CI_DIR" sparse-checkout disable
  fi
else
  log "cloning the private CI checkout ($CI_REPO_URL @ $CI_REF)"
  mkdir -p "$(dirname "$CI_DIR")"
  clone_ci() {
    rm -rf "$CI_DIR"
    git clone --depth 1 --filter=blob:none --branch "$CI_REF" "$CI_REPO_URL" "$CI_DIR" >/dev/null
  }
  retry 2 clone_ci
fi
[ -f "$CI_DIR/openchat/integrations.private.lock.json" ] \
  || die "the private CI checkout has no openchat/integrations.private.lock.json (ref $CI_REF)"

# --- 4. profile setup --------------------------------------------------------
BUILD_TOOLS="$(bash "$REPO_ROOT/development/scripts/build_tools.sh")" \
  || die "could not install the openchat-integrations build tools"
BUILD_TOOLS_PY="$(dirname "$BUILD_TOOLS")/python"
[ -x "$BUILD_TOOLS_PY" ] || BUILD_TOOLS_PY="python3"

# Materialize the checkout repositories of the requested profile. The
# full-development profile pulls every development checkout (complete private
# CI tooling, Helm chart, mobile/desktop clients and LLM coding context). Every
# other profile uses the complete full-ci tree so a sparse `ci_fragment`
# profile can never narrow the full `development/ci` checkout this script just
# prepared.
SETUP_PROFILE="full-ci"
case "$PROFILE" in
  full-development) SETUP_PROFILE="full-development" ;;
esac
log "setup --profile $SETUP_PROFILE (extra repositories + private integration fragment)"
retry 2 run_with_timeout "$NETWORK_TIMEOUT" "$BUILD_TOOLS" --repo-root "$REPO_ROOT" setup --profile "$SETUP_PROFILE"

# Mirror the private manifest and lockfile into the stable gitignored location
# agents and the integration manager read. Full checkouts (full-ci /
# full-development) provide `development/ci/openchat` directly instead of the
# sparse `ci_fragment` alias, so `setup` does not mirror it for them.
if [ -d "$REPO_ROOT/development/ci/openchat" ]; then
  mkdir -p "$REPO_ROOT/.integrations/private"
  cp -f "$REPO_ROOT/development/ci/openchat/integrations.private.yaml" \
    "$REPO_ROOT/.integrations/private/integrations.private.yaml"
  cp -f "$REPO_ROOT/development/ci/openchat/integrations.private.lock.json" \
    "$REPO_ROOT/.integrations/private/integrations.private.lock.json"
fi
[ -f "$REPO_ROOT/.integrations/private/integrations.private.yaml" ] \
  || die "the private manifest fragment was not mirrored into .integrations/private"
[ -f "$REPO_ROOT/.integrations/private/integrations.private.lock.json" ] \
  || die "the private lockfile was not mirrored into .integrations/private"

# --- 5. integration checkouts at the pinned commits --------------------------
# --no-setup: the profile setup above already materialised the repositories; a
# second `setup` for this profile would re-apply the sparse fragment checkout
# over the full ci checkout.
case "$PROFILE" in
  full-development)
    for required_repo in \
      development/ci/scripts \
      development/helm \
      clients/gomobile \
      clients/desktop \
      clients/llm_coding_agents; do
      [ -d "$REPO_ROOT/$required_repo" ] \
        || die "profile $PROFILE repository $required_repo was not materialized"
    done
    ;;
esac

log "sync --profile $PROFILE --frozen (every integration at its locked commit)"
retry 3 run_with_timeout "$NETWORK_TIMEOUT" "$BUILD_TOOLS" --repo-root "$REPO_ROOT" sync --profile "$PROFILE" --frozen --no-setup

# --- 6. Go workspace ---------------------------------------------------------
log "resolve --profile $PROFILE (backend/go.work, imports, build tags)"
"$BUILD_TOOLS" --repo-root "$REPO_ROOT" resolve --profile "$PROFILE" --no-setup

# --- 6b. public / community integration module checkouts ---------------------
# Private profiles exclude the public community modules from the build (they
# share tool names with their private counterparts), but a coding agent still
# needs their source checkouts under clients/integrations to work on tickets in
# the sibling module repositories. Sync the public core-only profile from its
# frozen lock and then restore the requested profile's Go workspace.
log "sync --profile core-only --frozen (public/community integration modules)"
retry 3 run_with_timeout "$NETWORK_TIMEOUT" "$BUILD_TOOLS" --repo-root "$REPO_ROOT" sync --profile core-only --frozen --no-setup
"$BUILD_TOOLS" --repo-root "$REPO_ROOT" resolve --profile "$PROFILE" --no-setup
for required_module in community_coder_integration community_ssh_integration community_sandboxes_integration; do
  [ -f "$REPO_ROOT/clients/integrations/$required_module/go.mod" ] \
    || die "public/community integration module $required_module was not materialized"
done

# --- 6c. cross-context development documentation -----------------------------
# Generate/refresh AGENTS.md, CLAUDE.md and DEVELOPMENT.md from development/README.md
# and every materialized integration's DEVELOPMENT.md (ExtendDefaultConfig).
log "cross-context --profile $PROFILE (initialize development context files)"
"$BUILD_TOOLS" --repo-root "$REPO_ROOT" cross-context --profile "$PROFILE" --no-setup

# --- 7. verify the private lock ---------------------------------------------
"$BUILD_TOOLS_PY" - "$REPO_ROOT" "$PROFILE" <<'PY'
import json
import subprocess
import sys
from pathlib import Path

repo_root = Path(sys.argv[1]).resolve()
profile = sys.argv[2]
sys.path.insert(0, str(repo_root / "development" / "build-tools"))

from openchat_integrations.manifest import Manifest  # noqa: E402
from openchat_integrations.setup import existing_private_lock  # noqa: E402

manifest = Manifest.load(repo_root, apply_local_overlay=True)
lock_path = existing_private_lock(repo_root)
if lock_path is None:
    print("missing private lockfile (openchat/integrations.private.lock.json)")
    raise SystemExit(1)

lock = json.loads(lock_path.read_text(encoding="utf-8"))
lock_entries = lock.get("integrations") or {}
if not lock_entries:
    print(f"missing private lock entries in {lock_path}")
    raise SystemExit(1)

def head_sha(path: Path) -> str:
    try:
        out = subprocess.run(
            ["git", "-C", str(path), "rev-parse", "HEAD"],
            capture_output=True, text=True, check=True,
        )
    except (OSError, subprocess.CalledProcessError):
        return ""
    return out.stdout.strip()

problems = 0
present = 0
for name in sorted(lock_entries):
    entry = lock_entries[name] or {}
    expected = str(entry.get("commit") or "").strip()
    integ = manifest.integrations.get(name)
    if integ is None:
        print(f"missing {name} (not in the merged manifest for profile {profile})")
        problems += 1
        continue
    path = manifest.path_for(integ)
    if not (path / "go.mod").exists():
        print(f"missing {name}")
        problems += 1
        continue
    actual = head_sha(path)
    if not actual:
        print(f"missing {name} (no git checkout at {path.relative_to(repo_root)})")
        problems += 1
        continue
    if expected and actual != expected:
        print(f"wrong-sha {name} {actual} expected {expected}")
        problems += 1
        continue
    print(f"present {name} {actual}")
    present += 1

print(f"[workspace-setup] verified {present}/{len(lock_entries)} private integrations "
      f"at their pinned commits (lock {lock_path.relative_to(repo_root)})")
raise SystemExit(1 if problems else 0)
PY

log "workspace ready (profile $PROFILE)"
