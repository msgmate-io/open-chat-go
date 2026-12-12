"use client"

import { useCallback, useMemo, useState } from "react"
import Prism from "prismjs"
import "prismjs/components/prism-yaml"
import "prismjs/components/prism-json"
import { Button } from "@open-chat-go/ui"
import { Check, Copy } from "lucide-react"
import { cn } from "@open-chat-go/ui"
import { configExamples } from "./configExamples"

type Language = "yaml" | "json"

const RESERVED = new Set(["true", "false", "null", "~", "yes", "no", "on", "off"])

const isPlainScalar = (value: string): boolean => {
  if (value === "") return false
  if (value !== value.trim()) return false
  if (RESERVED.has(value.toLowerCase())) return false
  if (/^[-?:,[\]{}#&*!|>'"%@`]/.test(value)) return false
  if (/[:#]\s/.test(value)) return false
  if (value.endsWith(":")) return false
  if (/[\n\r\t]/.test(value)) return false
  return true
}

const quote = (value: string): string => `"${value.replace(/\\/g, "\\\\").replace(/"/g, '\\"').replace(/\n/g, "\\n")}"`

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value)

const scalar = (value: unknown): string => {
  if (value === null || value === undefined) return "null"
  if (typeof value === "number" || typeof value === "boolean") return String(value)
  const text = String(value)
  return isPlainScalar(text) ? text : quote(text)
}

/**
 * Minimal, deterministic YAML renderer for the example documents.
 *
 * The docs deliberately render YAML and JSON from the *same* JavaScript object,
 * so the two tabs cannot drift apart. The renderer only has to cover the shapes
 * a config document uses (mappings, sequences, scalars, block scalars); it is
 * not a general YAML implementation.
 */
const toYaml = (value: unknown, indent = 0): string => {
  const pad = " ".repeat(indent)
  if (Array.isArray(value)) {
    if (value.length === 0) return "[]"
    return value
      .map((item) => {
        if (isRecord(item)) {
          const body = toYaml(item, indent + 2)
          return `${pad}- ${body.trimStart()}`
        }
        if (Array.isArray(item)) return `${pad}- ${toYaml(item, indent + 2).trimStart()}`
        return `${pad}- ${scalar(item)}`
      })
      .join("\n")
  }
  if (isRecord(value)) {
    const entries = Object.entries(value).filter(([, item]) => item !== undefined)
    if (entries.length === 0) return "{}"
    return entries
      .map(([key, item]) => {
        const renderedKey = isPlainScalar(key) ? key : quote(key)
        if (isRecord(item)) {
          if (Object.keys(item).length === 0) return `${pad}${renderedKey}: {}`
          return `${pad}${renderedKey}:\n${toYaml(item, indent + 2)}`
        }
        if (Array.isArray(item)) {
          if (item.length === 0) return `${pad}${renderedKey}: []`
          return `${pad}${renderedKey}:\n${toYaml(item, indent + 2)}`
        }
        if (typeof item === "string" && item.includes("\n")) {
          const lines = item
            .split("\n")
            .map((line) => `${pad}  ${line}`)
            .join("\n")
          return `${pad}${renderedKey}: |\n${lines}`
        }
        return `${pad}${renderedKey}: ${scalar(item)}`
      })
      .join("\n")
  }
  return `${pad}${scalar(value)}`
}

const highlight = (code: string, language: Language): string => {
  const grammar = Prism.languages[language]
  if (!grammar) return code
  try {
    return Prism.highlight(code, grammar, language)
  } catch {
    return code
  }
}

type ConfigExampleProps = {
  /** Id from `configExamples` (the same object backs both tabs). */
  id: string
  className?: string
}

/**
 * A configuration snippet with a YAML/JSON toggle, syntax highlighting and copy.
 *
 * Used from MDX as `<ConfigExample id="complete" />`: the page never embeds the
 * two representations by hand, so YAML and JSON always describe the same
 * document.
 */
export function ConfigExample({ id, className }: ConfigExampleProps) {
  const example = configExamples[id]
  const [language, setLanguage] = useState<Language>("yaml")
  const [copied, setCopied] = useState(false)

  const code = useMemo(() => {
    if (!example) return ""
    return language === "yaml" ? toYaml(example.value) : JSON.stringify(example.value, null, 2)
  }, [example, language])

  const rendered = useMemo(() => highlight(code, language), [code, language])

  const copy = useCallback(async () => {
    try {
      await navigator.clipboard.writeText(code)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      // Clipboard access can be denied; the code stays selectable.
    }
  }, [code])

  if (!example) {
    return (
      <div className="config-example config-example--missing">
        Unknown configuration example: {id}
      </div>
    )
  }

  const label = language === "yaml" ? "YAML" : "JSON"

  return (
    <figure className={cn("config-example", className)} data-example={id}>
      <figcaption className="config-example__header">
        <div className="config-example__heading">
          <span className="config-example__title">{example.title}</span>
          {example.summary ? <p className="config-example__summary">{example.summary}</p> : null}
        </div>
        <div className="config-example__controls">
          <div className="config-example__toggle" role="group" aria-label="Configuration format">
            {(["yaml", "json"] as Language[]).map((option) => (
              <button
                key={option}
                type="button"
                onClick={() => setLanguage(option)}
                aria-pressed={language === option}
                className={cn(
                  "config-example__toggle-option",
                  language === option && "config-example__toggle-option--active",
                )}
              >
                {option.toUpperCase()}
              </button>
            ))}
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={copy}
            aria-label={`Copy the ${label} example`}
          >
            {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
            <span>{copied ? "Copied" : "Copy"}</span>
          </Button>
        </div>
      </figcaption>

      <div className="config-example__code">
        <span className="config-example__badge">{label}</span>
        <pre className="docs-pre config-example__pre">
          <code
            className={`language-${language}`}
            // Prism escapes the content; the source is our own config data.
            dangerouslySetInnerHTML={{ __html: rendered }}
          />
        </pre>
      </div>

      {example.outcome?.length ? (
        <div className="config-example__outcome">
          <span className="config-example__outcome-label">At startup</span>
          <ul>
            {example.outcome.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        </div>
      ) : null}
    </figure>
  )
}

export default ConfigExample
