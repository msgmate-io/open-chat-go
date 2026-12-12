import { describe, expect, it } from "vitest";

import {
    createTranscriptRenderProfiler,
    TRANSCRIPT_RENDER_BUDGET,
} from "./transcriptRenderProfiler";

/**
 * ci#1274 item 3/4: the render-count budget that gates the ci#1271 contract.
 *
 * These tests pin the budget semantics themselves; `TranscriptHistory.test.ts`
 * pins the memo comparator that produces the counts in a real render.
 */
describe("transcript render budget", () => {
    it("passes a delta burst that only re-renders the live bubble", () => {
        const profiler = createTranscriptRenderProfiler();

        for (let delta = 0; delta < 200; delta += 1) {
            profiler.recordDelta();
            profiler.record("live");
        }

        const verdict = profiler.verdict();
        expect(verdict.ok).toBe(true);
        expect(verdict.counts).toEqual({ shell: 0, history: 0, live: 200 });
        expect(verdict.breaches).toEqual([]);
        expect(profiler.format()).toContain("within budget");
    });

    it("flags a burst that re-renders the persisted history", () => {
        const profiler = createTranscriptRenderProfiler();

        for (let delta = 0; delta < 10; delta += 1) {
            profiler.recordDelta();
            profiler.record("live");
            profiler.record("history");
        }

        const verdict = profiler.verdict();
        expect(verdict.ok).toBe(false);
        expect(verdict.breaches.map((breach) => breach.phase)).toEqual(["history"]);
        expect(verdict.breaches[0].rendered).toBe(10);
        expect(verdict.breaches[0].budget).toBe(TRANSCRIPT_RENDER_BUDGET.historyPerBurst);
        expect(profiler.format()).toContain("OVER BUDGET");
        expect(profiler.format()).toContain("historical messages re-rendered 10x");
    });

    it("flags the chat shell re-rendering on every delta", () => {
        const profiler = createTranscriptRenderProfiler();

        for (let delta = 0; delta < 5; delta += 1) {
            profiler.recordDelta();
            profiler.record("live");
            profiler.record("shell");
        }

        const verdict = profiler.verdict();
        expect(verdict.ok).toBe(false);
        expect(verdict.breaches.map((breach) => breach.phase)).toEqual(["shell"]);
    });

    it("flags dropped live-bubble updates as a breach too", () => {
        const profiler = createTranscriptRenderProfiler();

        for (let delta = 0; delta < 4; delta += 1) profiler.recordDelta();
        // Only two of the four deltas reached the bubble.
        profiler.record("live");
        profiler.record("live");

        const verdict = profiler.verdict();
        expect(verdict.ok).toBe(false);
        expect(verdict.breaches.map((breach) => breach.phase)).toEqual(["live"]);
        expect(verdict.breaches[0].budget).toBe(4);
    });

    it("accepts a single shell render per burst and a custom budget", () => {
        const profiler = createTranscriptRenderProfiler();

        profiler.recordDelta();
        profiler.record("shell");
        profiler.record("live");
        expect(profiler.verdict().ok).toBe(true);

        profiler.reset();
        expect(profiler.counts()).toEqual({ shell: 0, history: 0, live: 0 });
        expect(profiler.deltaCount()).toBe(0);

        profiler.recordDelta();
        profiler.record("live");
        profiler.record("history");
        // A relaxed budget can also be supplied per evaluation.
        expect(profiler.verdict({ historyPerBurst: 1, livePerDelta: 1, shellPerBurst: 0 }).ok).toBe(true);
    });

    it("keeps the default budget aligned with the ci#1271 contract", () => {
        expect(TRANSCRIPT_RENDER_BUDGET).toEqual({
            historyPerBurst: 0,
            livePerDelta: 1,
            shellPerBurst: 1,
        });
    });
});
