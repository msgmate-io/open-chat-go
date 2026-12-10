#!/usr/bin/env bash
# Forgejo REST API helper for CI workflows.
#
# Source this from a workflow step (after actions/checkout) instead of
# hand-rolling curl + Authorization headers per call site:
#
#   source development/scripts/forgejo-api.sh
#   forgejo_comment_upsert "open-chat/open-chat-go" 20 \
#     "<!-- open-chat-pr-ci-progress -->" "$body"
#
# Token resolution order:
#   1. $CI_FORGEJO_TOKEN - the name workflows bind a cross-repo credential to.
#      The runner injects its own $FORGEJO_TOKEN for its internal API access,
#      so a job-level (or even step-level, on older runner versions) binding of
#      that name is silently replaced by a token that cannot see other
#      repositories - which surfaced as HTTP 404 "The target couldn't be found"
#      from dispatch/run lookups against the private CI repository (ci#1208).
#   2. $FORGEJO_TOKEN
#   3. the 0600 token file written by git-credentials.sh
#      (${RUNNER_TEMP}/git-credentials-forgejo)
#   4. $FORGEJO_TOKEN_FILE
# The token is only ever sent in the Authorization header, never in a URL.
#
# Server resolution: $FORGEJO_SERVER_URL, else $GITHUB_SERVER_URL (Forgejo
# sets it for us), else https://git.msgmate.io.
#
# All functions print the raw response body on stdout. On a failed request
# they print a ::error:: line with the HTTP status and response body to
# stderr and return non-zero (after $FORGEJO_API_RETRIES attempts for
# network errors and 5xx/429).

set -euo pipefail

: "${FORGEJO_SERVER_URL:=${GITHUB_SERVER_URL:-https://git.msgmate.io}}"
: "${FORGEJO_API_RETRIES:=3}"
: "${FORGEJO_API_RETRY_DELAY:=2}"

forgejo_token() {
  if [ -n "${CI_FORGEJO_TOKEN:-}" ]; then
    printf '%s' "$CI_FORGEJO_TOKEN"
    return 0
  fi
  # Comment/issue steps bind COMMENT_TOKEN (the bot account that authors the
  # progress comments). Use it so the helper edits and deletes the comments it
  # actually owns; the runner's own token gets 403 on another identity's
  # comment (ci#1208).
  if [ -n "${COMMENT_TOKEN:-}" ]; then
    printf '%s' "$COMMENT_TOKEN"
    return 0
  fi
  if [ -n "${FORGEJO_TOKEN:-}" ]; then
    printf '%s' "$FORGEJO_TOKEN"
    return 0
  fi
  local file="${FORGEJO_TOKEN_FILE:-${RUNNER_TEMP:-/tmp}/git-credentials-forgejo}"
  if [ -r "$file" ]; then
    cat "$file"
  fi
}

