import { describe, expect, it } from "vitest";
import {
    LIVE_TEXT_LIMIT_CHARS,
    LIVE_THOUGHT_COUNT_LIMIT,
    LIVE_THOUGHT_LIMIT_CHARS,
    LIVE_TOOL_CALL_LIMIT,
    LIVE_TRUNCATION_MARKER,
    capLiveText,
    capLiveThought,
    capLiveThoughtArray,
    capLiveThoughts,
    capLiveToolCalls,
    splitSettledAndLive,
} from "./partialLiveBuffer";

function makeText(size: number): string {
    let out = "";
    while (out.length < size) {
        out += "lorem ipsum dolor sit amet ";
    }
    return out.slice(0, size);
}

describe("capLiveText (ci#1279)", () => {
    it("keeps short text untouched", () => {
        const text = "hello streamed world";
        expect(capLiveText(text)).toBe(text);
    });

    it("keeps only the trailing window of a long buffer", () => {
        const text = makeText(LIVE_TEXT_LIMIT_CHARS * 3);
        const capped = capLiveText(text);

        expect(capped.length).toBeLessThanOrEqual(LIVE_TEXT_LIMIT_CHARS + LIVE_TRUNCATION_MARKER.length);
        expect(capped.startsWith(LIVE_TRUNCATION_MARKER)).toBe(true);
        // The newest characters (what the user is reading) survive.
        expect(capped.endsWith(text.slice(-256))).toBe(true);
    });

    it("is idempotent once capped", () => {
        const text = makeText(LIVE_TEXT_LIMIT_CHARS * 2);
        const once = capLiveText(text);
        expect(capLiveText(once)).toBe(once);
    });

    it("keeps a bounded buffer over a simulated 200KB stream", () => {
        let buffer = "";
        const chunk = makeText(2048);
        for (let index = 0; index < 100; index += 1) {
            buffer = capLiveText(buffer + chunk);
        }
        expect(buffer.length).toBeLessThanOrEqual(
            LIVE_TEXT_LIMIT_CHARS + LIVE_TRUNCATION_MARKER.length,
        );
    });

    it("caps every thought to the smaller thought window", () => {
        const thoughts = [makeText(LIVE_THOUGHT_LIMIT_CHARS * 3), "short"];
        const capped = capLiveThoughts(thoughts);

        expect(capped).toHaveLength(2);
        expect(capped[0].startsWith(LIVE_TRUNCATION_MARKER)).toBe(true);
        expect(capped[0].length).toBeLessThanOrEqual(
            LIVE_THOUGHT_LIMIT_CHARS + LIVE_TRUNCATION_MARKER.length,
        );
        expect(capped[1]).toBe("short");
        expect(capLiveThought("tiny")).toBe("tiny");
    });
});

describe("splitSettledAndLive (ci#1279)", () => {
    it("returns everything as live when no block settled", () => {
        const text = "just one growing paragraph";
        expect(splitSettledAndLive(text)).toEqual({ settled: "", live: text });
        expect(splitSettledAndLive("")).toEqual({ settled: "", live: "" });
    });

    it("settles completed paragraphs and keeps the tail live", () => {
        const text = "First paragraph.\n\nSecond paragraph.\n\nstill grow";
        const { settled, live } = splitSettledAndLive(text);

        expect(settled).toBe("First paragraph.\n\n");
        expect(live).toBe("Second paragraph.\n\nstill grow");
        // Concatenating the halves is the original text: no markup is lost.
        expect(settled + live).toBe(text);
    });

    it("does not settle inside an open code fence", () => {
        const text = "Intro.\n\n```ts\nconst a = 1;\n\nconst b = 2;\n";
        const { settled, live } = splitSettledAndLive(text);

        expect(settled).toBe("Intro.\n\n");
        expect(live.startsWith("```ts")).toBe(true);
    });

    it("settles a block once its fence closed", () => {
        const text = "Intro.\n\n```ts\nconst a = 1;\n```\n\nnext block\n\nstill typing";
        const { settled, live } = splitSettledAndLive(text);

        expect(settled).toBe("Intro.\n\n```ts\nconst a = 1;\n```\n\n");
        expect(live).toBe("next block\n\nstill typing");
        expect(settled + live).toBe(text);
    });

    it("keeps markup equivalence for a finished long answer", () => {
        const blocks: string[] = [];
        for (let index = 0; index < 40; index += 1) {
            blocks.push(`## Heading ${index}\n\nBody ${index} with **bold** text.`);
        }
        const text = `${blocks.join("\n\n")}\n\n`;
        const { settled, live } = splitSettledAndLive(text);

        expect(settled + live).toBe(text);
        // Every closed block before the trailing one is settled markdown, so
        // the memoised parse only reruns on block boundaries - not per delta.
        expect(settled.endsWith("## Heading 39\n\n")).toBe(true);
        expect(live.trim()).toBe("Body 39 with **bold** text.");
    });
});

