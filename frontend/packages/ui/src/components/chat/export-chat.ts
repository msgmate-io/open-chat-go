import { normalizeLatexMathDelimiters } from "../../lib/latex-math";
/**
 * Dependency-free helpers for the "Export chat" dialog (ci#1926).
 *
 * The functions in this module are intentionally free of React and DOM APIs so
 * they can be unit tested in isolation (see `export-chat.test.ts`).
 */

export type ExportFormat = "markdown" | "pdf" | "json";

export type ExportCountSelection =
  | { mode: "all" }
  | { mode: "last"; count: number };

export interface ExportableMessage {
  uuid?: string;
  send_at?: string;
  sender_id?: number | string;
  receiver_id?: number | string;
  sender_uuid?: string;
  sender_is_automated?: boolean;
  data_type?: string;
  text?: string;
  reasoning?: string[] | string | null;
  tool_calls?: unknown[] | null;
  meta_data?: Record<string, unknown> | null;
  [key: string]: unknown;
}

export interface ExportOptions {
  chatTitle?: string;
  exportedAt?: Date;
  totalCount?: number;
}

/** Presets shown in the dialog's "Messages to export" selector. */
export const EXPORT_COUNT_PRESETS: { value: string; label: string }[] = [
  { value: "all", label: "All messages" },
  { value: "last:50", label: "Last 50" },
  { value: "last:100", label: "Last 100" },
];

export const DEFAULT_EXPORT_COUNT_VALUE = "all";

/** Serialises a selection back into the string value used by the selector. */
export function selectionToValue(selection: ExportCountSelection | undefined): string {
  if (!selection || selection.mode === "all") {
    return DEFAULT_EXPORT_COUNT_VALUE;
  }
  return `last:${selection.count}`;
}

/**
 * Parses the selector value (`"all"`, `"last:50"`) or a raw custom message
 * count. Anything that is not a positive integer falls back to "all messages".
 */
export function parseExportCount(
  value: string | number | null | undefined,
): ExportCountSelection {
  if (value === null || value === undefined) {
    return { mode: "all" };
  }
  const raw = typeof value === "number" ? String(value) : value.trim();
  if (raw === "" || raw.toLowerCase() === "all") {
    return { mode: "all" };
  }
  const digitPart = raw.startsWith("last:") ? raw.slice("last:".length) : raw;
  const count = Number.parseInt(digitPart, 10);
  if (!Number.isFinite(count) || count <= 0) {
    return { mode: "all" };
  }
  return { mode: "last", count };
}

/**
 * Takes the last `count` messages of a chronologically ordered (oldest first)
 * transcript. The result keeps chronological ordering so the export reads like
 * the conversation did.
 */
export function sliceMessagesForExport<T>(
  rows: T[] | null | undefined,
  selection: ExportCountSelection | undefined,
): T[] {
  if (!Array.isArray(rows)) {
    return [];
  }
  if (!selection || selection.mode === "all") {
    return rows.slice();
  }
  const count = Math.floor(selection.count);
  if (!Number.isFinite(count) || count <= 0) {
    return [];
  }
  return rows.slice(Math.max(0, rows.length - count));
}

function asText(value: unknown): string {
  if (typeof value === "string") {
    return value;
  }
  if (value === null || value === undefined) {
    return "";
  }
  return String(value);
}

function reasoningText(value: ExportableMessage["reasoning"]): string {
  if (Array.isArray(value)) {
    return value.map((entry) => asText(entry)).join("\n\n").trim();
  }
  return asText(value).trim();
}

/** Human readable label for the message author. */
export function messageRoleLabel(message: ExportableMessage): string {
  if (message.sender_is_automated) {
    return message.data_type === "tool_call" ? "Tool" : "Assistant";
  }
  if (message.data_type === "tool_call") {
    return "Tool call";
  }
  return "User";
}

function messageTimestamp(message: ExportableMessage): string {
  const raw = message.send_at;
  if (!raw) {
    return "";
  }
  const parsed = new Date(asText(raw));
  if (Number.isNaN(parsed.getTime())) {
    return asText(raw);
  }
  return parsed.toISOString();
}

/**
 * Renders the exported transcript as GitHub flavoured Markdown.
 *
 * The message body is emitted verbatim (it is already Markdown, including
 * LaTeX `$...$` / `$$...$$` source, which the renderer with remark-math turns
 * back into formulas). Reasoning and tool calls are appended as extra fenced
 * sections so nothing is lost.
 */
