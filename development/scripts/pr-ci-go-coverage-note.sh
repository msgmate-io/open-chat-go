#!/usr/bin/env bash
# ci#1223: a core-only public pass is not tree coverage - say so, and name the
# job that does verify the gap.
#
# 19 of the packages in `backend` (transitively) import a private
# `github.com/msgmate-io/*` integration module, so the public PR pipeline can
# never compile them: `run-pr-ci-go-tests` materializes integration profile
# `core-only` and holds no credential for those repositories. That is a design
# boundary, not a defect (see the ci#1223 section of DEVELOPMENT.md). The bug it
# used to cause was silence: a green core-only run read as if it covered the
# whole tree.
#
# This helper turns the measured narrowing into an explicit note: it takes the
# import paths this run could not load - one per line, on stdin - and emits
#   * a `::warning` annotation naming the authoritative verifier,
#   * a markdown block for `GITHUB_STEP_SUMMARY` naming it and listing every
#     touched-but-unverified package.
# With an empty list it emits nothing at all: full coverage needs no note. It is
# pure text handling, so the hermetic unit test can drive every branch without a
# Go toolchain, a module graph or a credential.
set -euo pipefail

# The single source of truth for the verifier's name. The hermetic test pins
# both that this is declared exactly once and that it is what the note says.
VERIFIER_JOB="dispatch-private-sandbox-tests"

usage() {
  echo "usage: pr-ci-go-coverage-note.sh [package ...]   (or one per line on stdin)"
}

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  usage
  exit 0
fi

# Collect the candidates: argv wins when present, otherwise stdin.
if [ "$#" -gt 0 ]; then
  candidates="$(printf '%s\n' "$@")"
else
  candidates="$(cat)"
fi

# Normalise to `backend/<pkg>` (that is how the rest of the repo names a package
# in a report), drop blanks and `./...`-style noise, sort, and dedupe.
packages="$(
  printf '%s\n' "$candidates" \
    | tr -d '\r' \
    | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' \
    | grep -v '^$' \
    | grep -v '^\.\.\.$' \
    | sed -e 's#^\./##' -e 's#^backend/##' -e 's#/$##' \
    | grep -v '^$' \
    | sed -e 's#^#backend/#' \
    | sort -u \
    || true
)"

if [ -z "$packages" ]; then
  # Full coverage: no narrowing note, no annotation, and nothing in the summary.
  exit 0
fi

count="$(printf '%s\n' "$packages" | grep -c '')"

annotation="::warning title=PR CI / go core-only::${count} backend package(s) could not be compiled in this run (they import a private integration module). The authoritative verifier is the private full-profile Go suite dispatched by \`${VERIFIER_JOB}\` on the consolidation branch and the [Dev promotion] PR. This job's green carries no verdict for them."
echo "$annotation"

summary="$(
  cat <<EOF
> **Coverage: partial (ci#1223).** ${count} backend package(s) were not compiled in this run: they (transitively) import a private \`github.com/msgmate-io/*\` integration module, and \`run-pr-ci-go-tests\` materializes integration profile \`core-only\` without a credential for those repositories. Their authoritative verifier is the private full-profile Go suite dispatched by \`${VERIFIER_JOB}\` on the consolidation branch and the \`[Dev promotion]\` PR - a green here carries **no verdict** for them.
>
> Touched but unverified here:
>
$(printf '%s\n' "$packages" | sed -e 's#^#- `#' -e 's#$#`#')
EOF
)"

if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  printf '%s\n' "$summary" >> "$GITHUB_STEP_SUMMARY"
fi

exit 0
