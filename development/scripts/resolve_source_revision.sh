#!/usr/bin/env bash
# Resolve the build-provenance stamp for the current checkout (ci#1870, ci#1890).
#
# On a `main <- dev` promotion the checked-out HEAD is the promotion PR's merge
# commit, not the promoted `dev` tip. Stamping HEAD would make /api/version
# report the merge commit, so a deployment-check loop cannot tell which `dev`
# commit is live. For a promotion merge commit we stamp the promoted `dev` tip
# (the merge commit's second parent) instead; every other revision (PR heads,
# ordinary commits, non-promotion merges) still stamps HEAD.
#
# Emits shell assignments on stdout:
#   SOURCE_SHA='<full sha>'
#   SOURCE_TREE='<full tree sha>'
#
# Usage: resolve_source_revision.sh [--repo DIR] [--fallback-sha SHA]
set -euo pipefail

repo="."
fallback_sha=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --repo)
      repo="${2:?--repo requires a directory}"
      shift 2
      ;;
    --fallback-sha)
      fallback_sha="${2:-}"
      shift 2
      ;;
    *)
      echo "resolve_source_revision.sh: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

source_sha=""
source_tree=""

if git -C "$repo" rev-parse --git-dir >/dev/null 2>&1; then
  source_sha="$(git -C "$repo" rev-parse --verify HEAD 2>/dev/null || true)"
  source_tree="$(git -C "$repo" rev-parse --verify 'HEAD^{tree}' 2>/dev/null || true)"

  if [ -n "$source_sha" ]; then
    subject="$(git -C "$repo" log -1 --format=%s HEAD 2>/dev/null || true)"
    case "$subject" in
      *'[Dev promotion] Promote dev -> main'*)
        # Forgejo wraps a merged promotion PR's subject as
        # "Merge pull request '[Dev promotion] Promote dev -> main ...' (#N)
        # from dev into main", while some hosts keep the marker directly as the
        # subject; match the marker anywhere. Read the raw commit header rather
        # than `HEAD^2` so this also works in a shallow (depth=1) checkout where
        # the parent object itself is absent. A promotion merge commit has two
        # parent lines: old main, then dev tip.
        promoted_sha="$(git -C "$repo" cat-file -p HEAD 2>/dev/null \
          | awk '/^parent / { n++; if (n == 2) { print $2; exit } }')"
        if [ -n "$promoted_sha" ]; then
          source_sha="$promoted_sha"
        fi
        ;;
    esac
  fi
fi

if [ -z "$source_sha" ] && [ -n "$fallback_sha" ]; then
  source_sha="$fallback_sha"
fi

printf "SOURCE_SHA='%s'\n" "$source_sha"
printf "SOURCE_TREE='%s'\n" "$source_tree"
