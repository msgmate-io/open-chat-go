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
#   ACTION=review-manual   PR=<n> ...             -> several PRs carry files the
#                                                    canonical one lacks; a human
#                                                    must merge or rebase them
#
# The classification (same `Closes` target *and* file coverage contained in the
# canonical PR) lives in `ticket_pr_dedupe.py`, so it is unit-tested separately.
#
# Only unauthenticated-free reads are performed (`gh pr list`, `gh pr view`);
# no secrets, tokens or kubeconfig are read, printed or required.
set -uo pipefail

REPO="msgmate-io/open-chat-go"
TICKET=""

usage() {
  cat <<'USAGE'
usage: devloop_pr_preflight.sh --ticket owner/repo#N [--repo owner/name]

Prints ACTION=push-existing|create-new|review-manual for the ci ticket.
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --ticket) TICKET="${2:-}"; shift 2 ;;
    --ticket=*) TICKET="${1#*=}"; shift ;;
    --repo) REPO="${2:-}"; shift 2 ;;
    --repo=*) REPO="${1#*=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ -z "$TICKET" ]; then
  echo "missing --ticket owner/repo#N" >&2
  exit 2
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CLASSIFIER="$REPO_ROOT/development/scripts/ticket_pr_dedupe.py"

if [ ! -f "$CLASSIFIER" ]; then
  echo "classifier not found: $CLASSIFIER" >&2
  exit 2
fi

command -v gh >/dev/null 2>&1 || { echo "ACTION=create-new"; echo "reason=gh-not-available"; exit 0; }
command -v python3 >/dev/null 2>&1 || { echo "ACTION=create-new"; echo "reason=python3-not-available"; exit 0; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

if ! gh pr list --repo "$REPO" --state open --limit 100 \
      --json number,title,headRefName,isDraft,body > "$TMP/prs.json" 2>"$TMP/err"; then
  # A GitHub-unreachable run must not block development: fall through to the
  # normal "open a PR" path and say why.
  echo "ACTION=create-new"
  echo "reason=gh-pr-list-failed"
  head -c 300 "$TMP/err" >&2 || true
  exit 0
fi

: > "$TMP/files.jsonl"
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

report_json="$(python3 "$CLASSIFIER" --prs "$TMP/prs.json" \
  --files "$TMP/files.jsonl" --ticket "$TICKET" --json)" || {
  echo "ACTION=create-new"
  echo "reason=classifier-failed"
  exit 0
}

python3 - "$report_json" <<'PY'
import json, sys

report = json.loads(sys.argv[1])
canon = report.get("canonical")
if not canon:
    print("ACTION=create-new")
    print(f"ticket={report['ticket']} open_prs=0")
    sys.exit(0)

print(f"ACTION=push-existing")
print(f"PR={canon['number']}")
print(f"BRANCH={canon['head']}")
print(f"FILES={canon['files']}")
if canon.get("is_draft"):
    print("DRAFT=true")

unique = report.get("excluded_with_unique_coverage") or []
if unique:
    print("ACTION=review-manual")
    print(f"PR={canon['number']}")
    print(f"BRANCH={canon['head']}")
    for entry in unique:
        print(
            "KEEP=#%s (%s) also touches: %s"
            % (entry["number"], entry["head"], ", ".join(entry["extra_files"]))
        )
PY
