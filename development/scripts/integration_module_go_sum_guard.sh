#!/usr/bin/env bash
# ci#1317: explain a private integration module that only builds inside the
# open-chat-go workspace, instead of leaking Go's
#
#   missing go.sum entry for module providing package
#   git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface
#    to add: go get git.msgmate.io/msgmate-io/open-chat-go-company-workspace
#
# at deploy time.
#
# Integration repos are materialized, not vendored, so nothing in this checkout
# can fix their module metadata - but the symptom can be made self-explanatory.
# `open-chat-go-company-workspace` shipped a bare go.mod
#
#     module git.msgmate.io/msgmate-io/open-chat-go-company-workspace
#     require git.msgmate.io/open-chat/open-chat-go-integration-interface v0.0.0
#
# with **no** `replace git.msgmate.io/open-chat/open-chat-go-integration-interface =>
# ../../go_integration_interface` and no go.sum entry for it (every other
# integration has both). It therefore resolves only while `backend/go.work` is in
# effect; the first standalone build (integration module CI, a `GOWORK=off`
# compile, the deploy image walk over the materialized integrations) failed, and
# Go blamed the consuming checkout that has no such problem instead of the
# private repository missing its metadata. These helpers name the repository, the
# unresolved requirements and the fix.
#
# Parsing is plain bash (`read` loops), not awk: go.mod/go.sum are tiny, and this
# avoids awk quirks across the BusyBox/gawk/mawk mix used by sandboxes and CI.
# The helpers are report-only and offline - no Go toolchain, no network, no
# materialization - so wiring them in can never change a build result. They are
# pinned hermetically by
# development/scripts/tests/test_integration_module_go_sum_guard.sh.

# integration_module_go_mod_module <go.mod>
#   Print the `module` path declared by <go.mod> (empty when absent/unreadable).
integration_module_go_mod_module() {
  local go_mod="${1:?integration_module_go_mod_module needs a go.mod path}"
  local line=""
  [ -f "$go_mod" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    # shellcheck disable=SC2086 # intentional word splitting of a go.mod line
    set -- $line
    if [ "${1:-}" = "module" ] && [ -n "${2:-}" ]; then
      printf '%s\n' "$2"
      return 0
    fi
  done < "$go_mod"
  return 0
}

# integration_module_go_mod_requirements <go.mod>
#   Print the module paths of the `require` directives in <go.mod>, one per line.
#   Both the single-line form (`require a v1.2.3`) and the block form
#   (`require (` ... `)`) are understood; `// indirect` rows are skipped because
#   the module itself does not import them.
integration_module_go_mod_requirements() {
  local go_mod="${1:?integration_module_go_mod_requirements needs a go.mod path}"
  local line="" in_block=0 raw=""
  [ -f "$go_mod" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    raw="$line"
    # shellcheck disable=SC2086 # intentional word splitting of a go.mod line
    set -- $line
    if [ "$in_block" -eq 1 ]; then
      if [ "${1:-}" = ")" ]; then
        in_block=0
        continue
      fi
    elif [ "${1:-}" = "require" ] && [ "${2:-}" = "(" ]; then
      in_block=1
      continue
    fi
    case "$raw" in
      *"// indirect"*) continue ;;
    esac
    if [ "$in_block" -eq 1 ]; then
      [ $# -ge 2 ] && printf '%s\n' "${1:-}"
    elif [ "${1:-}" = "require" ] && [ $# -ge 3 ] && [ -n "${2:-}" ]; then
      printf '%s\n' "$2"
    fi
  done < "$go_mod"
  return 0
}

# integration_module_has_go_sum_entry <go.sum> <module path>
#   True when <go.sum> carries an entry for <module path>, with or without the
#   `/go.mod` suffix. A missing go.sum or a missing module path fails.
integration_module_has_go_sum_entry() {
  local go_sum="${1:?integration_module_has_go_sum_entry needs a go.sum path}"
  local module="${2:?integration_module_has_go_sum_entry needs a module path}"
  local line="" first=""
  [ -f "$go_sum" ] || return 1
  [ -n "$module" ] || return 1
  while IFS= read -r line || [ -n "$line" ]; do
    # shellcheck disable=SC2086 # intentional word splitting of a go.sum line
    set -- $line
    first="${1:-}"
    if [ "$first" = "$module" ] || [ "$first" = "$module/go.mod" ]; then
      return 0
    fi
  done < "$go_sum"
  return 1
}

# integration_module_go_sum_issues <module dir>
#   Print one line per `require`d module that the private integration cannot
#   resolve on its own, i.e. that is neither pinned by a sibling `replace`
#   directive nor covered by a go.sum entry. Empty output means the module
#   carries metadata that standalone builds can resolve.
integration_module_go_sum_issues() {
  local dir="${1:?integration_module_go_sum_issues needs a module directory}"
  local go_mod="$dir/go.mod"
  local path=""
  [ -f "$go_mod" ] || return 0
  while IFS= read -r path; do
    [ -n "$path" ] || continue
    if integration_module_replaces_module "$go_mod" "$path"; then
      continue
    fi
    if integration_module_has_go_sum_entry "$dir/go.sum" "$path"; then
      continue
    fi
    printf '%s\n' "$path"
  done < <(integration_module_go_mod_requirements "$go_mod")
  return 0
}

# integration_module_go_sum_report <module dir>
#   Human-readable report for integration_module_go_sum_issues; prints nothing
#   when the module metadata resolves standalone.
integration_module_go_sum_report() {
  local dir="${1:?integration_module_go_sum_report needs a module directory}"
  local issues="" module=""
  issues="$(integration_module_go_sum_issues "$dir")"
  [ -n "$issues" ] || return 0

  module="$(integration_module_go_mod_module "$dir/go.mod")"
  [ -n "$module" ] || module="$(basename "$dir")"

  printf 'ci#1317: %s ships module metadata that only resolves inside backend/go.work\n' "$module"
  printf 'unresolved requirements (no sibling replace and no go.sum entry):\n'
  printf '%s\n' "$issues" | sed 's/^/  - /'
  cat <<'FIX'
fix in the private integration repository (this checkout is materialized, so no
change in open-chat-go can fix it): add the sibling replace directives, e.g.

  replace git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface

and commit the regenerated go.sum (`go mod tidy` inside the open-chat-go
workspace). Until then every standalone build of the module fails with
`missing go.sum entry for module providing package`.
FIX
}
