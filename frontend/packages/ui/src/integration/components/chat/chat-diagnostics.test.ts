import { describe, expect, it } from "vitest";
import {
  BREADCRUMB_LIMIT,
  DIAGNOSTICS_STORAGE_KEY,
  createBreadcrumbRing,
  createChatDiagnostics,
  createRateCounter,
  createVisibilityGate,
  isDiagnosticsModeEnabled,
  type DiagStorage,
} from "./chat-diagnostics";

// ci#1280: the diagnostics ring buffer, the crash marker and the hidden-tab
// gate are the three pieces the resilience work depends on, and all three are
// pure - so they are covered here, in the DOM-free unit project.

function memoryStorage(seed?: string): DiagStorage & { raw(): string | null } {
  const map = new Map<string, string>();
  if (seed !== undefined) map.set(DIAGNOSTICS_STORAGE_KEY, seed);
  return {
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => void map.set(key, value),
    removeItem: (key) => void map.delete(key),
    raw: () => map.get(DIAGNOSTICS_STORAGE_KEY) ?? null,
  };
}

describe("breadcrumb ring", () => {
  it("caps at 50 entries and keeps the most recent ones", () => {
    const ring = createBreadcrumbRing();
    for (let i = 0; i < BREADCRUMB_LIMIT + 25; i += 1) {
      ring.push(`event-${i}`, i);
    }
    expect(ring.size()).toBe(50);
    expect(ring.limit).toBe(50);
    const messages = ring.messages();
    expect(messages).toHaveLength(50);
    // The oldest 25 were evicted; the newest is last.
    expect(messages[0]).toBe("event-25");
    expect(messages[49]).toBe("event-74");
  });

  it("returns copies so callers cannot mutate the buffer", () => {
    const ring = createBreadcrumbRing(2);
    ring.push("a", 1);
    const entries = ring.entries();
    entries[0].message = "mutated";
    expect(ring.messages()).toEqual(["a"]);
  });
});

describe("crash marker", () => {
  it("reports an unclean previous session when no shutdown marker was written", () => {
    const storage = memoryStorage();
    // persistIntervalMs: 0 => every breadcrumb reaches storage, which is what
    // the hot path does for important events (deltas are throttled on purpose).
    const first = createChatDiagnostics({ storage, now: () => 1000, persistIntervalMs: 0 });
    first.startSession("/chat/abc");
    first.record("delta:chat=abc len=120");
    first.record("send chat=abc chars=5");
    // Renderer dies here: no pagehide/beforeunload, so no marker.

    const second = createChatDiagnostics({ storage, now: () => 2000 });
    const previous = second.startSession("/chat/abc");
    expect(previous.previous_session).toBe("unclean");
    expect(previous.route).toBe("/chat/abc");
    expect(previous.breadcrumbs).toEqual([
      "delta:chat=abc len=120",
      "send chat=abc chars=5",
    ]);
  });

  it("reports a clean previous session after the pagehide beacon ran", () => {
    const storage = memoryStorage();
    const first = createChatDiagnostics({ storage, now: () => 1000 });
    first.startSession("/chat/abc");
    first.record("send chat=abc chars=5");
    first.markCleanShutdown();
    expect(first.isCleanShutdown()).toBe(true);

    const second = createChatDiagnostics({ storage, now: () => 2000 });
    expect(second.startSession("/chat/abc").previous_session).toBe("clean");
  });

  it("starts a session without a marker as unknown", () => {
    const diagnostics = createChatDiagnostics({ storage: memoryStorage(), now: () => 1 });
    expect(diagnostics.startSession("/chat/abc").previous_session).toBe("unknown");
  });

  it("keeps the last render error in the report of the next load", () => {
    const storage = memoryStorage();
    const first = createChatDiagnostics({ storage, now: () => 1000, persistIntervalMs: 0 });
    first.startSession("/chat/abc");
    first.record("send chat=abc chars=5");
    const report = first.reportError(new Error("boom"), { route: "/chat/abc", componentStack: "at MessagesView" });

    expect(report.route).toBe("/chat/abc");
    expect(report.message).toBe("boom");
    expect(report.componentStack).toBe("at MessagesView");
    // The report carries the crumbs recorded before the crash ...
    expect(report.breadcrumbs).toContain("send chat=abc chars=5");
    // ... and the crash itself joins the ring for the next load.
    expect(first.messages()).toContain("error: boom");

    const previous = createChatDiagnostics({ storage, now: () => 2000 }).startSession("/chat/abc");
    expect(previous.previous_session).toBe("unclean");
    expect(previous.lastError?.message).toBe("boom");
  });

  it("survives broken storage instead of breaking the chat", () => {
    const storage: DiagStorage = {
      getItem: () => {
        throw new Error("blocked");
      },
      setItem: () => {
        throw new Error("quota");
      },
      removeItem: () => {
        throw new Error("quota");
      },
    };
    const diagnostics = createChatDiagnostics({ storage, now: () => 42 });
    expect(diagnostics.startSession("/chat/abc").previous_session).toBe("unknown");
    expect(() => diagnostics.record("send")).not.toThrow();
    expect(() => diagnostics.markCleanShutdown()).not.toThrow();
    expect(diagnostics.messages()).toEqual(["send"]);
  });

  it("throttles repeat timings so streaming cannot evict the ring", () => {
    let clock = 0;
    const diagnostics = createChatDiagnostics({ storage: null, now: () => clock });
    diagnostics.startSession("/chat/abc");
    diagnostics.recordTiming("markdown-parse", 12, 500);
    clock = 100;
    diagnostics.recordTiming("markdown-parse", 30, 500);
    clock = 900;
    diagnostics.recordTiming("markdown-parse", 8, 500);

    expect(diagnostics.messages()).toEqual(["markdown-parse 12ms", "markdown-parse 8ms"]);
  });
});

