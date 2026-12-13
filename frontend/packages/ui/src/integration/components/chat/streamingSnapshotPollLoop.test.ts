import { describe, expect, it, vi } from "vitest";

import { STREAMING_SNAPSHOT_POLL_MS, startStreamingSnapshotPoll } from "./streamingSnapshotPollLoop";

describe("startStreamingSnapshotPoll (ci#1272 item 3)", () => {
    it("polls every 3 s while the interaction is active", () => {
        expect(STREAMING_SNAPSHOT_POLL_MS).toBe(3000);

        const setTimer = vi.fn((_fn: () => void, _ms: number) => "handle");
        const fetchSnapshot = vi.fn(async () => null);
        startStreamingSnapshotPoll({
            isActive: () => true,
            fetchSnapshot,
            applySnapshot: () => {},
            setTimer,
            clearTimer: () => {},
        });

        expect(setTimer).toHaveBeenCalledTimes(1);
        expect(setTimer.mock.calls[0][1]).toBe(3000);
    });

    it("does not start a timer when nothing is in flight", () => {
        const setTimer = vi.fn(() => "handle");
        startStreamingSnapshotPoll({
            isActive: () => false,
            fetchSnapshot: async () => null,
            applySnapshot: () => {},
            setTimer,
            clearTimer: () => {},
        });
        expect(setTimer).not.toHaveBeenCalled();
    });

    it("applies a fetched snapshot", async () => {
        const snapshot = { session_id: "s1", seq: 4, text: "hi" };
        const applySnapshot = vi.fn();
        const loop = startStreamingSnapshotPoll({
            isActive: () => true,
            fetchSnapshot: async () => snapshot,
            applySnapshot,
            setTimer: () => "handle",
            clearTimer: () => {},
        });

        await loop.tick();
        expect(applySnapshot).toHaveBeenCalledWith(snapshot);
    });

    it("skips the request while the websocket is healthy", async () => {
        const fetchSnapshot = vi.fn(async () => ({ seq: 1 }));
        const applySnapshot = vi.fn();
        const loop = startStreamingSnapshotPoll({
            isActive: () => true,
            isSocketOpen: () => true,
            fetchSnapshot,
            applySnapshot,
            setTimer: () => "handle",
            clearTimer: () => {},
        });

        await loop.tick();
        expect(fetchSnapshot).not.toHaveBeenCalled();
        expect(applySnapshot).not.toHaveBeenCalled();
    });

    it("stops polling once the interaction finished (final message persisted)", async () => {
        let active = true;
        const clearTimer = vi.fn();
        const fetchSnapshot = vi.fn(async () => ({ seq: 9, session_id: "s1" }));
        const applySnapshot = vi.fn();
        const loop = startStreamingSnapshotPoll({
            isActive: () => active,
            fetchSnapshot,
            applySnapshot,
            setTimer: () => "handle",
            clearTimer,
        });

        await loop.tick();
        expect(applySnapshot).toHaveBeenCalledTimes(1);

        active = false;
        await loop.tick();
        expect(clearTimer).toHaveBeenCalledTimes(1);

        // Once stopped, further ticks are inert and never fetch again.
        await loop.tick();
        expect(fetchSnapshot).toHaveBeenCalledTimes(1);
    });

    it("keeps looping when a tick fails", async () => {
        const applySnapshot = vi.fn();
        const loop = startStreamingSnapshotPoll({
            isActive: () => true,
            fetchSnapshot: async () => {
                throw new Error("network down");
            },
            applySnapshot,
            setTimer: () => "handle",
            clearTimer: () => {},
        });

        await expect(loop.tick()).resolves.toBeUndefined();
        expect(applySnapshot).not.toHaveBeenCalled();
    });

    it("never applies a null snapshot and tolerates a slow double tick", async () => {
        let resolve: (value: { seq: number } | null) => void = () => {};
        const fetchSnapshot = vi.fn(
            () =>
                new Promise<{ seq: number } | null>(r => {
                    resolve = r;
                }),
        );
        const applySnapshot = vi.fn();
        const loop = startStreamingSnapshotPoll({
            isActive: () => true,
            fetchSnapshot,
            applySnapshot,
            setTimer: () => "handle",
            clearTimer: () => {},
        });

        const first = loop.tick();
        // A concurrent tick must not issue a second request.
        await loop.tick();
        expect(fetchSnapshot).toHaveBeenCalledTimes(1);

        resolve?.({ seq: 2 });
        await first;
        expect(applySnapshot).toHaveBeenCalledWith({ seq: 2 });
    });

    it("stop is idempotent", () => {
        const clearTimer = vi.fn();
        const loop = startStreamingSnapshotPoll({
            isActive: () => true,
            fetchSnapshot: async () => null,
            applySnapshot: () => {},
            setTimer: () => "handle",
            clearTimer,
        });

        loop.stop();
        loop.stop();
        expect(clearTimer).toHaveBeenCalledTimes(1);
    });
});
