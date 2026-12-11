package database

// read-path hygiene indexes (ci#1284).
//
// These support the read paths that previously wrote or over-read:
//   - the streaming snapshot GET now orders by updated_at, and stale snapshot
//     cleanup runs only in the background sweeper, so the sweeper needs an
//     index on updated_at instead of a full-table predicate;
//   - streaming_messages(session_id) is unique among live snapshots, so a
//     duplicated stream start cannot leave two concurrent snapshots for one
//     session.
//
// The unique index is a partial index: it only covers live rows of real
// sessions (deleted_at IS NULL and a non-empty session id). The predicate is
// deliberately narrower than the column so that history can never block a
// restart: rows removed by the stale-snapshot sweeper/dispose are hard-deleted,
// but any row that is soft-deleted (chat deletion cascades, manual cleanup) must
// not keep a session occupied either. Postgres and sqlite both support partial
// indexes, and gorm's soft delete always sets deleted_at, so the predicate is
// exactly the visibility the read paths use.
var readPathHygieneIndexes = []indexStatement{
	{
		Name:  "idx_streaming_messages_updated_at",
		Table: "streaming_messages",
		SQL:   "CREATE INDEX IF NOT EXISTS idx_streaming_messages_updated_at ON streaming_messages(updated_at)",
		Why:   "background stale-snapshot sweeper (ci#1284): range scan on updated_at instead of a full table scan",
	},
	{
		Name:  "idx_streaming_messages_updated_at_live",
		Table: "streaming_messages",
		SQL: "CREATE INDEX IF NOT EXISTS idx_streaming_messages_updated_at_live " +
			"ON streaming_messages(updated_at) WHERE deleted_at IS NULL",
		Why: "partial variant for sweeper passes that only consider live snapshots (ci#1284)",
	},
	{
		Name:  "idx_streaming_messages_session_id_unique",
		Table: "streaming_messages",
		SQL: "CREATE UNIQUE INDEX IF NOT EXISTS idx_streaming_messages_session_id_unique " +
			"ON streaming_messages(session_id) WHERE deleted_at IS NULL AND session_id <> ''",
		// Existing databases may already carry duplicate live rows (the
		// historical start path always inserted). Soft-delete every row of a
		// duplicated session except the newest one so the unique index can be
		// built; the start path then resumes the surviving row. Soft-deleting
		// (instead of hard-deleting) keeps the historical rows inspectable and
		// makes the pass idempotent.
		DedupeSQL: "UPDATE streaming_messages SET deleted_at = CURRENT_TIMESTAMP " +
			"WHERE deleted_at IS NULL AND session_id <> '' AND id NOT IN (" +
			"SELECT MAX(id) FROM streaming_messages WHERE deleted_at IS NULL AND session_id <> '' GROUP BY session_id)",
		Why: "a duplicated stream start must not create two live snapshots for one session (ci#1284)",
	},
}

// ensureIndexStatements returns every index the server maintains: the original
// hot-path set plus the read-path hygiene additions.
func ensureIndexStatements() []indexStatement {
	all := make([]indexStatement, 0, len(hotPathIndexes)+len(readPathHygieneIndexes))
	all = append(all, hotPathIndexes...)
	all = append(all, readPathHygieneIndexes...)
	return all
}
