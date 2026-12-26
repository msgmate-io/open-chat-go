import { describe, expect, it, vi } from "vitest";
import {
  DEFAULT_EXPORT_COUNT_VALUE,
  EXPORT_COUNT_PRESETS,
  buildExportJson,
  buildPrintDocument,
  exportFilename,
  fetchMessagesForExport,
  markdownToHtml,
  messageRoleLabel,
  messagesToMarkdown,
  parseExportCount,
  selectionToValue,
  sliceMessagesForExport,
  slugifyChatTitle,
  type ExportableMessage,
} from "./export-chat";

const EXPORTED_AT = new Date("2026-02-03T10:20:30.000Z");

function message(overrides: Partial<ExportableMessage> = {}): ExportableMessage {
  return {
    uuid: "m-1",
    send_at: "2026-02-01T09:00:00.000Z",
    sender_id: 7,
    data_type: "text",
    text: "Hello there",
    ...overrides,
  };
}

describe("parseExportCount", () => {
  it("defaults to all messages", () => {
    expect(parseExportCount("all")).toEqual({ mode: "all" });
    expect(parseExportCount(DEFAULT_EXPORT_COUNT_VALUE)).toEqual({ mode: "all" });
    expect(parseExportCount("")).toEqual({ mode: "all" });
    expect(parseExportCount(null)).toEqual({ mode: "all" });
    expect(parseExportCount(undefined)).toEqual({ mode: "all" });
  });

  it("parses the last:N presets and raw numbers", () => {
    expect(parseExportCount("last:50")).toEqual({ mode: "last", count: 50 });
    expect(parseExportCount("last:1")).toEqual({ mode: "last", count: 1 });
    expect(parseExportCount("25")).toEqual({ mode: "last", count: 25 });
    expect(parseExportCount(12)).toEqual({ mode: "last", count: 12 });
    expect(parseExportCount("  last:7  ")).toEqual({ mode: "last", count: 7 });
  });

  it("falls back to all for anything that is not a positive integer", () => {
    expect(parseExportCount("last:0")).toEqual({ mode: "all" });
    expect(parseExportCount("last:-5")).toEqual({ mode: "all" });
    expect(parseExportCount("abc")).toEqual({ mode: "all" });
    expect(parseExportCount("custom")).toEqual({ mode: "all" });
  });
});

describe("selectionToValue", () => {
  it("round-trips the presets", () => {
    expect(selectionToValue({ mode: "all" })).toBe("all");
    expect(selectionToValue(undefined)).toBe("all");
    expect(selectionToValue({ mode: "last", count: 50 })).toBe("last:50");
  });

  it("offers an all-messages default in the selector", () => {
    expect(EXPORT_COUNT_PRESETS[0]).toEqual({
      value: "all",
      label: "All messages",
    });
    expect(EXPORT_COUNT_PRESETS.map((preset) => preset.value)).toContain("last:50");
  });
});

describe("sliceMessagesForExport", () => {
  const rows = [1, 2, 3, 4, 5];

  it("keeps every message when the selector is all", () => {
    expect(sliceMessagesForExport(rows, { mode: "all" })).toEqual(rows);
    expect(sliceMessagesForExport(rows, undefined)).toEqual(rows);
  });

  it("takes the most recent N messages and keeps chronological order", () => {
    expect(sliceMessagesForExport(rows, { mode: "last", count: 2 })).toEqual([4, 5]);
    expect(sliceMessagesForExport(rows, { mode: "last", count: 10 })).toEqual(rows);
    expect(sliceMessagesForExport(rows, { mode: "last", count: 0 })).toEqual([]);
  });

  it("tolerates a missing list", () => {
    expect(sliceMessagesForExport(undefined, { mode: "all" })).toEqual([]);
    expect(sliceMessagesForExport(null, { mode: "last", count: 3 })).toEqual([]);
  });
});

