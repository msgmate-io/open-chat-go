/**
 * ci#1279: bounded live-buffer helpers for streamed assistant messages.
 *
 * A coder turn can stream hundreds of KB of answer text plus megabytes of
 * reasoning. Before this module the live bubble kept every byte forever and
 * re-parsed the whole accumulated markdown on every delta, which drove the
 * renderer into a hard SIGILL crash on long turns.
 *
 * The two guarantees provided here:
 *  - the live buffer used *for rendering* is bounded (trailing window only);
 *  - the markdown pipeline only ever sees *settled* blocks, i.e. text up to the
 *    last blank line outside a code fence. The trailing, still growing block is
 *    rendered as plain text, so markdown/Prism work per delta is zero.
 */

/** Trailing window of streamed answer text kept for the live bubble (32 KB). */
export const LIVE_TEXT_LIMIT_CHARS = 32 * 1024;

/** Trailing window kept per streamed thought/reasoning index (8 KB). */
export const LIVE_THOUGHT_LIMIT_CHARS = 8 * 1024;

/** Marker prepended when a live buffer was truncated to its trailing window. */
export const LIVE_TRUNCATION_MARKER = "…\n";

/** Fence opening/closing for ``` and ~~~ code blocks. */
const FENCE_RE = /^\s*(```|~~~)/;

/**
 * Keep only the trailing `limit` characters of a streamed text buffer.
 *
 * The persisted message (hydrated from the API once the turn finished) stays
 * the source of truth, so dropping the head of the live buffer never loses
 * data the UI still needs.
 */
export function capLiveText(text: string, limit: number = LIVE_TEXT_LIMIT_CHARS): string {
    if (!text || limit <= 0 || text.length <= limit) {
        return text;
    }
    return LIVE_TRUNCATION_MARKER + text.slice(text.length - limit);
}

/** Same trailing-window cap for a single streamed thought. */
export function capLiveThought(thought: string, limit: number = LIVE_THOUGHT_LIMIT_CHARS): string {
    return capLiveText(thought, limit);
}

/** Cap every thought of a streamed thoughts array. */
export function capLiveThoughts(
    thoughts: string[],
    limit: number = LIVE_THOUGHT_LIMIT_CHARS,
): string[] {
    return thoughts.map((thought) => capLiveThought(thought, limit));
}

export interface SettledAndLive {
    /** Complete markdown blocks (safe to parse + syntax highlight). */
    settled: string;
    /** The trailing block that is still growing (render as plain text). */
    live: string;
}

/**
 * Split a streaming text into settled markdown and the still growing tail.
 *
 * A block is considered settled once a blank line outside a code fence closed
 * it; only then does the markdown/Prism pipeline run over it. Because the
 * settled prefix is memoised by its text, the number of markdown parses is
 * bounded by the number of paragraph boundaries, not by the delta rate.
 */
export function splitSettledAndLive(text: string): SettledAndLive {
    if (!text) {
        return { settled: "", live: "" };
    }

    const lines = text.split("\n");
    let inFence = false;
    let boundary = 0;
    let offset = 0;

    for (let index = 0; index < lines.length; index += 1) {
        const line = lines[index];
        if (FENCE_RE.test(line)) {
            inFence = !inFence;
        }
        offset += line.length + 1;
        // The last two lines are always still being written.
        if (!inFence && line.trim() === "" && index < lines.length - 2) {
            boundary = offset;
        }
    }

    if (boundary <= 0 || boundary >= text.length) {
        return { settled: "", live: text };
    }
    return { settled: text.slice(0, boundary), live: text.slice(boundary) };
}

/**
 * ci#1640: the two remaining unbounded dimensions of a live stream buffer.
 *
 * `capLiveText`/`capLiveThoughts` bound the *bytes per entry*, but a long coder
 * turn keeps appending new reasoning entries and new tool calls to the same
 * live message. A single turn with hundreds of reasoning steps therefore kept
 * the full array (and every tool-call payload) alive in the zustand store and
 * re-rendered it on every streamed delta - which is what still kills the tab.
 */
/** Trailing window kept per streamed thoughts array (64 entries). */
export const LIVE_THOUGHT_COUNT_LIMIT = 64;

/** Keep only the newest reasoning entries of a live buffer. */
export function capLiveThoughtArray(thoughts: string[]): string[] {
    return thoughts.length > LIVE_THOUGHT_COUNT_LIMIT
        ? thoughts.slice(-LIVE_THOUGHT_COUNT_LIMIT)
        : thoughts;
}

/** Trailing window kept per streamed tool-call list (40 entries). */
export const LIVE_TOOL_CALL_LIMIT = 40;

/** Keep only the newest tool calls of a live buffer. */
export function capLiveToolCalls<T>(toolCalls: T[]): T[] {
    return toolCalls.length > LIVE_TOOL_CALL_LIMIT
        ? toolCalls.slice(-LIVE_TOOL_CALL_LIMIT)
        : toolCalls;
}