export function messagesToMarkdown(
  messages: ExportableMessage[],
  opts: ExportOptions = {},
): string {
  const rows = Array.isArray(messages) ? messages : [];
  const exportedAt = (opts.exportedAt ?? new Date()).toISOString();
  const title = (opts.chatTitle || "Chat export").trim() || "Chat export";
  const lines: string[] = [];

  lines.push(`# ${title}`);
  lines.push("");
  lines.push(`_Exported: ${exportedAt}_`);
  lines.push("");
  lines.push(
    `_Messages: ${rows.length}${
      typeof opts.totalCount === "number" ? ` of ${opts.totalCount}` : ""
    }_`,
  );
  lines.push("");

  rows.forEach((message) => {
    if (!message || typeof message !== "object") {
      return;
    }
    const role = messageRoleLabel(message);
    const timestamp = messageTimestamp(message);
    lines.push("---");
    lines.push("");
    lines.push(timestamp ? `## ${role} — ${timestamp}` : `## ${role}`);
    lines.push("");

    const body = normalizeLatexMathDelimiters(asText(message.text)).trimEnd();
    if (body !== "") {
      lines.push(body);
      lines.push("");
    }

    const reasoning = reasoningText(message.reasoning);
    if (reasoning !== "") {
      lines.push("<details>");
      lines.push("<summary>Reasoning</summary>");
      lines.push("");
      lines.push("```text");
      lines.push(reasoning);
      lines.push("```");
      lines.push("");
      lines.push("</details>");
      lines.push("");
    }

    const toolCalls = Array.isArray(message.tool_calls)
      ? message.tool_calls
      : [];
    if (toolCalls.length > 0) {
      lines.push("### Tool calls");
      lines.push("");
      toolCalls.forEach((call, index) => {
        let serialised: string;
        try {
          serialised = JSON.stringify(call, null, 2) ?? "null";
        } catch {
          serialised = asText(call);
        }
        lines.push(`Tool call ${index + 1}:`);
        lines.push("");
        lines.push("```json");
        lines.push(serialised);
        lines.push("```");
        lines.push("");
      });
    }
  });

  return `${lines.join("\n").replace(/\n{3,}/g, "\n\n").trimEnd()}\n`;
}

/**
 * Builds the raw API JSON export: the message rows exactly as returned by
 * `GET /api/v1/chats/<uuid>/messages/list`, untrimmed (all fields, including
 * `meta_data` and `tool_calls`), wrapped with a little envelope metadata.
 */
export function buildExportJson(
  messages: ExportableMessage[],
  opts: ExportOptions = {},
): string {
  const rows = Array.isArray(messages) ? messages : [];
  const exportedAt = (opts.exportedAt ?? new Date()).toISOString();
  const payload = {
    chat_title: opts.chatTitle || null,
    exported_at: exportedAt,
    message_count: rows.length,
    messages: rows,
  };
  return `${JSON.stringify(payload, null, 2)}\n`;
}

/** Filesystem safe slug used for the download file name. */
export function slugifyChatTitle(title: string | undefined): string {
  const slug = asText(title)
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/-{2,}/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 60)
    .replace(/-+$/g, "");
  return slug || "chat-export";
}

const FORMAT_EXTENSIONS: Record<ExportFormat, string> = {
  markdown: "md",
  pdf: "pdf",
  json: "json",
};

export function exportFilename(
  chatTitle: string | undefined,
  format: ExportFormat,
  at: Date = new Date(),
): string {
  const stamp = at.toISOString().slice(0, 10);
  const extension = FORMAT_EXTENSIONS[format] ?? "txt";
  return `${slugifyChatTitle(chatTitle)}-${stamp}.${extension}`;
}

