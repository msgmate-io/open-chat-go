/**
 * ci#1272: reload-while-streaming hydration rules.
 *
 * The page reload path fetches `GET /chats/{uuid}/messages/streaming`, which is
 * a throttled (1 s) snapshot of the in-flight reply. Turning that snapshot into
 * a live partial bubble needs three rulings that used to be inlined (and
 * therefore untested) in `MessagesView`:
 *
 *  1. a snapshot that stopped updating (`updated_at` older than
 *     `STREAMING_SNAPSHOT_STALE_MS`) is stale and must not render as live;
 *  2. a snapshot for a *different* `session_id` than the bubble already on
 *     screen must start a fresh bubble, never append to the stale one;
 *  3. a snapshot whose `seq` is <= the bubble's `seq` is already covered by what
 *     the client has, so it must not be re-applied (that is what duplicated
 *     text on a reload mid-stream).
 */

/** A snapshot with no update for this long is not live any more (ci#1272 item 5). */
export const STREAMING_SNAPSHOT_STALE_MS = 5 * 60 * 1000;

export interface StreamingSnapshotLike {
    session_id?: string | null;
    seq?: number | null;
    text?: string | null;
    reasoning?: unknown;
    tool_calls?: unknown;
    updated_at?: string | null;
}

export interface PartialBubbleLike {
    session_id?: string | null;
    seq?: number | null;
    text?: string | null;
}

/** Parse an RFC3339/ISO timestamp, returning NaN for anything unusable. */
function parseTimestamp(value: unknown): number {
    if (typeof value !== "string" || value.trim() === "") return Number.NaN;
    return Date.parse(value);
}

/**
 * True when the snapshot is too old to be treated as in-flight. A snapshot with
 * no (or an unparsable) `updated_at` is *not* considered stale: the backend
 * omits the field on some paths and dropping the only copy of the live reply
 * would be worse than showing a slightly old one.
 */
export function isStaleStreamingSnapshot(
    snapshot: StreamingSnapshotLike | null | undefined,
    now: number = Date.now(),
): boolean {
    if (!snapshot) return true;
    const updated = parseTimestamp(snapshot.updated_at);
    if (!Number.isFinite(updated)) return false;
    if (updated > now) return false;
    return now - updated > STREAMING_SNAPSHOT_STALE_MS;
}

/**
 * Whether a hydrated snapshot should be applied on top of the bubble that is
 * already in the store. Returns true for "no bubble yet" (the normal reload
 * case), a fresh session, or a snapshot that advanced `seq`.
 */
export function shouldApplyStreamingSnapshot(
    existing: PartialBubbleLike | null | undefined,
    snapshot: StreamingSnapshotLike | null | undefined,
): boolean {
    if (!snapshot || !snapshot.session_id) return false;
    if (isStaleStreamingSnapshot(snapshot)) return false;
    const existingSession = existing?.session_id ?? null;
    if (!existing || !existingSession) return true;
    if (existingSession !== snapshot.session_id) return true;
    const hydratedSeq = Number(existing.seq ?? 0) || 0;
    const snapshotSeq = Number(snapshot.seq ?? 0) || 0;
    return snapshotSeq > hydratedSeq;
}

/**
 * Normalise the snapshot's optional payloads. Malformed `tool_calls` /
 * `reasoning` (not an array) must not drop the rest of the snapshot, so they
 * degrade to `[]` while `text` still renders (ci#1272 item 1).
 */
export function streamingSnapshotPayload(snapshot: StreamingSnapshotLike) {
    return {
        text: typeof snapshot.text === "string" ? snapshot.text : "",
        thoughts: Array.isArray(snapshot.reasoning) ? snapshot.reasoning : [],
        tool_calls: Array.isArray(snapshot.tool_calls) ? snapshot.tool_calls : [],
        seq: Number(snapshot.seq ?? 0) || 0,
        session_id: snapshot.session_id ?? undefined,
    };
}
