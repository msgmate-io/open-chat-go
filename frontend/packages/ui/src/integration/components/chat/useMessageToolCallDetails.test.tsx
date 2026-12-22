import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { BotMessageItem } from "./MessageItem";
import {
  clearMessageToolCallDetailsCache,
  fetchMessageToolCallDetails,
  mergeHydratedToolCalls,
  needsToolCallDetails,
} from "./useMessageToolCallDetails";

const chat = { partner: { name: "Bot", is_bot: true } };

describe("message tool-call detail hydration", () => {
  it("detects compact list summaries that still need their detail rows", () => {
    expect(
      needsToolCallDetails([
        {
          id: "call-1",
          name: "coder_bash",
          status: "succeeded",
          arguments_bytes: 40,
          result_bytes: 120,
        },
      ]),
    ).toBe(true);
    expect(
      needsToolCallDetails([
        {
          id: "call-2",
          name: "coder_bash",
          status: "succeeded",
          arguments_bytes: 40,
          result_bytes: 120,
          result_truncated: true,
        },
      ]),
    ).toBe(true);
    expect(
      needsToolCallDetails([
        {
          id: "call-3",
          name: "coder_bash",
          status: "succeeded",
          arguments: { command: "ls" },
          result: { exit_code: 0 },
        },
      ]),
    ).toBe(false);
    expect(needsToolCallDetails([])).toBe(false);
    expect(needsToolCallDetails(null)).toBe(false);
  });

  it("merges hydrated arguments/results back onto the summary entries", () => {
    const merged = mergeHydratedToolCalls(
      [
        {
          id: "call-1",
          name: "coder_bash",
          status: "succeeded",
          arguments_bytes: 28,
          result_bytes: 20,
        },
      ],
      [
        {
          id: "call-1",
          name: "coder_bash",
          status: "succeeded",
          arguments: { command: "go test ./..." },
          result: '{"exit_code":0}',
        },
      ],
    );
    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({
      id: "call-1",
      name: "coder_bash",
      arguments: { command: "go test ./..." },
      result: '{"exit_code":0}',
    });
  });

  it("fetches one message's full tool calls from the detail endpoint", async () => {
    clearMessageToolCallDetailsCache();
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        message_uuid: "msg-1",
        tool_calls: [
          {
            id: "call-1",
            name: "coder_read",
            status: "succeeded",
            arguments: { path: "README.md" },
            result: "hello",
          },
        ],
      }),
    }));
    vi.stubGlobal("fetch", fetchMock);
    try {
      const calls = await fetchMessageToolCallDetails("chat-1", "msg-1");
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/v1/chats/chat-1/messages/msg-1/tool-calls",
        expect.objectContaining({ credentials: "include" }),
      );
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        name: "coder_read",
        arguments: { path: "README.md" },
        result: "hello",
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("renders the hydrated parameters and result in the core tool-call row", () => {
    const hydrated = mergeHydratedToolCalls(
      [
        {
          id: "call-1",
          name: "coder_bash",
          status: "succeeded",
          arguments_bytes: 42,
          result_bytes: 18,
        },
      ],
      [
        {
          id: "call-1",
          name: "coder_bash",
          status: "succeeded",
          arguments: { command: "go test ./backend/..." },
          result: { exit_code: 0, stdout: "ok backend/api/chats" },
        },
      ],
    );
    const html = renderToStaticMarkup(
      <BotMessageItem
        message={
          {
            uuid: "msg-hydrated",
            text: "done",
            send_at: "2026-12-22T00:00:00Z",
            thoughts: [],
            // An ongoing call keeps the card expanded in static markup, so the
            // detail sections are visible in the rendered markup.
            tool_calls: hydrated.map((call) => ({ ...call, status: "ongoing" })),
            meta_data: { finished: false },
          } as never
        }
        chat={chat as never}
        chatUUID="chat-1"
      />,
    );
    expect(html).toContain("go test ./backend/...");
    expect(html).toContain("backend/api/chats");
    expect(html).toContain("Parameters");
    expect(html).toContain("Result");
  });
});
