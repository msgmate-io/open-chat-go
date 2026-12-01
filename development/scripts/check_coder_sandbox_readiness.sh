#!/usr/bin/env bash
# ci#739: report whether the per-chat coding sandbox is ready for local Go
# checks. The msgmate coder agents repeatedly lost turns to two provisioning
# gaps instead of writing code:
#
#   1. `go`/`gofmt` are installed at /usr/local/go/bin (dev.dockerfile exports
#      PATH=/dev_bin:/usr/local/go/bin:...) but are missing from the PATH of the
#      shell the agent drives, so every `go build`/`go test` starts with
#      "command not found".
#   2. The integration modules are resolved through the private profile
#      workspace (`development/scripts/build_tools.sh` -> `openchat-integrations
#      prepare --profile full-ci`, which also writes the gitignored
#      backend/go.work). In a fresh sandbox that step has not run, so package
#      compilation dies on private imports such as upstream/go-integration-interface
#      and the agent mistakes it for a defect.
#
# Usage: development/scripts/check_coder_sandbox_readiness.sh [repo_root]
# Exit code 0 when ready, 1 when something the sandbox should provide is missing.
set -uo pipefail

root="${1:-$(cd "$(dirname "$0")/../.." && pwd)}"
[ -d "$root" ] || { echo "repo root '$root' does not exist" >&2; exit 2; }

status=0
note() { printf '%s\n' "$*"; }

note "== coding sandbox readiness (ci#739) =="

for tool in go gofmt; do
  if command -v "$tool" >/dev/null 2>&1; then
    note "ok   $tool on PATH ($(command -v "$tool"))"
  elif [ -x "/usr/local/go/bin/$tool" ]; then
    # ci#1038: `missing_cli: <tool>` is the machine-readable form of a missing
    # binary (the same token coder_bash reports for an absent CLI). It is emitted
    # whenever the shell this probe runs in cannot see the tool, so a reader can
    # recognise "no toolchain here" instead of trusting an agent's narrative.
    note "missing_cli: $tool"
    note "MISS $tool is installed at /usr/local/go/bin/$tool but not on PATH;"
    note "     run development/scripts/install_sandbox_go_toolchain.sh to wire it up"
    note "     (one repair path: it exports PATH and persists it for later shells)."
    status=1
  else
    note "missing_cli: $tool"
    note "MISS $tool is not installed in this image at all;"
    note "     the coder sandbox image must ship the Go toolchain before local checks are attempted."
    status=1
  fi
done

# ci#1038: the sandbox image now ships a Go toolchain that must satisfy the
# `go` directive in backend/go.mod and a warmed module cache so `go build ./...`
# works offline right after checkout. Without this, implementers could only
# learn about a red build from CI.
gomod_directive=""
if [ -f "$root/backend/go.mod" ]; then
  gomod_directive=$(awk '$1=="go"{print $2; exit}' "$root/backend/go.mod")
fi
if command -v go >/dev/null 2>&1; then
  go_reported=$(go env GOVERSION 2>/dev/null | sed 's/^go//')
  if [ "$(go env GOTOOLCHAIN 2>/dev/null)" = "local" ]; then
    note "ok   GOTOOLCHAIN=local (no implicit toolchain download)"
  else
    note "MISS GOTOOLCHAIN=$(go env GOTOOLCHAIN 2>/dev/null); an offline build will try to download a toolchain."
    note "     the sandbox image must export GOTOOLCHAIN=local (ci#1038)."
    status=1
  fi
  if [ -n "$gomod_directive" ] && [ -n "$go_reported" ]; then
    if [ "$(printf '%s\n%s\n' "$gomod_directive" "$go_reported" | sort -V | tail -n1)" = "$go_reported" ]; then
      note "ok   go $go_reported satisfies backend/go.mod (go $gomod_directive)"
    else
      note "MISS go $go_reported is older than the backend/go.mod directive (go $gomod_directive);"
      note "     bump GO_VERSION in the coder sandbox image (ci#1038)."
      status=1
    fi
  fi
  if [ -d "$(go env GOMODCACHE)/cache/download" ]; then
    note "ok   warmed module cache present ($(go env GOMODCACHE)/cache/download)"
  else
    note "MISS no warmed module cache at $(go env GOMODCACHE)/cache/download;"
    note "     an offline build will fail. The coder sandbox image must warm GOMODCACHE (ci#1038)."
    status=1
  fi
else
  note "go: MISSING"
  note "     this sandbox has no usable Go toolchain, so NO local build or test run is"
  note "     possible. Do not substitute narrative for a test run: say 'go: MISSING'"
  note "     in your report and rely on CI as the only gate (ci#1038)."
  status=1
fi

