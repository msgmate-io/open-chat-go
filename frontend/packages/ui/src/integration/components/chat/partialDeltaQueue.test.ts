import { describe, expect, it, vi } from "vitest";

import { PARTIAL_DELTA_MIN_COMMIT_INTERVAL_MS, createPartialDeltaQueue } from "./partialDeltaQueue";

function makeHarness() {
    const commits: Array<{ chatUUID: string; deltas: any[]; sessionId?: string }> = [];
    let frame: (() => void) | null = null;
    let scheduled = 0;

    const queue = createPartialDeltaQueue(
        (chatUUID, deltas, sessionId) => {
            commits.push({ chatUUID, deltas, sessionId });
        },
        {
            schedule: (cb) => {
                scheduled += 1;
                frame = cb;
                return scheduled;
            },
            cancel: () => {
                frame = null;
            },
        },
    );

    return {
        queue,
        commits,
        runFrame() {
            const cb = frame;
            frame = null;
            cb?.();
        },
        get scheduled() {
            return scheduled;
        },
    };
}

describe("createPartialDeltaQueue", () => {
    it("keeps every delta but commits them once per frame", () => {
        const h = makeHarness();

        h.queue.enqueue("chat-a", { text: "Hel" }, "session-1");
        h.queue.enqueue("chat-a", { text: "lo" }, "session-1");
        h.queue.enqueue("chat-a", { text: "!" }, "session-1");

        // nothing committed before the frame runs
        expect(h.commits).toHaveLength(0);
        // and only one frame was scheduled for the whole burst
        expect(h.scheduled).toBe(1);

        h.runFrame();

        expect(h.commits).toHaveLength(1);
        expect(h.commits[0].chatUUID).toBe("chat-a");
        expect(h.commits[0].sessionId).toBe("session-1");
        // the per-delta allocations the seq/session merge logic depends on are kept
        expect(h.commits[0].deltas).toEqual([{ text: "Hel" }, { text: "lo" }, { text: "!" }]);
    });

    it("batches per chat so a delta to chat B cannot re-render chat A", () => {
        const h = makeHarness();

        h.queue.enqueue("chat-a", { text: "a" }, "session-a");
        h.queue.enqueue("chat-b", { text: "b" }, "session-b");
        h.runFrame();

        expect(h.commits.map((c) => c.chatUUID)).toEqual(["chat-a", "chat-b"]);
        expect(h.commits[0].deltas).toEqual([{ text: "a" }]);
        expect(h.commits[1].deltas).toEqual([{ text: "b" }]);
        expect(h.queue.pendingCount("chat-a")).toBe(0);
    });

    it("flushes the previous session before a new session starts in the same frame", () => {
        const h = makeHarness();

        h.queue.enqueue("chat-a", { text: "old" }, "session-1");
        h.queue.enqueue("chat-a", { text: "new" }, "session-2");

        // the session switch forces an immediate commit so the store's session
        // guard cannot reject the old session's deltas
        expect(h.commits).toHaveLength(1);
        expect(h.commits[0].sessionId).toBe("session-1");
        expect(h.commits[0].deltas).toEqual([{ text: "old" }]);

        h.runFrame();
        expect(h.commits).toHaveLength(2);
        expect(h.commits[1].sessionId).toBe("session-2");
        expect(h.commits[1].deltas).toEqual([{ text: "new" }]);
    });

    it("dispose commits buffered deltas instead of dropping them", () => {
        const h = makeHarness();

        h.queue.enqueue("chat-a", { text: "tail" }, "session-1");
        expect(h.queue.pendingCount("chat-a")).toBe(1);

        h.queue.dispose();

        expect(h.commits).toHaveLength(1);
        expect(h.commits[0].deltas).toEqual([{ text: "tail" }]);
        expect(h.queue.pendingCount("chat-a")).toBe(0);
    });

    it("flush is a no-op when nothing is buffered", () => {
        const h = makeHarness();
        const commit = vi.fn();
        h.queue.flush();
        expect(h.commits).toHaveLength(0);
        expect(commit).not.toHaveBeenCalled();
    });
});

