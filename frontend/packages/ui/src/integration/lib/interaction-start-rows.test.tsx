import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import {
  foldInteractionStartRows,
  isInteractionStartResultRow,
} from "./interaction-start-rows";
import { isInteractionStartPartialMessage } from "./status-indicator";
import { prepareHistoryNodes } from "../components/chat/transcriptMemo";
import { BotMessageItem } from "../components/chat/MessageItem";

const callRow = (uuid: string, callId: string, step: string, tool: string, extra: Record<string, any> = {}) => ({
  uuid,
  sender_uuid: "bot-1",
  sender_is_automated: true,
  data_type: "text",
  text: "",
  send_at: "2026-12-22T00:00:00Z",
  meta_data: {
    context: { exclude: true },
    tool_call_id: callId,
    interaction_start: { step, tool },
  },
  tool_calls: [
    {
      id: callId,
      name: tool,
      status: "ongoing",
      arguments_bytes: 12,
      ...extra,
    },
  ],
});

const resultRow = (uuid: string, callId: string, step: string, tool: string, text: string, status = "succeeded", extra: Record<string, any> = {}) => ({
  uuid,
  sender_uuid: "bot-1",
  sender_is_automated: true,
  data_type: "text",
  text,
  send_at: "2026-12-22T00:00:01Z",
  meta_data: {
    context: { exclude: true },
    tool_call_id: callId,
    status,
    interaction_start: { step, tool },
    ...extra,
  },
  tool_calls: [],
});

const userRow = (uuid: string) => ({
  uuid,
  sender_uuid: "user-1",
  sender_is_automated: false,
  data_type: "text",
  text: "Do the task",
  send_at: "2026-12-22T00:00:02Z",
  meta_data: {},
  tool_calls: [],
});

