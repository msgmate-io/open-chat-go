import type { PartialMessage } from "./PartialMessages";

export type PartialDelta = Partial<PartialMessage>;

/**
 * Live-bubble commit cadence (ci#1279): at most 4 commits/s.
 *
 * Per-frame coalescing still let a busy stream commit ~60x/s, which kept the
 * renderer re-rendering (and re-parsing) the streamed markdown until a long
 * coder turn crashed the tab with SIGILL. 250ms is faster than a human can
 * read and 15x cheaper than a frame.
 */
export const PARTIAL_DELTA_MIN_COMMIT_INTERVAL_MS = 250;

type FrameHandle = number | ReturnType<typeof setTimeout>;

function defaultSchedule(cb: () => void): FrameHandle {
    if (typeof requestAnimationFrame === "function") {
        return requestAnimationFrame(() => cb());
    }
    return setTimeout(cb, 16);
}

function defaultCancel(handle: FrameHandle) {
    if (typeof cancelAnimationFrame === "function" && typeof handle === "number") {
        cancelAnimationFrame(handle);
        return;
    }
    clearTimeout(handle as ReturnType<typeof setTimeout>);
}

export interface PartialDeltaQueueOptions {
    schedule?: (cb: () => void) => FrameHandle;
    cancel?: (handle: FrameHandle) => void;
    /**
     * Minimum wall-clock distance between two commits of the same queue
     * (ci#1279). Per-frame coalescing still lets a busy stream commit ~60x/s,
     * which is far more than a human can read and enough to keep the renderer
     * re-parsing markdown on every frame. 0 (the default) keeps the historical
     * "one commit per frame" behaviour.
     */
    minCommitIntervalMs?: number;
    /** Clock used for `minCommitIntervalMs` (injectable for tests). */
    now?: () => number;
    /** Timer used to bridge the rest of a throttling window (injectable). */
    delay?: (cb: () => void, ms: number) => ReturnType<typeof setTimeout>;
    cancelDelay?: (handle: ReturnType<typeof setTimeout>) => void;
}

interface PendingBatch {
    deltas: PartialDelta[];
    sessionId?: string;
}

/**
 * Coalesces streamed partial-message deltas into at most one commit per
 * animation frame.
 *
 * Websocket frames arrive far faster than the browser can paint: committing
 * every delta straight into the partial-message store triggers a React render
 * per delta. The deltas are still kept individually (the store's per-delta
 * session/seq merge rules depend on that), they are just applied in one `set`
 * at the end of the frame instead of one `set` per delta.
 */
export function createPartialDeltaQueue(
    commit: (chatUUID: string, deltas: PartialDelta[], sessionId?: string) => void,
    options: PartialDeltaQueueOptions = {},
) {
    const schedule = options.schedule ?? defaultSchedule;
    const cancel = options.cancel ?? defaultCancel;
    const minIntervalMs = Math.max(0, options.minCommitIntervalMs ?? 0);
    const now = options.now ?? (() => Date.now());
    const delay = options.delay ?? ((cb: () => void, ms: number) => setTimeout(cb, ms));
    const cancelDelay =
        options.cancelDelay ?? ((timer: ReturnType<typeof setTimeout>) => clearTimeout(timer));

    let pending = new Map<string, PendingBatch>();
    let handle: FrameHandle | null = null;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let lastCommitAt = Number.NEGATIVE_INFINITY;

    const commitPending = () => {
        if (pending.size === 0) return;
        const batch = pending;
        pending = new Map();
        lastCommitAt = now();
        for (const [chatUUID, entry] of batch) {
            commit(chatUUID, entry.deltas, entry.sessionId);
        }
    };

    const clearTimer = () => {
        if (timer !== null) {
            cancelDelay(timer);
            timer = null;
        }
    };

    const flush = () => {
        handle = null;
        clearTimer();
        commitPending();
    };

    /**
     * Throttled scheduling (ci#1279): the frame callback only commits when the
     * minimum interval since the previous commit has elapsed; otherwise it
     * parks the batch on a timer and commits when the window is over. Deltas
     * arriving in between are simply appended to the pending batch, so a burst
     * of a hundred websocket deltas still produces a single commit.
     */
    const scheduleThrottled = () => {
        if (handle !== null || timer !== null) return;
        handle = schedule(() => {
            handle = null;
            if (pending.size === 0) return;
            const waitMs = minIntervalMs - (now() - lastCommitAt);
            if (waitMs > 0) {
                timer = delay(() => {
                    timer = null;
                    commitPending();
                }, waitMs);
                return;
            }
            commitPending();
        });
    };

    const enqueue = (chatUUID: string, delta: PartialDelta, sessionId?: string) => {
        const existing = pending.get(chatUUID);
        if (existing && existing.sessionId !== sessionId) {
            // A new session started inside the same frame: commit what we have
            // so far before the session guard starts rejecting the new deltas.
            pending.delete(chatUUID);
            commit(chatUUID, existing.deltas, existing.sessionId);
        }
        const batch = pending.get(chatUUID);
        if (batch) {
            batch.deltas.push(delta);
        } else {
            pending.set(chatUUID, { deltas: [delta], sessionId });
        }
        if (minIntervalMs > 0) {
            scheduleThrottled();
        } else if (handle === null) {
            handle = schedule(flush);
        }
    };

    return {
        enqueue,
        flush,
        /** Drop a pending frame (unmount): the deltas are committed, not lost. */
        dispose() {
            if (handle !== null) {
                cancel(handle);
                handle = null;
            }
            flush();
        },
        /** Number of deltas buffered for a chat (test/debug affordance). */
        pendingCount(chatUUID: string) {
            return pending.get(chatUUID)?.deltas.length ?? 0;
        },
    };
}
