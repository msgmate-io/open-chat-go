import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import {
  INTERACTION_START_PENDING_HINT,
  interactionStartPendingHintLabel,
  isInteractionStartPendingMessage,
} from "../../lib/status-indicator";
import { BotMessageItem, UserMessageItem } from "./MessageItem";

const chat = { partner: { name: "Bot", is_bot: true } };

describe("interaction_start pending message state", () => {
  it("recognises the server pending marker", () => {
    expect(
      isInteractionStartPendingMessage({ meta_data: { interaction_start_pending: true } }),
    ).toBe(true);
    expect(
      isInteractionStartPendingMessage({ meta_data: { interaction_start_pending: "pending" } }),
    ).toBe(true);
    expect(isInteractionStartPendingMessage({ meta_data: {} })).toBe(false);
    expect(isInteractionStartPendingMessage({ meta_data: { queue_state: "queued" } })).toBe(false);
    expect(interactionStartPendingHintLabel(true)).toBe(INTERACTION_START_PENDING_HINT);
    expect(interactionStartPendingHintLabel(false)).toBeNull();
  });

  it("renders a pending startup hint on the user bubble instead of queued delivery", () => {
    const html = renderToStaticMarkup(
      <UserMessageItem
        message={
          {
            uuid: "pending-1",
            text: "build the feature",
            meta_data: { interaction_start_pending: true },
          } as never
        }
        chat={chat as never}
        selfIsSender
      />,
    );
    expect(html).toContain('data-testid="interaction-start-pending-hint"');
    expect(html).toContain(INTERACTION_START_PENDING_HINT);
    expect(html).not.toContain('data-testid="queued-reply-hint"');
  });

  it("renders the pending startup hint on the bot-chat transcript path", () => {
    const html = renderToStaticMarkup(
      <BotMessageItem
        message={
          {
            uuid: "pending-2",
            text: "build the feature",
            meta_data: { interaction_start_pending: true },
          } as never
        }
        chat={chat as never}
        selfIsSender
      />,
    );
    expect(html).toContain('data-testid="interaction-start-pending-hint"');
    expect(html).toContain(INTERACTION_START_PENDING_HINT);
  });
});
