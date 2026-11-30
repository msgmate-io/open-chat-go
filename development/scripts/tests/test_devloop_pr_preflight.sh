#!/usr/bin/env bash
# ci#1207: self-test for development/scripts/devloop_pr_preflight.sh.
#
# No network and no GitHub credentials: a stub `gh` on PATH replays a recorded
# view of the ci#1207 PR fleet, so the preflight's decision is pinned:
#
#   1. fifteen open PRs for the same ticket, one of them the canonical carrier
#      -> ACTION=push-existing on that PR, and the PR that additionally touches
#         a file the canonical PR cannot contain -> ACTION=review-manual (KEEP)
#   2. no PR for the ticket                       -> ACTION=create-new
#   3. `gh pr list` failing (GitHub unreachable)  -> ACTION=create-new, never a
#                                                   hard failure that would
#                                                   stall the loop
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
PREFLIGHT="$REPO_ROOT/development/scripts/devloop_pr_preflight.sh"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

STUB_BIN="$TMP/bin"
mkdir -p "$STUB_BIN"
cat > "$STUB_BIN/gh" <<'STUB'
#!/usr/bin/env bash
# Replays $GH_FIXTURE_DIR/prs.json and files/<number>.json; honours GH_FAIL_LIST.
set -euo pipefail
if [ "$1" = "pr" ] && [ "$2" = "list" ]; then
  if [ -n "${GH_FAIL_LIST:-}" ]; then
    echo "stub gh: could not reach github.com" >&2
    exit 1
  fi
  cat "${GH_FIXTURE_DIR}/prs.json"
  exit 0
fi
if [ "$1" = "pr" ] && [ "$2" = "view" ]; then
  number="$3"
  if [ -f "${GH_FIXTURE_DIR}/files/${number}.json" ]; then
    cat "${GH_FIXTURE_DIR}/files/${number}.json"
    exit 0
  fi
  exit 1
fi
echo "stub gh: unsupported invocation: $*" >&2
exit 2
STUB
chmod +x "$STUB_BIN/gh"

export PATH="$STUB_BIN:$PATH"
export GH_FIXTURE_DIR="$TMP/fixture"
mkdir -p "$GH_FIXTURE_DIR/files"

CLOSES='Closes msgmate-io/open-chat-go-ci#1207'

# --- fixture: the ci#1207 fleet -------------------------------------------
cat > "$GH_FIXTURE_DIR/prs.json" <<JSON
[
  {"number": 245, "headRefName": "chore/ci1207-canonical", "isDraft": false,
   "title": "canonical", "body": "body\n$CLOSES\n"},
  {"number": 246, "headRefName": "chore/ci1207-narrow", "isDraft": true,
   "title": "narrow subset", "body": "$CLOSES"},
  {"number": 247, "headRefName": "chore/ci1207-unique", "isDraft": false,
   "title": "carries a private-sandbox file", "body": "$CLOSES"},
  {"number": 300, "headRefName": "chore/other-ticket", "isDraft": false,
   "title": "different ticket", "body": "Closes msgmate-io/open-chat-go-ci#9999"}
]
JSON

cat > "$GH_FIXTURE_DIR/files/245.json" <<'JSON'
{"number":245,"files":["backend/api/bots/AgentDispatch.go","DEVELOPMENT.md"]}
JSON
cat > "$GH_FIXTURE_DIR/files/246.json" <<'JSON'
{"number":246,"files":["DEVELOPMENT.md"]}
JSON
cat > "$GH_FIXTURE_DIR/files/247.json" <<'JSON'
{"number":247,"files":["DEVELOPMENT.md",".forgejo/workflows/private-sandbox-tests.yaml"]}
JSON
cat > "$GH_FIXTURE_DIR/files/300.json" <<'JSON'
{"number":300,"files":["backend/main.go"]}
JSON

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# --- case 1: reuse the canonical PR, keep the unique-coverage PR -----------
out="$(bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207)"
printf '%s\n' "$out"
grep -qx 'PR=245' <<<"$out" || fail "expected the widest-coverage PR (#245) to be canonical"
grep -qx 'BRANCH=chore/ci1207-canonical' <<<"$out" || fail "expected the canonical branch name"
grep -qx 'ACTION=review-manual' <<<"$out" || fail "unique coverage must be reported as a manual-merge block"
grep -q 'KEEP=#247' <<<"$out" || fail "PR #247 carries a file the canonical PR lacks - it must be kept"
grep -qx 'MERGE_INTO=chore/ci1207-canonical' <<<"$out" \
  || fail "the manual-merge block must name the branch to merge into"
# The decision is the *last* ACTION= line: a fleet with unique coverage must not
# park the loop in a terminal review state (that is how the ci#1207 turn stalled).
grep '^ACTION=' <<<"$out" | tail -1 | grep -qx 'ACTION=push-existing' \
  || fail "the last ACTION= line must stay push-existing, got: $(grep '^ACTION=' <<<"$out" | tail -1)"
grep -q 'private-sandbox-tests.yaml' <<<"$out" || fail "the unique file must be named"
if grep -q 'KEEP=#246' <<<"$out"; then
  fail "PR #246 is a pure subset - it is a duplicate, not a KEEP"
fi

# --- case 2: ticket URL is accepted too -----------------------------------
out="$(bash "$PREFLIGHT" --ticket https://github.com/msgmate-io/open-chat-go-ci/issues/1207)"
grep -qx 'PR=245' <<<"$out" || fail "a GitHub issue URL must resolve to the same ticket"
grep -qx 'ACTION=review-manual' <<<"$out" || fail "URL form must reach the same decision"

