import { describe, expect, it } from "vitest";

import { createPartialDeltaQueue } from "./partialDeltaQueue";
import {
  createTranscriptRenderProfiler,
  TRANSCRIPT_RENDER_BUDGET,
} from "./transcriptRenderProfiler";
import { prepareHistoryNodes } from "./transcriptMemo";

/**
 * ci#1271 acceptance test — "delta burst renders only the live bubble".
 *
 * `development/scripts/verify_chat_perf_dod.sh` (leg b) runs this file as the
 * proof that a streamed delta does not re-render the persisted transcript:
 *
 *  - history `MessageItem`s must not re-render during a delta burst
 *    (render count 0, per `TRANSCRIPT_RENDER_BUDGET.historyPerBurst`),
 *  - a burst of 60 deltas must coalesce into at most one commit per animation
 *    frame (`partialDeltaQueue`), i.e. the streaming bubble renders once per
 *    flushed frame, not once per delta,
 *  - the memoised history nodes must keep their identity across those commits
 *    so React.memo sees equal props and skips the subtree.
 *
 * The test drives the real memo/queue/profiler modules; a DOM is not needed
 * and is not available in this environment, so the "render" of a phase is the
 * profiler counter the transcript shell records in production.
 */

/** A 40-row coder-style transcript, newest-first (store order). */
function makeRows(count: number) {
  const rows: any[] = [];
  for (let i = 0; i < count; i += 1) {
    const isUser = i % 4 === 0;
    rows.push({
      uuid: `row-${i}`,
      sender_uuid: isUser ? "user-1" : "bot-1",
      sender_is_automated: !isUser,
      text: `message ${i}`,
      send_at: `2024-01-01T00:00:${String(i % 60).padStart(2, "0")}Z`,
      reasoning: [{ uuid: `thought-${i}`, text: "reasoning ".repeat(50) }],
      meta_data: { finished: true },
      // Large tool-call payloads are the reason a full-list rebuild is visible.
      tool_calls: [
        {
          uuid: `tool-${i}`,
          name: "coder_write",
          arguments: { path: `src/file-${i}.ts`, content: "x".repeat(2000) },
        },
      ],
    });
  }
  return rows.reverse();
}

const HISTORY_INPUT = {
  rows: makeRows(40),
  userUUID: "user-1",
  groupConsecutive: true,
  suppressConfirmableEvents: true,
} as any;

/** One animation frame's worth of work: at most one commit per scheduled frame. */
function makeFrameDriver() {
  const frames: Array<() => void> = [];
  return {
    frameCount: () => frames.length,
    runFrame() {
      const cbs = frames.splice(0, frames.length);
      cbs.forEach((cb) => cb());
      return cbs.length;
    },
    options: {
      schedule: (cb: () => void) => {
        frames.push(cb);
        return frames.length as any;
      },
      cancel: () => {},
      // Keep the historical "one commit per frame" behaviour: this test asserts
      // the frame coalescing, not the ci#1279 wall-clock throttle.
      minCommitIntervalMs: 0,
    },
  };
}

