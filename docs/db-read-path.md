# Read-path hygiene (ci#1284)

## GET never writes
`GET /api/v1/chats/{chat_uuid}/messages/streaming` and `GET .../messages` only
read. Stale streaming snapshots are swept by `msgmate.StartStreamingSnapshotSweeper`
(`CleanStaleStreamingMessages`), never from the request path, so a latency-critical
GET takes no write lock. `streaming_messages` is covered by
`idx_streaming_messages_updated_at` (`WHERE deleted_at IS NULL`) for the sweeper and
by `idx_streaming_messages_session_seq` for session resume.

## One snapshot per session
`streaming_messages(session_id)` is unique; a repeated stream start must upsert the
existing row instead of inserting a second live snapshot. `n_tup_upd` on the table
therefore grows with checkpoints only, not with reads.

## Projections
Hot list/scan handlers select typed projections (`messageTailColumns` and friends)
instead of `Find(&[]database.Message)`; full-row scans in hot handlers are forbidden.

## Retention interplay
Retention keeps the newest `HotMessageFloorPerChat` (default 200) messages per chat
(`MESSAGE_RETENTION_*` env knobs, see `backend/database/message_retention.go`).
Retention applies to `messages` only - `streaming_messages` rows are never part of
the retention window; they are retired exclusively by the stale-snapshot sweeper.
