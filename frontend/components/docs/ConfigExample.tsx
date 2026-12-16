"use client"

import { useCallback, useMemo, useState } from "react"
import { Button } from "@open-chat-go/ui"
import { Check, Copy } from "lucide-react"
import { cn } from "@open-chat-go/ui"
import { configExamples, configSnippets } from "./configExamples"
import { highlightDocsCode } from "./prism"
import { toYaml } from "./configRender"

type Language = "yaml" | "json"

const highlight = (code: string, language: Language): string =>
  highlightDocsCode(code, language)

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
  const example = configExamples[id] ?? configSnippets[id]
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
    <figure className={cn("config-example", !configExamples[id] && "config-example--snippet", className)} data-example={id}>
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
