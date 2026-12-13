/**
 * Heading slugs for markdown rendered outside the MDX docs pipeline.
 *
 * Keep the rule in sync with `frontend/lib/docs-slug.ts`; both must produce the
 * same anchor for the same heading text.
 */
export type HeadingHastNode = {
  type: string
  tagName?: string
  value?: string
  properties?: Record<string, unknown>
  children?: HeadingHastNode[]
}

export const slugifyHeading = (text: string): string =>
  text
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, "")
    .replace(/\s+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-+|-+$/g, "")

const hastText = (node: HeadingHastNode): string => {
  if (node.type === "text") return node.value ?? ""
  return (node.children ?? []).map(hastText).join("")
}

const isHeading = (node: HeadingHastNode): boolean =>
  node.type === "element" && !!node.tagName && /^h[1-6]$/.test(node.tagName)

/**
 * Rehype plugin: stamp every heading with a unique id derived from its text.
 * Explicit ids are preserved and duplicate headings get `-1`, `-2`, ...
 */
export const rehypeHeadingIds = () => {
  return (tree: HeadingHastNode) => {
    const seen = new Map<string, number>()

    const visit = (node: HeadingHastNode) => {
      if (isHeading(node)) {
        const existing = node.properties?.id
        if (typeof existing !== "string" || existing.trim() === "") {
          const base = slugifyHeading(hastText(node)) || `section-${seen.size + 1}`
          const count = seen.get(base) ?? 0
          seen.set(base, count + 1)
          node.properties = {
            ...(node.properties ?? {}),
            id: count === 0 ? base : `${base}-${count}`,
          }
        }
      }
      node.children?.forEach(visit)
    }

    visit(tree)
  }
}