describe("interaction_start row folding", () => {
  it("folds call+result audit rows into one settled tool-call message", () => {
    const rows = [
      callRow("c1", "call-1", "sandbox", "coder_select_workspace"),
      resultRow(
        "r1",
        "call-1",
        "sandbox",
        "coder_select_workspace",
        JSON.stringify({ workspace_uuid: "ws-1", project_path: "/workspace/w", success: true }),
      ),
      callRow("c2", "call-2", "clone", "git_clone"),
      resultRow(
        "r2",
        "call-2",
        "clone",
        "git_clone",
        JSON.stringify({ action: "cloned", checkout_path: "/workspace/w/open-chat-go", verified: true }),
      ),
    ];

    const folded = foldInteractionStartRows(rows);
    expect(folded).toHaveLength(1);
    const startup = folded[0] as any;
    expect(startup.uuid).toBe("interaction_start_c1");
    expect(startup.text).toBe("");
    expect(startup.meta_data.interaction_start_group).toBe(true);
    expect(startup.meta_data.finished).toBe(true);
    expect(startup.meta_data.interaction_start_steps).toEqual([
      { step: "sandbox", tool: "coder_select_workspace" },
      { step: "clone", tool: "git_clone" },
    ]);
    expect(startup.tool_calls).toHaveLength(2);
    expect(startup.tool_calls[0]).toMatchObject({
      id: "call-1",
      name: "coder_select_workspace",
      status: "succeeded",
      result: { workspace_uuid: "ws-1", project_path: "/workspace/w", success: true },
      arguments: { workspace_uuid: "ws-1" },
    });
    expect(startup.tool_calls[1]).toMatchObject({
      id: "call-2",
      name: "git_clone",
      status: "succeeded",
      result: { action: "cloned", checkout_path: "/workspace/w/open-chat-go", verified: true },
    });
    expect(JSON.stringify(startup)).not.toContain('"text":"{"');
  });

  it("keeps an in-flight startup call running until its result row arrives", () => {
    const folded = foldInteractionStartRows([
      callRow("c1", "call-1", "sandbox", "coder_select_workspace"),
    ]) as any[];
    expect(folded).toHaveLength(1);
    expect(folded[0].meta_data.finished).toBe(false);
    expect(folded[0].tool_calls[0].status).toBe("ongoing");

    const withResult = foldInteractionStartRows([
      callRow("c1", "call-1", "sandbox", "coder_select_workspace"),
      resultRow("r1", "call-1", "sandbox", "coder_select_workspace", '{"workspace_uuid":"ws-1"}'),
    ]) as any[];
    expect(withResult[0].meta_data.finished).toBe(true);
    expect(withResult[0].tool_calls[0].status).toBe("succeeded");
  });

  it("records a failed result as failed with its error text", () => {
    const folded = foldInteractionStartRows([
      callRow("c1", "call-1", "clone", "git_clone"),
      resultRow("r1", "call-1", "clone", "git_clone", "clone failed", "failed", { error: "clone failed" }),
    ]) as any[];
    expect(folded[0].meta_data.finished).toBe(true);
    expect(folded[0].tool_calls[0]).toMatchObject({
      status: "failed",
      result: "clone failed",
      error: "clone failed",
    });
  });

  it("folds only contiguous startup blocks and leaves other rows in order", () => {
    const folded = foldInteractionStartRows([
      callRow("c1", "call-1", "sandbox", "coder_select_workspace"),
      resultRow("r1", "call-1", "sandbox", "coder_select_workspace", '{"workspace_uuid":"ws-1"}'),
      userRow("u1"),
      resultRow("orphan", "call-2", "setup", "coder_bash", "exit 0"),
    ]) as any[];
    expect(folded.map((row) => row.uuid)).toEqual([
      "interaction_start_c1",
      "u1",
      "interaction_start_orphan",
    ]);
    expect(folded[2].tool_calls[0]).toMatchObject({ name: "coder_bash", result: "exit 0", status: "succeeded" });
  });

  it("is applied by prepareHistoryNodes so raw result JSON never becomes a transcript message", () => {
    const rowsNewestFirst = [
      userRow("u1"),
      resultRow("r1", "call-1", "sandbox", "coder_select_workspace", '{"workspace_uuid":"ws-1"}'),
      callRow("c1", "call-1", "sandbox", "coder_select_workspace"),
    ];
    const nodes = prepareHistoryNodes({
      rows: rowsNewestFirst,
      userUUID: "user-1",
      groupConsecutive: true,
      suppressConfirmableEvents: true,
    });
    expect(nodes).toHaveLength(2);
    const startup = nodes[0].kind === "item" ? (nodes[0].message as any) : null;
    expect(startup?.meta_data?.interaction_start_group).toBe(true);
    expect(startup?.text).toBe("");
    expect(startup?.tool_calls?.[0]).toMatchObject({ name: "coder_select_workspace", status: "succeeded" });
    expect(nodes[1].kind === "item" ? nodes[1].message.text : "").toBe("Do the task");
  });

  it("never renders a Working footer under a startup tool group", () => {
    const html = renderToStaticMarkup(
      <BotMessageItem
        message={
          {
            uuid: "interaction_start_c1",
            text: "",
            send_at: "2026-12-22T00:00:00Z",
            thoughts: [],
            tool_calls: [{ id: "call-1", name: "git_clone", status: "ongoing" }],
            meta_data: { interaction_start_group: true, finished: false },
          } as never
        }
        chat={{ partner: { name: "Bot", is_bot: true }, config: { backend: "msgmate.io" } } as never}
      />,
    );
    expect(html).not.toContain("Working…");
  });

  it("marks interaction_start partial frames as hidden progress", () => {
    expect(isInteractionStartPartialMessage({ meta_data: { partial_phase: "interaction_start" } })).toBe(true);
    expect(isInteractionStartPartialMessage({ meta_data: { partial_phase: "responding" } })).toBe(false);
    expect(isInteractionStartPartialMessage(null)).toBe(false);
    expect(isInteractionStartResultRow(resultRow("r1", "call-1", "s", "t", "ok"))).toBe(true);
  });
});
