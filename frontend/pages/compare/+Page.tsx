import React from "react"
import { MarketingShell } from "../../components/marketing/MarketingShell"
import ComparisonTable, {
  COMPARISON_COLUMNS,
  COMPARISON_COLUMN_LABELS,
} from "../../components/marketing/ComparisonTable"

// `/compare` (ci#1314): shared marketing chrome plus the feature matrix.
//
// `MarketingShell` already renders the page `<main>` and the `<h1>`, so the
// content below is a flat list of sections (nesting another `<main>` would be
// invalid HTML and a second `<h1>` would break the document outline).
export default function Page() {
  return (
    <MarketingShell
      eyebrow="Software comparison"
      title="How Open-Chat Go compares to other AI chat platforms"
      lead="Open-Chat Go is a federated, self-hostable chat platform with MCP tool calling, a sandboxed coding agent and a public REST API. The table below puts it next to the tools people most often evaluate instead, including Amber, Open WebUI, LibreChat, AnythingLLM, LobeChat and hosted ChatGPT."
      active="/compare"
      testId="compare-page"
    >
      <section aria-label="Legend" className="max-w-3xl">
        <p className="text-xs text-muted-foreground/80">
          Legend: ✓ supported, ~ partial or plugin-based, ✗ not available, ? not documented. Compiled from public vendor
          documentation; verify with each vendor before relying on it.
        </p>
      </section>

      <section className="marketing-fade-up marketing-stagger-1 mt-8" aria-label="Feature comparison table">
        <ComparisonTable />
      </section>

      <section
        className="marketing-fade-up marketing-stagger-2 mt-12 grid gap-4 sm:grid-cols-3"
        aria-label="Why it matters"
      >
        <div className="marketing-card">
          <h2 className="text-sm font-semibold text-foreground">No lock-in</h2>
          <p className="mt-2 text-xs text-muted-foreground">
            Every model and tool is configurable per instance. Point the same account at hosted APIs or your own
            OpenAI-compatible runtime.
          </p>
        </div>
        <div className="marketing-card">
          <h2 className="text-sm font-semibold text-foreground">Federated by design</h2>
          <p className="mt-2 text-xs text-muted-foreground">
            Separate instances can exchange chats and contacts, so teams keep their own deployment and still talk to
            each other.
          </p>
        </div>
        <div className="marketing-card">
          <h2 className="text-sm font-semibold text-foreground">Automation first</h2>
          <p className="mt-2 text-xs text-muted-foreground">
            Chats, models, integrations and coding sandboxes are all reachable through the documented REST API.
          </p>
        </div>
      </section>

      <section className="marketing-fade-up marketing-stagger-3 mt-12" aria-label="Compared platforms">
        <h2 className="text-lg font-semibold text-foreground">Compared platforms</h2>
        <ul className="mt-3 grid gap-2 sm:grid-cols-2">
          {COMPARISON_COLUMNS.map((column) => (
            <li key={column} className="rounded-xl border border-border/60 bg-card/50 px-3 py-2 text-xs text-muted-foreground">
              <span className="font-medium text-foreground">{COMPARISON_COLUMN_LABELS[column]}</span>
            </li>
          ))}
        </ul>
      </section>

      <nav className="marketing-fade-up marketing-stagger-4 mt-12 flex flex-wrap gap-3 text-xs" aria-label="Next steps">
        <a className="marketing-pill" href="/">
          Product overview
        </a>
        <a className="marketing-pill" href="/docs">
          Documentation
        </a>
        <a className="marketing-pill" href="/models">
          Model catalog
        </a>
        <a className="marketing-pill" href="/tools">
          Tool catalog
        </a>
        <a className="marketing-pill" href="/chat">
          Open chat
        </a>
      </nav>
    </MarketingShell>
  )
}