describe("messageRoleLabel", () => {
  it("labels users, bots and tool calls", () => {
    expect(messageRoleLabel(message())).toBe("User");
    expect(messageRoleLabel(message({ sender_is_automated: true }))).toBe("Assistant");
    expect(
      messageRoleLabel(message({ sender_is_automated: true, data_type: "tool_call" })),
    ).toBe("Tool");
    expect(messageRoleLabel(message({ data_type: "tool_call" }))).toBe("Tool call");
  });
});

describe("messagesToMarkdown", () => {
  it("renders a header with the chat title, export time and message count", () => {
    const markdown = messagesToMarkdown([message(), message({ uuid: "m-2" })], {
      chatTitle: "Math chat",
      exportedAt: EXPORTED_AT,
      totalCount: 9,
    });
    expect(markdown).toContain("# Math chat");
    expect(markdown).toContain("_Exported: 2026-02-03T10:20:30.000Z_");
    expect(markdown).toContain("_Messages: 2 of 9_");
  });

  it("keeps message bodies verbatim so LaTeX and fenced code survive", () => {
    const body = [
      "Solve $E = mc^2$ and then:",
      "",
      "$$\\int_0^1 x^2 dx = \\frac{1}{3}$$",
      "",
      "```python",
      "def add(a, b):",
      "    return a + b",
      "```",
    ].join("\n");
    const markdown = messagesToMarkdown([message({ text: body })], {
      chatTitle: "Chat",
      exportedAt: EXPORTED_AT,
    });
    expect(markdown).toContain("Solve $E = mc^2$ and then:");
    expect(markdown).toContain("$$\\int_0^1 x^2 dx = \\frac{1}{3}$$");
    expect(markdown).toContain("```python\ndef add(a, b):\n    return a + b\n```");
  });

  it("includes reasoning and tool calls as fenced sections", () => {
    const markdown = messagesToMarkdown(
      [
        message({
          sender_is_automated: true,
          text: "The answer is 4.",
          reasoning: ["First I counted", "then I checked"],
          tool_calls: [{ name: "calc", arguments: { expr: "2+2" } }],
        }),
      ],
      { chatTitle: "Chat", exportedAt: EXPORTED_AT },
    );
    expect(markdown).toContain("## Assistant — 2026-02-01T09:00:00.000Z");
    expect(markdown).toContain("<summary>Reasoning</summary>");
    expect(markdown).toContain("First I counted\n\nthen I checked");
    expect(markdown).toContain("### Tool calls");
    expect(markdown).toContain('"name": "calc"');
  });

  it("handles an empty transcript and missing fields", () => {
    expect(messagesToMarkdown([], { exportedAt: EXPORTED_AT })).toContain(
      "# Chat export",
    );
    const markdown = messagesToMarkdown(
      [message({ text: undefined, reasoning: null, tool_calls: null })],
      { exportedAt: EXPORTED_AT },
    );
    expect(markdown).toContain("## User — 2026-02-01T09:00:00.000Z");
  });
});

describe("buildExportJson", () => {
  it("emits the raw API message objects untouched", () => {
    const rows = [
      message({ meta_data: { tokens: 42 }, tool_calls: [{ id: "call-1" }] }),
    ];
    const parsed = JSON.parse(
      buildExportJson(rows, { chatTitle: "Chat", exportedAt: EXPORTED_AT }),
    );
    expect(parsed.chat_title).toBe("Chat");
    expect(parsed.exported_at).toBe("2026-02-03T10:20:30.000Z");
    expect(parsed.message_count).toBe(1);
    expect(parsed.messages).toEqual(rows);
    expect(parsed.messages[0].meta_data).toEqual({ tokens: 42 });
    expect(parsed.messages[0].tool_calls).toEqual([{ id: "call-1" }]);
  });
});

