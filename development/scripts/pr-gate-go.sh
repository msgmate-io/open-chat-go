#!/usr/bin/env bash
# ci#1221 — the `PR Gate / go` arm.
#
# `PR Gate` used to run `go build ./...`, and when that failed for a reason it
# recognised as "the private integration modules are not reachable from this
# runner" it printed `NOT EVALUATED` into the step summary and exited 0. The job
# concluded SUCCESS, so every PR into `dev` was green on the tracker-link rule
# and gofmt only, with zero compiler or test verification of the diff.
#
# This script is the body of a SECOND, separately named check — `PR Gate / go` —
# so the narrowing is visible in the check rollup and not only in a note nobody
# reads when merging from a green tick. It never fakes a compile: it either
# builds a package or it says, on every single run, that it could not.
#
# What it evaluates, from the `backend/` module root (the only module root in
# this repo):
#
#   1. `go build ./...` must not fail for any reason other than an unreachable
#      PRIVATE integration module (msgmate-io/go-tool-interface and friends,
#      which live in private repositories and are only materialised by the build
#      profiles / the forge runner with credentials). A missing `go.sum` entry, a
#      type error, an unresolved import or any other failure is a real failure:
#      this check goes RED.
#   2. the largest package subset that does not (transitively) import those
#      private modules is built for real, and the packages the diff touches are
#      `go test`ed when they belong to that subset. A deliberately broken Go file
#      in that subset therefore turns this check red.
#   3. the packages it could NOT verify are counted and reported on every run.
#      An unverifiable package is a declared gap, never a silent pass.
#
# Env:
#   BACKEND_DIR        module root (default: backend)
#   CHANGED_GO_FILES   file with one `backend/<...>.go` path per line, may be
#                      missing or empty (default: /tmp/changed-go.txt)
#   WORK               scratch dir (default: /tmp/pr-gate-go)

set -uo pipefail

BACKEND_DIR="${BACKEND_DIR:-backend}"
CHANGED_GO_FILES="${CHANGED_GO_FILES:-/tmp/changed-go.txt}"
WORK="${WORK:-/tmp/pr-gate-go}"

# Anything that means "this module lives in a private repository the runner
# cannot read". Deliberately does NOT excuse `missing go.sum entry` or
# `updates to go.mod needed`: those are exactly the ci#1221 failure and must be
# red. `PR Gate / go` has to fail when the module graph is not reproducible.
PRIVATE_SIG='github\.com/msgmate-io/(go-tool-interface|go-client-integration|go-integration-interface|rest-api-tool-integration|mcp-integration|open-chat-go-community-coder-integration)'
PRIVATE_SIG="$PRIVATE_SIG"'|Repository not found|could not read Username|terminal prompts disabled|git ls-remote|dial tcp|connection refused|i/o timeout|no such host|404 Not Found|410 Gone'

# ci#1223: the one check that *does* compile the private-module packages. Printed
# verbatim so "counted" can never be read as "verified by someone else, somewhere".
AUTHORITATIVE_VERIFIER='forge Go suite: run-pr-ci-go-tests in .forgejo/workflows/run-pr-ci-tests-and-deployments.yaml (profile full) — re-run by every [Dev promotion] PR before main advances'
# Used only for the markdown link in the step summary (annotations render no links).
FORGE_GO_JOB_URL='https://github.com/msgmate-io/open-chat-go/blob/dev/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml'

note()  { printf '%s\n' "$*"; }
loud()  { printf '::warning title=PR Gate / go::%s\n' "$*"; }
fail()  { printf '::error title=PR Gate / go::%s\n' "$*"; FAILED=1; }

FAILED=0
mkdir -p "$WORK"

cd "$BACKEND_DIR" 2>/dev/null || {
  printf '::error title=PR Gate / go::module root %s not found\n' "$BACKEND_DIR"
  exit 1
}

note "module root: $(pwd)"
go version

