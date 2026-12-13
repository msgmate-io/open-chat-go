import * as React from "react"
import { Hash } from "lucide-react"
import { cn } from "../../lib/utils"
import { useCopyFeedback } from "../../hooks/use-copy-feedback"

export type DocsHeadingAnchorProps = {
  /** Heading slug stamped by the rehype plugin. */
  id: string
  /** Heading text, used for the accessible label. */
  label?: string
  /**
   * Docs page path (e.g. `open-chat-config`). When present, the copied URL
   * carries `?doc=<path>` so reloading a copied heading link restores the same
   * document before scrolling to the hash.
   */
  docsPath?: string
  className?: string
}

/** Extract plain text from React children for the heading's aria-label. */
export function reactNodeText(node: React.ReactNode): string {
  if (node === null || node === undefined || typeof node === "boolean") return ""
  if (typeof node === "string" || typeof node === "number") return String(node)
  if (Array.isArray(node)) return node.map(reactNodeText).join("")
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    return reactNodeText(node.props.children)
  }
  return ""
}

/**
 * Absolute URL for a heading anchor. Keeps the current path and query (minus
 * the hash) and appends the heading slug, so the copied link scrolls to the
 * section when opened.
 */
export function docsHeadingUrl(id: string, docsPath?: string): string {
  if (typeof window === "undefined") return `#${id}`
  const url = new URL(window.location.href)
  url.hash = ""
  if (docsPath) url.searchParams.set("doc", docsPath)
  return `${url.origin}${url.pathname}${url.search}#${id}`
}

/**
 * The light-grey `#` that floats to the left of a docs heading. It is a real
 * anchor (`href="#slug"`) so the page scrolls normally, and clicking it also
 * copies the absolute URL and briefly announces "Copied".
 */
export function DocsHeadingAnchor({ id, label, docsPath, className }: DocsHeadingAnchorProps) {
  const { copied, copy } = useCopyFeedback()

  return (
    <a
      href={`#${id}`}
      className={cn("docs-heading-anchor", className)}
      aria-label={`Copy link to ${label?.trim() || id}`}
      title="Copy link to this section"
      data-copied={copied ? "true" : undefined}
      onClick={() => {
        // Do not preventDefault: the anchor still performs the normal scroll.
        void copy(docsHeadingUrl(id, docsPath))
      }}
    >
      <Hash aria-hidden="true" />
      <span className="docs-copy-feedback" role="status" aria-live="polite" data-visible={copied}>
        {copied ? "Copied" : ""}
      </span>
    </a>
  )
}
