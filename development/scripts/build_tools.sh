#!/usr/bin/env bash
# Ensure the Open-Chat build-tools CLI (`openchat-integrations`) is available
# and print the command to invoke. The pinned `development/build-tools`
# submodule checkout is installed into `.venv` on first use; when the submodule
# is absent the tool is installed from upstream instead.
#
# Override the venv location with OPENCHAT_BUILD_TOOLS_VENV. When
# `openchat-integrations` is already on PATH (e.g. inside a build image that
# installed it), it is used as-is.
#
# ci#1620: this bootstrap used to assume that `python3 -m venv` works and that
# the upstream fallback is world-readable. On the Forgejo runner both
# assumptions can be false (no `python3-venv` / `ensurepip`, private
# build-tools repo), and the script then died with a bare exit code 1 right
# after its banner, failing the whole build before anything was compiled. It now
# picks an interpreter that really can create a venv, wires the Forgejo
# credential helper for the git-based fallback and reports actionable errors.
set -euo pipefail

log() { printf '[build-tools] %s\n' "$*" >&2; }

if command -v openchat-integrations >/dev/null 2>&1; then
  printf '%s\n' "openchat-integrations"
  exit 0
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
VENV="${OPENCHAT_BUILD_TOOLS_VENV:-$REPO_ROOT/.venv}"
# A Windows venv uses Scripts/ instead of bin/.
if [ -d "$VENV/Scripts" ] && [ ! -d "$VENV/bin" ]; then
  VENV_BIN="$VENV/Scripts"
else
  VENV_BIN="$VENV/bin"
fi
CLI="$VENV_BIN/openchat-integrations"

# A `.venv` created on the host is bind-mounted into build/sandbox containers,
# where its absolute interpreter path no longer exists. Detect a runnable CLI
# instead of trusting that the directory exists.
runnable() {
  [ -x "$1" ] || return 1
  "$1" --help >/dev/null 2>&1
}

if runnable "$CLI"; then
  printf '%s\n' "$CLI"
  exit 0
fi

log "installing openchat-integrations into $VENV"

# Prefer an interpreter that can actually create a venv: slim runner images
# often ship `python3` without the `venv`/`ensurepip` modules.
PY=""
for candidate in python3 python3.13 python3.12 python3.11 python3.10 python; do
  command -v "$candidate" >/dev/null 2>&1 || continue
  if "$candidate" -c 'import venv' >/dev/null 2>&1; then
    PY="$candidate"
    break
  fi
done
if [ -z "$PY" ]; then
  log "ERROR: no python interpreter with the venv module found; install python3-venv in the runner image"
  exit 1
fi

rm -rf "$VENV"
if ! "$PY" -m venv "$VENV" >&2; then
  # ci#1620: several runner images ship the `venv` module but no `ensurepip`,
  # which makes plain `-m venv` fail. Retry without pip and bootstrap pip
  # separately instead of failing the whole build.
  log "'$PY -m venv' failed (ensurepip likely missing); retrying with --without-pip"
  rm -rf "$VENV"
  if ! "$PY" -m venv --without-pip "$VENV" >&2; then
    log "ERROR: '$PY -m venv $VENV' failed; install python3-venv/python3-pip in the runner image"
    exit 1
  fi
fi

if [ -d "$VENV/Scripts" ]; then
  VENV_BIN="$VENV/Scripts"
else
  VENV_BIN="$VENV/bin"
fi
CLI="$VENV_BIN/openchat-integrations"
PIP="$VENV_BIN/pip"
if [ ! -x "$PIP" ]; then
  if "$VENV_BIN/python" -m ensurepip --upgrade --default-pip >/dev/null 2>&1; then
    :
  elif command -v curl >/dev/null 2>&1 &&
    curl -fsSL https://bootstrap.pypa.io/get-pip.py -o "$VENV/get-pip.py" >/dev/null 2>&1 &&
    "$VENV_BIN/python" "$VENV/get-pip.py" --quiet >/dev/null 2>&1; then
    rm -f "$VENV/get-pip.py"
  fi
fi
if [ ! -x "$PIP" ]; then
  log "ERROR: venv at $VENV has no pip (ensurepip missing); install python3-venv in the runner image"
  exit 1
fi
"$VENV_BIN/python" -m pip install --quiet --upgrade pip

# The git-based fallback below talks to git.msgmate.io. Install the credential
# helper from development/scripts/git-credentials.sh so private repositories can
# be cloned without ever putting a token into a URL.
if [ -n "${FORGEJO_TOKEN:-}" ] && [ -x "$REPO_ROOT/development/scripts/git-credentials.sh" ]; then
  git config --global credential.https://git.msgmate.io.helper \
    "$REPO_ROOT/development/scripts/git-credentials.sh" || true
fi

if [ -d "$REPO_ROOT/development/build-tools/openchat_integrations" ]; then
  "$VENV_BIN/python" -m pip install --quiet "$REPO_ROOT/development/build-tools"
else
  log "pinned build-tools payload missing; falling back to upstream (needs FORGEJO_TOKEN for the private repo)"
  "$VENV_BIN/python" -m pip install --quiet "git+https://git.msgmate.io/open-chat/open-chat-go-build-tools.git"
fi

if ! runnable "$CLI"; then
  log "ERROR: $CLI is not runnable after installation"
  exit 1
fi

printf '%s\n' "$CLI"
