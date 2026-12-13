import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { registerChatUIExtension } from "./chat-ui/registry";
import { BotMessageItem, UserMessageItem } from "./MessageItem";

// A chat UI extension body stands in for the coder integration, which renders
// every message itself. It returns nothing for rows it does not understand.
function ExtensionBody() {
  return <div data-testid="ext-message-body">EXT</div>;
}

registerChatUIExtension({
  chatBackend: "provider_retry_test",
  MessageBody: ExtensionBody,
});

const chat = {
  partner: { name: "msgmate-coder-repl-bot", is_bot: true },
  config: { chat_backend: "provider_retry_test" },
};

function renderBot(message: Record<string, unknown>) {
  return renderToStaticMarkup(<BotMessageItem message={message as never} chat={chat as never} />);
}

// The exact shape the backend persists for a scheduled provider retry
// (makeProviderRetryReporter): data_type "event", no text, the retry payload in
// meta_data.
const retryEvent = {
  uuid: "evt-retry",
  text: "",
  meta_data: {
    finished: true,
    event_type: "provider_retry",
    provider_retry: {
      status: "retry_scheduled",
      attempt: 1,
      max_attempts: 4,
      retry_at: "2026-12-13T15:57:25Z",
    },
  },
};

describe("provider retry events are core-owned (coder chats)", () => {
  it("renders the retry widget even when the extension provides a MessageBody", () => {
    const html = renderBot(retryEvent);
    expect(html).toContain("Provider request failed (attempt 1/4)");
    expect(html).not.toContain("ext-message-body");
  });

  it("does not leave an empty bubble for a finished event the extension ignores", () => {
    const html = renderBot({
      uuid: "evt-unknown",
      text: "",
      meta_data: { finished: true, event_type: "some_other_lifecycle" },
    });
    expect(html).toBe("");
  });

  it("still renders the extension body for a finished message with text", () => {
    const html = renderBot({
      uuid: "m-text",
      text: "done",
      meta_data: { finished: true },
    });
    expect(html).toContain("ext-message-body");
  });

  it("keeps tool-call-only turns visible", () => {
    const html = renderBot({
      uuid: "m-tools",
      text: "",
      tool_calls: [{ name: "read", arguments: {}, result: "ok" }],
      meta_data: { finished: true },
    });
    expect(html).not.toBe("");
  });
});

describe("contentless user messages", () => {
  it("does not render an empty user bubble", () => {
    const html = renderToStaticMarkup(
      <UserMessageItem message={{ uuid: "m-empty", text: "" } as never} chat={chat as never} />,
    );
    expect(html).toBe("");
  });

  it("still renders a normal user message", () => {
    const html = renderToStaticMarkup(
      <UserMessageItem message={{ uuid: "m-hello", text: "hello" } as never} chat={chat as never} />,
    );
    expect(html).toContain("hello");
  });
});