describe("hidden-tab visibility gate", () => {
  it("applies deltas immediately while the tab is visible", () => {
    const applied: string[] = [];
    const gate = createVisibilityGate<string>((item) => applied.push(item), () => false);
    expect(gate.push("delta-1")).toBe(false);
    expect(applied).toEqual(["delta-1"]);
    expect(gate.pending()).toBe(0);
  });

  it("buffers while hidden and replays every delta exactly once on flush", () => {
    let hidden = true;
    const applied: string[] = [];
    const gate = createVisibilityGate<string>((item) => applied.push(item), () => hidden);

    gate.push("delta-1");
    gate.push("delta-2");
    gate.push("delta-3");
    expect(applied).toEqual([]);
    expect(gate.pending()).toBe(3);

    hidden = false;
    expect(gate.flush()).toBe(3);
    expect(applied).toEqual(["delta-1", "delta-2", "delta-3"]);

    // A second flush must not duplicate anything.
    expect(gate.flush()).toBe(0);
    expect(applied).toEqual(["delta-1", "delta-2", "delta-3"]);
  });

  it("keeps ordering across the hide/unhide boundary", () => {
    let hidden = false;
    const applied: string[] = [];
    const gate = createVisibilityGate<string>((item) => applied.push(item), () => hidden);

    gate.push("a");
    hidden = true;
    gate.push("b");
    gate.push("c");
    hidden = false;
    gate.push("d");
    gate.flush();

    expect(applied).toEqual(["a", "d", "b", "c"]);
  });
});

describe("helpers", () => {
  it("detects the ?diag=1 mode only", () => {
    expect(isDiagnosticsModeEnabled("?diag=1")).toBe(true);
    expect(isDiagnosticsModeEnabled("?foo=1&diag=1")).toBe(true);
    expect(isDiagnosticsModeEnabled("?diag=0")).toBe(false);
    expect(isDiagnosticsModeEnabled("?foo=1")).toBe(false);
    expect(isDiagnosticsModeEnabled(undefined)).toBe(false);
  });

  it("counts events inside a sliding window", () => {
    let clock = 0;
    const counter = createRateCounter(1000, () => clock);
    counter.hit();
    clock = 500;
    counter.hit();
    expect(counter.rate()).toBe(2);
    clock = 1200;
    expect(counter.rate()).toBe(1);
    clock = 1600;
    expect(counter.rate()).toBe(0);
  });
});
