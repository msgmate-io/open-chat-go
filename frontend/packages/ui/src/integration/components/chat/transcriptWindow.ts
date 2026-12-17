/**
 * ci#1640: hard render budget for the chat transcript.
 *
 * Why: a long-running interaction (hundreds of turns, tool calls, code blocks)
 * used to keep *every* persisted row mounted in the DOM at once. Chrome then
 * allocated a layout box, a syntax-highlighted code block and (for tool
 * widgets) a scroll container per row, which is what eventually pushed the tab
 * over its renderer memory budget and killed it ("Aw, snap" / renderer crash
 * with no JS-level error).
 *
 * The live path was already bounded (ci#1279 caps the streamed text/thoughts,
 * ci#1271 memoises the history, ci#1274/ci#1280 bound re-render counts), but the
 * *number of mounted history nodes* was not: it grew with chat length until the
 * tab died. This module puts a constant ceiling on that number.
 *
 * Semantics:
 * - the transcript is chronological (oldest first), so the window keeps the
 *   newest `maxNodes` nodes and drops the tail-adjacent-oldest ones;
 * - the result is cached per input array (WeakMap) so a streamed delta - which
 *   keeps the rows array identity - yields the *same* array instance and the
 *   memoised history list does not re-render (ci#1271 stays intact);
 * - a transcript that already fits the budget is returned unchanged (identity
 *   preserved, zero overhead), so short chats behave exactly as before.
 */

/** Default ceiling for mounted transcript nodes (groups/messages) per chat. */
export const MAX_TRANSCRIPT_NODES = 600;

export interface TranscriptWindowOptions {
    /** Maximum number of nodes that may stay mounted. */
    maxNodes?: number;
}

/** Per-input-array window cache; keyed weakly so a refetch can be collected. */
const windowCache = new WeakMap<object, WindowedResult<unknown>>();

interface WindowedResult<T> {
    maxNodes: number;
    length: number;
    nodes: T[];
    trimmed: number;
}

function resolveMaxNodes(options?: TranscriptWindowOptions): number {
    const requested = options?.maxNodes;
    if (typeof requested !== "number" || !Number.isFinite(requested)) {
        return MAX_TRANSCRIPT_NODES;
    }
    return Math.max(1, Math.floor(requested));
}

/**
 * Bounded view of a chronological transcript node list: the newest `maxNodes`
 * nodes, oldest first. Returns the input array itself when it already fits.
 */
export function windowTranscriptNodes<T>(
    nodes: T[],
    options?: TranscriptWindowOptions,
): T[] {
    if (!Array.isArray(nodes)) return nodes;

    const maxNodes = resolveMaxNodes(options);
    const cached = windowCache.get(nodes) as WindowedResult<T> | undefined;
    if (cached && cached.maxNodes === maxNodes && cached.length === nodes.length) {
        return cached.nodes;
    }

    const trimmed = Math.max(0, nodes.length - maxNodes);
    const windowed = trimmed === 0 ? nodes : nodes.slice(trimmed);

    windowCache.set(nodes, {
        maxNodes,
        length: nodes.length,
        nodes: windowed,
        trimmed,
    });
    return windowed;
}

/** How many nodes the window dropped (0 when the transcript fits). */
export function trimmedNodeCount(
    nodes: unknown[],
    options?: TranscriptWindowOptions,
): number {
    if (!Array.isArray(nodes)) return 0;
    return Math.max(0, nodes.length - resolveMaxNodes(options));
}