# ---------------------------------------------------------------------------
# 1. the packages the diff touches (module-relative dirs -> import paths)
# ---------------------------------------------------------------------------
: > "$WORK/touched-dirs.txt"
if [ -s "$CHANGED_GO_FILES" ]; then
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    d="$(dirname "${f#backend/}")"
    if [ "$d" = "." ]; then
      printf '.\n' >> "$WORK/touched-dirs.txt"
    else
      printf './%s\n' "${d#./}" >> "$WORK/touched-dirs.txt"
    fi
  done < "$CHANGED_GO_FILES"
  sort -u -o "$WORK/touched-dirs.txt" "$WORK/touched-dirs.txt"
fi

: > "$WORK/touched-pkgs.txt"
if [ -s "$WORK/touched-dirs.txt" ]; then
  # shellcheck disable=SC2046
  go list -e -f '{{.ImportPath}}' $(cat "$WORK/touched-dirs.txt") 2>/dev/null \
    | grep -E '^backend' | sort -u > "$WORK/touched-pkgs.txt" || true
fi
note "touched packages: $(wc -l < "$WORK/touched-pkgs.txt")"

# ---------------------------------------------------------------------------
# 2. the import graph, so we know exactly what we cannot verify
# ---------------------------------------------------------------------------
go list -e -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./... \
  > "$WORK/imports.txt" 2> "$WORK/imports.err" || true

# Packages that hold non-test Go files. `go build` refuses test-only packages
# ("no non-test Go files in ..."), which is not a compile failure — those are
# `go test`ed instead when the diff touches them.
go list -e -f '{{if or .GoFiles .CgoFiles}}{{.ImportPath}}{{end}}' ./... 2>/dev/null \
  | grep -E '^backend' | sort -u > "$WORK/compilable.txt" || true

python3 - "$WORK" "$PRIVATE_SIG" <<'PY'
import re
import sys
from pathlib import Path

work = Path(sys.argv[1])
private = re.compile(sys.argv[2])

imports = {}
for line in (work / "imports.txt").read_text(errors="replace").splitlines():
    parts = line.split()
    if parts:
        imports[parts[0]] = parts[1:]

# A package is unverifiable when it imports a private integration module, and so
# is every package that (transitively) imports one of those.
blocked = {p for p, imps in imports.items() if any(private.search(i) for i in imps)}
direct = set(blocked)
changed = True
while changed:
    changed = False
    for pkg, imps in imports.items():
        if pkg in blocked:
            continue
        if any(i in blocked for i in imps):
            blocked.add(pkg)
            changed = True

buildable = sorted(set(imports) - blocked)
(work / "buildable.txt").write_text("\n".join(buildable) + ("\n" if buildable else ""))

# Same subset, but only packages that actually hold non-test Go files: those are
# what `go build` can be handed without it rejecting test-only dirs.
compilable = set(p for p in (work / "compilable.txt").read_text().split() if p)
build_now = [p for p in buildable if p in compilable]
(work / "build-now.txt").write_text("\n".join(build_now) + ("\n" if build_now else ""))
(work / "blocked.txt").write_text("\n".join(sorted(blocked)) + "\n")

touched = [p for p in (work / "touched-pkgs.txt").read_text().split() if p]
testable = [p for p in touched if p in buildable]
unverifiable = [p for p in touched if p in blocked]
(work / "testable.txt").write_text("\n".join(testable) + ("\n" if testable else ""))
(work / "unverifiable.txt").write_text("\n".join(unverifiable) + ("\n" if unverifiable else ""))

print(f"packages listed: {len(imports)}")
print(f"blocked by a private integration module: {len(blocked)} ({len(direct)} directly)")
print(f"buildable without the private modules: {len(buildable)}")
print(f"touched packages: {len(touched)} — testable {len(testable)}, unverifiable {len(unverifiable)}")
PY

# ---------------------------------------------------------------------------
# 3. build the verifiable subset for real
# ---------------------------------------------------------------------------
mapfile -t BUILDABLE < "$WORK/build-now.txt"
if [ "${#BUILDABLE[@]}" -eq 0 ]; then
  fail "no package in the backend module can be built without the private integration modules — nothing was verified"
else
  out="$(go build "${BUILDABLE[@]}" 2>&1)"
  rc=$?
  if [ $rc -ne 0 ]; then
    # `go build` also refuses dirs that hold test files only; those are not
    # compile failures. Anything else is.
    unexpected="$(printf '%s\n' "$out" | grep -E '^[^ ]' | grep -Ev 'no non-test Go files in' | grep -Ev "$PRIVATE_SIG" || true)"
    if [ -n "$unexpected" ]; then
      printf '%s\n' "$out" | head -60
      fail "go build failed for the packages that do not need the private modules"
    else
      note "subset build reported only unverifiable/private-module problems"
      printf '%s\n' "$out" | head -5
    fi
  else
    note "built ${#BUILDABLE[@]} package(s) without the private integration modules"
  fi
fi

# ---------------------------------------------------------------------------
# 4. require that `go build ./...` fails ONLY because of the private modules
# ---------------------------------------------------------------------------
out="$(go build ./... 2>&1)"
rc=$?
if [ $rc -eq 0 ]; then
  COVERAGE="full: go build ./... succeeded"
  note "$COVERAGE"
else
  unexpected="$(printf '%s\n' "$out" | grep -E '^[^ ]' \
    | grep -Ev '^go: (finding module|downloading|found |added |removed )' \
    | grep -Ev 'no non-test Go files in' \
    | grep -Ev "$PRIVATE_SIG" || true)"
  if [ -n "$unexpected" ]; then
    printf '%s\n' "$out" | head -60
    fail "go build ./... failed for a reason that is NOT an unreachable private module"
  else
    LOUD="$(printf '%s\n' "$out" | grep -E '^[^ ]' | head -1 | cut -c1-200)"
    COVERAGE="partial: go build ./... blocked by the private integration modules, $(wc -l < "$WORK/blocked.txt") package(s) unverified"
    loud "the private integration modules (github.com/msgmate-io/go-*) are unreachable from this runner, so $(wc -l < "$WORK/blocked.txt") package(s) were NOT compiled; $(wc -l < "$WORK/buildable.txt") were. This check verifies the verifiable subset only. Authoritative verifier for the rest: ${AUTHORITATIVE_VERIFIER}. See DEVELOPMENT.md \"Who verifies the packages PR CI cannot compile (ci#1223)\"."
    note "first unreachable-module error: $LOUD"
  fi
fi

# ---------------------------------------------------------------------------
# 5. targeted tests for the touched packages that we can actually build
# ---------------------------------------------------------------------------
mapfile -t TESTABLE < "$WORK/testable.txt"
if [ "${#TESTABLE[@]}" -eq 0 ]; then
  note "no touched package in the verifiable subset — no targeted test to run"
  TESTS="skipped"
else
  out="$(go test "${TESTABLE[@]}" 2>&1)"
  rc=$?
  printf '%s\n' "$out" | tail -40
  if [ $rc -ne 0 ]; then
    fail "go test failed for: ${TESTABLE[*]}"
  fi
  TESTS="ok: ${TESTABLE[*]}"
fi

if [ -s "$WORK/unverifiable.txt" ]; then
  loud "the diff touches package(s) this check could not verify: $(tr '\n' ' ' < "$WORK/unverifiable.txt") — no verdict from this check; authoritative verifier: ${AUTHORITATIVE_VERIFIER}"
fi

# ---------------------------------------------------------------------------
# 6. summary — always says what was NOT verified
# ---------------------------------------------------------------------------
{
  echo "### PR Gate / go"
  echo ""
  echo "- coverage: \`${COVERAGE:-not reported}\`"
  echo "- packages listed in \`backend\`: $(wc -l < "$WORK/imports.txt")"
  echo "- built without the private integration modules: $(wc -l < "$WORK/buildable.txt")"
  echo "- unverified (private modules): $(wc -l < "$WORK/blocked.txt")"
  echo "- targeted tests: \`${TESTS:-not run}\`"
  if [ -s "$WORK/unverifiable.txt" ]; then
    echo "- **touched but unverified (this check cannot compile them):** $(tr '\n' ' ' < "$WORK/unverifiable.txt")"
    echo "- **authoritative verifier for the above:** \"${AUTHORITATIVE_VERIFIER}\" (ci#1223) — [job definition](${FORGE_GO_JOB_URL}), consumed by \`PR Test Merge Requirement\`"
  fi
  echo ""
  echo "This check is red when the module graph is unreproducible (a missing \`go.sum\`"
  echo "entry, an unmet \`go.mod\` requirement) or when a package it *can* build does not"
  echo "compile. It is only green-and-narrow when the private integration modules are"
  echo "unreachable, and it then says so here and in a check annotation — naming the"
  echo "check that does own them."
} >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"

if [ "$FAILED" -ne 0 ]; then
  echo "PR Gate / go: FAILED"
  exit 1
fi
echo "PR Gate / go: passed (coverage: ${COVERAGE:-unknown})"
