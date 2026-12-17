import React, { useMemo } from "react";

import { BotMessageGroup, MessageItem } from "./MessageItem";
import { prepareHistoryNodes } from "./transcriptMemo";
import { windowTranscriptNodes } from "./transcriptWindow";

/**
 * ci#1271: the persisted transcript is a memoised subtree of its own.
 *
 * `MessagesScroll` re-renders on every streamed delta (it subscribes to the
 * partial message of its chat) and used to rebuild the whole transcript with it:
 * `buildMessageGroups(...)` plus a fresh `toItemMessage()` object per row on
 * every commit, with `MessageItem` being a plain function. This component keeps
 * the history out of that path:
 *
 * - `prepareHistoryNodes` caches grouping + the per-row mapping on the rows
 *   array identity, so the node objects keep their identity across deltas;
 * - the component is wrapped in `React.memo` with an explicit comparator that
 *   ignores nothing but also never sees an unstable prop (only `rows`, `chat`,
 *   `chatUUID`, `userUUID`, the two grouping flags and `interactionState`).
 *
 * The live partial bubble is rendered by `MessagesScroll` as a *sibling* of this
 * subtree, so a delta burst re-renders only the streaming bubble (plus the
 * rAF-coalesced scroll pin).
 */

export interface TranscriptHistoryProps {
    /** Persisted transcript rows, newest-first (the store order). */
    rows: any[] | null | undefined;
    /** Chat object; only identity matters (its config picks the UI extension). */
    chat: any;
    chatUUID?: string;
    /** Only the viewer's uuid decides `selfIsSender`, so the user object is not a prop. */
    userUUID?: string | null;
    /** `ChatUIExtension.groupConsecutiveMessages`. */
    groupConsecutive: boolean;
    /** `ChatUIExtension.inlineConfirmableActions`. */
    suppressConfirmableEvents: boolean;
    interactionState?: string | null;
}

/**
 * ci#1271: stable identity key for the `chat` prop.
 *
 * The chat store hands out a fresh chat object on every streamed delta, so
 * comparing `prev.chat === next.chat` busted the memo comparator and re-rendered
 * every persisted message once per delta. Only the chat's own *config* decides
 * what the history subtree renders, so key on the sorted primitive members and
 * ignore object/function members (extension instances, callbacks), which are
 * derived from that config.
 */
const CHAT_KEY_MAX_DEPTH = 3;

function isPlainObject(value: any): boolean {
    if (value === null || typeof value !== "object") return false;
    const proto = Object.getPrototypeOf(value);
    return proto === Object.prototype || proto === null;
}

function appendChatKeyPart(parts: string[], prefix: string, value: any, depth: number): void {
    if (value === null || value === undefined) {
        parts.push(`${prefix}=${value === null ? "null" : "undefined"}`);
        return;
    }
    const kind = typeof value;
    if (kind === "string" || kind === "number" || kind === "boolean") {
        parts.push(`${prefix}=${String(value)}`);
        return;
    }
    // Callbacks and class instances (UI extension handlers, Dates, ...) are
    // derived from the data fields, so they never decide the history output.
    if (kind === "function" || depth >= CHAT_KEY_MAX_DEPTH) return;
    if (Array.isArray(value)) {
        value.forEach((item, index) => appendChatKeyPart(parts, `${prefix}[${index}]`, item, depth + 1));
        return;
    }
    if (!isPlainObject(value)) return;
    for (const key of Object.keys(value).sort()) {
        appendChatKeyPart(parts, `${prefix}.${key}`, value[key], depth + 1);
    }
}

export function chatTranscriptKey(chat: any): string {
    if (chat === null || chat === undefined) return "";
    if (typeof chat !== "object") return String(chat);

    const parts: string[] = [];
    for (const key of Object.keys(chat).sort()) {
        appendChatKeyPart(parts, key, chat[key], 1);
    }
    return parts.join("\u0001");
}

export function areTranscriptHistoryPropsEqual(
    prev: TranscriptHistoryProps,
    next: TranscriptHistoryProps,
): boolean {
    return (
        prev.rows === next.rows &&
        chatTranscriptKey(prev.chat) === chatTranscriptKey(next.chat) &&
        prev.chatUUID === next.chatUUID &&
        prev.userUUID === next.userUUID &&
        prev.groupConsecutive === next.groupConsecutive &&
        prev.suppressConfirmableEvents === next.suppressConfirmableEvents &&
        prev.interactionState === next.interactionState
    );
}

export const TranscriptHistory = React.memo(function TranscriptHistory({
    rows,
    chat,
    chatUUID,
    userUUID,
    groupConsecutive,
    suppressConfirmableEvents,
    interactionState,
}: TranscriptHistoryProps) {
    const allNodes = useMemo(
        () => prepareHistoryNodes({ rows, userUUID, groupConsecutive, suppressConfirmableEvents }),
        [rows, userUUID, groupConsecutive, suppressConfirmableEvents],
    );

    // ci#1640: keep a constant ceiling on mounted history nodes. Without it a
    // long-running interaction grows the DOM (and with it Chrome's renderer
    // memory) until the tab dies. Short transcripts are returned untouched.
    const nodes = useMemo(() => windowTranscriptNodes(allNodes), [allNodes]);
    const hiddenNodes = allNodes.length - nodes.length;

    return (
        <>
            {hiddenNodes > 0 && (
                <p
                    className="px-2 py-1 text-center text-xs text-muted-foreground"
                    data-testid="transcript-window-note"
                >
                    {hiddenNodes} earlier {hiddenNodes === 1 ? "entry" : "entries"} hidden
                    to keep this tab responsive.
                </p>
            )}
            {nodes.map((node) =>
                node.kind === "group" ? (
                    <BotMessageGroup
                        key={node.key}
                        messages={node.messages}
                        chat={chat}
                        chatUUID={chatUUID}
                        rerunSourceMessageUUID={node.rerunSourceMessageUUID}
                        interactionState={interactionState}
                    />
                ) : (
                    <MessageItem
                        key={node.key}
                        message={node.message}
                        chat={chat}
                        chatUUID={chatUUID}
                        rerunSourceMessageUUID={node.rerunSourceMessageUUID}
                        selfIsSender={node.selfIsSender}
                        isBotChat={true}
                        interactionState={interactionState}
                    />
                ),
            )}
        </>
    );
}, areTranscriptHistoryPropsEqual);