describe("streaming parse budget (ci#1279 acceptance)", () => {
    /**
     * The acceptance criterion is "markdown parses per delta = 0" for a 200 KB
     * stream. `MessageMarkdown` is memoised by its text and only ever receives
     * the settled prefix, so the number of markdown parses equals the number of
     * *distinct* settled strings. This drives the real buffering + splitting
     * code over a delta burst and counts those distinct strings, which is the
     * parse counter without needing a DOM renderer.
     */
    function runBurst(options: {
        totalChars: number;
        deltaChars: number;
        commitsPerSecond: number;
        deltasPerCommit: number;
    }) {
        const { totalChars, deltaChars, commitsPerSecond, deltasPerCommit } = options;
        const commitIntervalMs = 1000 / commitsPerSecond;

        // Build a realistic markdown answer that is at least as long as the
        // stream we want to feed.
        const blocks: string[] = [];
        let built = "";
        for (let index = 0; built.length < totalChars; index += 1) {
            blocks.push(
                `## Step ${index}\n\nSome **bold** prose for step ${index} with a list:\n\n- item a\n- item b`,
            );
            built = `${blocks.join("\n\n")}\n\n`;
        }
        const stream = built.slice(0, totalChars);

        let buffer = "";
        let streamed = 0;
        let elapsedMs = 0;
        let commits = 0;
        const parseKeys = new Set<string>();
        let maxBufferChars = 0;

        while (streamed < stream.length) {
            const next = stream.slice(streamed, streamed + deltaChars);
            streamed += next.length;
            // Every delta re-caps the live buffer, exactly like appendPartialMessage.
            buffer = capLiveText(buffer + next);

            if ((streamed / deltaChars) % deltasPerCommit === 0 || streamed >= stream.length) {
                // One throttled commit.
                elapsedMs += commitIntervalMs;
                commits += 1;
                // Only the settled prefix reaches the markdown renderer; the
                // memo means a repeated string does not re-parse.
                parseKeys.add(splitSettledAndLive(buffer).settled);
                maxBufferChars = Math.max(maxBufferChars, buffer.length);
            }
        }

        return { commits, parses: parseKeys.size, maxBufferChars, streamed, elapsedMs };
    }

    it("does not re-parse markdown per delta over a 200KB stream", () => {
        const result = runBurst({
            totalChars: 200 * 1024,
            deltaChars: 256,
            commitsPerSecond: 4,
            deltasPerCommit: 4,
        });

        expect(result.streamed).toBe(200 * 1024);
        expect(result.commits).toBeGreaterThan(100);
        // A parse can only happen on a throttled commit, never per delta: the
        // old code parsed once per delta (a 60fps stream = ~800 parses here).
        expect(result.parses).toBeLessThanOrEqual(result.commits);
        expect(result.parses).toBeLessThan(200 * 1024 / 4);
        // ...and the commit rate itself is capped at 4/s.
        const seconds = result.elapsedMs / 1000;
        expect(result.parses).toBeLessThanOrEqual(Math.ceil(seconds * 4) + 1);
        // The live buffer never exceeds its cap, so the renderer's working set
        // stays flat over a 10-minute simulated stream.
        expect(result.maxBufferChars).toBeLessThanOrEqual(
            LIVE_TEXT_LIMIT_CHARS + LIVE_TRUNCATION_MARKER.length,
        );
    });

    it("keeps a flat buffer over a 10-minute simulated stream", () => {
        let buffer = "";
        const chunk = "x".repeat(512);
        let peak = 0;
        for (let tick = 0; tick < 4 * 60 * 10; tick += 1) {
            buffer = capLiveText(buffer + chunk);
            peak = Math.max(peak, buffer.length);
        }
        expect(peak).toBeLessThanOrEqual(LIVE_TEXT_LIMIT_CHARS + LIVE_TRUNCATION_MARKER.length);
    });

    it("renders the growing tail as plain text, not markdown", () => {
        const { settled, live } = splitSettledAndLive(
            "Intro paragraph that settled.\n\nstill writing\n\nstill writing more",
        );
        expect(settled).toBe("Intro paragraph that settled.\n\n");
        expect(settled + live).toBe(
            "Intro paragraph that settled.\n\nstill writing\n\nstill writing more",
        );
        // Everything after the last settled boundary stays in the plain-text
        // live region, so no markdown/Prism work happens for the growing tail.
        expect(live.startsWith("still writing")).toBe(true);
    });

    it("keeps markup equivalence for a finished message", () => {
        // Once the turn finished, the bubble renders the full text (no live
        // split), so settled + live must reconstruct the original byte for byte.
        const text = "## Title\n\nBody with `code`.\n\n```ts\nconst a = 1;\n```\n\ntail";
        const { settled, live } = splitSettledAndLive(text);
        expect(settled + live).toBe(text);
    });
});

