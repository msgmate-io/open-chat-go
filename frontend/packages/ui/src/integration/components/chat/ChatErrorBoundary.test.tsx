import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

// The boundary imports the integration barrel's Button (which pulls in Vike via
// the package graph); stub the client-only pieces so this stays in the DOM-free
// unit project.
vi.mock("vike-react/usePageContext", () => ({ usePageContext: () => ({}) }));
vi.mock("vike/client/router", () => ({ navigate: vi.fn() }));

import { ChatViewErrorBoundary } from "./ChatErrorBoundary";
import type { ChatDiagnosticsErrorReport } from "./chat-diagnostics";

// ci#1280: a thrown render inside the chat tree must produce the recoverable
// panel (not a blank tab) and the report must carry route + breadcrumbs.
// react-dom/server cannot exercise error boundaries, so the boundary's own
// state is driven directly - that is exactly the state React produces after
// getDerivedStateFromError + componentDidCatch.
function renderErrorState(report: ChatDiagnosticsErrorReport, route?: string): string {
  const boundary = new ChatViewErrorBoundary({ route, children: React.createElement("div", null, "transcript") });
  boundary.state = { error: new Error(report.message), report, attempts: 1 };
  return renderToStaticMarkup(boundary.render() as React.ReactElement);
}

const report: ChatDiagnosticsErrorReport = {
  message: "cannot read properties of undefined (reading 'role')",
  route: "/chat/9f1c",
  componentStack: "at MessagesView",
  breadcrumbs: ["delta:chat=9f1c len=64", "send chat=9f1c chars=12"],
} as ChatDiagnosticsErrorReport;

describe("ChatViewErrorBoundary", () => {
  it("renders the recoverable panel instead of a blank page", () => {
    const markup = renderErrorState(report, "/chat/9f1c");
    expect(markup).toContain('data-testid="chat-error-panel"');
    expect(markup).toContain("This chat view crashed");
    expect(markup).toContain('data-testid="chat-error-recover"');
    expect(markup).toContain("Reload transcript");
    expect(markup).toContain('data-testid="chat-error-back"');
    expect(markup).toContain("Back to chats");
  });

  it("shows the error message, the route and the breadcrumbs", () => {
    const markup = renderErrorState(report, "/chat/9f1c");
    expect(markup).toContain("cannot read properties of undefined");
    expect(markup).toContain('data-testid="chat-error-route"');
    expect(markup).toContain("/chat/9f1c");
    expect(markup).toContain('data-testid="chat-error-breadcrumbs"');
    expect(markup).toContain("delta:chat=9f1c len=64");
    expect(markup).toContain("send chat=9f1c chars=12");
  });

  it("renders the children untouched while nothing has crashed", () => {
    const boundary = new ChatViewErrorBoundary({
      route: "/chat/9f1c",
      children: React.createElement("div", { "data-testid": "transcript" }, "hello"),
    });
    expect(renderToStaticMarkup(boundary.render() as React.ReactElement)).toContain("hello");
  });

  it("captures the thrown error as state", () => {
    const error = new Error("boom");
    expect(ChatViewErrorBoundary.getDerivedStateFromError(error)).toEqual({ error });
  });
});