function escapeHtml(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function stash(store: string[], html: string): string {
  store.push(html);
  return `\u0000${store.length - 1}\u0000`;
}

function restore(text: string, store: string[]): string {
  return text.replace(/\u0000(\d+)\u0000/g, (_match, index: string) => {
    const value = store[Number.parseInt(index, 10)];
    return value === undefined ? "" : value;
  });
}

function inlineToHtml(text: string, store: string[]): string {
  let out = text;

  // Inline code first so its content is never interpreted as Markdown.
  out = out.replace(/`([^`\n]+)`/g, (_match, code: string) =>
    stash(store, `<code>${escapeHtml(code)}</code>`),
  );

  // Keep LaTeX math intact for KaTeX auto-render, handing it over as \( \) /
  // \[ \] delimiters.
  out = out.replace(/\$\$([\s\S]+?)\$\$/g, (_match, math: string) =>
    stash(store, `\\[${escapeHtml(math.trim())}\\]`),
  );
  out = out.replace(/\$([^$\n]+?)\$/g, (_match, math: string) =>
    stash(store, `\\(${escapeHtml(math.trim())}\\)`),
  );

  out = escapeHtml(out);
  out = out.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  out = out.replace(/(^|[\s(])\*([^*\n]+)\*/g, "$1<em>$2</em>");
  out = out.replace(
    /\[([^\]]+)\]\((https?:[^)\s]+)\)/g,
    '<a href="$2">$1</a>',
  );

  return restore(out, store);
}

/**
 * Small self contained Markdown -> HTML converter used for the printable PDF
 * document. It covers the subset our chat messages use: fenced code blocks,
 * headings, lists, blockquotes, tables, inline code, emphasis, links and
 * LaTeX math (preserved for KaTeX).
 */
export function markdownToHtml(markdown: string): string {
  const source = normalizeLatexMathDelimiters(asText(markdown), {
    blockifyExistingDisplay: true,
  }).replace(/\r\n/g, "\n");
  const lines = source.split("\n");
  const html: string[] = [];
  const store: string[] = [];

  let index = 0;
  while (index < lines.length) {
    const line = lines[index] ?? "";

    const fence = line.match(/^\s*```\s*([\w+-]*)\s*$/);
    if (fence) {
      const language = fence[1] || "";
      const codeLines: string[] = [];
      index += 1;
      while (index < lines.length && !/^\s*```\s*$/.test(lines[index] ?? "")) {
        codeLines.push(lines[index] ?? "");
        index += 1;
      }
      index += 1;
      html.push(
        `<pre class="code"><code${
          language ? ` class="language-${escapeHtml(language)}"` : ""
        }>${escapeHtml(codeLines.join("\n"))}</code></pre>`,
      );
      continue;
    }

    if (line.trim() === "$$") {
      const mathLines: string[] = [];
      index += 1;
      while (index < lines.length && (lines[index] ?? "").trim() !== "$$") {
        mathLines.push(lines[index] ?? "");
        index += 1;
      }
      index += 1;
      html.push(`<p>\\[${escapeHtml(mathLines.join("\n").trim())}\\]</p>`);
      continue;
    }

    const heading = line.match(/^(#{1,6})\s+(.*)$/);
    if (heading) {
      const level = heading[1].length;
      html.push(
        `<h${level}>${inlineToHtml(heading[2], store)}</h${level}>`,
      );
      index += 1;
      continue;
    }

    if (/^\s*(-{3,}|\*{3,})\s*$/.test(line)) {
      html.push("<hr />");
      index += 1;
      continue;
    }

    if (/^\s*>\s?/.test(line)) {
      const quote: string[] = [];
      while (index < lines.length && /^\s*>\s?/.test(lines[index] ?? "")) {
        quote.push((lines[index] ?? "").replace(/^\s*>\s?/, ""));
        index += 1;
      }
      html.push(`<blockquote>${inlineToHtml(quote.join(" "), store)}</blockquote>`);
      continue;
    }

    if (/^\s*[-*+]\s+/.test(line)) {
      const items: string[] = [];
      while (index < lines.length && /^\s*[-*+]\s+/.test(lines[index] ?? "")) {
        items.push(
          (lines[index] ?? "").replace(/^\s*[-*+]\s+/, ""),
        );
        index += 1;
      }
      html.push(
        `<ul>${items
          .map((item) => `<li>${inlineToHtml(item, store)}</li>`)
          .join("")}</ul>`,
      );
      continue;
    }

    if (/^\s*\d+[.)]\s+/.test(line)) {
      const items: string[] = [];
      while (index < lines.length && /^\s*\d+[.)]\s+/.test(lines[index] ?? "")) {
        items.push((lines[index] ?? "").replace(/^\s*\d+[.)]\s+/, ""));
        index += 1;
      }
      html.push(
        `<ol>${items
          .map((item) => `<li>${inlineToHtml(item, store)}</li>`)
          .join("")}</ol>`,
      );
      continue;
    }

    if (/^\s*\|.*\|\s*$/.test(line)) {
      const rows: string[][] = [];
      while (index < lines.length && /^\s*\|.*\|\s*$/.test(lines[index] ?? "")) {
        const cells = (lines[index] ?? "")
          .trim()
          .replace(/^\|/, "")
          .replace(/\|$/, "")
          .split("|")
          .map((cell) => cell.trim());
        if (!cells.every((cell) => /^:?-{2,}:?$/.test(cell))) {
          rows.push(cells);
        }
        index += 1;
      }
      if (rows.length > 0) {
        const [header, ...body] = rows;
        html.push(
          `<table><thead><tr>${header
            .map((cell) => `<th>${inlineToHtml(cell, store)}</th>`)
            .join("")}</tr></thead><tbody>${body
            .map(
              (row) =>
                `<tr>${row
                  .map((cell) => `<td>${inlineToHtml(cell, store)}</td>`)
                  .join("")}</tr>`,
            )
            .join("")}</tbody></table>`,
        );
      }
      continue;
    }

    if (line.trim() === "") {
      index += 1;
      continue;
    }

    const paragraph: string[] = [];
    while (
      index < lines.length &&
      (lines[index] ?? "").trim() !== "" &&
      !/^\s*(```|#{1,6}\s|[-*+]\s|\d+[.)]\s|>|\|)/.test(lines[index] ?? "")
    ) {
      paragraph.push(lines[index] ?? "");
      index += 1;
    }
    if (paragraph.length === 0) {
      // Defensive: never loop forever on an unexpected line shape.
      paragraph.push(line);
      index += 1;
    }
    html.push(`<p>${inlineToHtml(paragraph.join(" "), store)}</p>`);
  }

  return html.join("\n");
}

