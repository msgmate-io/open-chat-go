"use client"

import { useMemo } from "react"
import { List } from "lucide-react"
import { cn } from "@open-chat-go/ui"

export type DocsIndexItem = {
  /** Anchor href, e.g. `#the-document-schema`. */
  href: string
  /** Visible label, usually the section heading text. */
  label: string
}

type DocsIndexProps = {
  items: DocsIndexItem[]
  /** Optional index title. */
  title?: string
  className?: string
}

/**
 * The in-page index rendered *after* the guide's TL;DR and first example.
 *
 * Heading ids are stamped by `rehypeDocsHeadingIds` (see lib/docs-slug.ts) in
 * the MDX build, using the same slug rule the hrefs here are written with.
 * `scripts/verify-docs-anchors.mjs` asserts every href matches a rendered id.
 */
export function DocsIndex({ items, title = "On this page", className }: DocsIndexProps) {
  const visibleItems = useMemo(
    () => (Array.isArray(items) ? items.filter((item) => item && item.href && item.label) : []),
    [items],
  )

  if (visibleItems.length === 0) {
    return null
  }

  return (
    <nav className={cn("docs-index", className)} aria-label={title}>
      <div className="docs-index__header">
        <List className="docs-index__icon size-4" aria-hidden="true" />
        <span className="docs-index__title">{title}</span>
      </div>
      <ol className="docs-index__list">
        {visibleItems.map((item) => (
          <li key={item.href} className="docs-index__item">
            <a className="docs-index__link" href={item.href}>
              {item.label}
            </a>
          </li>
        ))}
      </ol>
    </nav>
  )
}

export default DocsIndex