describe("ci#1640: live buffer array caps", () => {
    it("keeps every reasoning entry while the array is within budget", () => {
        const thoughts = Array.from({ length: LIVE_THOUGHT_COUNT_LIMIT }, (_, i) => `step ${i}`);
        expect(capLiveThoughtArray(thoughts)).toBe(thoughts);
    });

    it("keeps only the newest reasoning entries of a very long turn", () => {
        const thoughts = Array.from({ length: 1000 }, (_, i) => `step ${i}`);
        const capped = capLiveThoughtArray(thoughts);
        expect(capped).toHaveLength(LIVE_THOUGHT_COUNT_LIMIT);
        expect(capped[capped.length - 1]).toBe("step 999");
        expect(capped[0]).toBe(`step ${1000 - LIVE_THOUGHT_COUNT_LIMIT}`);
    });

    it("keeps only the newest tool calls of a very long turn", () => {
        const calls = Array.from({ length: 500 }, (_, i) => ({ name: `tool-${i}` }));
        const capped = capLiveToolCalls(calls);
        expect(capped).toHaveLength(LIVE_TOOL_CALL_LIMIT);
        expect(capped[capped.length - 1]).toEqual({ name: "tool-499" });
    });

    it("bounds a runaway turn across both dimensions", () => {
        // 300 reasoning entries x 32 KB each would be ~10 MB without the caps.
        let thoughts: string[] = [];
        let calls: Array<{ name: string }> = [];
        for (let step = 0; step < 300; step += 1) {
            thoughts = capLiveThoughtArray(
                capLiveThoughts([...thoughts, "y".repeat(32 * 1024)]),
            );
            calls = capLiveToolCalls([...calls, { name: `tool-${step}` }]);
        }
        expect(thoughts).toHaveLength(LIVE_THOUGHT_COUNT_LIMIT);
        expect(calls).toHaveLength(LIVE_TOOL_CALL_LIMIT);
        const perThought = LIVE_THOUGHT_LIMIT_CHARS + LIVE_TRUNCATION_MARKER.length;
        const bytes = thoughts.reduce((sum, thought) => sum + thought.length, 0);
        expect(bytes).toBeLessThanOrEqual(LIVE_THOUGHT_COUNT_LIMIT * perThought);
    });
});
