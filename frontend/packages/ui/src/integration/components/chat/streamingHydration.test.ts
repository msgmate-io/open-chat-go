import { describe, expect, it } from "vitest";

import {
    STREAMING_SNAPSHOT_STALE_MS,
    isStaleStreamingSnapshot,
    shouldApplyStreamingSnapshot,
    streamingSnapshotPayload,
} from "./streamingHydration";

/** A timestamp `offsetMs` away from *now*, so staleness uses the real clock. */
function at(offsetMs: number): string {
    return new Date(Date.now() + offsetMs).toISOString();
}

describe("isStaleStreamingSnapshot (ci#1272 item 5)", () => {
    it("treats a missing snapshot as stale", () => {
        expect(isStaleStreamingSnapshot(null)).toBe(true);
        expect(isStaleStreamingSnapshot(undefined)).toBe(true);
    });

    it("keeps a freshly updated snapshot live", () => {
        expect(isStaleStreamingSnapshot({ updated_at: at(-1000) })).toBe(false);
    });

    it("marks a snapshot older than 5 minutes as stale", () => {
        expect(STREAMING_SNAPSHOT_STALE_MS).toBe(5 * 60 * 1000);
        expect(isStaleStreamingSnapshot({ updated_at: at(-STREAMING_SNAPSHOT_STALE_MS + 1000) })).toBe(false);
        expect(isStaleStreamingSnapshot({ updated_at: at(-STREAMING_SNAPSHOT_STALE_MS - 1000) })).toBe(true);
    });

    it("never renders a future timestamp as stale", () => {
        expect(isStaleStreamingSnapshot({ updated_at: at(60_000) })).toBe(false);
    });

    it("does not hide a snapshot with a missing or unparsable timestamp", () => {
        expect(isStaleStreamingSnapshot({ updated_at: null })).toBe(false);
        expect(isStaleStreamingSnapshot({ updated_at: "not-a-date" })).toBe(false);
    });
});

describe("shouldApplyStreamingSnapshot (ci#1272 items 1-2)", () => {
    it("ignores a snapshot without a session id", () => {
        expect(shouldApplyStreamingSnapshot(null, null)).toBe(false);
        expect(shouldApplyStreamingSnapshot(null, { seq: 5, updated_at: at(-10) })).toBe(false);
    });

    it("ignores a stale snapshot (item 5)", () => {
        const stale = { session_id: "s1", seq: 5, updated_at: at(-STREAMING_SNAPSHOT_STALE_MS - 1000) };
        expect(shouldApplyStreamingSnapshot({ session_id: "s1", seq: 1 }, stale)).toBe(false);
    });

    it("applies the snapshot when no bubble is on screen yet (reload case)", () => {
        const snapshot = { session_id: "s1", seq: 3, updated_at: at(-10) };
        expect(shouldApplyStreamingSnapshot(null, snapshot)).toBe(true);
        expect(shouldApplyStreamingSnapshot(undefined, snapshot)).toBe(true);
        expect(shouldApplyStreamingSnapshot({}, snapshot)).toBe(true);
    });

    it("applies the snapshot when the on-screen bubble carries no session id", () => {
        expect(shouldApplyStreamingSnapshot({ seq: 9 }, { session_id: "s1", seq: 3, updated_at: at(-10) })).toBe(true);
    });

    it("starts a fresh bubble for a new session instead of appending to the stale one", () => {
        const existing = { session_id: "s1", seq: 9, text: "old" };
        expect(shouldApplyStreamingSnapshot(existing, { session_id: "s2", seq: 1, updated_at: at(-10) })).toBe(true);
    });

    it("drops deltas at or below the hydrated seq", () => {
        const existing = { session_id: "s1", seq: 7, text: "hello wor" };
        expect(shouldApplyStreamingSnapshot(existing, { session_id: "s1", seq: 7, updated_at: at(-10) })).toBe(false);
        expect(shouldApplyStreamingSnapshot(existing, { session_id: "s1", seq: 6, updated_at: at(-10) })).toBe(false);
        expect(shouldApplyStreamingSnapshot(existing, { session_id: "s1", seq: 0, updated_at: at(-10) })).toBe(false);
    });

    it("accepts the snapshot when it is ahead of the hydrated seq", () => {
        const existing = { session_id: "s1", seq: 7, text: "hello wor" };
        expect(shouldApplyStreamingSnapshot(existing, { session_id: "s1", seq: 8, updated_at: at(-10) })).toBe(true);
    });

    it("treats a missing hydrated seq as 0", () => {
        expect(shouldApplyStreamingSnapshot({ session_id: "s1" }, { session_id: "s1", seq: 0, updated_at: at(-10) })).toBe(
            false,
        );
        expect(shouldApplyStreamingSnapshot({ session_id: "s1" }, { session_id: "s1", seq: 1, updated_at: at(-10) })).toBe(
            true,
        );
    });
});

describe("streamingSnapshotPayload (ci#1272 item 1)", () => {
    it("restores text, reasoning, tool_calls, session_id and seq", () => {
        const payload = streamingSnapshotPayload({
            session_id: "s1",
            seq: 12,
            text: "partial answer",
            reasoning: ["thinking"],
            tool_calls: [{ id: "call_1", name: "search" }],
            updated_at: at(-10),
        });
        expect(payload).toEqual({
            text: "partial answer",
            thoughts: ["thinking"],
            tool_calls: [{ id: "call_1", name: "search" }],
            seq: 12,
            session_id: "s1",
        });
    });

    it("keeps the text when tool_calls or reasoning are malformed", () => {
        const payload = streamingSnapshotPayload({
            session_id: "s1",
            seq: 2,
            text: "still rendered",
            reasoning: "not-an-array" as unknown as string[],
            tool_calls: "{bad json" as unknown as unknown[],
        });
        expect(payload.text).toBe("still rendered");
        expect(payload.thoughts).toEqual([]);
        expect(payload.tool_calls).toEqual([]);
    });

    it("degrades missing fields without throwing", () => {
        const payload = streamingSnapshotPayload({});
        expect(payload).toEqual({ text: "", thoughts: [], tool_calls: [], seq: 0, session_id: undefined });
    });
});
