#!/usr/bin/env node
/**
 * Verifies the configuration docs:
 *
 * 1. every in-page anchor (`#foo`) used by the guide - including every entry of
 *    the `toc` index - has a matching heading id in the MDX **compiled output**,
 *    using the same rehype plugin the Vite build runs;
 * 2. no config example embeds a JSON document inside a YAML string (no
 *    `bootstrap_servers: "[{\"name\": ...}]"`);
 * 3. every example named by the examples-page selector exists, and every
 *    example id is a complete document (only allowed top-level keys).
 *
 * Run from `frontend/`: `npm run verify:docs` (or `node scripts/verify-docs-anchors.mjs`).
 */
import { readFileSync, readdirSync } from "node:fs"
import { fileURLToPath } from "node:url"
import { dirname, resolve } from "node:path"
import { compile, evaluate } from "@mdx-js/mdx"
import React from "react"
import * as runtime from "react/jsx-runtime"
import { renderToStaticMarkup } from "react-dom/server"
import remarkGfm from "remark-gfm"
import { rehypeDocsHeadingIds, slugifyHeading } from "../lib/docs-slug.ts"

const here = dirname(fileURLToPath(import.meta.url))
const frontendRoot = resolve(here, "..")
const contentDir = resolve(frontendRoot, "../clients/integrations/docs_integration/frontend/pages/docs/content")

const failures = []
const notes = []

const stripFrontmatter = (source) => {
  if (!source.startsWith("---")) return source
  const end = source.indexOf("\n---", 3)
  return end === -1 ? source : source.slice(end + "\n---".length).trimStart()
}

const readDoc = (name) => readFileSync(resolve(contentDir, name), "utf8")

const compileDoc = async (source) => {
  const compiled = await compile(stripFrontmatter(source), {
    remarkPlugins: [remarkGfm],
    rehypePlugins: [rehypeDocsHeadingIds],
  })
  return String(compiled)
}

const headingIds = (compiled) => {
  const ids = []
  const re = /jsx\(_components\.h([1-6]),\s*\{([\s\S]*?)\}\)/g
  let match
  while ((match = re.exec(compiled))) {
    const idMatch = /(?:^|,)\s*id:\s*"([^"]+)"/.exec(match[2])
    if (idMatch) ids.push(idMatch[1])
  }
  return ids
}

/** Pass-through MDX components so the page can be rendered to HTML in Node. */
const passthrough = (tag) => (props) => React.createElement(tag, props)
const renderComponents = {
  h1: passthrough("h1"),
  h2: passthrough("h2"),
  h3: passthrough("h3"),
  h4: passthrough("h4"),
  p: passthrough("p"),
  a: passthrough("a"),
  code: passthrough("code"),
  pre: passthrough("pre"),
  ul: passthrough("ul"),
  ol: passthrough("ol"),
  li: passthrough("li"),
  table: passthrough("table"),
  blockquote: passthrough("blockquote"),
  hr: passthrough("hr"),
  ConfigExample: () => null,
  ConfigExampleSelector: () => null,
  DocsIndex: ({ items }) =>
    React.createElement(
      "nav",
      null,
      (items ?? []).map((item) =>
        React.createElement("a", { key: item.href, href: item.href }, item.label),
      ),
    ),
}

/**
 * Render the MDX exactly the way the docs page does (`<ActiveDoc components>`)
 * and return the HTML. This is the rendered-output check: ids and links are
 * read from the same HTML string the browser would receive.
 */
const renderDocHtml = async (source) => {
  const { default: Content } = await evaluate(stripFrontmatter(source), {
    ...runtime,
    remarkPlugins: [remarkGfm],
    rehypePlugins: [rehypeDocsHeadingIds],
  })
  return renderToStaticMarkup(React.createElement(Content, { components: renderComponents }))
}

const indexHrefs = (source) => {
  const block = /export const toc = \[([\s\S]*?)\n\];/.exec(source)
  if (!block) return []
  return [...block[1].matchAll(/href:\s*"([^"]+)"/g)].map((m) => m[1])
}

