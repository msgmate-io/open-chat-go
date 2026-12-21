import { describe, expect, it } from "vitest";

import {
    areTranscriptHistoryPropsEqual,
    chatTranscriptKey,
    type TranscriptHistoryProps,
} from "./TranscriptHistory";

// ci#1271: a streamed delta hands the history a brand-new chat object while its
// render-relevant config stays put. Comparing the chat prop by object identity
// re-rendered every persisted message once per delta; the memo must key on the
// chat's config data instead.

const rows = [{ uuid: "row-1" }, { uuid: "row-2" }, { uuid: "row-3" }];

const makeProps = (chat: any): TranscriptHistoryProps => ({
    rows,
    chat,
    chatUUID: "chat-1",
    userUUID: "user-1",
    groupConsecutive: true,
    suppressConfirmableEvents: true,
    interactionState: "active",
});

describe("transcript chat identity (ci#1271)", () => {
    it("keeps the same key for a re-created chat object with an unchanged config", () => {
        const a = { uuid: "chat-1", name: "chat", config: { chat_backend: "msgmate.io" } };
        const b = { uuid: "chat-1", name: "chat", config: { chat_backend: "msgmate.io" } };

        expect(a).not.toBe(b);
        expect(chatTranscriptKey(a)).toBe(chatTranscriptKey(b));
    });

    it("ignores callbacks and other non-data members", () => {
        const a = { uuid: "chat-1", setChat: () => undefined, updatedAt: new Date(0) };
        const b = { uuid: "chat-1", setChat: () => undefined, updatedAt: new Date(1) };

        expect(chatTranscriptKey(a)).toBe(chatTranscriptKey(b));
    });

    it("changes the key when a nested render-relevant field changes", () => {
        const a = { uuid: "chat-1", config: { chat_backend: "msgmate.io" } };
        const b = { uuid: "chat-1", config: { chat_backend: "openai" } };

        expect(chatTranscriptKey(a)).not.toBe(chatTranscriptKey(b));
    });

    it("bails out of the history memo when only the chat object identity changed", () => {
        const prev = makeProps({ uuid: "chat-1", config: { chat_backend: "msgmate.io" } });
        const next = makeProps({ uuid: "chat-1", config: { chat_backend: "msgmate.io" } });

        // This is exactly the shape a streamed delta produces: a fresh chat object
        // with identical content.
        expect(next.chat).not.toBe(prev.chat);
        expect(areTranscriptHistoryPropsEqual(prev, next)).toBe(true);
    });

    it("still re-renders the history when the chat config actually changed", () => {
        const prev = makeProps({ uuid: "chat-1", config: { chat_backend: "msgmate.io" } });
        const next = makeProps({ uuid: "chat-1", config: { chat_backend: "openai" } });

        expect(areTranscriptHistoryPropsEqual(prev, next)).toBe(false);
    });
});