# ci#1038: `command -v go` above answers for *this* shell. coder_bash spawns a
# non-interactive, non-login shell that sources neither ~/.bashrc nor
# /etc/profile.d, so a sandbox could pass this probe and still answer
# `which: no go in (.../usr/local/bin:...)` to the implementer. Probe the bare
# image PATH explicitly; a default-PATH shim (written by
# install_sandbox_go_toolchain.sh) is what makes that leg pass without sourcing.
note "== default-PATH resolution (non-login coder_bash shell, ci#1038) =="
# The PATH below is the image's default; it is overridable so the hermetic test
# suite can prove both verdicts without reading the runner's environment.
default_path="${OPENCHAT_SANDBOX_GO_DEFAULT_PATH:-/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin}"
bare_go=$(env -i PATH="$default_path" sh -c 'command -v go' 2>/dev/null)
if [ -n "$bare_go" ]; then
  note "ok   go resolves on the default image PATH ($bare_go)"
else
  note "missing_cli: go"
  note "MISS a non-login shell cannot resolve go, so 'coder_bash go test ...' fails even"
  note "     though an interactive shell works. Write the default-PATH shim:"
  note "     development/scripts/install_sandbox_go_toolchain.sh (it symlinks"
  note "     /usr/local/bin/go -> /usr/local/go/bin/go)."
  status=1
fi

if [ -z "$bare_go" ]; then
  :
elif [ -n "${GOPRIVATE:-}" ]; then
  note "ok   GOPRIVATE=$GOPRIVATE"
else
  # ci#1038: the environment variable is only one of the two ways this can be
  # set. `go env GOPRIVATE` (from $GOENV) is what a non-login coder_bash shell
  # actually gets, and provisioning now persists it with `go env -w`, so probing
  # the variable alone reported a gap for a sandbox that was in fact configured.
  persisted_private=$(env -i PATH="$default_path" sh -c 'go env GOPRIVATE' 2>/dev/null)
  if [ -n "$persisted_private" ]; then
    note "ok   GOPRIVATE=$persisted_private (persisted in \$GOENV, so non-login shells get it)"
  else
    note "MISS GOPRIVATE is unset; private integration modules will not resolve non-interactively."
    note "     persist it: go env -w GOPRIVATE='github.com/msgmate-io/*' GONOSUMDB='github.com/msgmate-io/*'"
    status=1
  fi
fi

if [ -f "$root/backend/go.work" ]; then
  note "ok   backend/go.work exists (profile workspace prepared)"
else
  note "MISS backend/go.work is missing; run the profile setup before any Go check:"
  note "     development/scripts/build_tools.sh >/dev/null && \$(development/scripts/build_tools.sh) prepare --profile full-ci"
  status=1
fi

if command -v openchat-integrations >/dev/null 2>&1; then
  note "ok   openchat-integrations on PATH"
elif [ -x "$root/.venv/bin/openchat-integrations" ]; then
  note "ok   $root/.venv/bin/openchat-integrations present"
else
  note "MISS the integration manager CLI is absent, so the sandbox cannot self-provision the"
  note "     private profile workspace. Provisioning must install .venv/openchat-integrations."
  status=1
fi

for mod in upstream/go-tool-interface upstream/go-integration-interface; do
  if [ -d "$root/$mod" ]; then
    note "ok   $mod checkout present"
  else
    note "WARN $mod is not checked out; only needed by changes that touch it."
  fi
done

# ci#739: the set-up shell and the agent's later shells are different processes.
# If the PATH/module opt-outs were only exported and never persisted, the very
# next `coder_bash` starts with "go: command not found" again.
if [ -f "${HOME:-/root}/.bashrc" ] && grep -qF '# openchat sandbox environment' "${HOME:-/root}/.bashrc" 2>/dev/null; then
  note "ok   sandbox environment persisted to ~/.bashrc"
else
  note "WARN the sandbox environment is not persisted to ~/.bashrc; later shells may not"
  note "     see the Go toolchain. Re-run the dev set-up (the generated script persists it)."
fi

# ci#787: docker is a soft requirement. A sandbox without a docker daemon can
# still write code and run the fast Go/Python checks, so the missing daemon is
# reported as guidance instead of flipping the readiness exit code. What must
# never happen is an agent improvising raw `docker ...` shell commands: the
# typed docker_sandbox_* tools (or the wrapper below) are the supported surface.
note "== docker tooling (ci#787) =="
wrapper="$root/development/scripts/coder_docker.sh"
if [ -x "$wrapper" ]; then
  note "ok   docker wrapper present ($wrapper)"
else
  note "MISS $wrapper is missing or not executable; agents would fall back to raw docker shell commands."
  status=1
fi

if command -v docker >/dev/null 2>&1; then
  note "ok   docker CLI on PATH ($(command -v docker))"
  if docker info >/dev/null 2>&1; then
    note "ok   docker daemon reachable; docker_sandbox_* tools can run containers."
  else
    note "WARN docker CLI present but no daemon is reachable."
    note "     Do NOT install or start a docker daemon inside the sandbox and do not retry"
    note "     raw docker commands: report the gap and keep the change, PR CI builds the images."
  fi
else
  note "WARN docker CLI is not installed in this sandbox."
  note "     Docker-dependent checks (compose up, image builds, e2e) cannot run locally here;"
  note "     use the docker_sandbox_* tools where a daemon exists and otherwise let PR CI be the"
  note "     authoritative full-suite gate. Never shell out to raw docker commands (ci#787)."
