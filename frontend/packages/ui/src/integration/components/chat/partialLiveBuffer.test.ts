import { describe, expect, it } from "vitest";
import {
    LIVE_TEXT_LIMIT_CHARS,
    LIVE_THOUGHT_LIMIT_CHARS,
    LIVE_TRUNCATION_MARKER,
    capLiveText,
    capLiveThought,
    capLiveThoughts,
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
