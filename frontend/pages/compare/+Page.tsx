import React from "react"
import ComparisonTable, {
  COMPARISON_COLUMNS,
  COMPARISON_COLUMN_LABELS,
} from "../../components/marketing/ComparisonTable"

export default function Page() {
  return (
    <main className="marketing-surface mx-auto w-full max-w-6xl px-4 py-12">
      <header className="marketing-fade-up">
        <p className="text-xs font-semibold uppercase tracking-[0.2em] text-muted-foreground">Software comparison</p>
        <h1 className="marketing-gradient-text mt-3 text-3xl font-semibold tracking-tight sm:text-4xl">
          How Open-Chat Go compares to other AI chat platforms
        </h1>
        <p className="mt-4 max-w-3xl text-sm leading-relaxed text-muted-foreground">
          Open-Chat Go is a federated, self-hostable chat platform with MCP tool calling, a sandboxed coding agent
          and a public REST API. The table below puts it next to the tools people most often evaluate instead,
          including Amber, Open WebUI, LibreChat, AnythingLLM, LobeChat and hosted ChatGPT.
        </p>
        <p className="mt-3 max-w-3xl text-xs text-muted-foreground/80">
          Legend: ✓ supported, ~ partial or plugin-based, ✗ not available, ? not documented. Compiled from public vendor
          documentation; verify with each vendor before relying on it.
        </p>
      </header>

      <section className="marketing-fade-up marketing-stagger-1 mt-8" aria-label="Feature comparison table">
        <ComparisonTable />
      </section>

      <section className="marketing-fade-up marketing-stagger-2 mt-12 grid gap-4 sm:grid-cols-3" aria-label="Why it matters">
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
        <a className="marketing-pill" href="/">Product overview</a>
        <a className="marketing-pill" href="/docs">Documentation</a>
        <a className="marketing-pill" href="/models">Model catalog</a>
        <a className="marketing-pill" href="/tools">Tool catalog</a>
        <a className="marketing-pill" href="/chat">Open chat</a>
      </nav>
    </main>
  )
}
