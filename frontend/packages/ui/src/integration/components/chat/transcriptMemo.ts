/**
 * Transcript memo helpers (ci#1271).
 *
 * The chat transcript used to rebuild every message on every streamed delta:
 * `MessagesView` re-renders on each partial-message update, `buildMessageGroups`
 * ran during render and `toItemMessage()` recreated every item object, so no
 * `MessageItem` could ever bail out of re-rendering.
 *
 * The helpers here keep the *inputs* of the memoised transcript stable:
 *
 *  - `toItemMessage` caches the mapped item per source row, so rebuilding a
 *    transcript from the same rows yields referentially identical item objects.
 *  - `buildTranscriptNodes` turns the raw rows into the render-ready node list
 *    (grouping, rerun target, `selfIsSender`) so `MessagesView` can hand it to a
 *    `useMemo` keyed on `messages.rows` only.
 *  - `areItemPropsEqual` is the `React.memo` comparator used by `MessageItem`
 *    and `BotMessageGroup`: a streamed delta never changes any of their props,
 *    so a delta burst re-renders the live partial bubble only.
 *
 * Everything here is pure (and DOM-free) so it can be unit-tested in the node
 * test project.
 */

import { buildMessageGroups, type GroupableMessage } from "../../lib/message-groups";

/** The shape `MessageItem` / `BotMessageGroup` render (was inline in MessagesView). */
export interface TranscriptItemMessage {
  uuid: string;
  text: string;
  send_at: string;
  thoughts: unknown[];
  meta_data?: Record<string, unknown>;
  tool_calls: unknown[];
}

export type TranscriptNode =
  | {
      kind: "single";
      key: string;
      message: TranscriptItemMessage;
      rerunSourceMessageUUID?: string;
      selfIsSender: boolean;
    }
  | {
      kind: "group";
      key: string;
      messages: TranscriptItemMessage[];
      rerunSourceMessageUUID?: string;
    };

/** Shared empty value so an empty transcript keeps one referential identity. */
export const EMPTY_TRANSCRIPT_NODES: TranscriptNode[] = [];

const itemMessageCache = new WeakMap<object, TranscriptItemMessage>();

/**
 * Maps one transcript row to the item shape the message components render.
 *
 * Cached per row object: rows come from immutable JSON payloads (a mutation
 * replaces them), so the same row always maps to the same item and history
 * items keep their prop identity across re-renders.
 */
export function toItemMessage(row: any): TranscriptItemMessage {
  if (row && typeof row === "object") {
    const cached = itemMessageCache.get(row);
    if (cached) return cached;
  }

  const built: TranscriptItemMessage = {
    uuid: row?.uuid,
    text: row?.text || "",
    send_at: row?.send_at || "",
    thoughts: row?.reasoning || [],
    meta_data: row?.meta_data,
    tool_calls: row?.tool_calls || [],
  };

  if (row && typeof row === "object") {
    itemMessageCache.set(row, built);
  }
  return built;
}

export interface BuildTranscriptNodesOptions {
  /** Merge consecutive assistant turns into one bubble. */
  groupConsecutive?: boolean;
  /** Confirmable-action lifecycle events are transparent for grouping. */
  suppressConfirmableEvents?: boolean;
  /** UUID of the signed-in user, used to decide `selfIsSender` per row. */
  selfUserUUID?: string;
}

/**
 * Builds the render-ready transcript nodes from rows supplied newest-first
 * (the order the messages endpoint returns them in).
 */
export function buildTranscriptNodes<T extends GroupableMessage>(
  rowsNewestFirst: readonly T[] | undefined | null,
  options: BuildTranscriptNodesOptions = {},
): TranscriptNode[] {
  if (!rowsNewestFirst || rowsNewestFirst.length === 0) {
    return EMPTY_TRANSCRIPT_NODES;
  }

  // The grouping helper walks the transcript oldest-first.
  const reversedMessages = [...rowsNewestFirst].reverse();

  // Integrations whose bot emits many short turns (the msgmate coder pauses
  // after each confirmed tool call) opt into merging consecutive turns into one
  // bubble. Confirmable-action lifecycle events are transparent for grouping
  // when the extension renders them inline, since the core hides those bubbles
  // entirely.
  const nodes = buildMessageGroups(reversedMessages, {
    groupConsecutive: Boolean(options.groupConsecutive),
    suppressConfirmableEvents: Boolean(options.suppressConfirmableEvents),
  });

  return nodes.map((node) => {
    if (node.kind === "group") {
      return {
        kind: "group" as const,
        key: node.key,
        messages: node.messages.map((message) => toItemMessage(message)),
        rerunSourceMessageUUID: node.rerunSourceMessageUUID,
      };
    }

    const message = node.message;
    return {
      kind: "single" as const,
      key: node.key,
      message: toItemMessage(message),
      rerunSourceMessageUUID: node.rerunSourceMessageUUID,
      selfIsSender: Boolean(options.selfUserUUID && message.sender_uuid === options.selfUserUUID),
    };
  });
}

/**
 * `React.memo` comparator for the transcript item components.
 *
 * Deliberately shallow: every prop of a history item is either a memoised item
 * object, an identity-stable prop of `MessagesView` (`chat`, `chatUUID`) or a
 * scalar, so a streamed delta (which only touches the partial-message store)
 * leaves all of them `Object.is`-equal and the item skips rendering. `chat` is
 * compared by reference on purpose - it is a prop of the view, not a store
 * slice, so it cannot change because of a delta.
 */
export function areItemPropsEqual<T extends object>(prev: T, next: T): boolean {
  if (Object.is(prev, next)) return true;
  if (!prev || !next) return false;

  const prevRecord = prev as Record<string, unknown>;
  const nextRecord = next as Record<string, unknown>;
  const prevKeys = Object.keys(prevRecord);
  if (prevKeys.length !== Object.keys(nextRecord).length) return false;

  for (const key of prevKeys) {
    if (!Object.is(prevRecord[key], nextRecord[key])) return false;
  }
  return true;
}
