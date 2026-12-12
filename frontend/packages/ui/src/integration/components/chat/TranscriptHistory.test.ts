import { describe, expect, it } from "vitest";

import { areTranscriptHistoryPropsEqual, type TranscriptHistoryProps } from "./TranscriptHistory";
import { prepareHistoryNodes } from "./transcriptMemo";

/**
 * ci#1271: a streamed delta must not re-render the persisted transcript.
 *
 * The transcript history is a `React.memo` subtree with the exported comparator
 * below; the live partial bubble is rendered as its sibling by `MessagesScroll`.
 * A delta only mutates the partial-message store, so every prop the history
 * subtree receives keeps its identity and React skips the whole subtree.
 *
 * These tests pin the two halves of that contract deterministically in the node
 * unit project (no DOM renderer): (1) grouping + the per-row `toItemMessage`
 * mapping return the *identical* node array for the same rows, and (2) the memo
 * comparator reports "equal" across a delta burst and "not equal" whenever
 * something the history actually renders changed.
 */

/**
 * A 40-row coder-style transcript: alternating user turns and runs of
 * consecutive automated turns (which `groupConsecutive` merges into one bubble).
 */
function makeRows(count: number) {
    const rows: any[] = [];
    for (let i = 0; i < count; i += 1) {
        // A user turn every 4th row; the rest are consecutive bot turns.
        const isUser = i % 4 === 0;
        rows.push({
            uuid: `row-${i}`,
            sender_uuid: isUser ? "user-1" : "bot-1",
            sender_is_automated: !isUser,
            text: `message ${i}`,
            send_at: `2024-01-01T00:00:${String(i % 60).padStart(2, "0")}Z`,
            reasoning: [],
            meta_data: { finished: true },
            tool_calls: [],
        });
    }
    // The store keeps rows newest-first.
    return rows.reverse();
}

const baseProps = (rows: any[]): TranscriptHistoryProps => ({
    rows,
    chat: { uuid: "chat-1", config: { chat_backend: "msgmate.io" } },
    chatUUID: "chat-1",
    userUUID: "user-1",
    groupConsecutive: true,
    suppressConfirmableEvents: true,
    interactionState: "active",
});

describe("transcript memoisation (ci#1271)", () => {
    it("returns the identical node array for the same rows across a 60-delta burst", () => {
        const rows = makeRows(40);
        const props = baseProps(rows);

        const first = prepareHistoryNodes({
            rows,
            userUUID: props.userUUID,
            groupConsecutive: props.groupConsecutive,
            suppressConfirmableEvents: props.suppressConfirmableEvents,
        });

        // 60 streamed deltas: the partial store mutates, `messages.rows` does not.
        for (let delta = 0; delta < 60; delta += 1) {
            const again = prepareHistoryNodes({
                rows,
                userUUID: props.userUUID,
                groupConsecutive: props.groupConsecutive,
                suppressConfirmableEvents: props.suppressConfirmableEvents,
            });
            expect(again).toBe(first);
            expect(areTranscriptHistoryPropsEqual(props, { ...props })).toBe(true);
        }
    });

    it("bails out of the history re-render when only the partial message changed", () => {
        const rows = makeRows(40);
        const prev = baseProps(rows);
        // `MessagesScroll` re-rendered but hands down the very same props; only
        // the partial message (its sibling) changed.
        const next = { ...prev };

        // `MessagesScroll` re-rendered because the partial message changed; the
        // props it hands to the memoised history are unchanged by identity.
        expect(areTranscriptHistoryPropsEqual(prev, next)).toBe(true);
    });

    it("re-renders the history when something it renders actually changed", () => {
        const rows = makeRows(40);
        const prev = baseProps(rows);

        // A refetch produced a new rows array.
        expect(
            areTranscriptHistoryPropsEqual(prev, baseProps(makeRows(40))),
        ).toBe(false);
        // A different viewer changes `selfIsSender`.
        expect(areTranscriptHistoryPropsEqual(prev, { ...prev, userUUID: "user-2" })).toBe(false);
        // A different interaction state changes the action affordances.
        expect(areTranscriptHistoryPropsEqual(prev, { ...prev, interactionState: "waiting" })).toBe(
            false,
        );
        // Chat identity drives the UI extension resolution.
        expect(areTranscriptHistoryPropsEqual(prev, { ...prev, chat: { uuid: "chat-2" } })).toBe(
            false,
        );
        // The grouping flags change the node structure.
        expect(areTranscriptHistoryPropsEqual(prev, { ...prev, groupConsecutive: false })).toBe(
            false,
        );
        expect(
            areTranscriptHistoryPropsEqual(prev, { ...prev, suppressConfirmableEvents: false }),
        ).toBe(false);
    });

    it("keeps the live partial bubble out of the history nodes", () => {
        const rows = makeRows(40);
        const nodes = prepareHistoryNodes({
            rows,
            userUUID: "user-1",
            groupConsecutive: true,
            suppressConfirmableEvents: true,
        });

        // Every node comes from a persisted row (no `partial_`/`queued_` uuid),
        // because the live bubble is a sibling of the memoised history list.
        const keys = nodes.map((node) => node.key);
        expect(keys.every((key) => !key.includes("partial_") && !key.includes("queued_"))).toBe(
            true,
        );
        // Grouping into consecutive assistant turns is preserved.
        expect(nodes.some((node) => node.kind === "group")).toBe(true);
    });
});
