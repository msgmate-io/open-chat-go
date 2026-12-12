/**
 * ci#1274 item 3/4: render-count budget for the chat transcript.
 *
 * A streamed delta must only re-render the live (partial) bubble. Before
 * ci#1271 every delta re-rendered the whole persisted history, so a burst of
 * 200 deltas produced 200 x history nodes of work and the tab janked. That
 * regression is invisible to a wall-clock test on fast hardware but trivial to
 * catch by counting renders, which is what this profiler does.
 *
 * The module is pure TypeScript (no React, no DOM) so the same code can be
 * called from the components, from a unit test, and from the nightly perf
 * workflow, and so the budget can be asserted without a renderer.
 */

/** Which part of the transcript a render belongs to. */
export type TranscriptRenderPhase = "shell" | "history" | "live";

export interface TranscriptRenderBudget {
    /** Renders of the persisted history allowed per burst. A delta burst must be 0. */
    historyPerBurst: number;
    /** Renders of the live partial bubble allowed per delta. Exactly one. */
    livePerDelta: number;
    /** Renders of the surrounding chat shell allowed across a whole burst. */
    shellPerBurst: number;
}

/**
 * The asserted budget. `historyPerBurst: 0` is the contract landed in ci#1271:
 * the history subtree is a `React.memo` whose props keep their identity while a
 * delta streams, so React must skip it entirely.
 */
export const TRANSCRIPT_RENDER_BUDGET: TranscriptRenderBudget = {
    historyPerBurst: 0,
    livePerDelta: 1,
    shellPerBurst: 1,
};

export interface TranscriptRenderBreach {
    phase: TranscriptRenderPhase;
    rendered: number;
    budget: number;
    message: string;
}

export interface TranscriptRenderVerdict {
    ok: boolean;
    deltas: number;
    counts: Record<TranscriptRenderPhase, number>;
    breaches: TranscriptRenderBreach[];
}

export interface TranscriptRenderProfiler {
    /** Record one render of `phase` for this burst. */
    record(phase: TranscriptRenderPhase): void;
    /** Record one streamed delta (used as the denominator of the budget). */
    recordDelta(): void;
    /** Clear the counters, e.g. when the chat or the burst changes. */
    reset(): void;
    /** Current render counts. */
    counts(): Record<TranscriptRenderPhase, number>;
    /** Number of deltas recorded since the last reset. */
    deltaCount(): number;
    /** Evaluate the counters against a budget. */
    verdict(budget?: TranscriptRenderBudget): TranscriptRenderVerdict;
    /** One-line human summary, used in CI logs. */
    format(budget?: TranscriptRenderBudget): string;
}

const PHASES: TranscriptRenderPhase[] = ["shell", "history", "live"];

function emptyCounts(): Record<TranscriptRenderPhase, number> {
    return { shell: 0, history: 0, live: 0 };
}

export function createTranscriptRenderProfiler(
    budget: TranscriptRenderBudget = TRANSCRIPT_RENDER_BUDGET,
): TranscriptRenderProfiler {
    let counts = emptyCounts();
    let deltas = 0;

    const reset = () => {
        counts = emptyCounts();
        deltas = 0;
    };

    const verdict = (effectiveBudget: TranscriptRenderBudget = budget): TranscriptRenderVerdict => {
        const breaches: TranscriptRenderBreach[] = [];

        if (counts.history > effectiveBudget.historyPerBurst) {
            breaches.push({
                phase: "history",
                rendered: counts.history,
                budget: effectiveBudget.historyPerBurst,
                message:
                    `historical messages re-rendered ${counts.history}x for ${deltas} delta(s) ` +
                    `(budget ${effectiveBudget.historyPerBurst}); a delta must only touch the live bubble`,
            });
        }

        // The live bubble renders once per delta. Fewer renders than deltas is a
        // dropped update, not a saving, so the budget is an exact match.
        if (counts.live !== deltas * effectiveBudget.livePerDelta) {
            breaches.push({
                phase: "live",
                rendered: counts.live,
                budget: deltas * effectiveBudget.livePerDelta,
                message:
                    `live bubble rendered ${counts.live}x for ${deltas} delta(s) ` +
                    `(expected ${deltas * effectiveBudget.livePerDelta})`,
            });
        }

        if (counts.shell > effectiveBudget.shellPerBurst) {
            breaches.push({
                phase: "shell",
                rendered: counts.shell,
                budget: effectiveBudget.shellPerBurst,
                message:
                    `chat shell re-rendered ${counts.shell}x for ${deltas} delta(s) ` +
                    `(budget ${effectiveBudget.shellPerBurst}); subscribe to a narrow store slice`,
            });
        }

        return { ok: breaches.length === 0, deltas, counts: { ...counts }, breaches };
    };

    return {
        record(phase) {
            if (!PHASES.includes(phase)) return;
            counts[phase] += 1;
        },
        recordDelta() {
            deltas += 1;
        },
        reset,
        counts() {
            return { ...counts };
        },
        deltaCount() {
            return deltas;
        },
        verdict,
        format(effectiveBudget = budget) {
            const result = verdict(effectiveBudget);
            const summary =
                `transcript renders: ${result.counts.history} history / ` +
                `${result.counts.live} live / ${result.counts.shell} shell ` +
                `for ${result.deltas} delta(s) - ${result.ok ? "within budget" : "OVER BUDGET"}`;
            if (result.ok) return summary;
            return [summary, ...result.breaches.map((breach) => `  - ${breach.message}`)].join("\n");
        },
    };
}

/**
 * Module-level profiler used by the components in development builds. It is
 * inert in production because `record` is only called behind
 * `import.meta.env.DEV` guards in the render path.
 */
export const transcriptRenderProfiler = createTranscriptRenderProfiler();