# --- case 3: nothing open for this ticket -> open a new PR ----------------
out="$(bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#4242)"
printf '%s\n' "$out"
grep -qx 'ACTION=create-new' <<<"$out" || fail "no open PR must yield ACTION=create-new"

# --- case 4: GitHub unreachable -> still create-new, exit 0 ---------------
set +e
out="$(GH_FAIL_LIST=1 bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207 2>/dev/null)"
rc=$?
set -e
printf '%s\n' "$out"
[ "$rc" -eq 0 ] || fail "an unreachable gh must not fail the loop (rc=$rc)"
grep -qx 'ACTION=create-new' <<<"$out" || fail "unreachable gh must fall back to creating a PR"
grep -qx 'reason=gh-pr-list-failed' <<<"$out" || fail "the fallback reason must be reported"

# --- case 5: usage errors are explicit, not silent ------------------------
set +e
bash "$PREFLIGHT" >/dev/null 2>&1
rc=$?
bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207 --forge gitlab >/dev/null 2>&1
rc_bad_forge=$?
set -e
[ "$rc" -eq 2 ] || fail "missing --ticket must exit 2 (got $rc)"
[ "$rc_bad_forge" -eq 2 ] || fail "an unknown --forge must exit 2 (got $rc_bad_forge)"

# --- case 6: the self-hosted forge is read, not `gh` ----------------------
# ci#1207 was caused by the guard only ever asking `gh` (api.github.com). On
# git.msgmate.io that call fails, so "nothing open" was indistinguishable from
# "could not look" and every turn opened a sibling PR. The Forgejo reader must
# therefore reach the *same* decision from the same fleet, without `gh`.
cat > "$TMP/forgejo_list_stub.py" <<'PY'
import argparse, json, os

parser = argparse.ArgumentParser()
parser.add_argument("--repo")
parser.add_argument("--prs-out")
parser.add_argument("--files-out")
parser.add_argument("--limit", type=int, default=50)
args = parser.parse_args()
if os.environ.get("FORGEJO_FAIL"):
    raise SystemExit("stub: forge unreachable")
fixture = os.environ["GH_FIXTURE_DIR"]
with open(os.path.join(fixture, "prs.json"), encoding="utf-8") as handle:
    prs = json.load(handle)
with open(args.prs_out, "w", encoding="utf-8") as handle:
    json.dump(prs, handle)
with open(args.files_out, "w", encoding="utf-8") as handle:
    for pr in prs:
        path = os.path.join(fixture, "files", "%s.json" % pr["number"])
        entry = json.load(open(path, encoding="utf-8")) if os.path.exists(path) else {"files": []}
        handle.write(json.dumps({"number": pr["number"], "files": entry["files"]}) + "\n")
PY

out="$(DEVLOOP_FORGEJO_PR_LIST="$TMP/forgejo_list_stub.py" \
  bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207 --forge forgejo)"
printf '%s\n' "$out"
grep -qx 'forge=forgejo' <<<"$out" || fail "the Forgejo reader must be reported as the source"
grep -qx 'PR=245' <<<"$out" || fail "the Forgejo path must pick the same canonical PR"
grep -q 'KEEP=#247' <<<"$out" || fail "the Forgejo path must keep the unique-coverage PR too"

# A repository on git.msgmate.io must auto-route to Forgejo, and a github.com
# checkout must keep using `gh`.
out="$(OPEN_CHAT_GIT_PROVIDER=forgejo DEVLOOP_FORGEJO_PR_LIST="$TMP/forgejo_list_stub.py" \
  bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207)"
grep -qx 'forge=forgejo' <<<"$out" || fail "OPEN_CHAT_GIT_PROVIDER=forgejo must route to the forge"
out="$(OPEN_CHAT_GIT_PROVIDER=github bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207)"
grep -qx 'forge=github' <<<"$out" || fail "OPEN_CHAT_GIT_PROVIDER=github must keep using gh"

# --- case 7: an unreachable forge still yields create-new, exit 0 ---------
set +e
out="$(FORGEJO_FAIL=1 DEVLOOP_FORGEJO_PR_LIST="$TMP/forgejo_list_stub.py" \
  bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207 --forge forgejo 2>/dev/null)"
rc=$?
set -e
printf '%s\n' "$out"
[ "$rc" -eq 0 ] || fail "an unreachable forge must not fail the loop (rc=$rc)"
grep -qx 'ACTION=create-new' <<<"$out" || fail "unreachable forge must fall back to creating a PR"
grep -qx 'reason=forgejo-pr-list-failed' <<<"$out" || fail "the forge fallback reason must be reported"

# --- case 8: a missing Forgejo reader is reported, not silently ignored ---
set +e
out="$(DEVLOOP_FORGEJO_PR_LIST="$TMP/does-not-exist.py" \
  bash "$PREFLIGHT" --ticket msgmate-io/open-chat-go-ci#1207 --forge forgejo 2>/dev/null)"
rc=$?
set -e
[ "$rc" -eq 0 ] || fail "a missing reader must not fail the loop (rc=$rc)"
grep -qx 'reason=forgejo-pr-lister-missing' <<<"$out" || fail "a missing reader must name its reason"

echo "OK: devloop_pr_preflight.sh"
