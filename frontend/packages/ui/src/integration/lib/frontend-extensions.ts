// Generic frontend-extension seam for compiled-in integrations.
//
// An integration that contributes branding or chrome to the shared frontend
// registers an extension from its own `integration.frontend.json` `extension`
// module (imported through the generated `frontend/integrations/extensions.gen`
// aggregator). The core never knows which integration supplied an extension:
// it only fetches the extension's registered public API, calls its parser, and
// applies the resulting generic chrome overrides.

export type IntegrationTypewriterSlide = {
  model: string
  prompt: string
  completion: string
}

export type IntegrationTextReplacement = {
  find: string
  replace: string
}

export type IntegrationHomeLinkOverride = {
  hidden?: boolean
  url?: string
  label?: string
}

export type IntegrationFrontendAttributionConfig = {
  href: string
  label: string
  iconUrl?: string
}

export type IntegrationFrontendChrome = {
  /** Version-line template; `{version}` is substituted by the core frontend. */
  versionLine?: string
  logoUrl?: string
  logoAlt?: string
  typewriter?: IntegrationTypewriterSlide[]
  homeLink?: IntegrationHomeLinkOverride
  textReplacements?: IntegrationTextReplacement[]
  /** Routes where exact-text replacements may run (same leading-slash shape). */
  textReplacementRoutes?: readonly string[]
  /** Small corner attribution shown while the extension requests it. */
  attribution?: IntegrationFrontendAttributionConfig | null
}

export const EMPTY_INTEGRATION_FRONTEND_CHROME: IntegrationFrontendChrome = Object.freeze({})

export type IntegrationFrontendExtension = {
  /** Stable id for diagnostics/tests; does not need to be a core-known name. */
  id: string
  /** Public API path registered by the integration (e.g. `/public/...`). */
  publicConfigPath: string
  /** Defensive parser for this extension's public config response. */
  parseConfig: (raw: unknown) => IntegrationFrontendChrome
}

const extensions = new Map<string, IntegrationFrontendExtension>()

export function registerIntegrationFrontendExtension(extension: IntegrationFrontendExtension): void {
  const id = (extension?.id || "").trim()
  const path = (extension?.publicConfigPath || "").trim()
  if (!id || !path || typeof extension.parseConfig !== "function") {
    return
  }
  extensions.set(id, { ...extension, id, publicConfigPath: path })
}

export function listIntegrationFrontendExtensions(): IntegrationFrontendExtension[] {
  return [...extensions.values()]
}

/** Test-only helper to clear the process-wide registry. */
export function resetIntegrationFrontendExtensionsForTests(): void {
  extensions.clear()
}

/** Merge parsed extension results in registration order; later extensions win. */
export function mergeIntegrationFrontendChrome(
  parsed: readonly (IntegrationFrontendChrome | null | undefined)[],
): IntegrationFrontendChrome {
  let merged: IntegrationFrontendChrome | null = null
  for (const part of parsed) {
    if (!part) continue
    merged = { ...(merged ?? {}), ...part }
  }
  return merged ?? EMPTY_INTEGRATION_FRONTEND_CHROME
}

/** Substitutes `{version}` in a configured version line. */
export function formatIntegrationVersionLine(template: string, version?: string): string {
  return template.replace(/\{version\}/g, version?.trim() || "…")
}

/** True when the extension allows exact-text replacements on `pathname`. */
export function isIntegrationTextReplacementRoute(
  pathname: string | null | undefined,
  routes?: readonly string[],
): boolean {
  if (!pathname || !routes || routes.length === 0) return false
  const normalized = pathname.split("?")[0].split("#")[0]
  if (normalized === "/") return true
  const withoutTrailingSlash = normalized.endsWith("/") ? normalized.slice(0, -1) : normalized
  return routes.includes(withoutTrailingSlash)
}

/** Applies one whole-node exact-text replacement. */
export function replaceIntegrationText(
  value: string,
  replacements?: readonly IntegrationTextReplacement[] | null,
): string {
  if (!replacements || replacements.length === 0 || value === "") return value
  for (const replacement of replacements) {
    if (replacement.find === "" || replacement.find === replacement.replace) continue
    if (value === replacement.find) return replacement.replace
    const trimmed = value.trim()
    if (trimmed === replacement.find) {
      const start = value.indexOf(trimmed)
      if (start < 0) continue
      return value.slice(0, start) + replacement.replace + value.slice(start + trimmed.length)
    }
  }
  return value
}