const inlineAnchors = (source) => {
  const body = stripFrontmatter(source)
  return [...body.matchAll(/\]\(#([^)\s]+)\)/g)]
    .map((m) => m[1])
    .filter((target) => !target.includes("?"))
}

const checkGuideAnchors = async () => {
  const source = readDoc("open-chat-config.mdx")
  const compiled = await compileDoc(source)
  const ids = headingIds(compiled)
  const idSet = new Set(ids)

  const hrefs = indexHrefs(source).map((href) => href.replace(/^#/, ""))
  const anchors = [...new Set([...hrefs, ...inlineAnchors(source)])]

  for (const anchor of anchors) {
    if (!idSet.has(anchor)) {
      failures.push(`guide anchor "#${anchor}" has no matching heading id (ids: ${ids.join(", ")})`)
    }
  }

  // Every guide h2 must be listed in the index, otherwise the section list
  // silently goes stale.
  const h2Ids = [...compiled.matchAll(/jsx\(_components\.h2,\s*\{([\s\S]*?)\}\)/g)]
    .map((m) => /(?:^|,)\s*id:\s*"([^"]+)"/.exec(m[1])?.[1])
    .filter(Boolean)
  for (const id of h2Ids) {
    if (!hrefs.includes(id)) {
      failures.push(`guide heading "#${id}" is missing from the toc index`)
    }
  }

  notes.push(
    `guide: ${anchors.length} anchors checked against ${ids.length} compiled heading ids (${h2Ids.length} h2 sections)`,
  )
  notes.push(`guide heading ids: ${ids.join(", ")}`)

  // Rendered-output check: render the page the way +Page.tsx does and compare
  // every in-page href in the produced HTML against the ids in that HTML.
  const html = await renderDocHtml(source)
  const htmlIds = new Set([...html.matchAll(/<h[1-6][^>]*\bid="([^"]+)"/g)].map((m) => m[1]))
  const htmlAnchors = [...new Set([...html.matchAll(/href="#([^"]+)"/g)].map((m) => m[1]))].filter(
    (target) => !target.includes("?") && !target.startsWith("/"),
  )
  for (const anchor of htmlAnchors) {
    if (!htmlIds.has(anchor)) {
      failures.push(`rendered guide has href="#${anchor}" but no element with that id`)
    }
  }
  notes.push(
    `rendered guide: ${htmlAnchors.length} in-page hrefs checked against ${htmlIds.size} rendered heading ids (${htmlAnchors.join(", ")})`,
  )

  if (slugifyHeading("1. Environment variables first") !== "1-environment-variables-first") {
    failures.push("slugifyHeading no longer produces the documented 1-environment-variables-first anchor")
  }
}

const checkExamplesPage = async () => {
  const source = readDoc("open-chat-config-examples.mdx")
  const compiled = await compileDoc(source)
  const ids = headingIds(compiled)
  notes.push(`examples page: compiled heading ids: ${ids.join(", ") || "(none)"}`)
  if (!/jsx\(ConfigExampleSelector/.test(compiled)) {
    failures.push("examples page does not render <ConfigExampleSelector />")
  }
}

const checkNoStringifiedJson = async () => {
  const { configExampleList, configSnippets } = await import("../../clients/integrations/docs_integration/frontend/components/docs/configExamples.ts")

  const isJsonDocument = (value) => {
    const trimmed = value.trim()
    if (!trimmed.startsWith("[") && !trimmed.startsWith("{")) return false
    try {
      const parsed = JSON.parse(trimmed)
      return parsed !== null && typeof parsed === "object"
    } catch {
      return false
    }
  }

  const walk = (value, path) => {
    if (typeof value === "string") {
      if (isJsonDocument(value)) {
        failures.push(`stringified JSON in example at ${path}: ${JSON.stringify(value.slice(0, 80))}`)
      }
      return
    }
    if (Array.isArray(value)) {
      value.forEach((item, index) => walk(item, `${path}[${index}]`))
      return
    }
    if (value && typeof value === "object") {
      for (const [key, item] of Object.entries(value)) walk(item, `${path}.${key}`)
    }
  }

  const allowedTopLevel = new Set(["env", "integrations", "bootstrap", "anchors", "providers"])
  for (const example of configExampleList) {
    walk(example.value, example.id)
    for (const key of Object.keys(example.value)) {
      if (!allowedTopLevel.has(key)) {
        failures.push(`example ${example.id} uses unknown top-level key ${key}`)
      }
    }
    if (!example.value.bootstrap?.users?.length) {
      failures.push(`example ${example.id} is not a complete document (no bootstrap.users)`)
    }
  }

  const mdx = readDoc("open-chat-config.mdx")
  const yamlBlocks = [...mdx.matchAll(/```ya?ml\n([\s\S]*?)```/g)].map((match) => match[1])
  for (const block of yamlBlocks) {
    for (const line of block.split("\n")) {
      const value = line.split(/:\s*/).slice(1).join(":").trim()
      if (value.startsWith("'[") || value.startsWith('"[') || value.startsWith("'{")) {
        failures.push(`guide YAML block still quotes a JSON document: ${line.trim()}`)
      }
    }
  }

  for (const snippet of Object.values(configSnippets)) {
    walk(snippet.value, snippet.id)
  }

  notes.push(`examples checked: ${configExampleList.map((example) => example.id).join(", ")}`)
}

/**
 * Every `ConfigExample` id must resolve to a complete example or a registered
 * snippet, and every fenced block must name a language so the docs renderer can
 * highlight it instead of silently falling back to plain text.
 */
const checkConfigWidgetsAndCodeFences = async () => {
  const { configExamples, configSnippets } = await import("../../clients/integrations/docs_integration/frontend/components/docs/configExamples.ts")
  const known = new Set([...Object.keys(configExamples), ...Object.keys(configSnippets)])
  const files = readdirSync(contentDir).filter((name) => name.endsWith(".mdx"))

  for (const file of files) {
    const source = readDoc(file)
    for (const match of source.matchAll(/<ConfigExample\s+id="([^"]+)"/g)) {
      if (!known.has(match[1])) {
        failures.push(`${file} renders unknown ConfigExample id ${match[1]}`)
      }
    }

    const lines = source.split("\n")
    let inFence = false
    for (let index = 0; index < lines.length; index += 1) {
      const line = lines[index]
      if (!line.startsWith("```")) continue
      if (!inFence) {
        inFence = true
        if (!line.slice(3).trim()) {
          failures.push(`${file}:${index + 1} opening code fence has no language`)
        }
      } else {
        inFence = false
      }
    }
    if (inFence) {
      failures.push(`${file} has an unclosed code fence`)
    }
  }

  notes.push(`config widgets checked: ${known.size} registered example/snippet ids`)
}

await checkGuideAnchors()
await checkExamplesPage()
await checkNoStringifiedJson()
await checkConfigWidgetsAndCodeFences()

for (const note of notes) console.log(`note: ${note}`)
if (failures.length > 0) {
  for (const failure of failures) console.error(`FAIL: ${failure}`)
  process.exit(1)
}
console.log("OK: docs anchors, toc coverage and YAML/JSON hygiene verified")
