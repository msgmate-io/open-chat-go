"use client"

import { useEffect, useMemo } from "react"
import useSWR from "swr"

import {
  EMPTY_INTEGRATION_FRONTEND_CHROME,
  isIntegrationTextReplacementRoute,
  listIntegrationFrontendExtensions,
  mergeIntegrationFrontendChrome,
  replaceIntegrationText,
  type IntegrationFrontendChrome,
  type IntegrationTextReplacement,
} from "../lib/frontend-extensions"

async function fetchExtensionConfig(path: string): Promise<unknown> {
  try {
    const response = await fetch(path, { headers: { Accept: "application/json" } })
    if (!response.ok) return null
    return await response.json().catch(() => null)
  } catch {
    return null
  }
}

async function fetchExtensionConfigs(paths: string[]): Promise<unknown[]> {
  return Promise.all(paths.map((path) => fetchExtensionConfig(path)))
}

/**
 * Fetch every registered integration frontend extension's public API and merge
 * its parsed generic chrome overrides. A missing/disabled integration (404 or
 * enabled:false) simply resolves to no overrides.
 */
export function useIntegrationFrontendConfig(): IntegrationFrontendChrome {
  const extensions = listIntegrationFrontendExtensions()
  const paths = extensions.map((extension) => extension.publicConfigPath)
  const key = paths.length > 0 ? ["integration-frontend-config", ...paths] : null
  const { data } = useSWR<unknown[]>(
    key,
    () => fetchExtensionConfigs(paths),
    { revalidateOnFocus: false, shouldRetryOnError: false },
  )
  return useMemo(() => {
    if (!Array.isArray(data)) return EMPTY_INTEGRATION_FRONTEND_CHROME
    const parsed = extensions.map((extension, index) => {
      try {
        return extension.parseConfig(data[index])
      } catch {
        return null
      }
    })
    return mergeIntegrationFrontendChrome(parsed)
  }, [data])
}

const SKIP_TEXT_TAGS = new Set([
  "SCRIPT",
  "STYLE",
  "NOSCRIPT",
  "TEXTAREA",
  "INPUT",
  "SELECT",
  "OPTION",
  "CODE",
  "PRE",
  "KBD",
  "SAMP",
])

function applyReplacementsToNode(
  node: Text,
  replacements: readonly IntegrationTextReplacement[],
  applied: WeakMap<Text, string>,
): void {
  const parent = node.parentElement
  if (!parent) return
  if (SKIP_TEXT_TAGS.has(parent.tagName)) return
  if (parent.isContentEditable) return
  if (parent.closest("[data-integration-frontend-skip]")) return

  const current = node.nodeValue ?? ""
  if (applied.get(node) === current) return
  const next = replaceIntegrationText(current, replacements)
  if (next === current) return
  applied.set(node, next)
  node.nodeValue = next
}

/**
 * Apply a registered extension's exact-text replacements to rendered text
 * nodes while the current route is allowed by that extension.
 */
export function useIntegrationFrontendTextReplacements(
  chrome: IntegrationFrontendChrome,
  pathname?: string | null,
): void {
  const replacements = chrome.textReplacements
  const route = pathname ?? (typeof window === "undefined" ? null : window.location.pathname)
  const allowed = isIntegrationTextReplacementRoute(route, chrome.textReplacementRoutes)

  useEffect(() => {
    if (typeof window === "undefined" || !replacements || replacements.length === 0 || !allowed) {
      return
    }

    const applied = new WeakMap<Text, string>()
    let frame = 0

    const walk = (root: Node) => {
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
      let node = walker.nextNode()
      while (node) {
        applyReplacementsToNode(node as Text, replacements, applied)
        node = walker.nextNode()
      }
    }

    const run = () => {
      frame = 0
      walk(document.body)
    }

    const schedule = () => {
      if (frame) return
      frame = window.requestAnimationFrame(run)
    }

    run()
    const observer = new MutationObserver(schedule)
    observer.observe(document.body, { childList: true, subtree: true, characterData: true })

    return () => {
      observer.disconnect()
      if (frame) window.cancelAnimationFrame(frame)
    }
  }, [allowed, replacements])
}
