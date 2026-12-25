#!/usr/bin/env bash
# Regression test for the image source-revision stamp (ci#1890).
#
# The deployment verification loop requires GET /api/version to report the
# promoted dev tip after a `[Dev promotion]` merge into `main`. HEAD at that
# moment is the promotion PR's merge commit, so the stamp resolver must select
# the merge commit's second parent (the promoted dev tip) instead of HEAD,
# while ordinary commits and non-promotion merges keep stamping HEAD.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
resolver="${repo_root}/development/scripts/resolve_source_revision.sh"
workflow="${repo_root}/.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
case_no=0

pass() { case_no=$((case_no + 1)); printf 'ok %d - %s\n' "$case_no" "$1"; }
fail() {
  case_no=$((case_no + 1))
  printf 'not ok %d - %s\n' "$case_no" "$1"
  failures=$((failures + 1))
}
assert_eq() {
  if [ "$1" = "$2" ]; then pass "$3"; else fail "$3 (expected=$1 actual=$2)"; fi
}
assert_contains() {
  case "$1" in
    *"$2"*) pass "$3" ;;
    *) fail "$3 (missing: $2)" ;;
  esac
}

[ -x "$resolver" ] || { echo "not ok 1 - resolver is missing or not executable: $resolver"; exit 1; }

# Build a tiny repo with a promotion-shaped merge commit:
#   main: old-main ---- M  (M = "[Dev promotion] Promote dev -> main - dev @ <short>")
#   dev:  base -- dev1 -/
make_repo() {
  local dir="$1"
  mkdir -p "$dir"
  git -C "$dir" init -q
  git -C "$dir" config user.email test@example.com
  git -C "$dir" config user.name Test
  printf 'base\n' > "$dir/file.txt"
  git -C "$dir" add file.txt
  git -C "$dir" commit -q -m 'base'
  git -C "$dir" branch -M main
  base="$(git -C "$dir" rev-parse HEAD)"

  git -C "$dir" checkout -q -b dev
  printf 'dev\n' >> "$dir/file.txt"
  git -C "$dir" commit -q -am 'dev change (ci#1890)'
  dev_sha="$(git -C "$dir" rev-parse HEAD)"

  git -C "$dir" checkout -q main
  # main is an ancestor of dev at promotion time; --no-ff still produces the
  # two-parent promotion merge commit whose tree equals the promoted dev tree.
  old_main="$(git -C "$dir" rev-parse HEAD)"

  git -C "$dir" merge -q --no-ff dev -m "[Dev promotion] Promote dev -> main - dev @ ${dev_sha:0:7} (ci#833)"
  merge_sha="$(git -C "$dir" rev-parse HEAD)"
  merge_tree="$(git -C "$dir" rev-parse 'HEAD^{tree}')"
  dev_tree="$(git -C "$dir" rev-parse "${dev_sha}^{tree}")"
  printf '%s\n%s\n%s\n%s\n%s\n' "$old_main" "$dev_sha" "$merge_sha" "$merge_tree" "$dev_tree" > "$dir/.test-shas"
}

repo="$work/repo"
make_repo "$repo"
mapfile -t shas < "$repo/.test-shas"
old_main="${shas[0]}"
dev_sha="${shas[1]}"
merge_sha="${shas[2]}"
merge_tree="${shas[3]}"
dev_tree="${shas[4]}"

assert_eq "$merge_tree" "$dev_tree" "promotion merge tree equals promoted dev tree"

# 1. Promotion merge commit: stamp the promoted dev tip, keep the tree.
out="$(bash "$resolver" --repo "$repo")"
eval "$out"
assert_eq "$SOURCE_SHA" "$dev_sha" "promotion merge stamps promoted dev tip, not merge commit"
assert_eq "$SOURCE_TREE" "$merge_tree" "promotion merge keeps tree"
[ "$SOURCE_SHA" != "$merge_sha" ] && pass "promotion merge source_sha differs from merge commit" \
  || fail "promotion merge source_sha must not be the merge commit"

# 1b. Forgejo-wrapped promotion subject: a promotion PR merged through
# Forgejo gives HEAD the subject
#   Merge pull request '[Dev promotion] Promote dev -> main - dev @ ...' (#N) from dev into main
# The resolver must still select the second parent as the promoted dev tip.
wrapped="$work/wrapped"
mkdir -p "$wrapped"
git -C "$wrapped" init -q
git -C "$wrapped" config user.email test@example.com
git -C "$wrapped" config user.name Test
printf 'base\n' > "$wrapped/file.txt"
git -C "$wrapped" add file.txt
git -C "$wrapped" commit -q -m 'base'
git -C "$wrapped" branch -M main
git -C "$wrapped" checkout -q -b dev
printf 'dev\n' >> "$wrapped/file.txt"
git -C "$wrapped" commit -q -am 'dev change (ci#1890 wrapped)'
wrapped_dev_sha="$(git -C "$wrapped" rev-parse HEAD)"
git -C "$wrapped" checkout -q main
git -C "$wrapped" merge -q --no-ff dev -m "Merge pull request '[Dev promotion] Promote dev -> main - dev @ ${wrapped_dev_sha:0:7} (ci#833)' (#494) from dev into main"
wrapped_merge_sha="$(git -C "$wrapped" rev-parse HEAD)"
out="$(bash "$resolver" --repo "$wrapped")"
eval "$out"
assert_eq "$SOURCE_SHA" "$wrapped_dev_sha" "Forgejo-wrapped promotion merge stamps promoted dev tip"
[ "$SOURCE_SHA" != "$wrapped_merge_sha" ] && pass "Forgejo-wrapped promotion source_sha differs from merge commit" \
  || fail "Forgejo-wrapped promotion source_sha must not be the merge commit"

