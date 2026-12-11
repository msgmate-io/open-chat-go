/**
 * ci#1280: chat resilience diagnostics.
 *
 * A renderer crash (SIGILL/SIGSEGV) gives the page no JS-level event at all -
 * the tab is simply replaced by the browser's "Aw, Snap!" page. The only way to
 * observe such a crash is a marker written on a *clean* shutdown: the marker
 * survives a normal unload but is missing after a crash, so the next load can
 * report `previous_session=unclean`.
 *
 * On top of that marker we keep a tiny ring buffer of the last 50 user/stream
 * events ("breadcrumbs"), so both a caught render error and the report of the
 * next load say what the tab was doing right before it died.
 *
 * This module is dependency free; the browser wiring lives in
 * `installChatDiagnostics()` and is opt-in from the page.
 */

export const BREADCRUMB_LIMIT = 50;

/** Where the session marker lives (localStorage, per browser profile). */
export const DIAGNOSTICS_STORAGE_KEY = "openchat:diag:session";

/** Support handle: `window.__openchat_diag`. */
export const DIAGNOSTICS_GLOBAL_KEY = "__openchat_diag";

/** Throttle for the noisy render-timing breadcrumbs. */
export const RENDER_BREADCRUMB_THROTTLE_MS = 500;

export type Breadcrumb = { at: number; message: string };

export type ChatDiagnosticsErrorReport = {
  message: string;
  name?: string;
  stack?: string;
  componentStack?: string;
  route?: string;
  at: number;
  breadcrumbs: string[];
  documentHidden: boolean;
  userAgent?: string;
};

export type StoredDiagSession = {
  startedAt: number;
  route?: string;
  endedAt?: number;
  cleanShutdown: boolean;
  breadcrumbs: string[];
  lastError?: ChatDiagnosticsErrorReport;
};

export type PreviousSessionReport = {
  /**
   * `unclean` means a marker from an earlier session existed but was never
   * closed by a pagehide/beforeunload beacon - the tab died (renderer crash,
   * OOM kill, force quit) instead of navigating away.
   */
  previous_session: "clean" | "unclean" | "unknown";
  route?: string;
  endedAt?: number;
  breadcrumbs: string[];
  lastError?: ChatDiagnosticsErrorReport;
};

export type ChatDiagnosticsSnapshot = {
  route?: string;
  startedAt?: number;
  documentHidden: boolean;
  breadcrumbs: Breadcrumb[];
  lastError?: ChatDiagnosticsErrorReport;
  previousSession: PreviousSessionReport;
};

/** The minimal storage surface we need; injectable so the unit tests stay DOM-free. */
export interface DiagStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

export function nowMs(): number {
  if (typeof performance !== "undefined" && typeof performance.now === "function") {
    return performance.now();
  }
  return Date.now();
}

export function isDocumentHidden(): boolean {
  return typeof document !== "undefined" && document.hidden === true;
}

/** True when the page was opened with `?diag=1`. */
export function isDiagnosticsModeEnabled(
  search: string | undefined = typeof window !== "undefined" ? window.location?.search : undefined,
): boolean {
  if (!search) return false;
  try {
    return new URLSearchParams(search).get("diag") === "1";
  } catch {
    return false;
  }
}

function defaultStorage(): DiagStorage | null {
  try {
    if (typeof localStorage === "undefined") return null;
    const probe = `${DIAGNOSTICS_STORAGE_KEY}:probe`;
    localStorage.setItem(probe, "1");
    localStorage.removeItem(probe);
    return localStorage;
  } catch {
    // Private mode / storage disabled: diagnostics degrade to memory only.
    return null;
  }
}

/**
 * A fixed-capacity FIFO of breadcrumbs. O(1) push, the oldest entry is dropped
 * once the cap is reached so a long streaming session cannot grow the buffer.
 */
export function createBreadcrumbRing(limit: number = BREADCRUMB_LIMIT) {
  const max = Math.max(1, Math.floor(limit));
  const entries: Breadcrumb[] = [];
  return {
    push(message: string, at: number = Date.now()) {
      entries.push({ at, message });
      if (entries.length > max) {
        entries.splice(0, entries.length - max);
      }
      return entries.length;
    },
    entries(): Breadcrumb[] {
      return entries.map((entry) => ({ ...entry }));
    },
    messages(): string[] {
      return entries.map((entry) => entry.message);
    },
    size(): number {
      return entries.length;
    },
    clear() {
      entries.length = 0;
    },
    limit: max,
  };
}

export interface ChatDiagnosticsOptions {
  storage?: DiagStorage | null;
  now?: () => number;
  breadcrumbLimit?: number;
  isHidden?: () => boolean;
  userAgent?: string;
  /** Do not write the marker more often than this while streaming. */
  persistIntervalMs?: number;
}

