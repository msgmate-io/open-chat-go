import { renderToStaticMarkup } from "react-dom/server";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it, vi } from "vitest";

// InteractionChatInfo imports from the @open-chat-go/ui barrel, which pulls in
// Vike via the integration surface. Stub Vike's Node-version-gated client entry
// points so the pure Node unit project can render the header.
vi.mock("vike-react/usePageContext", () => ({ usePageContext: () => ({}) }));
vi.mock("vike/client/router", () => ({ navigate: vi.fn() }));

import {
  CHAT_DETAILS_DIALOG_CONTENT_CLASS,
  ChatDetailsDialog,
  ChatDetailsDialogHeader,
  InteractionChatInfo,
  parseChatDetailsUrl,
} from "./InteractionChatInfo";
import { Dialog } from "../../../components/dialog";

const interactionChat = {
  chat_type: "interaction",
  partner: { name: "msgmate-coder-bot" },
  config: { model: "gpt-4o" },
  status: { state: "idle" },
};

// The coder integration floats its workspace Shell and Open-Chat TUI launchers
// into the shared header via this slot (ci#466). These tests pin the slot
// contract: provided controls render as a compact, right-aligned row, and no
// empty row is drawn when an integration supplies nothing.
describe("InteractionChatInfo headerActions slot", () => {
  it("renders supplied header actions in a right-aligned row", () => {
    const html = renderToStaticMarkup(
      <InteractionChatInfo
        chat={interactionChat}
        headerActions={
          <>
            <button type="button">Shell</button>
            <button type="button">TUI</button>
          </>
        }
      />,
    );

    expect(html).toContain("justify-end");
    const slot = html.slice(html.indexOf("justify-end"));
    expect(slot).toContain("Shell");
    expect(slot).toContain("TUI");
    // ci#831: desktop keeps the controls inline in the header row (md:flex)
    // while small screens fall back to the wrapped row below (md:hidden).
    expect(html).toContain("items-center justify-end gap-1");
    expect(html).toContain("md:flex");
    expect(html).toContain("md:hidden");
  });

  it("does not render the header actions row when no actions are supplied", () => {
    const html = renderToStaticMarkup(<InteractionChatInfo chat={interactionChat} />);

    expect(html).not.toContain("justify-end");
  });

  it("renders nothing for a non-interaction chat the user cannot inspect", () => {
    const html = renderToStaticMarkup(
      <InteractionChatInfo
        chat={{ ...interactionChat, chat_type: "chat" }}
        headerActions={<button type="button">Shell</button>}
      />,
    );

    expect(html).toBe("");
  });
});

// The desktop header used to draw the model indicator as its own oversized row;
// it is now merged inline with the chat title as a compact chip (ci#488).
describe("InteractionChatInfo merged model chip", () => {
  it("renders the model chip inline with the chat title", () => {
    const html = renderToStaticMarkup(<InteractionChatInfo chat={interactionChat} />);

    expect(html).toContain("gpt-4o");
    // The title and model chip share one flex row.
    expect(html).toContain("flex min-w-0 items-center gap-2");
  });

  it("hides the model chip when an integration renders it in its own card", () => {
    const html = renderToStaticMarkup(<InteractionChatInfo chat={interactionChat} hideModelDisplay />);

    expect(html).not.toContain("gpt-4o");
  });
});

