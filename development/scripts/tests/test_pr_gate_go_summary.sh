#!/usr/bin/env bash
# ci#1223: pin what `PR Gate / go` reports when it can only verify part of the module.
#
# `PR Gate / go` runs on a github.com runner without a credential for the private
# integration repositories, so every package that (transitively) imports
# `github.com/msgmate-io/go-*` is never compiled there. That narrowing is allowed
# to stay green-and-narrow only if the check *names* the verifier that owns those
# packages - otherwise a reviewer reads a green tick and cannot tell that nothing
# was compiled (the ci#1221 failure mode, one level down).
#
# This test is the acceptance criterion "nothing becomes red that is green today,
# and the new wording is verified" for that report: it drives the real script with
# a stub `go` on PATH (fixtures only, no network, no toolchain) and asserts
#
#   1. a `go build ./...` that fails *only* because a private module is unreachable
#      still exits 0 (green-and-narrow preserved) while the step summary and the
#      check annotation both name the authoritative verifier and list the touched
#      packages the check could not verify;
#   2. `go build ./...` failing for any OTHER reason is still red - the ci#1221
#      regression guard, and the reason a "just always exit 0" fix is not allowed;
#   3. the subset build failing for a real reason is red too;
#   4. a module with nothing buildable is red (the check never claims a pass it
#      did not earn);
#   5. wiring: `AUTHORITATIVE_VERIFIER` is declared and used exactly once in the
#      script, `.github/workflows/pr-gate.yaml` still invokes the script, and the
#      job it names (`run-pr-ci-go-tests`) exists in the forge workflow.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
SCRIPT="$ROOT/development/scripts/pr-gate-go.sh"
GITHUB_GATE="$ROOT/.github/workflows/pr-gate.yaml"
FORGE_GATE="$ROOT/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

failures=0
fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}
ok() { printf 'ok: %s\n' "$1"; }

[ -x "$SCRIPT" ] || fail "pr-gate-go.sh must exist and be executable"
command -v python3 >/dev/null 2>&1 || fail "pr-gate-go.sh needs python3 for its import-graph step"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"

# ---------------------------------------------------------------------------
# stub `go` - answers every sub-command pr-gate-go.sh uses, from fixtures
# ---------------------------------------------------------------------------
# STUB_PACKAGES      one package per line: "<import path> [dependency ...]"
# STUB_BUILD_ALL     ok | private | gosum | real      (behaviour of `go build ./...`)
# STUB_BUILD_SUBSET  ok | real                        (behaviour of `go build <subset>`)
# STUB_CALLS         log of the invocations the script made
cat > "$work/bin/go" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_CALLS"
cmd="${1:-}"
shift || true

