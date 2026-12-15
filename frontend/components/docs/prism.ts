import Prism from "prismjs"
import "prismjs/themes/prism-tomorrow.css"
import "prismjs/components/prism-markup"
import "prismjs/components/prism-clike"
import "prismjs/components/prism-javascript"
import "prismjs/components/prism-typescript"
import "prismjs/components/prism-jsx"
import "prismjs/components/prism-tsx"
import "prismjs/components/prism-bash"
import "prismjs/components/prism-json"
import "prismjs/components/prism-yaml"
import "prismjs/components/prism-python"
import "prismjs/components/prism-go"
import "prismjs/components/prism-powershell"
import "prismjs/components/prism-http"
import "prismjs/components/prism-ini"

/**
 * Docs code-block language handling.
 *
 * Every fenced block in the documentation surfaces through this module, so a
 * code fence gets the same alias handling, escaping and Prism grammar whether
 * it is rendered by the MDX code block or by the configuration widgets.
 */
export type DocsCodeLanguage = {
  /** The Prism grammar key after alias resolution. */
  grammar: string
  /** The short label shown in the code-block header. */
  label: string
}

const ALIASES: Record<string, string> = {
  "": "text",
  plain: "text",
  text: "text",
  shell: "bash",
  sh: "bash",
  zsh: "bash",
  console: "bash",
  yml: "yaml",
  js: "javascript",
  ts: "typescript",
  tsx: "tsx",
  jsx: "jsx",
  golang: "go",
  py: "python",
  ps1: "powershell",
  pwsh: "powershell",
  dockerfile: "docker",
  http: "http",
  rest: "http",
  ini: "ini",
  env: "ini",
  dotenv: "ini",
}

const LABELS: Record<string, string> = {
  bash: "BASH",
  go: "GO",
  http: "HTTP",
  ini: "ENV",
  javascript: "JS",
  json: "JSON",
  jsx: "JSX",
  powershell: "POWERSHELL",
  python: "PYTHON",
  text: "TEXT",
  tsx: "TSX",
  typescript: "TS",
  yaml: "YAML",
}

export function normalizeDocsLanguage(language?: string | null): DocsCodeLanguage {
  const raw = (language ?? "").trim().toLowerCase()
  const grammar = ALIASES[raw] ?? raw
  const label = LABELS[grammar] ?? (grammar ? grammar.toUpperCase() : "TEXT")
  return { grammar, label }
}

const escapeHtml = (value: string): string =>
  value.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")

/**
 * Highlight a code block. Unknown/text grammars are HTML-escaped and returned
 * as-is, so the code remains readable and never becomes markup.
 */
export function highlightDocsCode(code: string, language?: string | null): string {
  const { grammar } = normalizeDocsLanguage(language)
  if (!grammar || grammar === "text") {
    return escapeHtml(code)
  }
  const definition = Prism.languages[grammar]
  if (!definition) {
    return escapeHtml(code)
  }
  try {
    return Prism.highlight(code, definition, grammar)
  } catch {
    return escapeHtml(code)
  }
}

export default Prism