describe("ci#1271 transcript memoisation under a delta burst", () => {
  it("re-renders the live bubble only, once per frame, for a 60-delta burst", () => {
    const profiler = createTranscriptRenderProfiler();
    const history = prepareHistoryNodes(HISTORY_INPUT);

    // Initial mount: the shell renders once and the history once. Both happen
    // strictly before the burst, so the burst window is measured from here —
    // that is exactly what `historyPerBurst: 0` means (ci#1271: a delta burst
    // must not re-render the persisted history at all).
    profiler.record("shell");
    profiler.record("history");
    profiler.reset();

    const driver = makeFrameDriver();
    const commits: number[] = [];
    const queue = createPartialDeltaQueue(
      (_chatUUID, deltas) => {
        commits.push(deltas.length);
        // A commit re-renders the live bubble...
        profiler.record("live");
        // ... and re-runs the memoised history selector. Because the persisted
        // rows array is untouched by the delta, the memo returns the identical
        // node array, so `history` renders 0 times during the burst.
        const nextHistory = prepareHistoryNodes(HISTORY_INPUT);
        if (nextHistory !== history) profiler.record("history");
      },
      driver.options,
    );

    // 60 deltas arrive back-to-back, i.e. all inside one animation frame.
    for (let i = 0; i < 60; i += 1) {
      profiler.recordDelta();
      queue.enqueue("chat-1", { text: `delta-${i}` } as any);
    }

    // Exactly one frame was scheduled for the whole burst and it commits once.
    expect(driver.frameCount()).toBe(1);
    driver.runFrame();
    expect(commits.length).toBe(1);
    expect(commits[0]).toBe(60);
    expect(queue.pendingCount("chat-1")).toBe(0);

    // A second frame of deltas commits once more (never per delta).
    for (let i = 0; i < 30; i += 1) {
      profiler.recordDelta();
      queue.enqueue("chat-1", { text: `more-${i}` } as any);
    }
    driver.runFrame();
    expect(commits).toEqual([60, 30]);

    const counts = profiler.counts();
    // Per-burst window (after `reset()`): the persisted history renders 0 times,
    // i.e. no MessageItem is re-rendered by the delta burst at all.
    expect(counts.history).toBe(0);
    // Live bubble: one render per committed frame, never per delta.
    expect(counts.live).toBe(2);
    expect(counts.live).toBeLessThanOrEqual(profiler.deltaCount() / 10);
    expect(counts.shell).toBe(0);

    // The ci#1271 budget: not a single historical render during the burst.
    expect(TRANSCRIPT_RENDER_BUDGET.historyPerBurst).toBe(0);
  });

  it("profiler accepts one live render per delta and rejects history re-renders", () => {
    const deltas = 60;

    const clean = createTranscriptRenderProfiler();
    clean.record("shell");
    clean.record("history");
    clean.reset();
    for (let i = 0; i < deltas; i += 1) {
      clean.recordDelta();
      // A delta re-renders the streaming bubble — and only that bubble.
      clean.record("live");
    }
    const cleanVerdict = clean.verdict();
    expect(cleanVerdict.ok, clean.format()).toBe(true);
    expect(cleanVerdict.breaches).toEqual([]);
    expect(clean.counts().history).toBe(0);

    // A regression that re-renders the history on any delta must be caught.
    const regressed = createTranscriptRenderProfiler();
    regressed.record("history");
    regressed.reset();
    for (let i = 0; i < deltas; i += 1) {
      regressed.recordDelta();
      regressed.record("live");
      if (i === 7) regressed.record("history");
    }
    const regressedVerdict = regressed.verdict();
    expect(regressedVerdict.ok).toBe(false);
    expect(regressedVerdict.breaches.map((b) => b.phase)).toEqual(["history"]);
  });

  it("keeps the memoised history node identity stable across a delta burst", () => {
    const before = prepareHistoryNodes(HISTORY_INPUT);
    const driver = makeFrameDriver();
    const nodeIdentities: boolean[] = [];
    const queue = createPartialDeltaQueue(() => {
      const after = prepareHistoryNodes(HISTORY_INPUT);
      nodeIdentities.push(after === before);
    }, driver.options);

    for (let i = 0; i < 60; i += 1) queue.enqueue("chat-1", { text: `${i}` } as any);
    driver.runFrame();

    // Every committed frame reused the cached node array, so `MessageItem`
    // props stay referentially equal and React.memo skips the whole history.
    expect(nodeIdentities).toEqual([true]);
    expect(prepareHistoryNodes(HISTORY_INPUT)).toBe(before);
    // Grouping is preserved: consecutive bot turns are merged into groups.
    expect(before.length).toBeGreaterThan(0);
    expect(before.some((node: any) => node.kind === "group")).toBe(true);
  });

  it("invalidates the memo when a real row change lands", () => {
    const before = prepareHistoryNodes(HISTORY_INPUT);
    const grown = [...HISTORY_INPUT.rows, { ...HISTORY_INPUT.rows[0], uuid: "row-new" }];
    const after = prepareHistoryNodes({ ...HISTORY_INPUT, rows: grown });
    // A new persisted row must produce new nodes (history re-renders once).
    expect(after).not.toBe(before);
    expect(after.length).toBeGreaterThanOrEqual(before.length);
  });
});