describe("markdownToHtml", () => {
  it("renders code blocks, headings, lists and emphasis", () => {
    const html = markdownToHtml(
      [
        "# Title",
        "",
        "Some **bold** and *italic* text with `inline()` code.",
        "",
        "- one",
        "- two",
        "",
        "```js",
        "const a = 1 < 2;",
        "```",
      ].join("\n"),
    );
    expect(html).toContain("<h1>Title</h1>");
    expect(html).toContain("<strong>bold</strong>");
    expect(html).toContain("<em>italic</em>");
    expect(html).toContain("<code>inline()</code>");
    expect(html).toContain("<ul><li>one</li><li>two</li></ul>");
    expect(html).toContain(
      '<pre class="code"><code class="language-js">const a = 1 &lt; 2;</code></pre>',
    );
  });

  it("escapes HTML in prose so message content cannot inject markup", () => {
    const html = markdownToHtml("<script>alert(1)</script>");
    expect(html).not.toContain("<script>");
    expect(html).toContain("&lt;script&gt;");
  });

  it("preserves LaTeX math for KaTeX rather than mangling underscores", () => {
    const html = markdownToHtml("Inline $a_1 + b_2$ and display:\n\n$$\\sum_{i=1}^{n} i$$");
    expect(html).toContain("\\(a_1 + b_2\\)");
    expect(html).toContain("\\[\\sum_{i=1}^{n} i\\]");
  });

  // ci#1929: LaTeX \\[ ... \\] / \\( ... \\) delimiters must render in exports too.
  it("handles classic LaTeX delimiters in the PDF print document and markdown export", () => {
    const message = "\\[\n\\boxed{\\Delta\\log|\\Xi(z)| = 2\\pi}\n\\]\n\nand \\(S^2 \\cong \\mathbb{CP}^1\\) inline";
    const markdown = messagesToMarkdown([{ uuid: "m-1", text: message }], { chatTitle: "Math", exportedAt: EXPORTED_AT });
    expect(markdown).toContain("$$");
    expect(markdown).toContain("$S^2 \\cong \\mathbb{CP}^1$");
    const html = markdownToHtml(message);
    expect(html).toContain("\\[\\boxed{");
    expect(html).toContain("\\(S^2 \\cong \\mathbb{CP}^1\\)");
  });

  it("renders a multi-line bracketed boxed formula as its own display block in PDF and markdown", () => {
    const formula = "[ \\boxed{\n\\Delta\\log|\\Xi(z)|\n=\n2\\pi\\sum_{\\rho_{\\Xi}} m_{\\rho_{\\Xi}}\\delta_{\\rho_{\\Xi}}\n} ]";
    const markdown = messagesToMarkdown([{ uuid: "m-1", text: formula }], { chatTitle: "Math", exportedAt: EXPORTED_AT });
    expect(markdown).toContain("$$");
    expect(markdown).toContain("\\boxed{");
    const html = markdownToHtml(formula);
    expect(html).toContain("\\[\\boxed{");
    expect(html).toContain("\\sum_{\\rho_{\\Xi}}");
  });

  it("renders links, quotes and tables", () => {
    const html = markdownToHtml(
      [
        "See [docs](https://example.com/docs).",
        "",
        "> quoted line",
        "",
        "| a | b |",
        "| --- | --- |",
        "| 1 | 2 |",
      ].join("\n"),
    );
    expect(html).toContain('<a href="https://example.com/docs">docs</a>');
    expect(html).toContain("<blockquote>quoted line</blockquote>");
    expect(html).toContain("<th>a</th>");
    expect(html).toContain("<td>2</td>");
  });
});

describe("buildPrintDocument", () => {
  it("builds a printable document with math and code rendering hooks", () => {
    const html = buildPrintDocument(
      [
        message({ text: "Integral: $$\\int_0^1 x dx$$\n\n```go\nfmt.Println(1)\n```" }),
        message({
          sender_is_automated: true,
          text: "Answer",
          reasoning: ["thinking"],
          tool_calls: [{ name: "tool" }],
        }),
      ],
      { chatTitle: "Math & code", exportedAt: EXPORTED_AT },
    );

    expect(html).toContain("<!DOCTYPE html>");
    expect(html).toContain("<title>Math &amp; code</title>");
    expect(html).toContain("katex");
    expect(html).toContain("renderMathInElement");
    expect(html).toContain("window.print()");
    expect(html).toContain("\\[\\int_0^1 x dx\\]");
    expect(html).toContain('class="language-go"');
    expect(html).toContain("Exported 2026-02-03T10:20:30.000Z — 2 messages");
    expect(html).toContain("<summary>Reasoning</summary>");
    expect(html).toContain("Tool call 1");
    // Print CSS keeps the paper layout sane.
    expect(html).toContain("@page");
  });

  it("escapes the chat title", () => {
    const html = buildPrintDocument([message()], {
      chatTitle: "</title><script>x</script>",
      exportedAt: EXPORTED_AT,
    });
    expect(html).not.toContain("<script>x</script>");
    expect(html).toContain("&lt;/title&gt;&lt;script&gt;x&lt;/script&gt;");
  });
});

