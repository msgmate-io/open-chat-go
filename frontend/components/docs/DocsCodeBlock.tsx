"use client"

import React, { useCallback, useMemo, useState } from "react"
import { Button } from "@open-chat-go/ui"
import { Check, Copy } from "lucide-react"
import { highlightDocsCode, normalizeDocsLanguage } from "./prism"

type CodeChildProps = {
  className?: string
  children?: React.ReactNode
}

function extractCode(children: React.ReactNode): { language: string; code: string } {
  const child = React.Children.toArray(children)[0]
  if (React.isValidElement<CodeChildProps>(child)) {
    const className = child.props.className ?? ""
    const language = /language-([\w-]+)/.exec(className)?.[1] ?? ""
    const raw = child.props.children
    const code = Array.isArray(raw) ? raw.join("") : String(raw ?? "")
    return { language, code }
  }
  return { language: "", code: typeof children === "string" ? children : "" }
}

type DocsCodeBlockProps = {
  children: React.ReactNode
  className?: string
}

/**
 * The one renderer for fenced documentation code blocks.
 *
 * It replaces the old plain `<pre>` (whose left-hand accent was the only visual
 * difference between a code block and the page) with a bordered card, a
 * language header, a copy control and Prism highlighting for every language the
 * docs use.
 */
export function DocsCodeBlock({ children, className }: DocsCodeBlockProps) {
  const { language, code } = extractCode(children)
  const normalized = normalizeDocsLanguage(language)
  const rendered = useMemo(() => highlightDocsCode(code, language), [code, language])
  const [copied, setCopied] = useState(false)

  const copy = useCallback(async () => {
    try {
      await navigator.clipboard.writeText(code)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      // Clipboard access can be denied; the block stays selectable.
    }
  }, [code])

  return (
    <figure className={["docs-codeblock", className].filter(Boolean).join(" ")}>
      <figcaption className="docs-codeblock__header">
        <span className="docs-codeblock__language">{normalized.label}</span>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={copy}
          aria-label={`Copy the ${normalized.label} code block`}
          className="docs-codeblock__copy"
        >
          {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
          <span>{copied ? "Copied" : "Copy"}</span>
        </Button>
      </figcaption>
      <pre className="docs-codeblock__pre">
        <code
          className={`docs-codeblock__code language-${normalized.grammar}`}
          // highlightDocsCode escapes text grammars and Prism escapes its output.
          dangerouslySetInnerHTML={{ __html: rendered }}
        />
      </pre>
    </figure>
  )
}

export default DocsCodeBlock