# forgejo_request METHOD PATH [JSON-BODY]
# Prints the response body. Retries network errors and 5xx/429 up to
# $FORGEJO_API_RETRIES attempts; on a final failure prints an ::error:: line
# with the HTTP status and response body to stderr and returns non-zero.
forgejo_request() {
  local method="$1" path="$2" body="${3:-}"
  local token attempt code response_file err_file
  token="$(forgejo_token)"
  if [ -z "$token" ]; then
    echo "::error::forgejo-api: no Forgejo token (set FORGEJO_TOKEN or write ${RUNNER_TEMP:-/tmp}/git-credentials-forgejo)" >&2
    return 1
  fi
  response_file="$(mktemp)"
  err_file="$(mktemp)"
  attempt=1
  while :; do
    code="$(curl -sS --connect-timeout 10 --max-time 60 \
      -o "$response_file" -w '%{http_code}' \
      -X "$method" \
      -H "Authorization: Bearer ${token}" \
      -H 'Accept: application/json' \
      ${body:+-H 'Content-Type: application/json'} \
      ${body:+--data-binary} ${body:+@-} <<< "${body:-}" \
      "${FORGEJO_SERVER_URL}/api/v1/${path#/}" 2>"$err_file")" || code="000"
    if { [ "$code" -ge 200 ] && [ "$code" -lt 300 ]; }; then
      cat "$response_file"
      rm -f "$response_file" "$err_file"
      return 0
    fi
    if [ "$code" = "000" ] || [ "$code" -ge 500 ] || [ "$code" = "429" ]; then
      if [ "$attempt" -lt "$FORGEJO_API_RETRIES" ]; then
        sleep "$FORGEJO_API_RETRY_DELAY"
        attempt=$((attempt + 1))
        continue
      fi
    fi
    echo "::error::forgejo-api: ${method} ${path} failed (HTTP ${code}): $(head -c 400 "$response_file" 2>/dev/null || true)" >&2
    if [ -s "$err_file" ]; then
      head -c 400 "$err_file" >&2
    fi
    rm -f "$response_file" "$err_file"
    return 1
  done
}

forgejo_api_get() { forgejo_request GET "$1"; }
forgejo_api_post() { forgejo_request POST "$1" "${2:-}"; }
forgejo_api_patch() { forgejo_request PATCH "$1" "${2:-}"; }
forgejo_api_delete() { forgejo_request DELETE "$1"; }

# forgejo_api_get_url URL -> response body.
# Accepts a full URL (absolute server URL including the /api/v1 prefix) so
# call sites that build GitHub-shaped URLs keep working unchanged.
forgejo_api_get_url() {
  local url="$1"
  url="${url#"$FORGEJO_SERVER_URL"}"
  url="${url#/api/v1}"
  forgejo_api_get "$url"
}

# forgejo_comment_list REPO INDEX
forgejo_comment_list() {
  forgejo_api_get "repos/$1/issues/$2/comments?limit=100"
}

# forgejo_comment_find REPO INDEX MARKER -> comment id (empty when absent)
forgejo_comment_find() {
  forgejo_comment_list "$1" "$2" |
    jq -r --arg m "$3" '[.[] | select((.body // "") | contains($m))][0].id // ""'
}

# forgejo_comment_body REPO INDEX MARKER -> body (empty when absent)
forgejo_comment_body() {
  forgejo_comment_list "$1" "$2" |
    jq -r --arg m "$3" '[.[] | select((.body // "") | contains($m))][0].body // ""'
}

# forgejo_comment_edit REPO COMMENT_ID BODY
# A marker comment written by a *different* identity (the runner's own
# `forgejo-actions` author, or a bot account replaced by another token) cannot
# be edited by the current token: Forgejo answers HTTP 403. That must never fail
# a run - a stale progress comment is harmless - so post an equivalent comment
# on the same issue instead (ci#1208).
forgejo_comment_edit() {
  if forgejo_api_patch "repos/$1/issues/comments/$2" "$(jq -n --arg body "$3" '{body: $body}')" >/dev/null 2>/tmp/forgejo-comment-edit.err; then
    return 0
  fi
  local issue
  issue="$(forgejo_api_get "repos/$1/issues/comments/$2" 2>/dev/null | jq -r '.issue.number // .issue_url // ""' | sed 's#.*/##' || true)"
  if [ -n "$issue" ]; then
    echo "::warning::could not edit comment $2 (another identity owns it); posting a new comment on #$issue instead" >&2
    forgejo_comment_add "$1" "$issue" "$3" >/dev/null
    return 0
  fi
  # Last resort: never fail a run over a cosmetic comment update.
  echo "::warning::could not edit comment $2 and could not resolve its issue; leaving it unchanged" >&2
  return 0
}

# forgejo_comment_add REPO INDEX BODY -> comment id
forgejo_comment_add() {
  forgejo_api_post "repos/$1/issues/$2/comments" "$(jq -n --arg body "$3" '{body: $body}')" |
    jq -r '.id // ""'
}

# forgejo_comment_upsert REPO INDEX MARKER BODY
# Edits the existing comment containing MARKER, or creates it. A marker comment
# written by another identity (the runner's own `forgejo-actions` author, or a
# previous bot account) cannot be edited by the current token (HTTP 403); fall
# back to posting a fresh comment with the same marker instead of failing the
# run on a stale-comment permission error (ci#1208).
forgejo_comment_upsert() {
  local repo="$1" index="$2" marker="$3" body="$4" id
  id="$(forgejo_comment_find "$repo" "$index" "$marker")"
  if [ -n "$id" ]; then
    if forgejo_comment_edit "$repo" "$id" "$body"; then
      return 0
    fi
    echo "::warning::could not edit comment ${id}; posting a new progress comment instead" >&2
  fi
  forgejo_comment_add "$repo" "$index" "$body" >/dev/null
}

# forgejo_comment_delete REPO INDEX MARKER (no-op when absent)
forgejo_comment_delete() {
  local repo="$1" index="$2" marker="$3" id
  id="$(forgejo_comment_find "$repo" "$index" "$marker")"
  if [ -n "$id" ]; then
    forgejo_api_delete "repos/$repo/issues/comments/$id" >/dev/null
  fi
}

# forgejo_labels_list REPO INDEX -> newline-separated label names
forgejo_labels_list() {
  forgejo_api_get "repos/$1/issues/$2/labels?limit=100" | jq -r '.[].name'
}

# forgejo_labels_add REPO INDEX CSV
forgejo_labels_add() {
  forgejo_api_post "repos/$1/issues/$2/labels" \
    "$(jq -n --arg labels "$3" '{labels: ($labels | split(",") | map(select(length > 0)))}')" >/dev/null
}

# forgejo_labels_remove REPO INDEX CSV
forgejo_labels_remove() {
  local repo="$1" index="$2" name
  local IFS=','
  for name in $3; do
    [ -n "$name" ] || continue
    forgejo_api_delete "repos/$repo/issues/$index/labels/$name" >/dev/null || true
  done
}

# forgejo_dispatch_payload REPO WORKFLOW_FILE PAYLOAD_JSON
# Like forgejo_dispatch but takes a ready-made {"ref": ..., "inputs": ...}
# body (workflows build their payloads with jq from several variables).
forgejo_dispatch_payload() {
  local repo="$1" workflow="$2" payload="$3"
  local token code body_file err_file
  token="$(forgejo_token)"
  if [ -z "$token" ]; then
    echo "forgejo-api: no Forgejo token (set FORGEJO_TOKEN or write ${RUNNER_TEMP:-/tmp}/git-credentials-forgejo)" >&2
    return 1
  fi
  body_file="$(mktemp)"
  err_file="$(mktemp)"
  code="$(curl -sS --connect-timeout 10 --max-time 60 \
    -o "$body_file" -w '%{http_code}' \
    -X POST \
    -H "Authorization: Bearer ${token}" \
    -H 'Accept: application/json' \
    -H 'Content-Type: application/json' \
    --data-binary "$payload" \
    "${FORGEJO_SERVER_URL}/api/v1/repos/$repo/actions/workflows/$workflow/dispatches" 2>"$err_file")" || code="000"
  if { [ "$code" -ge 200 ] && [ "$code" -lt 300 ]; }; then
    rm -f "$body_file" "$err_file"
    return 0
  fi
  echo "forgejo-api: dispatch of $workflow in $repo rejected (HTTP ${code}):" >&2
  head -c 400 "$body_file" >&2 || true
  [ -s "$err_file" ] && head -c 400 "$err_file" >&2 || true
  rm -f "$body_file" "$err_file"
  return 1
}

# forgejo_dispatch REPO WORKFLOW_FILE REF JSON_INPUTS
# Builds the {"ref": ..., "inputs": ...} body and dispatches. A rejected
# dispatch prints a plain (non-::error::) reason plus the response body to
# stderr and returns non-zero, so tolerant call sites can downgrade it to a
# warning. Dispatch is not retried: a duplicate dispatch would double-run
# workflows.
forgejo_dispatch() {
  local repo="$1" workflow="$2" ref="$3" inputs="${4:-{\}}"
  forgejo_dispatch_payload "$repo" "$workflow" \
    "$(jq -n --arg ref "$ref" --argjson inputs "$inputs" '{ref: $ref, inputs: $inputs}')"
}

# forgejo_runs_list REPO QUERY -> run list JSON array (query e.g.
# 'workflow_id=x&limit=30'); the endpoint wraps results in .workflow_runs.
forgejo_runs_list() {
  forgejo_api_get "repos/$1/actions/runs?$2" | jq '.workflow_runs'
}

# forgejo_run_get REPO RUN_ID -> run JSON
forgejo_run_get() {
  forgejo_api_get "repos/$1/actions/runs/$2"
}

# forgejo_tasks_list REPO [RUN_NUMBER] [QUERY] -> task list JSON.
# The tasks endpoint ignores limit/pagination server-side, so a run_number
# argument filters client-side (run_number is the run's index_in_repo).
forgejo_tasks_list() {
  local repo="$1" run_number="${2:-}" query="${3:-}"
  local json
  json="$(forgejo_api_get "repos/$repo/actions/tasks?$query")"
  if [ -n "$run_number" ]; then
    jq --argjson rn "$run_number" '[.workflow_runs[]? | select(.run_number == $rn)]' <<< "$json"
  else
    jq '.workflow_runs' <<< "$json"
  fi
}

# forgejo_wait_task REPO RUN_NUMBER TASK_NAME_REGEX TIMEOUT_SECONDS [INTERVAL]
# Polls the tasks endpoint until a task with a matching name reaches a
# terminal status (success/failure/cancelled/skipped). Prints the final
# status; returns non-zero on timeout or failure/cancelled.
forgejo_wait_task() {
  local repo="$1" run_number="$2" pattern="$3" timeout="$4" interval="${5:-10}"
  local deadline status line
  deadline=$(( $(date +%s) + timeout ))
  while :; do
    status="$(forgejo_tasks_list "$repo" "$run_number" |
      jq -r --arg re "$pattern" '[.[] | select(.name | test($re))][0].status // ""')"
    case "$status" in
      success|failure|cancelled|skipped)
        printf '%s' "$status"
        [ "$status" = "success" ] || [ "$status" = "skipped" ] && return 0
        return 1
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "::error::forgejo-api: timed out after ${timeout}s waiting for task matching '$pattern' in run $run_number" >&2
      return 1
    fi
    sleep "$interval"
  done
}
