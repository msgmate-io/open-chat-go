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

  // ci#1929: classic LaTeX delimiters (\[ ... \] / \( ... \)) and
  // escaped-bracket display formulas must render as KaTeX blocks too.
  it("renders \\[ ... \\] display formulas as individual KaTeX blocks", () => {
    const html = render(
      "\\[\n\\boxed{\n\\Delta\\log|\\Xi(z)| = 2\\pi\\sum_{\\rho_{\\Xi}} m_{\\rho_{\\Xi}}\\delta_{\\rho_{\\Xi}}\n}\n\\]",
    );
    expect(html).toContain("katex-display");
    expect(html).toContain("fbox");
    expect(html).not.toContain("\\[");
    expect(html).not.toContain("\\]");
  });

  it("renders \\( ... \\) inline formulas as KaTeX", () => {
    const html = render("Under stereographic projection \\(S^2 \\cong \\mathbb{CP}^1\\) we get roots.");
    expect(html).toContain("katex");
    expect(html).not.toContain("\\(");
    expect(html).not.toContain("\\)");
    expect(html).toContain("we get roots");
  });

  it("renders a display formula written inline inside a sentence as its own block", () => {
    const html = render("Consider \\[ E = mc^2 \\] in physics.");
    expect(html).toContain("katex-display");
    expect(html).not.toContain("\\[");
  });

  it("renders a standalone [ \\boxed{...} ] paragraph whose backslashes were lost", () => {
    const html = render("[ \\boxed{\\Delta\\log|\\Xi(z)|} ]");
    expect(html).toContain("katex-display");
    expect(html).toContain("fbox");
    expect(html).not.toContain("\\[");
  });

  it("renders a multi-line [ \\boxed{...} ] formula block whose delimiters lost their backslashes", () => {
    const html = render(
      "[ \\boxed{\n\\Delta\\log|\\Xi(z)|\n=\n2\\pi\\sum_{\\rho_{\\Xi}} m_{\\rho_{\\Xi}}\\delta_{\\rho_{\\Xi}}\n} ]",
    );
    expect(html).toContain("katex-display");
    expect(html).toContain("fbox");
    expect(html).not.toContain("\\[");
  });

  it("leaves LaTeX-looking text inside code blocks and inline code untouched", () => {
    const html = render("```\n\\[ x^2 \\]\n```\n\nand `\\(y\\)` inline");
    expect(html).not.toContain("katex");
    expect(html).toContain("\\[ x^2 \\]");
    expect(html).toContain("\\(y\\)");
  });
});
