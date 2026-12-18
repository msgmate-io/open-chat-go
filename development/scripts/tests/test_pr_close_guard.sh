#!/usr/bin/env bash
# Static guard: ci#1232 - no silent pull-request closer may exist outside the
# typed tool.
#
# ci#1231: a mergeable, linked pull request was closed 9 minutes after it was
# opened. No comment, no review, branch deleted, and the tracker recorded an
# EMPTY `state_reason` - so the closer bypassed `github_pr_edit` (whose close
# path is guarded by `guardGitHubPREditClose` and now also posts a
# machine-readable receipt comment). The visible, testable invariant this repo
# can hold is: a raw close write may only exist in the allow-listed typed-tool
# guard path, so a future workflow/script cannot reintroduce a silent closer.
#
# What counts as a raw close write (scanned over tracked workflow/script files):
#   * `"state":"closed"` / `"state": "closed"` (JSON close body, any spacing)
#   * `"state" : "closed"` style variants
#   * `gh pr close` (the CLI closer)
#
# A hit is allowed only when it is the typed-tool guard path (see
# ALLOWED_ENTRIES below). Everything else is a failure with file:line output.
#
# Usage: bash development/scripts/tests/test_pr_close_guard.sh
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
cd "${repo_root}"

failures=0

fail() {
  printf 'not ok - %s\n' "$*" >&2
  failures=$((failures + 1))
}
ok() { printf 'ok - %s\n' "$*"; }

# ---------------------------------------------------------------------------
# Allow-list. These are the only places a raw close write may live:
#
#   * backend/api/msgmate/tools/github_pr_edit_tool.go
#       The typed tool itself: its close path is guarded by
#       `guardGitHubPREditClose` and now posts the receipt comment before the
#       state write. This is the sanctioned closer.
#   * development/scripts/tests/test_pr_close_guard.sh
#       This guard. It has to contain the patterns it looks for, and its
#       fixture self-tests below exercise them.
#   * development/scripts/tests/test_production_promotion_pr_labels.sh
#       A negative assertion (`check_absent '"state": "closed"'`): it pins that
#       the promotion flow does NOT close/recreate its PR (ci#833 / G2).
#       (This guard file itself needs no entry: scan_files skips it.)
#   * .forgejo/workflows/run-pr-ci-tests-and-deployments.yaml
#       Two pre-existing, *attributed* closers: the duplicate dev -> main
#       promotion PR convergence and the `Closes ...` linked-issue close in
#       `close-linked-ci-issues` (which posts `Closed by #<pr> ..., merged as
#       <sha>` first). Both are allow-listed with an explicit count so the list
#       cannot grow silently; new hits in this file still fail. The main ->
#       production promotion flow refreshes in place and has no closer.
# ---------------------------------------------------------------------------
ALLOWED_ENTRIES="$(cat <<'ALLOW'
backend/api/msgmate/tools/github_pr_edit_tool.go|*|typed-tool close path (guarded + receipt)
development/scripts/tests/test_production_promotion_pr_labels.sh|*|negative assertion only
.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml|2|pre-existing attributed closers (linked issue and duplicate promotion PR convergence)
ALLOW
)"

# Paths whose raw close writes are scanned. Workflows, CI scripts and the Go
# tooling are where a closer would be wired in.
scan_globs=(
  '.forgejo/workflows/*.yaml'
  '.forgejo/workflows/*.yml'
  '.forgejo/actions/**/*.yaml'
  '.forgejo/actions/**/*.yml'
  '.github/workflows/*.yaml'
  '.github/workflows/*.yml'
  'development/scripts/*.sh'
  'development/scripts/tests/*.sh'
  'development/scripts/**/*.py'
  'development/ci/scripts/**/*.py'
  'development/ci/scripts/**/*.sh'
  'backend/api/msgmate/tools/*.go'
)

# The raw close patterns. Kept as EREs so JSON spacing variants all match.
close_patterns='("state"[[:space:]]*:[[:space:]]*"closed")|(gh[[:space:]]+pr[[:space:]]+close)'

is_allowed() {
  # is_allowed <path> -> 0 when the path is allow-listed
  local path="$1" entry count _reason
  while IFS='|' read -r entry count _reason; do
    [ -n "${entry}" ] || continue
    if [ "${path}" = "${entry}" ]; then
      return 0
    fi
  done <<< "${ALLOWED_ENTRIES}"
  return 1
}