# 2. Normal non-promotion merge: HEAD is still stamped.
git -C "$repo" checkout -q main
printf 'side\n' > "$repo/side.txt"
git -C "$repo" add side.txt
git -C "$repo" commit -q -m 'side branch base'
git -C "$repo" checkout -q -b side
printf 'side2\n' > "$repo/side2.txt"
git -C "$repo" add side2.txt
git -C "$repo" commit -q -m 'side work'
git -C "$repo" checkout -q main
git -C "$repo" merge -q --no-ff side -m 'Merge branch side'
ordinary_merge="$(git -C "$repo" rev-parse HEAD)"
ordinary_tree="$(git -C "$repo" rev-parse 'HEAD^{tree}')"
out="$(bash "$resolver" --repo "$repo")"
eval "$out"
assert_eq "$SOURCE_SHA" "$ordinary_merge" "ordinary merge stamps HEAD"
assert_eq "$SOURCE_TREE" "$ordinary_tree" "ordinary merge keeps HEAD tree"

# 3. Plain single-parent commit: HEAD is stamped.
git -C "$repo" checkout -q main
printf 'plain\n' > "$repo/plain.txt"
git -C "$repo" add plain.txt
git -C "$repo" commit -q -m 'plain commit'
plain_sha="$(git -C "$repo" rev-parse HEAD)"
plain_tree="$(git -C "$repo" rev-parse 'HEAD^{tree}')"
out="$(bash "$resolver" --repo "$repo")"
eval "$out"
assert_eq "$SOURCE_SHA" "$plain_sha" "plain commit stamps HEAD"
assert_eq "$SOURCE_TREE" "$plain_tree" "plain commit keeps HEAD tree"

# 4. Shallow clone of the promotion merge still resolves the dev parent from the
#    commit header (the runner checkout can be shallow).
git -C "$repo" checkout -q "$merge_sha"
git -C "$repo" branch -f promo-shallow "$merge_sha"
shallow="$work/shallow"
git clone -q --depth=1 --branch promo-shallow "file://${repo}" "$shallow"
out="$(bash "$resolver" --repo "$shallow")"
eval "$out"
assert_eq "$SOURCE_SHA" "$dev_sha" "shallow promotion checkout stamps promoted dev tip"
assert_eq "$SOURCE_TREE" "$merge_tree" "shallow promotion checkout keeps tree"

# 5. No git checkout: fall back to the caller-provided SHA via --fallback-sha.
not_repo="$work/not-a-repo"
mkdir -p "$not_repo"
out="$(bash "$resolver" --repo "$not_repo" --fallback-sha "$dev_sha")"
eval "$out"
assert_eq "$SOURCE_SHA" "$dev_sha" "missing checkout falls back to provided sha"
assert_eq "$SOURCE_TREE" "" "missing checkout leaves tree empty"

# 6. The workflow must actually use the resolver in both stamping steps, not
#    fall back to `git rev-parse HEAD` directly.
wf="$(cat "$workflow")"
resolver_refs="$(grep -c 'development/scripts/resolve_source_revision.sh' "$workflow" || true)"
if [ "$resolver_refs" -ge 2 ]; then
  pass "workflow invokes resolve_source_revision.sh in both image metadata steps"
else
  fail "workflow invokes resolve_source_revision.sh fewer than twice (found ${resolver_refs})"
fi
if printf '%s\n' "$wf" | grep -q 'SOURCE_SHA="$(git rev-parse HEAD'; then
  fail "workflow must not stamp HEAD directly (missing promotion-dev resolution)"
else
  pass "workflow no longer stamps HEAD directly"
fi
assert_contains "$wf" 'OPEN_CHAT_SOURCE_SHA=${{ steps.image.outputs.source_sha }}' \
  "workflow passes resolved source_sha into image builds"

if [ "$failures" -ne 0 ]; then
  printf '\ntest_resolve_source_revision: FAILED (%d/%d)\n' "$failures" "$case_no" >&2
  exit 1
fi
printf '\ntest_resolve_source_revision: OK (%d checks)\n' "$case_no"
