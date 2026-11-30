#!/usr/bin/env bash
# ci#1207: pick the pull request an automatic-development agent should push to.
#
# The loop used to open a *new* PR for every agent turn on the same ticket. For
# ci#1207 that produced fifteen open PRs against `dev`, all carrying the same
# `Closes msgmate-io/open-chat-go-ci#1207` line, and the one PR that touched a
# file the others did not was closed as "superseded" five times in a row - some
# of that work never reached `dev`.
#
# Run this *before* committing when you are driving a ci ticket:
#
#   development/scripts/devloop_pr_preflight.sh \
#       --ticket msgmate-io/open-chat-go-ci#1207
#
# It prints one of:
#
#   ACTION=push-existing   PR=<n> BRANCH=<head>   -> check out/push that branch
#   ACTION=create-new                             -> open a PR against `dev`
#
# The *last* `ACTION=` line is the decision. When the fleet also contains PRs
# carrying files the canonical PR cannot absorb, a supplementary
# `ACTION=review-manual` block (with `MERGE_INTO=`/`KEEP=`) is printed *before*
# it: those branches must be merged or rebased into the canonical branch by
# whoever pushes next. It is deliberately not a terminal state - making it one
# is how the ci#1207 turn stalled with 19 such PRs in the fleet.
#
# Forge routing (ci#1207): the guard must read the PR fleet of the forge that
# actually serves the repository. It used to shell out to `gh` only, and `gh`
# speaks api.github.com exclusively - on git.msgmate.io every call failed, the
# guard fell through to `ACTION=create-new`, and "could not look" was
# indistinguishable from "nothing open". That is the duplication above. The
# reader is now selected per forge: `gh` for github.com, and
# `development/scripts/forgejo_pr_list.py` for the self-hosted Forgejo, which
# emits exactly the shapes the classifier consumes. `--forge auto` (the default)
# follows the deployment's own routing (`OPEN_CHAT_GIT_PROVIDER`,
# `OPEN_CHAT_GIT_FORGEJO_OWNERS`), so a GitHub-shaped job keeps its behaviour.
#
# The classification (same `Closes` target *and* file coverage contained in the
# canonical PR) lives in `ticket_pr_dedupe.py`, so it is unit-tested separately.
#
# No secrets are read, printed or required: the Forgejo reader performs an
# anonymous read unless the deployment already exported a forge token, which it
# then sends in the Authorization header and never echoes.
set -uo pipefail

REPO="msgmate-io/open-chat-go"
TICKET=""
FORGE="auto"
DEFAULT_FORGEJO_OWNERS="open-chat,msgmate-io"

usage() {
  cat <<'USAGE'
usage: devloop_pr_preflight.sh --ticket owner/repo#N [--repo owner/name] [--forge auto|github|forgejo]

Prints ACTION=push-existing|create-new|review-manual for the ci ticket.
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --ticket) TICKET="${2:-}"; shift 2 ;;
    --ticket=*) TICKET="${1#*=}"; shift ;;
    --repo) REPO="${2:-}"; shift 2 ;;
    --repo=*) REPO="${1#*=}"; shift ;;
    --forge) FORGE="${2:-}"; shift 2 ;;
    --forge=*) FORGE="${1#*=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ -z "$TICKET" ]; then
  echo "missing --ticket owner/repo#N" >&2
  exit 2
fi

case "$FORGE" in
  auto|github|forgejo) ;;
  *) echo "unknown --forge value: $FORGE (auto|github|forgejo)" >&2; exit 2 ;;
esac

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CLASSIFIER="$REPO_ROOT/development/scripts/ticket_pr_dedupe.py"
FORGEJO_LISTER="${DEVLOOP_FORGEJO_PR_LIST:-$REPO_ROOT/development/scripts/forgejo_pr_list.py}"

if [ ! -f "$CLASSIFIER" ]; then
  echo "classifier not found: $CLASSIFIER" >&2
  exit 2
fi

command -v python3 >/dev/null 2>&1 || { echo "ACTION=create-new"; echo "reason=python3-not-available"; exit 0; }

# ci#1207: which forge serves this repository? `auto` mirrors the server's own
# routing (backend/githublinks): the provider is the gate, and only a Forgejo
# provider makes the owner split apply. An unset provider falls back to the
# origin remote of this checkout, so an agent working in a git.msgmate.io clone
# reads the forge it is actually going to push to instead of guessing GitHub.
resolve_forge() {
  if [ "$FORGE" != "auto" ]; then
    printf '%s\n' "$FORGE"
    return 0
  fi
  provider="$(printf '%s' "${OPEN_CHAT_GIT_PROVIDER:-}" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
  case "$provider" in
    forgejo|gitea) printf 'forgejo\n'; return 0 ;;
    github) printf 'github\n'; return 0 ;;
    "") ;;
    *) printf 'github\n'; return 0 ;;
  esac
  origin="$(git -C "$REPO_ROOT" remote get-url origin 2>/dev/null || true)"
  case "$origin" in
    *msgmate.io*|*"/api/v1"*) printf 'forgejo\n' ;;
    *) printf 'github\n' ;;
  esac
}