allowed_count() {
  # allowed_count <path> -> prints the permitted hit count ('*' means any)
  local path="$1" entry count _reason
  while IFS='|' read -r entry count _reason; do
    [ -n "${entry}" ] || continue
    if [ "${path}" = "${entry}" ]; then
      printf '%s' "${count}"
      return 0
    fi
  done <<< "${ALLOWED_ENTRIES}"
  printf '0'
}

readonly SELF_REL='development/scripts/tests/test_pr_close_guard.sh'

# is_tracked <root> <rel> -> 0 when <rel> is tracked by the git worktree at
# <root>. non-git roots (the hermetic fixtures) are treated as "everything
# tracked" so the fixture self-tests keep working unchanged.
is_tracked() {
  local root="$1" rel="$2"
  git -C "${root}" rev-parse --is-inside-work-tree >/dev/null 2>&1 || return 0
  git -C "${root}" ls-files --error-unmatch -- "${rel}" >/dev/null 2>&1
}

# scan_files <root> [tracked_only] -> prints "relative/path:line:content" for
# every raw close write under <root>. Kept separate so the fixture tests can
# drive it hermetically. This guard file itself is skipped: it necessarily
# contains the patterns it hunts for, in its documentation and in its fixtures.
#
# ci#1244: in Part 1 the scan is restricted to paths this repository actually
# tracks (`tracked_only`). The checkout also carries subtrees that are
# materialised from *other* repositories at CI time (notably development/ci,
# a DAIM checkout of the private ci repo) and are not tracked here. A raw close
# write inside such a tree is unreachable from an open-chat-go branch, so it
# used to fail this job on every head - including on `dev` itself - with no
# possible fix in a pull request. Those trees keep their own repo's guard; the
# invariant this file holds is over the surface this repo can actually change.
scan_files() {
  local root="$1" tracked_only="${2:-0}" glob path rel
  shopt -s nullglob globstar
  for glob in "${scan_globs[@]}"; do
    for path in "${root}/"${glob}; do
      [ -f "${path}" ] || continue
      rel="${path#"${root}"/}"
      [ "${rel}" = "${SELF_REL}" ] && continue
      if [ "${tracked_only}" = '1' ] && ! is_tracked "${root}" "${rel}"; then
        continue
      fi
      grep -nEI -- "${close_patterns}" "${path}" 2>/dev/null \
        | sed -e "s|^|${rel}:|" || true
    done
  done
  shopt -u nullglob globstar
}

printf '# ci#1232 pull-request close guard: scanning the tracked close surface\n'

# ---------------------------------------------------------------------------
# Part 1: the repository itself.
# ---------------------------------------------------------------------------
repo_hits="$(scan_files "${repo_root}" 1)"
if [ -z "${repo_hits}" ]; then
  ok 'no raw close write anywhere in the tracked close surface'
fi

# ci#1244: a materialised, untracked subtree (development/ci is a DAIM checkout
# of the private ci repo) must not be able to redden this job, because no
# open-chat-go branch can change it. Prove both halves: the tree is really
# untracked here, and a hit inside it is skipped rather than reported.
materialised='development/ci/scripts/forgejo-gh.py'
if git -C "${repo_root}" ls-files --error-unmatch -- "${materialised}" >/dev/null 2>&1; then
  fail "${materialised} became tracked - it belongs to the private ci repo, not this one (ci#1244)"
else
  ok 'the private development/ci subtree is not tracked by this repository (ci#1244)'
fi
if [ -f "${repo_root}/${materialised}" ]; then
  if printf '%s\n' "${repo_hits}" | grep -qxF "$(printf '%s' "${materialised}")" 2>/dev/null \
     || printf '%s\n' "${repo_hits}" | grep -q "^${materialised}:"; then
    fail 'a raw close write in the untracked development/ci subtree still reddens this job (ci#1244)'
  else
    ok 'a raw close write in the untracked development/ci subtree is out of scope here (ci#1244)'
  fi
fi

declare -A per_file=()
while IFS= read -r hit; do
  [ -n "${hit}" ] || continue
  file="${hit%%:*}"
  per_file["${file}"]=$(( ${per_file["${file}"]:-0} + 1 ))
done <<< "${repo_hits}"

for file in $(printf '%s\n' "${!per_file[@]}" | sort); do
  count="${per_file[${file}]}"
  if ! is_allowed "${file}"; then
    fail "${file}: ${count} raw close write(s) outside the typed-tool guard path (ci#1232)"
    printf '%s\n' "${repo_hits}" | grep -F "${file}:" >&2 || true
    continue
  fi
  # A refused hit is deliberately *not* a silent closer: the typed go path and
  # the negative assertion are allow-listed wholesale, the workflow is capped.
  allowed="$(allowed_count "${file}")"
  if [ "${allowed}" = '*' ] || [ "${count}" -le "${allowed}" ]; then
    ok "${file}: ${count} raw close write(s), allow-listed (typed guard path)"
  else
    fail "${file}: ${count} raw close write(s), only ${allowed} allow-listed - a new silent closer appeared (ci#1232)"
    printf '%s\n' "${repo_hits}" | grep -F "${file}:" >&2 || true
  fi