fi

# ci#1048: the same self-check finding (ci#687) also named a missing `gh` CLI as
# part of `sandbox_misprovisioned_workspace`. The typed GitHub tools work without
# it, so the absence is guidance, not a hard blocker - but it must be stated with
# the machine-readable `missing_cli:` token so a reader can tell "no CLI here"
# apart from "the agent gave up".
note "== github CLI (ci#1048) =="
if command -v gh >/dev/null 2>&1; then
  note "ok   gh CLI on PATH ($(command -v gh))"
else
  note "missing_cli: gh"
  note "WARN gh is not installed in this sandbox; use the typed GitHub tools"
  note "     (github_pr_create, github_issue_comment, ...) instead of shelling out to gh."
fi

# ci#1207: the automatic development loop runs on the Forgejo backend. Tickets
# live in `msgmate-io/open-chat-go-ci` on git.msgmate.io, and a sandbox that only
# knows the GitHub surface either files its PR against the wrong tracker or waits
# for an issue that does not exist there. The authoritative tracker is therefore
# part of what the probe always reports, together with whether *this* sandbox can
# reach its API. Reachability is guidance, never a blocker: PR CI runs on the
# Forgejo side and stays the authoritative gate. The base URL and repository are
# overridable so the hermetic test can prove the verdicts without the network.
note "== tracker backend (ci#1207) =="
tracker_base="${OPENCHAT_CI_TRACKER_BASE_URL:-https://git.msgmate.io}"
tracker_repo="${OPENCHAT_CI_TRACKER_REPO:-msgmate-io/open-chat-go-ci}"
note "ok   authoritative tracker: ${tracker_base}/${tracker_repo}"
note "     open the ticket there (issues, not GitHub) and put its number in the PR"
note "     body as a standalone 'Closes ${tracker_repo}#<n>' line."
if [ -n "${OPENCHAT_CI_TRACKER_SKIP_NETWORK:-}" ]; then
  note "skip tracker reachability probe (OPENCHAT_CI_TRACKER_SKIP_NETWORK is set)"
elif ! command -v curl >/dev/null 2>&1; then
  note "missing_cli: curl"
  note "WARN curl is not installed, so tracker reachability cannot be probed here."
else
  tracker_api="${tracker_base%/}/api/v1"
  tracker_code=$(curl -s -o /dev/null -m 8 -w '%{http_code}' "${tracker_api}/repos/${tracker_repo}/issues?limit=1" 2>/dev/null)
  case "${tracker_code:-}" in
    ""       ) note "WARN the tracker API did not answer (${tracker_api}); this sandbox is offline."
               note "     Do not substitute a GitHub lookup for it: report the gap and let PR CI"
               note "     on the Forgejo side be the authoritative gate (ci#1207)." ;;
    2*|401|403) note "ok   tracker API reachable (${tracker_api}, HTTP ${tracker_code})" ;;
    404      ) note "WARN the tracker answered 404 for ${tracker_repo}; either OPENCHAT_CI_TRACKER_REPO"
               note "     is wrong or the tracker is private, which is expected for a token-less"
               note "     sandbox. Neither is a blocker: the ticket text arrives with the prompt and"
               note "     PR CI on the Forgejo side is the authoritative gate (ci#1207)." ;;
    *        ) note "WARN the tracker API answered HTTP ${tracker_code} for ${tracker_api}." ;;
  esac
fi

# ci#1038: a report is only trustworthy if it carries command output instead of a
# narrative. This states the one command that produces verifiable evidence, with
# the environment the installer provisions, so an implementer never has to guess
# (and a lead never has to re-derive a red test from CI logs).
note "== verifiable local check (ci#1038) =="
note "   development/scripts/install_sandbox_go_toolchain.sh \\"
note "     --verify='go build ./... && go test ./<pkg>/...' ."
note "   prints the command output and exits with its status; when the toolchain is"
note "   missing it prints 'go: MISSING' and refuses to run, so it cannot be mistaken"
note "   for a passing run. Quote that output (or 'go: MISSING') in the report."
note "   For the ticket's acceptance line specifically (offline build after checkout):"
note "     development/scripts/check_sandbox_go_offline_build.sh ."
note "   it runs 'go build ./...' with GOPROXY=off / -mod=readonly / GOTOOLCHAIN=local"
note "   and prints 'go: MISSING', 'go_work: MISSING' or 'go_build: OK|FAILED'."

if [ "$status" -eq 0 ]; then
  note "== ready: local targeted Go checks can run =="
else
  # `note` is `printf '%s\n' "$*"`, which does NOT interpret escapes inside its
  # argument, so an embedded `\n` used to reach the caller as the two literal
  # characters `\` `n`. That mangled exactly the line an agent reads to decide
  # whether to keep the change, so the two halves are separate note calls.
  note "== NOT ready: see the MISS lines above. =="
  note "   If a private module is the only blocker, keep the change and let PR CI be the"
  note "   authoritative full-suite gate (ci#739). =="
fi
exit "$status"
