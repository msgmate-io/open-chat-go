import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ChatItemCompact } from "./ChatItem";
import {
  TypewriterLabel,
  shouldAnimateTypewriterChange,
  typewriterStepMs,
} from "./TypewriterLabel";

describe("typewriter label animation", () => {
  it("binds the reveal duration between the floor and ceiling", () => {
    expect(typewriterStepMs(0)).toBe(55);
    expect(typewriterStepMs(1)).toBe(55);
    expect(typewriterStepMs(40)).toBe(20);
    expect(typewriterStepMs(400)).toBe(16);
  });

  it("animates only an actual label appearance or change", () => {
    expect(shouldAnimateTypewriterChange("", "Deploy summary", false)).toBe(true);
    expect(shouldAnimateTypewriterChange("Old", "New", false)).toBe(true);
    expect(shouldAnimateTypewriterChange("Same", "Same", false)).toBe(false);
    expect(shouldAnimateTypewriterChange("Old", "", false)).toBe(false);
    expect(shouldAnimateTypewriterChange("", "Deploy summary", true)).toBe(false);
  });

  it("renders the full label on the server so hydration never flashes empty", () => {
    const html = renderToStaticMarkup(<TypewriterLabel text="Deploy pipeline summary" />);
    expect(html).toContain("Deploy pipeline summary");
    expect(html).toContain('aria-label="Deploy pipeline summary"');
    expect(html).toContain('data-typewriter-label="idle"');
    expect(html).not.toContain("▌");
  });

  it("renders nothing for an empty label", () => {
    expect(renderToStaticMarkup(<TypewriterLabel text="" />)).toBe("");
  });

  it("wraps the chat item title in the typewriter label", () => {
    const html = renderToStaticMarkup(
      <ChatItemCompact
        chat={{
          uuid: "chat-1",
          settings: { title: "Automation generated label" },
          latest_message: { text: "latest" },
        }}
        navigateTo={() => {}}
      />,
    );
    expect(html).toContain("Automation generated label");
    expect(html).toContain('aria-label="Automation generated label"');
    expect(html).toContain('data-typewriter-label="idle"');
  });
});