done

# The typed tool must still be the *only* closer among the Go tools, and it must
# still carry both halves of the ci#1232 fix: the guard and the receipt comment.
typed_tool='backend/api/msgmate/tools/github_pr_edit_tool.go'
if grep -qF 'guardGitHubPREditClose(' "${typed_tool}"; then
  ok 'the typed close guard (guardGitHubPREditClose) is still wired'
else
  fail "${typed_tool} no longer calls guardGitHubPREditClose - the fail-closed close guard is gone (ci#1232)"
fi
if grep -qF 'githubPRCloseReceiptMarker' "${typed_tool}"; then
  ok 'the typed close still posts its receipt comment marker'
else
  fail "${typed_tool} lost the close receipt marker - a typed close would be silent again (ci#1232)"
fi
if grep -qF '<!-- open-chat:pr-close -->' "${typed_tool}"; then
  ok 'the receipt marker is the documented <!-- open-chat:pr-close -->'
else
  fail "the receipt marker must be the documented <!-- open-chat:pr-close --> (ci#1232)"
fi

# ---------------------------------------------------------------------------
# Part 2: the guard must actually bite. Hermetic fixtures under a temp root.
# ---------------------------------------------------------------------------
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

fixture() {
  # fixture <relative path> <content>
  local rel="$1" body="$2"
  mkdir -p "${work}/$(dirname "${rel}")"
  printf '%s\n' "${body}" > "${work}/${rel}"
}

# 2a. A workflow with a raw close write that is NOT allow-listed must be caught.
fixture '.forgejo/workflows/rogue-close.yaml' 'run: curl -X PATCH -d '"'"'{"state": "closed"}'"'"''
if scan_files "${work}" | grep -qF 'rogue-close.yaml'; then
  ok 'detects {"state": "closed"} in a new workflow (spaced JSON form)'
else
  fail 'missed a spaced {"state": "closed"} close write in a new workflow'
fi
if scan_files "${work}" | grep -qE 'rogue-close\.yaml:[0-9]+:'; then
  ok 'reports file:line for the offending close write'
else
  fail 'the scan must report file:line so the offender is obvious'
fi
if is_allowed '.forgejo/workflows/rogue-close.yaml'; then
  fail 'a new workflow must never be allow-listed implicitly'
else
  ok 'a new workflow is not allow-listed implicitly'
fi

# 2b. The compact JSON form and the CLI closer are both caught.
fixture '.forgejo/workflows/rogue-compact.yaml' 'run: curl -X PATCH -d '"'"'{"state":"closed"}'"'"''
fixture 'development/scripts/rogue-close.sh' 'gh pr close "$number" --delete-branch'
for needle in 'rogue-compact.yaml' 'rogue-close.sh'; do
  if scan_files "${work}" | grep -qF "${needle}"; then
    ok "detects the raw close write in ${needle}"
  else
    fail "missed the raw close write in ${needle}"
  fi
done

# 2c. A plain read of `state == "closed"` must NOT be flagged, otherwise the
# guard would be unusable and the first reviewer would delete it.
fixture '.forgejo/workflows/benign-read.yaml' 'if [ "$(jq -r '"'"'.state'"'"' <<<"$pr")" = "closed" ]; then echo already; fi'
if scan_files "${work}" | grep -qF 'benign-read.yaml'; then
  fail 'a read-only state check must not be flagged as a close write'
else
  ok 'a read-only state check is not flagged'
fi

# 2d. The workflow cap is exact: one hit inside the cap passes, one over fails.
cap_hits="$(allowed_count '.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml')"
case "${cap_hits}" in
  '' | 0)
    fail 'the workflow allow-list entry must permit its pre-existing attributed closers'
    ;;
  *)
    ok "the workflow allow-list entry permits ${cap_hits} pre-existing attributed closer(s)"
    ;;
esac

if [ "${failures}" -ne 0 ]; then
  printf '\n%d check(s) failed - the close surface is not guarded (ci#1232).\n' "${failures}" >&2
  exit 1
fi
printf '\nall checks passed - every raw close write is the typed-tool guard path (ci#1232).\n'
