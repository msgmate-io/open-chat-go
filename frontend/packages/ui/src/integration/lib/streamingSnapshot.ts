// Streaming snapshot hydration helpers (ci#1272).
//
// A page reload (or a socket reconnect) while a bot reply is still streaming
// must rehydrate the in-flight message from
// `GET /api/v1/chats/{uuid}/messages/streaming` and then continue live from the
// websocket without duplicating text. The helpers below are deliberately pure
// so the merge rules (seq/session dedupe, staleness, poll lifecycle, tolerant
// tool-call parsing) can be unit tested without a browser or a server.

/** Poll cadence used while the socket is down and the interaction is active. */
export const STREAMING_SNAPSHOT_POLL_INTERVAL_MS = 3000;

/**
 * A snapshot that has not been refreshed for this long is not live any more:
 * the persister refreshes roughly once per second while chunks arrive, so a
 * five minute gap means the stream died (worker crash, lost job) and the row
 * is about to be cleaned up server side.
 */
export const STREAMING_SNAPSHOT_STALE_AFTER_MS = 5 * 60 * 1000;

export interface HydratedStreamingSnapshot {
    session_id: string;
    sender_uuid: string;
    text: string;
    reasoning: string[];
    tool_calls: unknown[];
    seq: number;
    /** Unix epoch milliseconds, or null when the payload had no usable timestamp. */
    updated_at: number | null;
}

export interface StreamingSnapshotInput {
    session_id?: unknown;
    sender_uuid?: unknown;
    text?: unknown;
    reasoning?: unknown;
    tool_calls?: unknown;
    seq?: unknown;
    updated_at?: unknown;
}

function parseTimestamp(value: unknown): number | null {
    if (typeof value === 'number' && Number.isFinite(value)) {
        return value;
    }
    if (typeof value === 'string' && value.trim() !== '') {
        const parsed = Date.parse(value);
        return Number.isNaN(parsed) ? null : parsed;
    }
    return null;
}

/**
 * Tool calls are stored as JSON blobs and may arrive as already-decoded
 * objects, as JSON strings, or (after a failed marshal) as garbage. A bad entry
 * is skipped on its own: it must never drop the text, reasoning or the other
 * tool calls from the snapshot.
 */
export function parseStreamingToolCalls(value: unknown): unknown[] {
    if (!Array.isArray(value)) {
        return [];
    }
    const parsed: unknown[] = [];
    for (const entry of value) {
        if (entry === null || entry === undefined) {
            continue;
        }
        if (typeof entry === 'string') {
            const trimmed = entry.trim();
            if (trimmed === '') {
                continue;
            }
            try {
                parsed.push(JSON.parse(trimmed));
            } catch {
                // malformed tool-call JSON: keep the rest of the snapshot
                continue;
            }
            continue;
        }
        parsed.push(entry);
    }
    return parsed;
}

/** Reasoning chunks are strings; tolerate a bare string and drop non-strings. */
export function parseStreamingReasoning(value: unknown): string[] {
    if (typeof value === 'string') {
        return value === '' ? [] : [value];
    }
    if (!Array.isArray(value)) {
        return [];
    }
    return value.filter((entry): entry is string => typeof entry === 'string');
}

/**
 * Normalises the `messages/streaming` payload (or a hydrated cache entry) into
 * a snapshot. Returns null for anything that is not an object, so callers can
 * treat "no snapshot" and "garbage snapshot" identically.
 */
export function parseStreamingSnapshot(raw: unknown): HydratedStreamingSnapshot | null {
    if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) {
        return null;
    }
    const input = raw as StreamingSnapshotInput;
    return {
        session_id: typeof input.session_id === 'string' ? input.session_id : '',
        sender_uuid: typeof input.sender_uuid === 'string' ? input.sender_uuid : '',
        text: typeof input.text === 'string' ? input.text : '',
        reasoning: parseStreamingReasoning(input.reasoning),
        tool_calls: parseStreamingToolCalls(input.tool_calls),
        seq: typeof input.seq === 'number' && Number.isFinite(input.seq) ? input.seq : 0,
        updated_at: parseTimestamp(input.updated_at),
    };
}

/**
 * Staleness for a bubble that was built from live deltas: a missing timestamp
 * means "fresh" (the delta that created it just arrived), an old one means the
 * stream died while we were not looking.
 */
