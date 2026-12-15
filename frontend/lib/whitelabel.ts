// Whitelabel overrides (private whitelabel integration).
//
// The private `whitelabel` integration serves an anonymous JSON payload at
// `/public/whitelabel` while it is compiled in *and* enabled. This module is
// the pure half of the consumer side: it validates that payload defensively and
// exposes it as a small, fully-optional structure. A build without the
// integration gets a 404, a disabled integration answers `enabled:false`, and
// in both cases the result is NO_WHITELABEL_OVERRIDES - the frontend then
// renders exactly the stock copy, logo and animation.
//
// Keep this file free of React/DOM imports: it is unit-tested with
// `node --test` (see `whitelabel.node.mts`).

export const WHITELABEL_PUBLIC_PATH = "/public/whitelabel"

/** Longest accepted brand name (mirrors the integration's cap). */
export const WHITELABEL_MAX_BRAND_NAME = 80
/** Longest accepted version line (mirrors the integration's cap). */
export const WHITELABEL_MAX_VERSION_LINE = 200
/** Most typewriter slides accepted (mirrors the integration's cap). */
export const WHITELABEL_MAX_SLIDES = 12
/** Most exact-text replacements accepted (mirrors the integration's cap). */
export const WHITELABEL_MAX_REPLACEMENTS = 100
/** Longest accepted replacement match (mirrors the integration's cap). */
export const WHITELABEL_MAX_FIND = 200
/** Longest accepted replacement text (mirrors the integration's cap). */
export const WHITELABEL_MAX_REPLACE = 400
/** Longest accepted corner quick-link label (mirrors the integration's cap). */
export const WHITELABEL_MAX_HOME_LINK_LABEL = 80

export type WhitelabelTypewriterSlide = {
  model: string
  prompt: string
  completion: string
}

export type WhitelabelTextReplacement = {
  find: string
  replace: string
}

export type WhitelabelLogo = {
  url: string
  alt?: string
}

/**
 * The landing page corner quick link ("What can <brand> do?"). `hidden` wins
 * over the other fields: while it is true the button is not rendered at all.
 * `url` and `label` are each optional and fall back to the stock `/overview`
 * target and "What can <brand> do?" copy.
 */
export type WhitelabelHomeLink = {
  hidden?: boolean
  url?: string
  label?: string
}

export type WhitelabelOverrides = {
  enabled: boolean
  brandName?: string
  versionLine?: string
  logo?: WhitelabelLogo
  homeLink?: WhitelabelHomeLink
  typewriter?: WhitelabelTypewriterSlide[]
  textReplacements?: WhitelabelTextReplacement[]
}

/** The no-op value: nothing is overridden. */
export const NO_WHITELABEL_OVERRIDES: WhitelabelOverrides = Object.freeze({ enabled: false })

function nonEmptyString(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined
  const trimmed = value.trim()
  return trimmed === "" ? undefined : trimmed
}

/**
 * Accepts only an absolute http(s) URL or a same-origin absolute path. This
 * mirrors the server-side validation; the frontend never turns an arbitrary
 * string into an image URL.
 */
