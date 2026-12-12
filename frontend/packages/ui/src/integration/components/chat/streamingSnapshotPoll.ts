/**
 * ci#1272 - offline snapshot polling while a completion is in flight.
 *
 * After a reload the page rehydrates the in-flight bot bubble from
 * `GET /chats/{uuid}/messages/streaming`. Deltas then arrive over the socket.
 * If the socket is *down* at load time nothing updates that bubble, so the
 * client polls the persisted snapshot until the final message appears (the
 * stream finished) or the interaction is no longer active, and then stops.
 */

/** Poll cadence for the streaming snapshot while the interaction stays active. */
export const STREAMING_SNAPSHOT_POLL_MS = 3000;

export type StreamingPollDecision = "poll" | "stop";

export interface StreamingPollInput {
  /** Interaction still in flight (`status.is_active`). */
  isActive: boolean;
  /** The socket is open, so deltas are delivered live and polling is pointless. */
  socketOpen: boolean;
  /** The final persisted message for this interaction is already in the transcript. */
  finalMessagePresent: boolean;
}

/**
 * Decides whether the streaming-snapshot poller should keep polling.
 *
 * Stops as soon as the interaction finished, the final persisted message
 * appeared (the stream completed, so the partial bubble must not be kept
 * alive), or the socket is back (it will stream the rest live).
 */
export function nextStreamingPollDecision({
  isActive,
  socketOpen,
  finalMessagePresent,
}: StreamingPollInput): StreamingPollDecision {
  if (!isActive) return "stop";
  if (finalMessagePresent) return "stop";
  if (socketOpen) return "stop";
  return "poll";
}
