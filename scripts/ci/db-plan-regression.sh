#!/usr/bin/env bash
# ci#1284 - EXPLAIN regression gate for the pinned read-path queries.
#
# Seeds a fixed-size Postgres fixture (~50k messages / 300 chats), runs
# `EXPLAIN (ANALYZE, FORMAT JSON)` on the four pinned queries below and fails if
#   * a query regresses to a Seq Scan over messages/streaming_messages (the
#     fixture is big enough that an index must be picked), or
#   * its total plan cost more than doubles versus baseline.json.
# Every run writes query_N.plan.json + plans.json to ARTIFACT_DIR so CI publishes
# them as a per-run artifact.
#
# Usage: DATABASE_URL=postgres://... scripts/ci/db-plan-regression.sh [--update-baseline]
# Only ever point DATABASE_URL at a throwaway database.
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BASELINE="$DIR/db-plan/baseline.json"
ARTIFACT_DIR="${ARTIFACT_DIR:-$DIR/db-plan/out}"
CHATS="${DB_PLAN_CHATS:-300}"
PER_CHAT="${DB_PLAN_MESSAGES_PER_CHAT:-167}"
FACTOR="${DB_PLAN_COST_FACTOR:-2}"
UPDATE=0
[ "${1:-}" = "--update-baseline" ] && UPDATE=1

fail() { echo "db-plan-regression: FAIL - $*" >&2; exit 1; }
command -v psql >/dev/null || fail "psql not found"
command -v jq >/dev/null || fail "jq not found"
: "${DATABASE_URL:?DATABASE_URL must point at a disposable Postgres database}"
mkdir -p "$ARTIFACT_DIR" "$DIR/db-plan"
PLANS="$ARTIFACT_DIR/plans.json"; : >"$PLANS"

# Pinned queries, kept in sync with the Go builders in backend/api/chats:
# ListMessages.go, ActionTasks.go (messageTailColumns), InteractionStatus.go and
# the streaming session-resume lookup in StreamingMessage.go.
names=(messages_list action_tasks_batch status_tail streaming_get)
sqls=(
"SELECT id, uuid, chat_id, created_at, updated_at, read_at, sender_id, receiver_id, data_type, text, tool_calls, meta_data FROM messages WHERE deleted_at IS NULL AND chat_id = 1 ORDER BY created_at DESC, id DESC LIMIT 50"
"SELECT id, uuid, chat_id, created_at, meta_data, tool_calls, text FROM messages WHERE deleted_at IS NULL AND chat_id = 1 ORDER BY created_at DESC, id DESC LIMIT 10"
"SELECT id, chat_id, created_at, data_type, sender_id, tool_calls, meta_data FROM messages WHERE deleted_at IS NULL AND chat_id = 1 ORDER BY created_at DESC, id DESC LIMIT 25"
"SELECT id, uuid, chat_id, session_id, seq, text, updated_at FROM streaming_messages WHERE session_id = 'fixture-session-7' AND deleted_at IS NULL ORDER BY seq DESC LIMIT 1"
)

psql_run() { psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -qAt "$@"; }

seed() {
  echo "db-plan-regression: seeding $CHATS chats x $PER_CHAT messages"
  psql_run -f "$DIR/db-plan/fixture.sql" -v chats="$CHATS" -v per_chat="$PER_CHAT" >/dev/null
}

collect() {
  local i name sql plan
  for i in "${!names[@]}"; do
    name="${names[$i]}"; sql="${sqls[$i]}"
    plan="$(psql_run -c "EXPLAIN (ANALYZE, FORMAT JSON) $sql")"
    printf '%s\n' "$plan" >"$ARTIFACT_DIR/$name.plan.json"
    printf '%s\n' "$plan" | jq -c --arg name "$name" --arg sql "$sql" \
      '{name:$name, sql:$sql, cost:(.[0].Plan["Total Cost"] // 0),
        seq_scan:([.. | objects | .["Node Type"]? // empty | select(tostring | test("Seq Scan"))] | length)}' \
      >>"$PLANS"
  done
}

seed; collect

if [ "$UPDATE" = 1 ]; then
  jq -s '.' "$PLANS" >"$BASELINE"
  echo "db-plan-regression: wrote candidate baseline $BASELINE - review and commit it"
  exit 0
fi

rc=0
while IFS= read -r row; do
  name="$(jq -r .name <<<"$row")"; cost="$(jq -r .cost <<<"$row")"; seqs="$(jq -r .seq_scan <<<"$row")"
  [ "$seqs" != 0 ] && { echo "db-plan-regression: $name uses a Seq Scan at fixture size" >&2; rc=1; }
  base="$(jq -r --arg n "$name" 'map(select(.name==$n))[0].cost // empty' "$BASELINE" 2>/dev/null || true)"
  if [ -n "$base" ]; then
    awk -v b="$base" -v c="$cost" -v f="$FACTOR" -v n="$name" 'BEGIN {
      if (c + 0 > b * f + 0 && c + 0 > 1) { printf "db-plan-regression: %s cost %s > %sx baseline %s\n", n, c, f, b > "/dev/stderr"; exit 1 } }' || rc=1
  fi
done <"$PLANS"

[ "$rc" = 0 ] || fail "pinned query plan regression (see $ARTIFACT_DIR)"
echo "db-plan-regression: OK - plans written to $ARTIFACT_DIR"