export function isStaleUpdatedAt(
    updatedAt: number | null | undefined,
    now: number = Date.now(),
    maxAgeMs: number = STREAMING_SNAPSHOT_STALE_AFTER_MS,
): boolean {
    if (typeof updatedAt !== 'number' || !Number.isFinite(updatedAt)) {
        return false;
    }
    return now - updatedAt > maxAgeMs;
}

/**
 * Staleness for a rehydrated snapshot: without a usable `updated_at` we cannot
 * prove the stream is alive, so the snapshot must not render as live.
 */
export function isHydratedSnapshotStale(
    snapshot: HydratedStreamingSnapshot | null | undefined,
    now: number = Date.now(),
    maxAgeMs: number = STREAMING_SNAPSHOT_STALE_AFTER_MS,
): boolean {
    if (!snapshot) {
        return true;
    }
    if (typeof snapshot.updated_at !== 'number' || !Number.isFinite(snapshot.updated_at)) {
        return true;
    }
    return now - snapshot.updated_at > maxAgeMs;
}

/**
 * The hydration entry point used by the chat view: drops stale snapshots (they
 * must not render as live) and returns the rest untouched.
 */
export function hydrateStreamingSnapshot(
    raw: unknown,
    now: number = Date.now(),
    maxAgeMs: number = STREAMING_SNAPSHOT_STALE_AFTER_MS,
): HydratedStreamingSnapshot | null {
    const snapshot = parseStreamingSnapshot(raw);
    if (!snapshot) {
        return null;
    }
    if (isHydratedSnapshotStale(snapshot, now, maxAgeMs)) {
        return null;
    }
    return snapshot;
}

/** Snapshot shape expected by the partial-message store. */
export function toPartialMessage(snapshot: HydratedStreamingSnapshot): {
    text: string;
    thoughts: string[];
    tool_calls: unknown[];
    session_id: string;
    seq: number;
    updated_at: number;
} {
    return {
        text: snapshot.text,
        thoughts: snapshot.reasoning,
        tool_calls: snapshot.tool_calls,
        session_id: snapshot.session_id,
        seq: snapshot.seq,
        updated_at: snapshot.updated_at ?? Date.now(),
    };
}

export type StreamingDeltaDecision = 'drop' | 'append' | 'restart';

/**
 * Decides what to do with an incoming partial delta given the bubble currently
 * rendered for the chat:
 *
 *  - `drop`    the delta was already included in a hydrated snapshot (same
 *              session, `seq` at or below the hydrated seq),
 *  - `restart` the delta belongs to a different (new) session, or the rendered
 *              bubble is stale, so it must start a fresh bubble instead of
 *              appending to the stale one,
 *  - `append`  the ordinary live path.
 */
export function decideStreamingDelta(
    current:
        | { session_id?: string | null; seq?: number | null; updated_at?: number | null }
        | null
        | undefined,
    delta: { session_id?: string | null; seq?: number | null },
    now: number = Date.now(),
    maxAgeMs: number = STREAMING_SNAPSHOT_STALE_AFTER_MS,
): StreamingDeltaDecision {
    if (!current) {
        return 'restart';
    }
    const currentSession = current.session_id ?? '';
    const deltaSession = delta.session_id ?? '';
    if (currentSession && deltaSession && currentSession !== deltaSession) {
        return 'restart';
    }
    if (isStaleUpdatedAt(current.updated_at, now, maxAgeMs)) {
        return 'restart';
    }
    const currentSeq = typeof current.seq === 'number' && Number.isFinite(current.seq) ? current.seq : 0;
    const deltaSeq = typeof delta.seq === 'number' && Number.isFinite(delta.seq) ? delta.seq : 0;
    if (deltaSeq > 0 && deltaSeq <= currentSeq) {
        return 'drop';
    }
    return 'append';
}

/**
 * Polling lifecycle for `messages/streaming`: while live frames cannot arrive
 * (socket down) the client polls the endpoint until the snapshot disappears
 * (final message persisted) or the interaction reports inactive again.
 */
export function shouldPollStreamingSnapshot(state: {
    socketOpen: boolean;
    isActive: boolean;
    snapshot: HydratedStreamingSnapshot | null;
}): boolean {
    if (state.socketOpen) {
        return false;
    }
    if (state.isActive) {
        return true;
    }
    return Boolean(state.snapshot);
}
