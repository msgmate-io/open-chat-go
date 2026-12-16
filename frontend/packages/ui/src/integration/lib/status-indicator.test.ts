import { describe, expect, it } from "vitest";
import {
  BOOTING_STATUS_LABEL,
  QUEUED_STATUS_LABEL,
  isQueuePendingMessage,
  resolveChatTurnStatus,
  resolveStatusIndicator,
} from "./status-indicator";

const idle = {
  finished: false,
  queuePending: false,
  hasText: false,
  hasThoughts: false,
  toolCallCount: 0,
};

describe("resolveStatusIndicator", () => {
  it("shows the booting placeholder for an empty, in-flight turn", () => {
    expect(resolveStatusIndicator(idle)).toEqual({ kind: "booting", label: BOOTING_STATUS_LABEL });
  });

  it("shows the queued placeholder while the interaction sits in the queue", () => {
    expect(resolveStatusIndicator({ ...idle, queuePending: true })).toEqual({
      kind: "queued",
      label: QUEUED_STATUS_LABEL,
    });
  });

  it("stops showing a placeholder once the turn produced anything", () => {
    expect(resolveStatusIndicator({ ...idle, hasText: true })).toBeNull();
    expect(resolveStatusIndicator({ ...idle, hasThoughts: true })).toBeNull();
    expect(resolveStatusIndicator({ ...idle, toolCallCount: 1 })).toBeNull();
  });

  it("stops showing a placeholder once the turn finished", () => {
    expect(resolveStatusIndicator({ ...idle, finished: true })).toBeNull();
    // A finished, still-queued message also renders nothing.
    expect(resolveStatusIndicator({ ...idle, finished: true, queuePending: true })).toBeNull();
  });
});

describe("isQueuePendingMessage", () => {
  it("recognises the queue_state marker", () => {
    expect(isQueuePendingMessage({ meta_data: { queue_state: "queued" } })).toBe(true);
  });

  it("recognises the synthetic queued placeholder uuid", () => {
    expect(isQueuePendingMessage({ uuid: "queued_1234" })).toBe(true);
  });

  it("is false for a normal message", () => {
    expect(isQueuePendingMessage({ uuid: "msg_1", meta_data: { queue_state: "running" } })).toBe(false);
    expect(isQueuePendingMessage({})).toBe(false);
    expect(isQueuePendingMessage({ meta_data: null })).toBe(false);
  });
});

// Regression coverage for the "two bot bubbles" bug: a queued chat-level state
// and a booting empty partial message used to render as two separate rows. The
// merge helper must always collapse them into one indicator (or none).
describe("resolveChatTurnStatus", () => {
  const activeTurn = {
    isActive: true,
    source: "queue",
    state: "queued",
    queuePendingMessage: false,
    hasText: false,
    hasThoughts: false,
    toolCallCount: 0,
  };

  it("renders a single queued widget while the agent sits in the queue", () => {
    const status = resolveChatTurnStatus(activeTurn);
    expect(status).toEqual({ kind: "queued", label: QUEUED_STATUS_LABEL });
    expect(Array.isArray(status)).toBe(false);
  });

  it("replaces the queued label with booting in place instead of appending a row", () => {
    const queued = resolveChatTurnStatus(activeTurn);
    const booting = resolveChatTurnStatus({
      ...activeTurn,
      // chat-level lifecycle moved on, the queue marker is gone
      source: null,
      state: "working",
      queuePendingMessage: false,
    });

    expect(queued).toEqual({ kind: "queued", label: QUEUED_STATUS_LABEL });
    expect(booting).toEqual({ kind: "booting", label: BOOTING_STATUS_LABEL });
    // exactly one widget at a time: the second state replaces the first
    expect([queued, booting].filter(Boolean)).toHaveLength(2);
    expect(queued?.kind).not.toBe(booting?.kind);
  });

  it("still collapses queued + booting signals into ONE indicator", () => {
    // Both a queued chat status and a booting (queue-marked) partial message
    // are present in the same render pass.
    const status = resolveChatTurnStatus({
      ...activeTurn,
      source: "queue",
      state: "queued",
      queuePendingMessage: true,
    });

    expect(status).toEqual({ kind: "queued", label: QUEUED_STATUS_LABEL });
    expect(JSON.stringify(status).match(/Msgmate /g)).toHaveLength(1);
  });

  it("disappears once the bot produced content or the turn ended", () => {
    expect(resolveChatTurnStatus({ ...activeTurn, hasText: true })).toBeNull();
    expect(resolveChatTurnStatus({ ...activeTurn, hasThoughts: true })).toBeNull();
    expect(resolveChatTurnStatus({ ...activeTurn, toolCallCount: 1 })).toBeNull();
    expect(resolveChatTurnStatus({ ...activeTurn, isActive: false })).toBeNull();
  });
});