case "$cmd" in
  version)
    printf 'go version go1.23.0 linux/amd64 (stub, hermetic)\n'
    exit 0
    ;;
  list)
    fmt=""
    args=()
    while [ "$#" -gt 0 ]; do
      case "$1" in
        -f) fmt="${2:-}"; shift 2 ;;
        -e) shift ;;
        *) args+=("$1"); shift ;;
      esac
    done
    case "$fmt" in
      *'.Imports'*) cat "$STUB_PACKAGES" ;;
      *'.GoFiles'*) awk 'NF {print $1}' "$STUB_PACKAGES" ;;
      *)
        for a in "${args[@]:-}"; do
          case "$a" in
            ./...) awk 'NF {print $1}' "$STUB_PACKAGES" ;;
            .) printf 'backend\n' ;;
            ./*) printf 'backend/%s\n' "${a#./}" ;;
            *) printf '%s\n' "$a" ;;
          esac
        done
        ;;
    esac
    exit 0
    ;;
  build)
    if [ "${*:-}" = "./..." ]; then
      case "${STUB_BUILD_ALL:-private}" in
        ok) exit 0 ;;
        private)
          # What `go build ./...` prints when the private integration modules are
          # not readable from this runner: the ci#1221 excuse, verbatim enough.
          printf 'go: github.com/msgmate-io/go-tool-interface@v0.0.0-00010101000000-000000000000: reading https://github.com/msgmate-io/go-tool-interface/@v/v0.0.0.zip: 404 Not Found\n' >&2
          exit 1
          ;;
        gosum)
          printf 'backend/pkg/a/a.go:5:2: missing go.sum entry for module providing package github.com/example/dep; to add:\n\tgo mod download github.com/example/dep\n' >&2
          exit 1
          ;;
        real)
          printf '# backend/pkg/a\nbackend/pkg/a/a.go:3:2: undefined: notAThing\n' >&2
          exit 1
          ;;
      esac
    fi
    case "${STUB_BUILD_SUBSET:-ok}" in
      ok) exit 0 ;;
      real)
        printf '# backend/pkg/a\nbackend/pkg/a/a.go:7:1: syntax error: unexpected }\n' >&2
        exit 1
        ;;
    esac
    exit 0
    ;;
  test)
    printf 'ok  \t%s\t0.002s\n' "${*:-}"
    exit 0
    ;;
esac
exit 0
STUB
chmod +x "$work/bin/go"

# ---------------------------------------------------------------------------
# case plumbing
# ---------------------------------------------------------------------------
case_no=0
CASE_OUT=""
CASE_RC=0
CASE_SUMMARY=""
CASE_CALLS=""

write_packages() { printf '%s\n' "$@" > "$work/packages.txt"; }

# run_case <name> <changed-go-files> <build-all-mode> <build-subset-mode>
run_case() {
  local name="$1" changed="$2" build_all="$3" build_subset="$4"
  case_no=$((case_no + 1))
  local base="$work/case-$case_no"
  CASE_SUMMARY="$base/step-summary.md"
  CASE_CALLS="$base/go-calls"
  mkdir -p "$base/backend"
  printf '%s' "$changed" > "$base/changed.txt"
  : > "$CASE_SUMMARY"
  : > "$CASE_CALLS"
  CASE_OUT="$(PATH="$work/bin:$PATH" \
    STUB_CALLS="$CASE_CALLS" STUB_PACKAGES="$work/packages.txt" \
    STUB_BUILD_ALL="$build_all" STUB_BUILD_SUBSET="$build_subset" \
    BACKEND_DIR="$base/backend" CHANGED_GO_FILES="$base/changed.txt" \
    WORK="$base/scratch" GITHUB_STEP_SUMMARY="$CASE_SUMMARY" \
    bash "$SCRIPT" 2>&1)"
  CASE_RC=$?
  printf -- '--- %s: %s (exit %s)\n' "$case_no" "$name" "$CASE_RC"
}

expect_rc() {
  [ "$CASE_RC" -eq "$1" ] || fail "expected exit $1, got $CASE_RC — output: $CASE_OUT"
}

# expect_in <haystack-file|-> <needle> <description>   ('-' = the captured output)
expect_in() {
  local where="$1" needle="$2" what="$3" haystack
  if [ "$where" = "-" ]; then
    haystack="$CASE_OUT"
  else
    haystack="$(cat "$CASE_SUMMARY")"
  fi
  case "$haystack" in
    *"$needle"*) ;;
    *) fail "$what: expected '$needle'; got: $haystack" ;;
  esac
}

expect_not_in() {
  local where="$1" needle="$2" what="$3" haystack
  if [ "$where" = "-" ]; then
    haystack="$CASE_OUT"
  else
    haystack="$(cat "$CASE_SUMMARY")"
  fi
  case "$haystack" in
    *"$needle"*) fail "$what: must NOT contain '$needle'; got: $haystack" ;;
  esac
}

expect_call() {
  if ! grep -qxF -- "$1" "$CASE_CALLS"; then
    fail "expected the script to call 'go $1'; calls were: $(tr '\n' '|' < "$CASE_CALLS")"
  fi
}

# ---------------------------------------------------------------------------
# 1. green-and-narrow: `go build ./...` blocked ONLY by the private modules
# ---------------------------------------------------------------------------
write_packages \
  'backend/pkg/a' \
  'backend/pkg/b github.com/msgmate-io/go-tool-interface' \
  'backend/pkg/c backend/pkg/b'
run_case "private-module narrowing" \
'backend/pkg/a/a.go
backend/pkg/b/b.go
backend/pkg/c/c.go
' private ok

expect_rc 0
expect_in - '::warning title=PR Gate / go::' "the narrowing must be annotated on the check"
expect_in - 'authoritative verifier' "the annotation must name the authoritative verifier"
expect_in - 'run-pr-ci-go-tests' "the annotation must name the forge job that owns the gap"
expect_in - 'PR Gate / go: passed' "the summary verdict line"
expect_in summary 'coverage: `partial:' "the summary must report partial coverage"
expect_in summary 'authoritative verifier' "the summary must name the authoritative verifier"
expect_in summary 'run-pr-ci-go-tests' "the summary must name the forge job that owns the gap"
expect_in summary 'touched but unverified' "the summary must flag touched-but-unverified packages"
expect_in summary 'backend/pkg/b' "the summary must list the directly blocked package"
expect_in summary 'backend/pkg/c' "the summary must list the transitively blocked package"
expect_in summary '.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml' \
  "the summary must link the job definition"
expect_call 'build ./...'
expect_call 'build backend/pkg/a'
expect_call 'test backend/pkg/a'
ok "green-and-narrow is preserved and reports its gap"

# ---------------------------------------------------------------------------
# 2. the same script, but everything it can build: no gap to report
# ---------------------------------------------------------------------------
write_packages 'backend/pkg/a'
run_case "full coverage" 'backend/pkg/a/a.go
' ok ok

expect_rc 0
expect_in summary 'coverage: `full:' "full coverage must be reported as full"
expect_in - 'PR Gate / go: passed' "the verdict line"
expect_not_in summary 'authoritative verifier' "no gap means no verifier claim"
expect_not_in summary 'touched but unverified' "no gap means no unverified list"
expect_not_in - '::warning' "no gap means no warning annotation"
ok "a fully verified diff carries no narrowing note"

# ---------------------------------------------------------------------------
# 3. ci#1221 regression guard: any other `go build ./...` failure stays RED
# ---------------------------------------------------------------------------
write_packages 'backend/pkg/a'
run_case "non-private build failure" 'backend/pkg/a/a.go
' real ok

expect_rc 1
expect_in - 'failed for a reason that is NOT an unreachable private module' \
  "a real compile error must be reported as such"
expect_in - 'PR Gate / go: FAILED' "the verdict must be FAILED"
expect_not_in - 'PR Gate / go: passed' "a real compile error must not pass"

write_packages 'backend/pkg/a'
run_case "unreproducible module graph" 'backend/pkg/a/a.go
' gosum ok

expect_rc 1
expect_in - 'failed for a reason that is NOT an unreachable private module' \
  "a missing go.sum entry must be red, not excused as a private module"
expect_in - 'PR Gate / go: FAILED' "the verdict must be FAILED"
ok "a non-private build failure is still red (ci#1221)"

# ---------------------------------------------------------------------------
# 4. the verifiable subset itself must compile; a real error there is red
# ---------------------------------------------------------------------------
write_packages \
  'backend/pkg/a' \
  'backend/pkg/b github.com/msgmate-io/go-tool-interface'
run_case "subset build failure" 'backend/pkg/a/a.go
backend/pkg/b/b.go
' private real

expect_rc 1
expect_in - 'go build failed for the packages that do not need the private modules' \
  "a subset build failure must be red"
expect_in - 'PR Gate / go: FAILED' "the verdict must be FAILED"
ok "a broken file in the verifiable subset is red"

# ---------------------------------------------------------------------------
# 5. nothing buildable means nothing verified: never a green claim
# ---------------------------------------------------------------------------
write_packages 'backend/pkg/b github.com/msgmate-io/go-tool-interface'
run_case "nothing buildable" 'backend/pkg/b/b.go
' private ok

expect_rc 1
expect_in - 'nothing was verified' "an empty verifiable subset must be red"
ok "an empty verifiable subset is not a pass"

# ---------------------------------------------------------------------------
# 6. wiring: the wording is reachable and the named verifier exists
# ---------------------------------------------------------------------------
defs="$(grep -c '^AUTHORITATIVE_VERIFIER=' "$SCRIPT")"
[ "$defs" -eq 1 ] || fail "AUTHORITATIVE_VERIFIER must be declared exactly once in pr-gate-go.sh, found $defs"
uses="$(grep -c '\${AUTHORITATIVE_VERIFIER}' "$SCRIPT")"
[ "$uses" -ge 3 ] || fail "AUTHORITATIVE_VERIFIER must be used at all three report sites, found $uses"
if grep -E '^[A-Z_]+=.*run-pr-ci-go-tests' "$SCRIPT" | grep -qEv '^AUTHORITATIVE_VERIFIER='; then
  fail "the verifier name must live in AUTHORITATIVE_VERIFIER only, not be re-spelled inline"
fi

grep -q 'development/scripts/pr-gate-go.sh' "$GITHUB_GATE" \
  || fail "the 'PR Gate' workflow must still invoke pr-gate-go.sh"
grep -q '^  run-pr-ci-go-tests:' "$FORGE_GATE" \
  || fail "the named verifier 'run-pr-ci-go-tests' must exist as a job in the forge workflow"
grep -q 'development/scripts/tests/test_pr_gate_go_summary.sh' "$FORGE_GATE" \
  || fail "this test must be registered in the forge workflow"

if [ "$failures" -ne 0 ]; then
  printf '%s check(s) failed\n' "$failures" >&2
  exit 1
fi
echo "pr-gate-go.sh summary: all checks passed"