/** Per-message HTML block for the printable PDF document. */
export function messagesToPrintHtml(
  messages: ExportableMessage[],
  opts: ExportOptions = {},
): string {
  const rows = Array.isArray(messages) ? messages : [];
  const blocks = rows.map((message) => {
    if (!message || typeof message !== "object") {
      return "";
    }
    const role = messageRoleLabel(message);
    const timestamp = messageTimestamp(message);
    const parts: string[] = [];
    parts.push(
      `<section class="message message-${escapeHtml(
        role.toLowerCase().replace(/\s+/g, "-"),
      )}">`,
    );
    parts.push(
      `<header class="message-head"><span class="role">${escapeHtml(
        role,
      )}</span>${
        timestamp
          ? `<span class="timestamp">${escapeHtml(timestamp)}</span>`
          : ""
      }</header>`,
    );
    const body = asText(message.text);
    if (body.trim() !== "") {
      parts.push(markdownToHtml(body));
    }
    const reasoning = reasoningText(message.reasoning);
    if (reasoning !== "") {
      parts.push(
        `<details class="reasoning"><summary>Reasoning</summary><pre class="code"><code>${escapeHtml(
          reasoning,
        )}</code></pre></details>`,
      );
    }
    const toolCalls = Array.isArray(message.tool_calls)
      ? message.tool_calls
      : [];
    if (toolCalls.length > 0) {
      toolCalls.forEach((call, index) => {
        let serialised: string;
        try {
          serialised = JSON.stringify(call, null, 2) ?? "null";
        } catch {
          serialised = asText(call);
        }
        parts.push(
          `<h4>Tool call ${index + 1}</h4><pre class="code"><code class="language-json">${escapeHtml(
            serialised,
          )}</code></pre>`,
        );
      });
    }
    parts.push("</section>");
    return parts.join("");
  });

  const title = escapeHtml((opts.chatTitle || "Chat export").trim());
  const exportedAt = (opts.exportedAt ?? new Date()).toISOString();
  const printCss = `
    @page { margin: 18mm 14mm; }
    body { font-family: ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
      color: #111827; line-height: 1.55; font-size: 11pt; }
    h1 { font-size: 18pt; margin: 0 0 4pt; }
    h2 { font-size: 14pt; margin: 18pt 0 6pt; break-after: avoid; }
    h3, h4 { font-size: 12pt; margin: 12pt 0 4pt; break-after: avoid; }
    .meta { color: #6b7280; font-size: 9pt; margin-bottom: 16pt; }
    .message { margin: 0 0 14pt; padding: 0 0 10pt; border-bottom: 1px solid #e5e7eb;
      break-inside: avoid; }
    .message-head { display: flex; gap: 8pt; align-items: baseline; margin-bottom: 4pt;
      break-after: avoid; }
    .role { font-weight: 600; }
    .timestamp { color: #6b7280; font-size: 8.5pt; }
    pre.code { background: #f3f4f6; border: 1px solid #e5e7eb; border-radius: 4pt;
      padding: 7pt; font-size: 9pt; white-space: pre-wrap; word-break: break-word;
      overflow-wrap: anywhere; break-inside: avoid; }
    code { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
    p code { background: #f3f4f6; padding: 0 2pt; border-radius: 3pt; }
    blockquote { border-left: 3pt solid #d1d5db; margin: 6pt 0; padding-left: 8pt;
      color: #374151; }
    table { border-collapse: collapse; margin: 6pt 0; font-size: 9.5pt; }
    th, td { border: 1px solid #d1d5db; padding: 3pt 5pt; text-align: left; }
    img { max-width: 100%; height: auto; }
    .reasoning { margin: 6pt 0; }
    .reasoning summary { cursor: pointer; color: #6b7280; font-size: 9.5pt; }
    .katex-display { margin: 8pt 0; overflow-x: auto; }
  `;

  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<title>${title}</title>
<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/katex@0.16.9/dist/katex.min.css" />
<style>${printCss}</style>
</head>
<body>
<h1>${title}</h1>
<div class="meta">Exported ${escapeHtml(exportedAt)} — ${rows.length} message${
    rows.length === 1 ? "" : "s"
  }</div>
${blocks.join("\n")}
<script src="https://cdn.jsdelivr.net/npm/katex@0.16.9/dist/katex.min.js"></script>
<script src="https://cdn.jsdelivr.net/npm/katex@0.16.9/dist/contrib/auto-render.min.js"></script>
<script>
  (function () {
    function finish() {
      try {
        if (window.renderMathInElement) {
          window.renderMathInElement(document.body, {
            delimiters: [
              { left: "\\\\[", right: "\\\\]", display: true },
              { left: "\\\\(", right: "\\\\)", display: false },
            ],
            throwOnError: false,
          });
        }
      } catch (error) {
        /* rendering is best effort: the print dialog still opens */
      }
      window.setTimeout(function () {
        window.focus();
        window.print();
      }, 350);
    }
    if (document.readyState === "complete") {
      finish();
    } else {
      window.addEventListener("load", finish, { once: true });
    }
  })();
</script>
</body>
</html>
`;
}

/**
 * Builds the complete HTML document for the PDF (print) export: page chrome
 * plus the rendered transcript.
 */
export function buildPrintDocument(
  messages: ExportableMessage[],
  opts: ExportOptions = {},
): string {
  return messagesToPrintHtml(messages, opts);
}

const MESSAGE_PAGE_LIMIT = 100;
const MAX_MESSAGE_PAGES = 200;

interface MessageListResponse {
  rows?: ExportableMessage[];
  messages?: ExportableMessage[];
  has_more?: boolean;
  next_before?: string | null;
}

/**
 * Fetches the newest `selection` messages of a chat by paging backwards through
 * `GET /api/v1/chats/<uuid>/messages/list` and returns them in chronological
 * (oldest first) order.
 */
export async function fetchMessagesForExport(
  chatUUID: string,
  selection: ExportCountSelection = { mode: "all" },
  fetchImpl: typeof fetch = fetch,
): Promise<ExportableMessage[]> {
  const wanted =
    selection.mode === "last" ? Math.max(1, Math.floor(selection.count)) : null;

  const pages: ExportableMessage[][] = [];
  let collected = 0;
  let before: string | null = null;
  let page = 0;

  while (page < MAX_MESSAGE_PAGES) {
    const limit =
      wanted === null
        ? MESSAGE_PAGE_LIMIT
        : Math.min(MESSAGE_PAGE_LIMIT, Math.max(1, wanted - collected));
    const params = new URLSearchParams({ limit: String(limit) });
    if (before) {
      params.set("before", before);
    }
    const response = await fetchImpl(
      `/api/v1/chats/${encodeURIComponent(chatUUID)}/messages/list?${params.toString()}`,
      { credentials: "same-origin" },
    );
    if (!response.ok) {
      throw new Error(`Failed to load messages (HTTP ${response.status})`);
    }
    const payload = (await response.json()) as MessageListResponse;
    const rows = Array.isArray(payload?.rows)
      ? payload.rows
      : Array.isArray(payload?.messages)
        ? payload.messages
        : [];
    if (rows.length === 0) {
      break;
    }
    // Each page is newest-window-first; keep the page as returned and reverse
    // the concatenation at the end.
    pages.push(rows);
    collected += rows.length;
    page += 1;

    if (wanted !== null && collected >= wanted) {
      break;
    }
    const next = payload?.next_before ?? null;
    if (!payload?.has_more || !next || next === before) {
      break;
    }
    before = next;
  }

  const chronological: ExportableMessage[] = [];
  for (let index = pages.length - 1; index >= 0; index -= 1) {
    chronological.push(...(pages[index] ?? []));
  }
  return sliceMessagesForExport(chronological, selection);
}
