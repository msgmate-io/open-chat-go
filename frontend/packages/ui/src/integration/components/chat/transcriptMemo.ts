import { buildMessageGroups } from "../../lib/message-groups";
import { foldInteractionStartRows } from "../../lib/interaction-start-rows";

/**
 * ci#1271: transcript memoisation helpers.
 *
 * The streaming path only ever mutates the partial message of a chat; the
 * persisted transcript rows keep their array identity. `prepareHistoryNodes`
 * caches the grouped/rendered history on that row identity, so a commit caused
 * by a streamed delta hands the very same node array to the memoised history
 * list and no history bubble re-renders.
 *
 * The cache is keyed by the rows array itself (WeakMap) plus the flags that
 * change grouping and the current user (whose uuid decides `selfIsSender`), so
 * a stale entry can never leak across a transcript refetch, a chat switch or a
 * different viewer.
 */

export interface TranscriptItemMessage {
    uuid: string;
    text: string;
    send_at: string;
    thoughts: any[];
    meta_data: any;
    tool_calls: any[];
}

export interface TranscriptHistoryGroupNode {
    kind: "group";
    key: string;
    messages: TranscriptItemMessage[];
    rerunSourceMessageUUID?: string;
}

export interface TranscriptHistoryItemNode {
    kind: "item";
    key: string;
    message: TranscriptItemMessage;
    rerunSourceMessageUUID?: string;
    selfIsSender: boolean;
}

export type TranscriptHistoryNode = TranscriptHistoryGroupNode | TranscriptHistoryItemNode;

export interface TranscriptHistoryInput {
    rows: any[] | null | undefined;
    userUUID?: string | null;
    groupConsecutive: boolean;
    suppressConfirmableEvents: boolean;
}

const EMPTY_ROWS: any[] = [];
const cache = new WeakMap<any[], Map<string, TranscriptHistoryNode[]>>();

/**
 * Stable identity for the "no rows yet" case, so the memo comparison of the
 * history list does not see a fresh `[]` on every render while loading.
 */
export function transcriptRows(rows: any[] | null | undefined): any[] {
    return rows ?? EMPTY_ROWS;
}

export function toItemMessage(message: any): TranscriptItemMessage {
    return {
        uuid: message.uuid,
        text: message.text || "",
        send_at: message.send_at || "",
        thoughts: message.reasoning || [],
        meta_data: message?.meta_data,
        tool_calls: message?.tool_calls || [],
    };
}

function cacheKey(input: TranscriptHistoryInput): string {
    return [
        input.userUUID ?? "",
        input.groupConsecutive ? 1 : 0,
        input.suppressConfirmableEvents ? 1 : 0,
    ].join("|");
}

/**
 * Group the (newest-first) transcript into renderable history nodes.
 *
 * Repeated calls with the same rows array and the same flags return the
 * *identical* node array, which is what lets `React.memo` on the history list
 * bail out of a delta re-render.
 */
export function prepareHistoryNodes(input: TranscriptHistoryInput): TranscriptHistoryNode[] {
    const rows = transcriptRows(input.rows);
    const key = cacheKey(input);

    let perRows = cache.get(rows);
    if (!perRows) {
        perRows = new Map<string, TranscriptHistoryNode[]>();
        cache.set(rows, perRows);
    }

    const cached = perRows.get(key);
    if (cached) return cached;

    // The store keeps messages newest-first; the transcript renders oldest-first.
    const reversedMessages = [...rows].reverse();

    // Fold interaction_start call/result audit rows into one synthetic tool-call
    // message before grouping, so raw result JSON never renders as a chat
    // bubble and the startup reads as a normal collapsible tool group.
    const orderedMessages = foldInteractionStartRows(reversedMessages);

    // Integrations whose bot emits many short turns (the msgmate coder pauses
    // after each confirmed tool call) opt into merging consecutive turns into
    // one bubble. Confirmable-action lifecycle events are transparent for
    // grouping when the extension renders them inline.
    const grouped = buildMessageGroups(orderedMessages, {
        groupConsecutive: input.groupConsecutive,
        suppressConfirmableEvents: input.suppressConfirmableEvents,
    });

    const userUUID = input.userUUID ?? undefined;
    const nodes: TranscriptHistoryNode[] = grouped.map((node: any) => {
        if (node.kind === "group") {
            return {
                kind: "group" as const,
                key: node.key,
                messages: (node.messages ?? []).map(toItemMessage),
                rerunSourceMessageUUID: node.rerunSourceMessageUUID,
            };
        }

        const message = node.message;
        return {
            kind: "item" as const,
            key: node.key,
            message: toItemMessage(message),
            rerunSourceMessageUUID: node.rerunSourceMessageUUID,
            selfIsSender: userUUID === message?.sender_uuid,
        };
    });

    perRows.set(key, nodes);
    return nodes;
}
