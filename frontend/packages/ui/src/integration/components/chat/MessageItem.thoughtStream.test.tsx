import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { BotMessageItem } from "./MessageItem";

const chat = { partner: { name: "Bot", is_bot: true } };

function render(message: Record<string, unknown>) {
  return renderToStaticMarkup(
    <BotMessageItem message={message as never} chat={chat as never} />,
  );
}

// A live tool-using turn: one reasoning block (still streaming) and one call.
function liveTurn(thought: string) {
  return {
    uuid: "m-live",
    text: "checking the build",
    meta_data: {
      finished: false,
      timeline: [{ kind: "thought", text: thought, streaming: true }],
    },
    tool_calls: [
      {
        name: "bash",
        arguments: { command: "npm run build" },
        result: { exit_code: 1 },
        status: "failed",
        timeline_index: 1,
      },
    ],
  };
}

function elementWithTestId(html: string, testId: string): string {
  const match = html.match(new RegExp(`<[^>]*data-testid="${testId}"[^>]*>`));
  if (!match) {
    throw new Error(`missing element with data-testid="${testId}"`);
  }
  return match[0];
}

describe("BotMessageItem live thought stream stacking", () => {
  it("keeps the tool call and the thought stream as separate sections", () => {
    const html = render(liveTurn("I should inspect the failing build."));
    // Both widgets render in the same turn...
    expect(html).toContain("I should inspect the failing build.");
    expect(html).toContain("npm run build");
    expect(html).toContain('data-testid="turn-thought-stream"');
    expect(html).toContain('id="tool-call-card-m-live-tool-call-0"');
    // ...and the thought stream is not nested inside the capped sequence: the
    // tool row keeps its own header/state outside it.
    expect(html.indexOf('id="tool-call-card-m-live-tool-call-0"')).toBeLessThan(
      html.indexOf('data-testid="turn-thought-stream"'),
    );
  });

  it("does not unmount the tool call when a new thought arrives", () => {
    const first = render(liveTurn("First thought."));
    const second = render(liveTurn("First thought. Then a second thought."));
    for (const html of [first, second]) {
      expect(html).toContain('id="tool-call-card-m-live-tool-call-0"');
      expect(html).toContain('data-testid="turn-thought-stream"');
    }
  });

  it("caps the uncollapsed thought area at 12rem and scrolls internally", () => {
    const html = render(liveTurn("A very long reasoning block."));
    const body = elementWithTestId(html, "turn-thought-body");
    expect(body).toContain("max-h-48");
    expect(body).toContain("overflow-y-auto");
  });

  it("exposes the expanded state and a live log for the thought stream", () => {
    const html = render(liveTurn("Thinking out loud."));
    expect(elementWithTestId(html, "turn-thought-toggle")).toContain('aria-expanded="true"');
    const body = elementWithTestId(html, "turn-thought-body");
    expect(body).toContain('role="log"');
    expect(body).toContain('aria-live="polite"');
  });
});
