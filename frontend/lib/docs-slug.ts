/**
 * Heading ids for the documentation pages.
 *
 * The MDX pipeline (`@mdx-js/rollup`) does not generate heading ids, so the
 * in-page index on the configuration guide had links that pointed at nothing.
 * `rehypeDocsHeadingIds` runs in the MDX rehype phase and stamps every heading
 * with the same slug the docs index links use.
 *
 * The slug rule is deliberately small and documented so the index and the
 * rendered headings can be verified against each other
 * (`scripts/verify-docs-anchors.mjs`):
 *
 * 1. trim and lowercase the heading text,
 * 2. drop every character that is not a letter, number, whitespace, `_` or `-`
 *    (`1. Environment variables first` -> `1 environment variables first`),
 * 3. collapse runs of whitespace into a single `-`,
 * 4. collapse repeated `-` and trim leading/trailing `-`.
 *
 * This keeps the `#1-environment-variables-first` style anchors used by the
 * configuration guide. Duplicate headings get `-1`, `-2`, ... appended, like
 * github-slugger.
 */

export type HastNode = {
  type: string
  tagName?: string
  value?: string
  properties?: Record<string, unknown>
  children?: HastNode[]
}

export const slugifyHeading = (text: string): string =>
  text
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, "")
    .replace(/\s+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-+|-+$/g, "")

/** Concatenate the text nodes of a hast subtree (inline code included). */
export const hastText = (node: HastNode): string => {
  if (node.type === "text") {
    return node.value ?? ""
  }
  if (!node.children) {
    return ""
  }
  return node.children.map(hastText).join("")
}

const isHeading = (node: HastNode): boolean =>
  node.type === "element" && !!node.tagName && /^h[1-6]$/.test(node.tagName)

/**
 * `rehypePlugins: [rehypeDocsHeadingIds]` in the MDX config. Idempotent: an
 * existing explicit id (for example one written by hand) is kept.
 */
export const rehypeDocsHeadingIds = () => {
  return (tree: HastNode) => {
    const seen = new Map<string, number>()

    const visit = (node: HastNode) => {
      if (isHeading(node)) {
        const existing = node.properties?.id
        if (typeof existing !== "string" || existing.trim() === "") {
          const base =
            slugifyHeading(hastText(node)) || `section-${seen.size + 1}`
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