describe("createPartialDeltaQueue throttling (ci#1279)", () => {
    function makeThrottleHarness(minCommitIntervalMs: number) {
        const commits: Array<{ chatUUID: string; deltas: any[] }> = [];
        let frame: (() => void) | null = null;
        let timer: (() => void) | null = null;
        let clock = 1_000;

        const queue = createPartialDeltaQueue(
            (chatUUID, deltas) => {
                commits.push({ chatUUID, deltas });
            },
            {
                minCommitIntervalMs,
                schedule: (cb) => {
                    frame = cb;
                    return 1;
                },
                cancel: () => {
                    frame = null;
                },
                now: () => clock,
                delay: (cb) => {
                    timer = cb;
                    return 1 as any;
                },
                cancelDelay: () => {
                    timer = null;
                },
            },
        );

        return {
            queue,
            commits,
            advance(ms: number) {
                clock += ms;
            },
            runFrame() {
                const cb = frame;
                frame = null;
                cb?.();
            },
            runTimer() {
                const cb = timer;
                timer = null;
                cb?.();
            },
            hasTimer: () => timer !== null,
        };
    }

    it("commits the first frame immediately, then parks a burst on a timer", () => {
        const h = makeThrottleHarness(250);

        h.queue.enqueue("chat-a", { text: "a" }, "s1");
        h.runFrame();
        expect(h.commits).toHaveLength(1);

        // Same 250ms window: the next frame must not commit.
        h.advance(100);
        h.queue.enqueue("chat-a", { text: "b" }, "s1");
        h.runFrame();
        expect(h.commits).toHaveLength(1);
        expect(h.hasTimer()).toBe(true);

        // Everything that arrived inside the window lands in one commit.
        h.queue.enqueue("chat-a", { text: "c" }, "s1");
        h.advance(200);
        h.runTimer();
        expect(h.commits).toHaveLength(2);
        expect(h.commits[1].deltas).toEqual([{ text: "b" }, { text: "c" }]);
    });

    it("never commits faster than the interval during a 60fps stream", () => {
        const commits: Array<{ at: number; deltas: any[] }> = [];
        // Held in an object so that TypeScript's control-flow analysis does not
        // narrow the callbacks to `never` between loop iterations.
        const pending: { frame: (() => void) | null; timer: (() => void) | null } = {
            frame: null,
            timer: null,
        };
        let timerDue = Number.POSITIVE_INFINITY;
        let clock = 0;

        const queue = createPartialDeltaQueue(
            (_chatUUID, deltas) => {
                commits.push({ at: clock, deltas });
            },
            {
                minCommitIntervalMs: PARTIAL_DELTA_MIN_COMMIT_INTERVAL_MS,
                schedule: (cb) => {
                    pending.frame = cb;
                    return 1;
                },
                cancel: () => {
                    pending.frame = null;
                },
                now: () => clock,
                delay: (cb, ms) => {
                    pending.timer = cb;
                    timerDue = clock + ms;
                    return 1 as any;
                },
                cancelDelay: () => {
                    pending.timer = null;
                    timerDue = Number.POSITIVE_INFINITY;
                },
            },
        );

        const tickMs = 5;
        const frameMs = 1000 / 60;
        const durationMs = 10_000;
        let nextFrameAt = 0;

        while (clock < durationMs) {
            clock += tickMs;
            queue.enqueue("chat-a", { text: "x" }, "s1");

            if (pending.frame && clock >= nextFrameAt) {
                const cb = pending.frame;
                pending.frame = null;
                nextFrameAt = clock + frameMs;
                cb();
            }
            if (pending.timer && clock >= timerDue) {
                const cb = pending.timer;
                pending.timer = null;
                timerDue = Number.POSITIVE_INFINITY;
                cb();
            }
        }

        expect(commits.length).toBeGreaterThan(0);
        // At most 4 commits/s (plus the very first one).
        expect(commits.length).toBeLessThanOrEqual(durationMs / PARTIAL_DELTA_MIN_COMMIT_INTERVAL_MS + 1);
        for (let index = 1; index < commits.length; index += 1) {
            const gap = commits[index].at - commits[index - 1].at;
            // A tick of granularity (5ms) is allowed on top of the interval.
            expect(gap).toBeGreaterThanOrEqual(PARTIAL_DELTA_MIN_COMMIT_INTERVAL_MS - tickMs);
        }
    });
});