export function resolveWhitelabelLogoURL(value: unknown): string | undefined {
  const url = nonEmptyString(value)
  if (!url) return undefined
  // The URL is rendered inside a CSS url(...) by the logo component. Reject
  // anything that could terminate that context (quotes, parentheses, backticks,
  // angle brackets, backslashes, whitespace) even though the server already
  // validates it.
  if (/[\s\\"'()`<>]/.test(url)) return undefined
  if (url.startsWith("//")) return undefined
  if (url.startsWith("/")) return url
  return /^https?:\/\//i.test(url) ? url : undefined
}

/**
 * Accepts only an absolute http(s) URL or a same-origin absolute path for the
 * corner quick link. A `javascript:`/`data:`/protocol-relative target is never
 * turned into a navigation destination. The server applies the same rule.
 */
export function resolveWhitelabelLinkURL(value: unknown): string | undefined {
  const url = nonEmptyString(value)
  if (!url) return undefined
  if (/[\s\\"'<>]/.test(url)) return undefined
  if (url.startsWith("//")) return undefined
  if (url.startsWith("/")) return url
  return /^https?:\/\//i.test(url) ? url : undefined
}

function parseTypewriter(raw: unknown): WhitelabelTypewriterSlide[] | undefined {
  if (!Array.isArray(raw)) return undefined
  const slides: WhitelabelTypewriterSlide[] = []
  for (const entry of raw) {
    if (slides.length >= WHITELABEL_MAX_SLIDES) break
    if (!entry || typeof entry !== "object") continue
    const record = entry as Record<string, unknown>
    const prompt = nonEmptyString(record.prompt)
    const completion = nonEmptyString(record.completion)
    if (!prompt || !completion) continue
    slides.push({
      model: nonEmptyString(record.model) ?? "",
      prompt,
      completion,
    })
  }
  return slides.length > 0 ? slides : undefined
}

function parseTextReplacements(raw: unknown): WhitelabelTextReplacement[] | undefined {  if (!Array.isArray(raw)) return undefined
  const replacements: WhitelabelTextReplacement[] = []
  const seen = new Set<string>()
  for (const entry of raw) {
    if (replacements.length >= WHITELABEL_MAX_REPLACEMENTS) break
    if (!entry || typeof entry !== "object") continue
    const record = entry as Record<string, unknown>
    const find = typeof record.find === "string" ? record.find : ""
    const replace = typeof record.replace === "string" ? record.replace : ""
    if (find.trim() === "" || find === replace) continue
    if (find.length > WHITELABEL_MAX_FIND || replace.length > WHITELABEL_MAX_REPLACE) continue
    if (seen.has(find)) continue
    seen.add(find)
    replacements.push({ find, replace })
  }
  return replacements.length > 0 ? replacements : undefined
}

function parseHomeLink(raw: unknown): WhitelabelHomeLink | undefined {
  if (!raw || typeof raw !== "object") return undefined
  const record = raw as Record<string, unknown>
  if (record.hidden === true) return { hidden: true }

  const homeLink: WhitelabelHomeLink = {}
  const url = resolveWhitelabelLinkURL(record.url)
  if (url) homeLink.url = url
  const label = nonEmptyString(record.label)
  if (label && label.length <= WHITELABEL_MAX_HOME_LINK_LABEL) {
    homeLink.label = label
  }
  if (!homeLink.url && !homeLink.label) return undefined
  return homeLink
}

/**
 * Validates a raw `/public/whitelabel` payload. Anything malformed (a 404 body,
 * an error envelope, a future shape) degrades to "no overrides" instead of
 * throwing, so the stock frontend can never be broken by this module.
 */
export function resolveWhitelabelOverrides(raw: unknown): WhitelabelOverrides {
  if (!raw || typeof raw !== "object") return NO_WHITELABEL_OVERRIDES
  const record = raw as Record<string, unknown>
  if (record.enabled !== true) return NO_WHITELABEL_OVERRIDES

  const resolved: WhitelabelOverrides = { enabled: true }

  const brandName = nonEmptyString(record.brand_name)
  if (brandName && brandName.length <= WHITELABEL_MAX_BRAND_NAME) {
    resolved.brandName = brandName
  }

  const versionLine = nonEmptyString(record.version_line)
  if (versionLine && versionLine.length <= WHITELABEL_MAX_VERSION_LINE) {
    resolved.versionLine = versionLine
  }

  const logoRecord =
    record.logo && typeof record.logo === "object" ? (record.logo as Record<string, unknown>) : undefined
  const logoURL = resolveWhitelabelLogoURL(logoRecord?.url)
  if (logoURL) {
    resolved.logo = { url: logoURL, alt: nonEmptyString(logoRecord?.alt) }
  }

  const typewriter = parseTypewriter(record.typewriter)
  if (typewriter) resolved.typewriter = typewriter

  const replacements = parseTextReplacements(record.text_replacements)
  if (replacements) resolved.textReplacements = replacements

  const homeLink = parseHomeLink(record.home_link)
  if (homeLink) resolved.homeLink = homeLink

  // `enabled` without a single usable slot is still a no-op.
  if (
    !resolved.brandName &&
    !resolved.versionLine &&
    !resolved.logo &&
    !resolved.homeLink &&
    !resolved.typewriter &&
    !resolved.textReplacements
  ) {
    return NO_WHITELABEL_OVERRIDES
  }

  return resolved
}

/**
 * Substitutes `{version}` in a configured version line. A missing version keeps
 * the line readable instead of rendering an empty gap.
 */
export function formatWhitelabelVersionLine(template: string, version?: string): string {
  return template.replace(/\{version\}/g, version?.trim() || "…")
}

/**
 * The public marketing routes the exact-text replacement layer may touch.
 * Everything else (the authenticated app, chat, admin, forms) is deliberately
 * excluded: overriding rendered text must never rewrite a user's conversation.
 */
export const WHITELABEL_TEXT_REPLACEMENT_ROUTES = [
  "/",
  "/overview",
  "/any_use_case",
  "/enterprise",
  "/company_ai_integration",
  "/framework",
  "/evaluations_and_benchmarks",
  "/faq_page",
  "/compare",
  "/team",
] as const

/** True when the replacement layer may run on `pathname`. */
export function isWhitelabelTextReplacementRoute(pathname: string | null | undefined): boolean {
  if (!pathname) return false
  const normalized = pathname.split("?")[0].split("#")[0]
  if (normalized === "/") return true
  const withoutTrailingSlash = normalized.endsWith("/") ? normalized.slice(0, -1) : normalized
  return (WHITELABEL_TEXT_REPLACEMENT_ROUTES as readonly string[]).includes(withoutTrailingSlash)
}

/**
 * Applies the exact-text replacement list to one rendered string. The match is
 * whole-node by contract: the trimmed node text has to equal `find` exactly,
 * and any surrounding whitespace is preserved so inline layout does not shift.
 * Partial substrings are never rewritten.
 */
export function replaceWhitelabelText(
  value: string,
  replacements?: readonly WhitelabelTextReplacement[] | null,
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

/**
 * React props for the home page logo. `undefined` keeps the component default.
 */
export function whitelabelLogoURL(overrides: WhitelabelOverrides): string | undefined {
  return overrides.enabled ? overrides.logo?.url : undefined
}

/**
 * Brand name used in the home page chrome. Falls back to the stock label.
 */
export function whitelabelBrandName(overrides: WhitelabelOverrides, fallback: string): string {
  return overrides.enabled ? overrides.brandName ?? fallback : fallback
}

/** True only while the integration explicitly hides the corner quick link. */
export function whitelabelHomeLinkHidden(overrides: WhitelabelOverrides): boolean {
  return overrides.enabled === true && overrides.homeLink?.hidden === true
}

/**
 * Configured corner quick-link destination, or `undefined` for the stock
 * `/overview` target.
 */
export function whitelabelHomeLinkURL(overrides: WhitelabelOverrides): string | undefined {
  return overrides.enabled ? overrides.homeLink?.url : undefined
}

/**
 * Configured corner quick-link label, or `undefined` for the stock
 * "What can <brand> do?" copy.
 */
export function whitelabelHomeLinkLabel(overrides: WhitelabelOverrides): string | undefined {
  return overrides.enabled ? overrides.homeLink?.label : undefined
}

/** Destination of the "powered by" attribution that accompanies a logo override. */
export const WHITELABEL_ATTRIBUTION_HREF = "https://msgmate.io"

/** Copy of the "powered by" attribution shown while a logo override is effective. */
export const WHITELABEL_ATTRIBUTION_LABEL = "Powered by open-source Open Chat"

/**
 * By the integration's contract the `logo` slot is present only while its own
 * opt-in flag is on and it carries a usable value, so this predicate is exactly
 * "the logo override is active". The attribution footer is deliberately tied to
 * the logo slot and not merely to `enabled`: an admin who only changed the brand
 * name or typewriter copy must not sprout a footer on the stock frontend.
 */
export function shouldShowWhitelabelAttribution(overrides: WhitelabelOverrides): boolean {
  return overrides.enabled === true && Boolean(overrides.logo?.url)
}
