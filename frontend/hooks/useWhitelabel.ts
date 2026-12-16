"use client"

// React bindings for the private whitelabel integration's public payload.
//
// `useWhitelabel` is a no-op unless the integration is compiled in AND enabled:
// a 404 (integration absent) or a payload with `enabled:false` resolves to
// NO_WHITELABEL_OVERRIDES, which callers treat as "render the stock value".
//
// `useWhitelabelTextReplacements` is the only DOM-touching part: it applies the
// admin's exact-text replacements to rendered text nodes, and only on the
// public marketing routes in WHITELABEL_TEXT_REPLACEMENT_ROUTES. It is inert
// without a non-empty replacement list, so a disabled or absent integration
// performs no DOM work at all.

import { useEffect, useMemo } from "react"
import useSWR from "swr"

import { fetcher } from "@/lib/utils"
import {
  NO_WHITELABEL_OVERRIDES,
  WHITELABEL_PUBLIC_PATH,
  isWhitelabelTextReplacementRoute,
  replaceWhitelabelText,
  resolveWhitelabelOverrides,
  type WhitelabelOverrides,
  type WhitelabelTextReplacement,
} from "@/lib/whitelabel"

export function useWhitelabel(): WhitelabelOverrides {
  const { data, error } = useSWR(WHITELABEL_PUBLIC_PATH, fetcher, {
    revalidateOnFocus: false,
    shouldRetryOnError: false,
  })
  return useMemo(() => {
    if (error) return NO_WHITELABEL_OVERRIDES
    return resolveWhitelabelOverrides(data)
  }, [data, error])
}

// Tags whose contents are code, form state or non-visible text and must never
// be rewritten by a marketing override.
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
  replacements: readonly WhitelabelTextReplacement[],
  applied: WeakMap<Text, string>,
): void {
  const parent = node.parentElement
  if (!parent) return
  if (SKIP_TEXT_TAGS.has(parent.tagName)) return
  if (parent.isContentEditable) return
  if (parent.closest("[data-whitelabel-skip]")) return

  const current = node.nodeValue ?? ""
  // Skip nodes we already rewrote for this exact content. React can restore a
  // node during a re-render; the applied-value check then lets us re-apply.
  if (applied.get(node) === current) return
  const next = replaceWhitelabelText(current, replacements)
  if (next === current) return
  applied.set(node, next)
  node.nodeValue = next
}

/**
 * Applies exact-text replacements to the rendered document while the current
 * route is a public marketing route. Observes the DOM so client-side navigation
 * and hydration re-renders are covered. Disabled entirely without a
 * replacement list.
 */
export function useWhitelabelTextReplacements(
  overrides: WhitelabelOverrides,
  pathname?: string | null,
): void {
  const replacements = overrides.enabled ? overrides.textReplacements : undefined
  const route = pathname ?? (typeof window === "undefined" ? null : window.location.pathname)
  const allowed = isWhitelabelTextReplacementRoute(route)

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