// ci#788 moves the chat details out of the header into their own modal: the
// header must stay compact (no inline tabbed panel, no expansion toggle) and
// the details surface must render inside a centered dialog.
describe("InteractionChatInfo chat details modal", () => {
  it("keeps the details panel out of the header until the modal is opened", () => {
    const html = renderToStaticMarkup(<InteractionChatInfo chat={interactionChat} />);

    // The tabbed surface only exists inside the (closed) modal.
    expect(html).not.toContain('role="tablist"');
    expect(html).not.toContain("chat-details-panel-overview");
  });

  it("exposes a dialog opener instead of an in-place expansion toggle", () => {
    const html = renderToStaticMarkup(<InteractionChatInfo chat={interactionChat} />);

    expect(html).toContain('aria-haspopup="dialog"');
    expect(html).toContain(`aria-controls="interaction-chat-details"`);
    expect(html).not.toContain('aria-expanded="true"');
  });

  it("renders the modal header with its title and description", () => {
    const html = renderToStaticMarkup(
      <Dialog open>
        <ChatDetailsDialogHeader />
      </Dialog>,
    );

    expect(html).toContain("Chat details");
    expect(html).toContain("Overview of this chat");
  });

  it("describes the shared view as read-only", () => {
    const html = renderToStaticMarkup(
      <Dialog open>
        <ChatDetailsDialogHeader isSharedView />
      </Dialog>,
    );

    expect(html).toContain("Read-only overview of this shared chat.");
  });

  it("renders nothing when there is no chat to describe", () => {
    const html = renderToStaticMarkup(
      <ChatDetailsDialog
        open
        onOpenChange={() => undefined}
        chat={null}
        activeTab="overview"
        onTabChange={() => undefined}
      />,
    );

    expect(html).toBe("");
  });

  // ci#831: the details modal was too small on desktop, forcing a scrollbar per
  // section. It now grows into a taller/wider panel on large screens while
  // keeping the small-screen sheet behaviour.
  it("grows into a taller, wider panel on desktop", () => {
    // DialogContent uses a Radix portal (empty in static server rendering), so
    // pin the shared class contract directly.
    expect(CHAT_DETAILS_DIALOG_CONTENT_CLASS).toContain("max-h-[90dvh]");
    expect(CHAT_DETAILS_DIALOG_CONTENT_CLASS).toContain("sm:max-w-[640px]");
    expect(CHAT_DETAILS_DIALOG_CONTENT_CLASS).toContain("lg:max-w-[80rem]");
    expect(CHAT_DETAILS_DIALOG_CONTENT_CLASS).toContain("lg:h-[min(88dvh,52rem)]");
    const panel = renderToStaticMarkup(
      <Dialog open>
        <ChatDetailsDialogHeader chat={interactionChat} />
      </Dialog>,
    );
    expect(panel).toContain("Copy config");
  });

  it("parses deep-linked modal and tab query state", () => {
    expect(parseChatDetailsUrl("")).toEqual({ open: false, tab: "overview" });
    expect(parseChatDetailsUrl("?tab=todos")).toEqual({ open: true, tab: "todos" });
    expect(parseChatDetailsUrl("?details=1&tab=tools")).toEqual({ open: true, tab: "tools" });
    expect(parseChatDetailsUrl("?details=todos")).toEqual({ open: true, tab: "todos" });
    expect(parseChatDetailsUrl("?details=0&tab=todos")).toEqual({ open: false, tab: "todos" });
    expect(parseChatDetailsUrl("?details=1&tab=unknown")).toEqual({ open: true, tab: "overview" });
  });
});

// ci#1913: the non-coder interaction chat header used to render an
// absolutely-positioned overlay pill (collapse toggle + model selector) on top
// of the header card, so the model selector overlapped the header title. The
// header is now one clean base chat header with a display-only model chip.
describe("InteractionChatInfo single header (ci#1913)", () => {
  it("renders exactly one header card with a truncated title", () => {
    const html = renderToStaticMarkup(
      <InteractionChatInfo chat={interactionChat} />,
    );

    expect(html.match(/border-border\/70 bg-card\/95/g) ?? []).toHaveLength(1);
    expect(html).toContain("msgmate-coder-bot");
    expect(html).toContain("truncate");
    expect(html).toContain("gpt-4o");
  });

  it("renders no overlapping header overlay pill or model-selector dropdown", () => {
    const html = renderToStaticMarkup(
      <InteractionChatInfo chat={interactionChat} />,
    );

    expect(html).not.toMatch(/top-0 z-40/);
    expect(html).not.toContain("⌄");
  });

  it("keeps the MessagesView header free of the old overlay pill", () => {
    const here = dirname(fileURLToPath(import.meta.url));
    const source = readFileSync(resolve(here, "MessagesView.tsx"), "utf8");

    expect(source).not.toMatch(/top-0 z-40/);
  });
});
