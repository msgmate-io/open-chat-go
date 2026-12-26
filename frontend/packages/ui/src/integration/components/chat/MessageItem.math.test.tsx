import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { BotMessageItem } from "./MessageItem";

const chat = { partner: { name: "Bot", is_bot: true } };

function render(text: string) {
  return renderToStaticMarkup(
    <BotMessageItem
      message={{ uuid: "m-math", text, meta_data: { finished: true } } as never}
      chat={chat as never}
    />,
  );
}

// ci#1925: LaTeX formulas in chat messages must render through KaTeX instead of
// leaking the raw `$...$` source into the transcript.
describe("MessageItem LaTeX math rendering", () => {
  it("renders inline math as KaTeX markup", () => {
    const html = render("the mass-energy relation is $E = mc^2$ exactly");
    expect(html).toContain("katex");
    expect(html).not.toContain("$E = mc^2$");
  });

  it("renders display math as a KaTeX block", () => {
    const html = render("$$\n\\int_0^1 x^2 \\, dx = \\frac{1}{3}\n$$");
    expect(html).toContain("katex-display");
    expect(html).not.toContain("$$");
  });

  it("keeps plain prose without math unchanged", () => {
    const html = render("no math here, just text");
    expect(html).toContain("no math here, just text");
    expect(html).not.toContain("katex");
  });

  it("does not break gfm tables when math is present", () => {
    const html = render("| a | b |\n| --- | --- |\n| $x$ | 2 |");
    expect(html).toContain("<table");
    expect(html).toContain("katex");
  });
});
