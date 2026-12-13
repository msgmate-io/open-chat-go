/**
 * ci#1272 acceptance 3: poll `GET /chats/{uuid}/messages/streaming` while a
 * completion is in flight but the websocket is not delivering deltas.
 *
 * The page reload path rehydrates the in-flight snapshot once. If the socket
 * was down at load time nothing else arrives on its own, so the transcript
 * would freeze on an old partial bubble. This loop re-fetches the snapshot
 * every few seconds until the interaction is no longer in flight (the bubble
 * left the store, i.e. the final message landed) and then stops for good.
 *
 * All timing/inspection is injectable so the loop can be unit tested without
 * fake network or real timers.
 */

/** Poll cadence for the offline snapshot fallback. */
export const STREAMING_SNAPSHOT_POLL_MS = 3000;

export interface StreamingSnapshotPollLoopOptions<T> {
  /** Whether a completion is still in flight; `false` stops the loop. */
  isActive: () => boolean;
  /** True while the socket delivers deltas - polling is skipped then. */
  isSocketOpen?: () => boolean;
  /** Fetch the snapshot; `null` means "nothing to apply this tick". */
  fetchSnapshot: () => Promise<T | null>;
  /** Apply a fetched snapshot (never called with `null`). */
  applySnapshot: (snapshot: T) => void;
  intervalMs?: number;
  setTimer?: (fn: () => void, ms: number) => unknown;
  clearTimer?: (handle: unknown) => void;
}

export interface StreamingSnapshotPollLoop {
  /** Stop polling; idempotent. */
  stop: () => void;
  /** Run one poll tick eagerly (exposed for tests and reconnects). */
  tick: () => Promise<void>;
}

/**
 * Start the fallback poll loop. Returns a handle whose `stop()` is safe to call
 * from a React effect cleanup, twice, or after the loop stopped itself.
 */
export function startStreamingSnapshotPoll<T>(
  options: StreamingSnapshotPollLoopOptions<T>,
): StreamingSnapshotPollLoop {
  const {
    isActive,
    isSocketOpen,
    fetchSnapshot,
    applySnapshot,
    intervalMs = STREAMING_SNAPSHOT_POLL_MS,
    setTimer = (fn, ms) => setInterval(fn, ms),
    clearTimer = handle => clearInterval(handle as ReturnType<typeof setInterval>),
  } = options;

  let stopped = false;
  let inFlight = false;
  let handle: unknown = null;

  const stop = () => {
    if (stopped) return;
    stopped = true;
    if (handle !== null) {
      clearTimer(handle);
      handle = null;
    }
  };

  const tick = async () => {
    if (stopped) return;
    if (!isActive()) {
      // The interaction finished: drop the last partial bubble for good
      // instead of polling forever after the stream ended.
      stop();
      return;
    }
    // Live deltas win; do not hammer the endpoint while the socket is healthy.
    if (isSocketOpen?.()) return;
    if (inFlight) return;
    inFlight = true;
    try {
      const snapshot = await fetchSnapshot();
      if (snapshot === null || snapshot === undefined) return;
      if (stopped) return;
      applySnapshot(snapshot);
      // A snapshot that is no longer in flight means the final persisted
      // message landed; the next tick sees `isActive() === false`.
    } catch {
      // Polling is best-effort: a failed tick must not kill the loop.
    } finally {
      inFlight = false;
    }
  };

  if (!isActive()) return { stop, tick };

  handle = setTimer(() => {
    void tick();
  }, intervalMs);

  return { stop, tick };
}