RESOLVED_FORGE="$(resolve_forge)"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

: > "$TMP/files.jsonl"

if [ "$RESOLVED_FORGE" = "forgejo" ]; then
  # --- self-hosted Forgejo (git.msgmate.io) --------------------------------
  if [ ! -f "$FORGEJO_LISTER" ]; then
    echo "ACTION=create-new"
    echo "reason=forgejo-pr-lister-missing"
    echo "forge=forgejo"
    echo "lister not found: $FORGEJO_LISTER" >&2
    exit 0
  fi
  if ! python3 "$FORGEJO_LISTER" --repo "$REPO" \
        --prs-out "$TMP/prs.json" --files-out "$TMP/files.jsonl" >/dev/null 2>"$TMP/err"; then
    # The forge being unreachable must not stall the loop, but it must say so:
    # the reason is reported so a silently-broken guard is visible in the log.
    echo "ACTION=create-new"
    echo "reason=forgejo-pr-list-failed"
    echo "forge=forgejo"
    head -c 300 "$TMP/err" >&2 || true
    exit 0
  fi
else
  # --- github.com via the `gh` CLI ----------------------------------------
  command -v gh >/dev/null 2>&1 || { echo "ACTION=create-new"; echo "reason=gh-not-available"; echo "forge=github"; exit 0; }

  if ! gh pr list --repo "$REPO" --state open --limit 100 \
        --json number,title,headRefName,isDraft,body > "$TMP/prs.json" 2>"$TMP/err"; then
    # A GitHub-unreachable run must not block development: fall through to the
    # normal "open a PR" path and say why.
    echo "ACTION=create-new"
    echo "reason=gh-pr-list-failed"
    echo "forge=github"
    head -c 300 "$TMP/err" >&2 || true
    exit 0
  fi

  python3 - "$TMP/prs.json" > "$TMP/numbers.txt" <<'PY'
import json, sys

for pr in json.load(open(sys.argv[1], encoding="utf-8")):
    number = pr.get("number")
    if number is not None:
        print(int(number))
PY

  # A PR whose file list cannot be read simply has no coverage entry; the
  # classifier then treats it as "no evidence", never as a duplicate.
  while IFS= read -r number; do
    [ -n "$number" ] || continue
    gh pr view "$number" --repo "$REPO" --json files \
      --jq "{number: $number, files: [.files[].path]}" >> "$TMP/files.jsonl" 2>/dev/null || true
  done < "$TMP/numbers.txt"
fi

report_json="$(python3 "$CLASSIFIER" --prs "$TMP/prs.json" \
  --files "$TMP/files.jsonl" --ticket "$TICKET" --json)" || {
  echo "ACTION=create-new"
  echo "reason=classifier-failed"
  echo "forge=$RESOLVED_FORGE"
  exit 0
}

python3 - "$report_json" "$RESOLVED_FORGE" <<'PY'
import json, sys

report = json.loads(sys.argv[1])
forge = sys.argv[2]
canon = report.get("canonical")
if not canon:
    print("ACTION=create-new")
    print(f"ticket={report['ticket']} open_prs=0")
    print(f"forge={forge}")
    sys.exit(0)

print(f"forge={forge}")
if canon.get("is_draft"):
    print("DRAFT=true")

unique = report.get("excluded_with_unique_coverage") or []
if unique:
    # Supplementary, printed *before* the decision: the last `ACTION=` line is
    # the one an agent acts on. A `review-manual` action made agents stop and
    # wait for a human on a PR fleet that had 19 PRs with unique coverage, so
    # no turn ever pushed anything. `KEEP=#<n>` now means "merge or rebase this
    # into the canonical branch", not "halt".
    print("ACTION=review-manual")
    print(f"PR={canon['number']}")
    print(f"BRANCH={canon['head']}")
    print(f"MERGE_INTO={canon['head']}")
    for entry in unique:
        print(
            "KEEP=#%s (%s) also touches: %s"
            % (entry["number"], entry["head"], ", ".join(entry["extra_files"]))
        )

# The decision line comes last so a naive `tail -1`/last-match consumer does
# the right thing even when the fleet needs a manual merge.
print(f"ACTION=push-existing")
print(f"PR={canon['number']}")
print(f"BRANCH={canon['head']}")
print(f"FILES={canon['files']}")
print(f"forge={forge}")
if canon.get("is_draft"):
    print("DRAFT=true")
PY