export function createChatDiagnostics(options: ChatDiagnosticsOptions = {}) {
  const storage = options.storage ?? null;
  const now = options.now ?? (() => Date.now());
  const isHidden = options.isHidden ?? (() => false);
  const persistIntervalMs = options.persistIntervalMs ?? 2000;
  const ring = createBreadcrumbRing(options.breadcrumbLimit ?? BREADCRUMB_LIMIT);
  const lastTimingAt = new Map<string, number>();

  let route: string | undefined;
  let startedAt: number | undefined;
  let lastPersistAt = 0;
  let cleanShutdown = false;
  let lastError: ChatDiagnosticsErrorReport | undefined;

  const buildSession = (): StoredDiagSession => ({
    startedAt: startedAt ?? now(),
    route,
    endedAt: cleanShutdown ? now() : undefined,
    cleanShutdown,
    breadcrumbs: ring.messages(),
    lastError,
  });

  const persist = () => {
    if (!storage) return;
    try {
      storage.setItem(DIAGNOSTICS_STORAGE_KEY, JSON.stringify(buildSession()));
    } catch {
      // Quota/blocked storage must never break the chat.
    }
  };

  const readPreviousSession = (): PreviousSessionReport => {
    if (!storage) {
      return { previous_session: "unknown", breadcrumbs: [] };
    }
    let raw: string | null = null;
    try {
      raw = storage.getItem(DIAGNOSTICS_STORAGE_KEY);
    } catch {
      raw = null;
    }
    if (!raw) {
      return { previous_session: "unknown", breadcrumbs: [] };
    }
    let stored: StoredDiagSession;
    try {
      stored = JSON.parse(raw) as StoredDiagSession;
    } catch {
      return { previous_session: "unknown", breadcrumbs: [] };
    }
    if (!stored || typeof stored !== "object") {
      return { previous_session: "unknown", breadcrumbs: [] };
    }
    const breadcrumbs = Array.isArray(stored.breadcrumbs)
      ? stored.breadcrumbs.filter((entry): entry is string => typeof entry === "string").slice(-ring.limit)
      : [];
    return {
      previous_session: stored.cleanShutdown ? "clean" : "unclean",
      route: typeof stored.route === "string" ? stored.route : undefined,
      endedAt: typeof stored.endedAt === "number" ? stored.endedAt : undefined,
      breadcrumbs,
      lastError: stored.lastError,
    };
  };

  const persistThrottled = () => {
    const at = now();
    if (at - lastPersistAt < persistIntervalMs) return;
    lastPersistAt = at;
    persist();
  };

  return {
    limit: ring.limit,
    setRoute(nextRoute?: string) {
      route = nextRoute;
    },
    getRoute(): string | undefined {
      return route;
    },
    /** Append a breadcrumb. Cheap by design: called from the delta hot path. */
    record(message: string, recordOptions: { persist?: boolean } = {}) {
      ring.push(message, now());
      if (recordOptions.persist) {
        lastPersistAt = now();
        persist();
        return;
      }
      persistThrottled();
    },
    /**
     * Record a measured duration, e.g. `markdown-parse 4ms`. `throttleMs`
     * suppresses repeat entries for the same label so a render-loop metric does
     * not evict the interesting breadcrumbs from the ring.
     */
    recordTiming(label: string, durationMs: number, throttleMs = 0) {
      const at = now();
      if (throttleMs > 0) {
        const last = lastTimingAt.get(label) ?? Number.NEGATIVE_INFINITY;
        if (at - last < throttleMs) return;
      }
      lastTimingAt.set(label, at);
      ring.push(`${label} ${Math.max(0, Math.round(durationMs))}ms`, Date.now());
      persistThrottled();
    },
    breadcrumbs(): Breadcrumb[] {
      return ring.entries();
    },
    messages(): string[] {
      return ring.messages();
    },
    /**
     * Open a fresh session marker and return the verdict on the one that was
     * open before it (so the caller can report `previous_session=unclean`).
     */
    startSession(nextRoute?: string): PreviousSessionReport {
      const previous = readPreviousSession();
      if (nextRoute !== undefined) route = nextRoute;
      startedAt = now();
      cleanShutdown = false;
      lastError = undefined;
      ring.clear();
      lastPersistAt = now();
      persist();
      return previous;
    },
    /** Called from the pagehide/beforeunload beacon: this session ended cleanly. */
    markCleanShutdown() {
      if (startedAt === undefined) return;
      cleanShutdown = true;
      lastPersistAt = now();
      persist();
    },
    isCleanShutdown(): boolean {
      return cleanShutdown;
    },
    /** Build the report handed to the error panel and to support. */
    reportError(error: unknown, info: { route?: string; componentStack?: string } = {}): ChatDiagnosticsErrorReport {
      const normalized = error instanceof Error ? error : new Error(String(error));
      const report: ChatDiagnosticsErrorReport = {
        message: normalized.message || normalized.name || "Unknown render error",
        name: normalized.name,
        stack: normalized.stack,
        componentStack: info.componentStack,
        route: info.route ?? route,
        at: now(),
        breadcrumbs: ring.messages(),
        documentHidden: isHidden(),
        userAgent: options.userAgent,
      };
      lastError = report;
      ring.push(`error: ${report.message}`, Date.now());
      lastPersistAt = now();
      persist();
      return report;
    },
    lastError(): ChatDiagnosticsErrorReport | undefined {
      return lastError;
    },
    currentSession(): StoredDiagSession {
      return buildSession();
    },
    previousSession(): PreviousSessionReport {
      return readPreviousSession();
    },
    snapshot(): ChatDiagnosticsSnapshot {
      return {
        route,
        startedAt,
        documentHidden: isHidden(),
        breadcrumbs: ring.entries(),
        lastError,
        previousSession: readPreviousSession(),
      };
    },
  };
}

