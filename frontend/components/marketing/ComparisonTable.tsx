import React from "react"

export type ComparisonValue = "yes" | "partial" | "no" | "unknown"

export type ComparisonRow = {
    label: string
    detail?: string
    values: Record<string, ComparisonValue>
}

export const COMPARISON_COLUMNS = [
    "open-chat",
    "amber",
    "openwebui",
    "librechat",
    "anythingllm",
    "lobechat",
    "chatgpt",
] as const

export const COMPARISON_COLUMN_LABELS: Record<string, string> = {
    "open-chat": "Open-Chat Go",
    amber: "Amber",
    openwebui: "Open WebUI",
    librechat: "LibreChat",
    anythingllm: "AnythingLLM",
    lobechat: "LobeChat",
    chatgpt: "ChatGPT (hosted)",
}

export const COMPARISON_ROWS: ComparisonRow[] = [
    {
        label: "Fully open source",
        detail: "Entire product, including server, frontend and agent runtime, under an OSI licence.",
        values: { "open-chat": "yes", amber: "no", openwebui: "yes", librechat: "yes", anythingllm: "yes", lobechat: "yes", chatgpt: "no" },
    },
    {
        label: "Self-hostable without a paid tier",
        detail: "Run the whole stack on your own hardware with no feature gates.",
        values: { "open-chat": "yes", amber: "no", openwebui: "yes", librechat: "yes", anythingllm: "yes", lobechat: "yes", chatgpt: "no" },
    },
    {
        label: "No vendor lock-in on models",
        detail: "Route to OpenAI, Anthropic, Groq, OpenRouter or local runtimes from one account.",
        values: { "open-chat": "yes", amber: "partial", openwebui: "yes", librechat: "yes", anythingllm: "yes", lobechat: "yes", chatgpt: "no" },
    },
    {
        label: "Local / on-prem model runtimes",
        detail: "Ollama, llama.cpp, vLLM or any OpenAI-compatible endpoint.",
        values: { "open-chat": "yes", amber: "partial", openwebui: "yes", librechat: "yes", anythingllm: "yes", lobechat: "yes", chatgpt: "no" },
    },
    {
        label: "Agentic tool calling (MCP)",
        detail: "Model Context Protocol servers as first-class, user-installable tools.",
        values: { "open-chat": "yes", amber: "partial", openwebui: "yes", librechat: "partial", anythingllm: "partial", lobechat: "yes", chatgpt: "partial" },
    },
    {
        label: "Federated, cross-instance chat",
        detail: "Talk to users and share chats across independently operated instances.",
        values: { "open-chat": "yes", amber: "no", openwebui: "no", librechat: "no", anythingllm: "no", lobechat: "no", chatgpt: "no" },
    },
    {
        label: "Bring-your-own identity (OIDC / OAuth)",
        detail: "Point login at your own IdP instead of the vendor.",
        values: { "open-chat": "yes", amber: "unknown", openwebui: "yes", librechat: "yes", anythingllm: "partial", lobechat: "yes", chatgpt: "no" },
    },
    {
        label: "Built-in coding agent + Git forge integration",
        detail: "Sandboxed coding sessions, workspace clones and pull requests from the chat.",
        values: { "open-chat": "yes", amber: "no", openwebui: "no", librechat: "no", anythingllm: "no", lobechat: "no", chatgpt: "partial" },
    },
    {
        label: "Public REST API for automation",
        detail: "Script the platform (chats, models, integrations) without scraping the UI.",
        values: { "open-chat": "yes", amber: "partial", openwebui: "yes", librechat: "yes", anythingllm: "yes", lobechat: "yes", chatgpt: "yes" },
    },
    {
        label: "Mobile / native app bridge",
        detail: "Native shell or WebView bridge with device capabilities.",
        values: { "open-chat": "yes", amber: "partial", openwebui: "partial", librechat: "partial", anythingllm: "no", lobechat: "partial", chatgpt: "yes" },
    },
    {
        label: "No telemetry dependency on the vendor",
        detail: "Platform keeps working with the vendor offline; no mandatory cloud hop.",
        values: { "open-chat": "yes", amber: "no", openwebui: "yes", librechat: "yes", anythingllm: "partial", lobechat: "partial", chatgpt: "no" },
    },
    {
        label: "Transparent model & tool catalog docs",
        detail: "Published, crawlable list of supported models and tools on the product site.",
        values: { "open-chat": "yes", amber: "partial", openwebui: "partial", librechat: "partial", anythingllm: "partial", lobechat: "partial", chatgpt: "partial" },
    },
]

const MARK: Record<ComparisonValue, { glyph: string; label: string; className: string }> = {
    yes: { glyph: "✓", label: "Yes", className: "text-emerald-500" },
    partial: { glyph: "~", label: "Partial", className: "text-amber-500" },
    no: { glyph: "✗", label: "No", className: "text-rose-500" },
    unknown: { glyph: "?", label: "Not documented", className: "text-muted-foreground" },
}

export function Mark({ value }: { value: ComparisonValue }) {
    const mark = MARK[value]
    return (
        <span className={"inline-flex items-center gap-1 " + mark.className} title={mark.label}>
            <span aria-hidden="true" className="text-base font-semibold">{mark.glyph}</span>
            <span className="sr-only">{mark.label}</span>
        </span>
    )
}

export default function ComparisonTable() {
    return (
        <div className="overflow-x-auto rounded-2xl border border-border/60 bg-card/60">
            <table className="w-full min-w-[52rem] border-collapse text-left text-xs">
                <caption className="sr-only">
                    Feature comparison of Open-Chat Go against Amber, Open WebUI, LibreChat, AnythingLLM, LobeChat and ChatGPT
                </caption>
                <thead>
                    <tr className="border-b border-border/60 bg-muted/40">
                        <th scope="col" className="sticky left-0 z-10 bg-muted/40 px-3 py-3 font-semibold">Capability</th>
                        {COMPARISON_COLUMNS.map((column) => (
                            <th key={column} scope="col" className="px-3 py-3 text-center font-semibold whitespace-nowrap">
                                {COMPARISON_COLUMN_LABELS[column]}
                            </th>
                        ))}
                    </tr>
                </thead>
                <tbody>
                    {COMPARISON_ROWS.map((row) => (
                        <tr key={row.label} className="border-b border-border/40 last:border-0 hover:bg-accent/40">
                            <th scope="row" className="sticky left-0 z-10 bg-card/90 px-3 py-3 align-top font-medium">
                                {row.label}
                                {row.detail ? (
                                    <span className="mt-0.5 block text-[11px] font-normal text-muted-foreground">{row.detail}</span>
                                ) : null}
                            </th>
                            {COMPARISON_COLUMNS.map((column) => (
                                <td key={column} className="px-3 py-3 text-center align-top">
                                    <Mark value={row.values[column] ?? "unknown"} />
                                </td>
                            ))}
                        </tr>
                    ))}
                </tbody>
            </table>
        </div>
    )
}
