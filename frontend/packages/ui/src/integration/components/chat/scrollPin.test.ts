import { describe, expect, it } from "vitest";
import { createScrollPin, isNearScrollBottom } from "./scrollPin";

// The live thought stream uses this predicate to decide whether it is still
// following its newest line. These cases pin the standard chat rule: follow
// while at the bottom, stop following once the reader scrolls up, resume when
// they return to the bottom.
describe("isNearScrollBottom", () => {
  it("is true at the bottom and within the slack threshold", () => {
    expect(isNearScrollBottom({ scrollHeight: 1000, clientHeight: 200, scrollTop: 800 })).toBe(true);
    expect(isNearScrollBottom({ scrollHeight: 1000, clientHeight: 200, scrollTop: 790 })).toBe(true);
  });

  it("is false when the reader scrolled up", () => {
    expect(isNearScrollBottom({ scrollHeight: 1000, clientHeight: 200, scrollTop: 0 })).toBe(false);
    expect(isNearScrollBottom({ scrollHeight: 1000, clientHeight: 200, scrollTop: 700 })).toBe(false);
  });
});

function pinHarness(initialScrollTop: number) {
  const element = { scrollHeight: 1000, clientHeight: 200, scrollTop: initialScrollTop };
  let stuck = isNearScrollBottom(element);
  const pin = createScrollPin({
    getElement: () => element,
    shouldPin: () => stuck,
    // Run the frame synchronously so the test observes the scroll write.
    requestFrame: (cb) => {
      cb();
      return 1;
    },
    cancelFrame: () => {},
  });
  return {
    element,
    scrollToBottom() {
      element.scrollTop = element.scrollHeight - element.clientHeight;
      stuck = isNearScrollBottom(element);
    },
    growBy(pixels: number) {
      element.scrollHeight += pixels;
      pin.schedule();
    },
  };
}

describe("createScrollPin follow/stop/resume", () => {
  it("follows new content while pinned to the bottom", () => {
    const harness = pinHarness(800);
    harness.growBy(400);
    expect(harness.element.scrollTop).toBe(1200);
  });

  it("does not follow new content once the reader scrolled up", () => {
    const harness = pinHarness(0);
    harness.growBy(400);
    expect(harness.element.scrollTop).toBe(0);
  });

  it("resumes following when the reader returns to the bottom", () => {
    const harness = pinHarness(0);
    harness.growBy(400);
    expect(harness.element.scrollTop).toBe(0);
    harness.scrollToBottom();
    harness.growBy(400);
    expect(harness.element.scrollTop).toBe(1600);
  });
});