export type ChatDiagnostics = ReturnType<typeof createChatDiagnostics>;

/**
 * Process-wide diagnostics instance. Not wired to the browser until
 * `installChatDiagnostics()` runs, so importing this from a shared barrel is
 * side-effect free.
 */
export const chatDiagnostics: ChatDiagnostics = createChatDiagnostics({
  storage: defaultStorage(),
  isHidden: isDocumentHidden,
  userAgent: typeof navigator !== "undefined" ? navigator.userAgent : undefined,
});

export type VisibilityGate<T> = {
  /** Apply immediately when visible, buffer while the tab is hidden. */
  push(item: T): boolean;
  /** Replay every buffered item in arrival order; returns how many. */
  flush(): number;
  pending(): number;
  clear(): void;
};

/**
 * Buffers work that must not run in a background tab (websocket delta
 * application) and replays it verbatim once the tab is visible again, so the
 * transcript catches up exactly - nothing dropped, nothing applied twice.
 */
export function createVisibilityGate<T>(
  apply: (item: T) => void,
  isHidden: () => boolean = isDocumentHidden,
): VisibilityGate<T> {
  const buffered: T[] = [];
  return {
    push(item: T) {
      if (!isHidden()) {
        apply(item);
        return false;
      }
      buffered.push(item);
      return true;
    },
    flush() {
      if (buffered.length === 0) return 0;
      const items = buffered.splice(0, buffered.length);
      for (const item of items) {
        apply(item);
      }
      return items.length;
    },
    pending() {
      return buffered.length;
    },
    clear() {
      buffered.length = 0;
    },
  };
}

/** `window.__openchat_diag`: the support-facing handle. */
export type ChatDiagnosticsGlobal = {
  snapshot: () => ChatDiagnosticsSnapshot;
  breadcrumbs: () => string[];
  previousSession: () => PreviousSessionReport;
  reportError: (error: unknown) => ChatDiagnosticsErrorReport;
};

let lifecycleInstalled = false;

/**
 * Start the diagnostics session, expose `window.__openchat_diag` and install the
 * `pagehide`/`beforeunload` clean-shutdown beacon. Returns a disposer.
 */
export function installChatDiagnostics(
  route: string | undefined = typeof window !== "undefined" ? window.location?.pathname : undefined,
): () => void {
  if (typeof window === "undefined" || lifecycleInstalled) {
    return () => {};
  }
  lifecycleInstalled = true;

  const previous = chatDiagnostics.startSession(route);
  chatDiagnostics.record(`session:start route=${route ?? "?"}`, { persist: true });
  if (previous.previous_session === "unclean") {
    chatDiagnostics.record(
      `previous_session=unclean route=${previous.route ?? "?"} crumbs=${previous.breadcrumbs.length}`,
      { persist: true },
    );
    // Observable even without the ?diag=1 overlay; contains no user data.
    console.warn("[openchat] previous session ended unclean", previous);
  }

  const diagGlobal: ChatDiagnosticsGlobal = {
    snapshot: () => chatDiagnostics.snapshot(),
    breadcrumbs: () => chatDiagnostics.messages(),
    previousSession: () => chatDiagnostics.previousSession(),
    reportError: (error: unknown) => chatDiagnostics.reportError(error),
  };
  (window as unknown as Record<string, unknown>)[DIAGNOSTICS_GLOBAL_KEY] = diagGlobal;

  const onCleanShutdown = () => chatDiagnostics.markCleanShutdown();
  const onPersist = () => chatDiagnostics.record("visibility:hidden", { persist: true });

  window.addEventListener("pagehide", onCleanShutdown);
  window.addEventListener("beforeunload", onCleanShutdown);
  document.addEventListener("visibilitychange", onPersist);

  return () => {
    window.removeEventListener("pagehide", onCleanShutdown);
    window.removeEventListener("beforeunload", onCleanShutdown);
    document.removeEventListener("visibilitychange", onPersist);
    delete (window as unknown as Record<string, unknown>)[DIAGNOSTICS_GLOBAL_KEY];
    lifecycleInstalled = false;
  };
}

/** Rate counter used by the `?diag=1` overlay (deltas per second). */
export function createRateCounter(windowMs = 1000, now: () => number = () => Date.now()) {
  const stamps: number[] = [];
  return {
    hit() {
      stamps.push(now());
      const cutoff = now() - windowMs;
      while (stamps.length > 0 && stamps[0] < cutoff) stamps.shift();
      return stamps.length;
    },
    rate() {
      const cutoff = now() - windowMs;
      while (stamps.length > 0 && stamps[0] < cutoff) stamps.shift();
      return stamps.length;
    },
  };
}
