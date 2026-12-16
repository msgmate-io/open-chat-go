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
 * Pure, exported so the memo contract can be asserted without a DOM renderer.
 *
 * Returns `true` when the history subtree must be skipped (nothing that it
 * renders changed). A streamed delta changes none of these props: it only
 * mutates the partial-message store.
 */
export function areTranscriptHistoryPropsEqual(
    prev: TranscriptHistoryProps,
    next: TranscriptHistoryProps,
): boolean {
    return (
        prev.rows === next.rows &&
        prev.chat === next.chat &&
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
