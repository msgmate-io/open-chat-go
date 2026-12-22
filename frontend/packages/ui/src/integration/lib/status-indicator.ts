// Assistant "booting" / "queued" status resolution.
//
// While a bot turn has produced no text, no reasoning and no tool calls yet, the
// transcript shows a placeholder status: "queued" while the interaction sits in
// the provider queue, "booting" once it is being picked up. The core renders a
// default indicator; a chat-backend integration can replace it with a compact,
// on-brand one (see `ChatUIExtension.StatusIndicator`). The decision is pure so
// it can be unit-tested without a DOM.

export type StatusIndicatorKind = "booting" | "queued";

export interface StatusIndicatorState {
  kind: StatusIndicatorKind;
  label: string;
}

export interface StatusIndicatorInput {
  /** True once the message is marked finished (no placeholder anymore). */
  finished: boolean;
  /** True while the interaction is held in the provider queue. */
  queuePending: boolean;
  /** True when the turn already produced assistant text. */
  hasText: boolean;
  /** True when the turn already produced reasoning/thoughts. */
  hasThoughts: boolean;
  /** Number of tool calls the turn already emitted. */
  toolCallCount: number;
}

export const BOOTING_STATUS_LABEL = "Msgmate Booting";
export const QUEUED_STATUS_LABEL = "Msgmate Agent Queued";
export const INTERACTION_START_PENDING_HINT = "Setting up the workspace...";

// isInteractionStartPendingMessage recognises a user message the server holds
// pending until the configured interaction_start startup tools have run (the
// message is released only after the startup rows, so it must not be rendered
// as an already-delivered transcript row).
export function isInteractionStartPendingMessage(message: {
  meta_data?: any;
} | null | undefined): boolean {
  const value = message?.meta_data?.interaction_start_pending;
  return value === true || value === "pending";
}

// isInteractionStartPartialMessage recognises the live progress bubble the
// server streams while interaction_start runs. The same steps are already
// persisted as audit rows (which the transcript folds into one tool-call
// group), so rendering the partial as well would duplicate every startup call.
export function isInteractionStartPartialMessage(partial: {
  meta_data?: any;
} | null | undefined): boolean {
  return partial?.meta_data?.partial_phase === "interaction_start";
}

export function interactionStartPendingHintLabel(isPending: boolean): string | null {
  return isPending ? INTERACTION_START_PENDING_HINT : null;
}

// resolveStatusIndicator returns the placeholder to show, or null once the turn
// has anything to render (text, thoughts or a tool call) or has finished.
export function resolveStatusIndicator(input: StatusIndicatorInput): StatusIndicatorState | null {
  if (input.finished) {
    return null;
  }
  if (input.hasText || input.hasThoughts || input.toolCallCount > 0) {
    return null;
  }
  return input.queuePending
    ? { kind: "queued", label: QUEUED_STATUS_LABEL }
    : { kind: "booting", label: BOOTING_STATUS_LABEL };
}

// isQueuePendingMessage mirrors the server's queue markers: a live queue_state
// of "queued", or the synthetic `queued_<chatUUID>` placeholder message.
export function isQueuePendingMessage(message: {
  uuid?: string;
  meta_data?: { queue_state?: string } | null;
}): boolean {
  const queueState = message?.meta_data?.queue_state;
  const uuid = typeof message?.uuid === "string" ? message.uuid : "";
  return queueState === "queued" || uuid.startsWith("queued_");
}

/**
 * Merge the chat-level lifecycle (queue/booting) with an empty in-flight
 * partial message into ONE status indicator for the turn.
 *
 * The opening seconds of a bot turn can carry two independent signals: the
 * chat status may report `source: "queue"` / `state: "queued"` while the
 * partial message placeholder already exists with no content yet. Both used to
 * render their own bubble. Resolving them here yields a single state
 * (`queued` -> `booting` -> null) that the view renders in place, in one row.
 */
export interface ChatTurnStatusInput {
  /** True while the backend reports an active turn for the chat. */
  isActive: boolean;
  /** `chat.status.source` (eg "queue", "user"). */
  source?: string | null;
  /** `chat.status.state` (eg "queued", "working"). */
  state?: string | null;
  /** True when the partial message still carries a queue marker. */
  queuePendingMessage: boolean;
  /** True when the turn already produced assistant text. */
  hasText: boolean;
  /** True when the turn already produced reasoning/thoughts. */
  hasThoughts: boolean;
  /** Number of tool calls the turn already emitted. */
  toolCallCount: number;
}

export function resolveChatTurnStatus(
  input: ChatTurnStatusInput,
): ReturnType<typeof resolveStatusIndicator> {
  if (!input.isActive) {
    return null;
  }
  const queuePending =
    input.source === "queue" ||
    input.state === "queued" ||
    input.queuePendingMessage;
  return resolveStatusIndicator({
    finished: false,
    queuePending,
    hasText: input.hasText,
    hasThoughts: input.hasThoughts,
    toolCallCount: input.toolCallCount,
  });
}