describe("exportFilename", () => {
  it("builds a dated, slugified file name per format", () => {
    expect(exportFilename("My Chat: math & code!", "markdown", EXPORTED_AT)).toBe(
      "my-chat-math-code-2026-02-03.md",
    );
    expect(exportFilename("My Chat", "pdf", EXPORTED_AT)).toBe(
      "my-chat-2026-02-03.pdf",
    );
    expect(exportFilename(undefined, "json", EXPORTED_AT)).toBe(
      "chat-export-2026-02-03.json",
    );
  });

  it("slugifies safely", () => {
    expect(slugifyChatTitle("  ...  ")).toBe("chat-export");
    expect(slugifyChatTitle("ÄÖÜ chat")).toBe("chat");
  });
});

describe("fetchMessagesForExport", () => {
  function jsonResponse(body: unknown, ok = true, status = 200) {
    return {
      ok,
      status,
      json: async () => body,
    } as unknown as Response;
  }

  it("pages backwards and returns messages in chronological order", async () => {
    const fetchImpl = vi
      .fn()
      .mockResolvedValueOnce(
        jsonResponse({
          rows: [message({ uuid: "m-4" }), message({ uuid: "m-3" })],
          has_more: true,
          next_before: "2026-02-01T09:00:00.000Z",
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse({
          rows: [message({ uuid: "m-2" }), message({ uuid: "m-1" })],
          has_more: false,
          next_before: null,
        }),
      ) as unknown as typeof fetch;

    const rows = await fetchMessagesForExport("chat-1", { mode: "all" }, fetchImpl);

    expect(rows.map((row) => row.uuid)).toEqual(["m-2", "m-1", "m-4", "m-3"]);
    expect(fetchImpl).toHaveBeenCalledTimes(2);
    const firstUrl = String((fetchImpl as any).mock.calls[0][0]);
    expect(firstUrl).toContain("/api/v1/chats/chat-1/messages/list?limit=");
    expect(firstUrl).not.toContain("before=");
    const secondUrl = String((fetchImpl as any).mock.calls[1][0]);
    expect(secondUrl).toContain("before=2026-02-01T09%3A00%3A00.000Z");
  });

  it("requests only the newest window when last:N is selected", async () => {
    const fetchImpl = vi.fn().mockResolvedValue(
      jsonResponse({ rows: [message({ uuid: "m-3" }), message({ uuid: "m-2" })], has_more: true, next_before: "x" }),
    ) as unknown as typeof fetch;

    const rows = await fetchMessagesForExport(
      "chat-1",
      { mode: "last", count: 2 },
      fetchImpl,
    );

    expect(rows.map((row) => row.uuid)).toEqual(["m-3", "m-2"]);
    expect(fetchImpl).toHaveBeenCalledTimes(1);
    expect(String((fetchImpl as any).mock.calls[0][0])).toContain("limit=2");
  });

  it("stops on an empty page and surfaces HTTP errors", async () => {
    const emptyFetch = vi.fn().mockResolvedValue(
      jsonResponse({ rows: [] }),
    ) as unknown as typeof fetch;
    await expect(
      fetchMessagesForExport("chat-1", { mode: "all" }, emptyFetch),
    ).resolves.toEqual([]);

    const failing = vi
      .fn()
      .mockResolvedValue(jsonResponse({}, false, 503)) as unknown as typeof fetch;
    await expect(
      fetchMessagesForExport("chat-1", { mode: "all" }, failing),
    ).rejects.toThrow("Failed to load messages (HTTP 503)");
  });
});
