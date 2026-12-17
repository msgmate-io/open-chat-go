import { describe, expect, it } from "vitest";

import {
    MAX_TRANSCRIPT_NODES,
    trimmedNodeCount,
    windowTranscriptNodes,
} from "./transcriptWindow";

function makeNodes(count: number): number[] {
    return Array.from({ length: count }, (_, index) => index);
}

describe("windowTranscriptNodes", () => {
    it("returns the input array untouched when the transcript fits", () => {
        const nodes = makeNodes(10);
        expect(windowTranscriptNodes(nodes)).toBe(nodes);
        expect(trimmedNodeCount(nodes)).toBe(0);
    });

    it("keeps the newest nodes when the transcript exceeds the budget", () => {
        const nodes = makeNodes(MAX_TRANSCRIPT_NODES + 25);
        const windowed = windowTranscriptNodes(nodes);

        expect(windowed).toHaveLength(MAX_TRANSCRIPT_NODES);
        expect(windowed[windowed.length - 1]).toBe(nodes[nodes.length - 1]);
        expect(windowed[0]).toBe(nodes[25]);
        expect(trimmedNodeCount(nodes)).toBe(25);
    });

    it("reuses the windowed array for the same input identity (memo friendly)", () => {
        const nodes = makeNodes(50);
        expect(windowTranscriptNodes(nodes, { maxNodes: 20 })).toBe(
            windowTranscriptNodes(nodes, { maxNodes: 20 }),
        );
    });

    it("recomputes when the budget changes", () => {
        const nodes = makeNodes(50);
        expect(windowTranscriptNodes(nodes, { maxNodes: 20 })).toHaveLength(20);
        expect(windowTranscriptNodes(nodes, { maxNodes: 40 })).toHaveLength(40);
    });

    it("falls back to the default budget for invalid options", () => {
        const nodes = makeNodes(MAX_TRANSCRIPT_NODES + 1);
        expect(windowTranscriptNodes(nodes, { maxNodes: Number.NaN })).toHaveLength(
            MAX_TRANSCRIPT_NODES,
        );
        expect(windowTranscriptNodes(nodes, { maxNodes: 0 })).toHaveLength(1);
    });

    it("tolerates nullish input", () => {
        expect(windowTranscriptNodes(null as unknown as number[])).toBeNull();
        expect(trimmedNodeCount(null as unknown as number[])).toBe(0);
    });
});
