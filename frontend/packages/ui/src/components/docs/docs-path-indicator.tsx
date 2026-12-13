import * as React from "react"
import { Check, Copy, ExternalLink } from "lucide-react"
import { cn } from "../../lib/utils"
import { useCopyFeedback } from "../../hooks/use-copy-feedback"

export type DocsPathIndicatorProps = {
  /** Page title, e.g. "Tool interface". */
  title: string
  /** Sidebar section, e.g. "Core concepts". */
  section?: string
  /** MDX source URL on git.msgmate.io. */
  sourceUrl?: string
  className?: string
}

/**
 * `Docs / <section> / <title>` location indicator for the docs top bar, with a
 * copy-link action and a link to the page's MDX source. Narrow screens collapse
 * the breadcrumb to the current page title.
 */
export function DocsPathIndicator({ title, section, sourceUrl, className }: DocsPathIndicatorProps) {
  const { copied, copy } = useCopyFeedback()

  const onCopy = () => {
    if (typeof window === "undefined") return
    void copy(window.location.href)
  }

  return (
    <nav className={cn("docs-path", className)} aria-label="Documentation location">
      <span className="docs-path__crumb docs-path__crumb--root">Docs</span>
      {section && section.toLowerCase() !== title.toLowerCase() ? (
        <>
          <span className="docs-path__separator docs-path__optional" aria-hidden="true">
            /
          </span>
          <span className="docs-path__crumb docs-path__optional">{section}</span>
        </>
      ) : null}
      <span className="docs-path__separator" aria-hidden="true">
        /
      </span>
      <span className="docs-path__crumb docs-path__crumb--current" title={title}>
        {title}
      </span>
      <button
        type="button"
        className="docs-path__action"
        onClick={onCopy}
        aria-label={`Copy link to ${title}`}
      >
        {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
        <span className="docs-copy-feedback docs-copy-feedback--inline" role="status" aria-live="polite" data-visible={copied}>
          {copied ? "Copied" : ""}
        </span>
      </button>
      {sourceUrl ? (
        <a
          href={sourceUrl}
          target="_blank"
          rel="noreferrer"
          className="docs-path__action"
          aria-label={`View MDX source for ${title} on git.msgmate.io`}
          title="View MDX source"
        >
          <ExternalLink aria-hidden="true" />
        </a>
      ) : null}
    </nav>
  )
}
