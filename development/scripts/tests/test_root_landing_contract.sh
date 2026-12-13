#!/usr/bin/env bash
# Unit test for the server-rendered site-root landing.
#
# The root landing used to be a *client-side visual redirect*: the prerendered
# "/" page fetched /public/landing-variant in the browser and called
# navigate("/overview") for a hard navigation, behind
# OCI_PRODUCT_LANDING_PAGES_ROOT_REDIRECT. That cannot be verified with curl (the
# body is the app entry plus a JS bundle) and it renders the landing at a second
# URL.
#
# The contract pinned here is the replacement:
#   * the toggle is OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT and defaults to false;
#   * the core resolves it on the server and serves the integration's active
#     landing *document* at "/" in place (no redirect, no client navigate());
#   * the document comes from the generic public route contract
#     `GET /public/landing-root`, so the core names no integration;
#   * a signed-in visitor keeps the app entry at "/" and the app entry has the
#     stable /home path every landing page links to;
#   * the old toggle name is gone from the tree.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "${script_dir}/../../.." && pwd)"
doc="${root}/DEVELOPMENT.md"
landing_go="${root}/backend/server/landing_root.go"
routing_go="${root}/backend/server/routing.go"
middleware_go="${root}/backend/server/middleware.go"
index_page="${root}/frontend/pages/index/+Page.tsx"
home_page="${root}/frontend/pages/home/+Page.tsx"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

expect_in() {
  local file="$1" needle="$2" what="$3"
  [ -f "$file" ] || fail "$what: missing $file"
  grep -Fq -- "$needle" "$file" || fail "$what: $file does not contain: $needle"
}

expect_absent() {
  local file="$1" needle="$2" what="$3"
  if [ -f "$file" ] && grep -Fq -- "$needle" "$file"; then
    fail "$what: $file still contains: $needle"
  fi
}

[ -f "$doc" ] || fail "DEVELOPMENT.md must exist"

# 1. The documented contract, including the default.
expect_in "$doc" "OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT" "the root-landing section"
expect_in "$doc" "GET /public/landing-root" "the root-landing section"
expect_in "$doc" "/home" "the root-landing section"

# 2. The core resolves the toggle and dispatches the document in place.
expect_in "$landing_go" "OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT" "the server decision"
expect_in "$landing_go" "GET /public/landing-root" "the server decision"
expect_in "$landing_go" "shouldServeRootLanding" "the server decision"
expect_in "$routing_go" "shouldServeRootLanding" "the root handler"
expect_in "$routing_go" "serveRootLandingDocument" "the root handler"

# 3. The stable app entry is public, so a landing page can always link it.
expect_in "$middleware_go" '"/home"' "the public route list"
expect_in "$home_page" "AppEntry" "the /home app entry"

# 4. The client-side visual redirect is gone: the root page must not fetch the
#    variant metadata or navigate to the landing.
expect_absent "$index_page" "landing-variant" "the root page"
expect_absent "$index_page" "navigate(" "the root page"
expect_absent "$index_page" "isHardNavigation" "the root page"

# 5. The old toggle name must not survive anywhere in the tracked tree.
if git -C "$root" grep -q "OCI_PRODUCT_LANDING_PAGES_ROOT_REDIRECT" -- \
  ':!development/scripts/tests/test_root_landing_contract.sh'; then
  fail "OCI_PRODUCT_LANDING_PAGES_ROOT_REDIRECT is still referenced"
fi

echo "ok: root landing contract"
