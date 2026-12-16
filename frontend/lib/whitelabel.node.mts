// Unit tests for the whitelabel override consumer (private whitelabel
// integration). This file is `.mts` for the same reason
// `accountManagementGate.node.mts` is: the frontend tsconfig only includes
// `**/*.ts`/`**/*.tsx`, so a DOM-less `node --test` suite does not join the
// build typecheck.
//
//   node --test frontend/lib/whitelabel.node.mts
import test from "node:test"
import assert from "node:assert/strict"

import {
  NO_WHITELABEL_OVERRIDES,
  WHITELABEL_ATTRIBUTION_HREF,
  WHITELABEL_ATTRIBUTION_LABEL,
  formatWhitelabelVersionLine,
  isWhitelabelTextReplacementRoute,
  replaceWhitelabelText,
  resolveWhitelabelLinkURL,
  resolveWhitelabelLogoURL,
  resolveWhitelabelOverrides,
  shouldShowWhitelabelAttribution,
  whitelabelBrandName,
  whitelabelHomeLinkHidden,
  whitelabelHomeLinkLabel,
  whitelabelHomeLinkURL,
  whitelabelLogoURL,
} from "./whitelabel.ts"

test("a missing payload (integration absent) is a no-op", () => {
  assert.deepEqual(resolveWhitelabelOverrides(undefined), NO_WHITELABEL_OVERRIDES)
  assert.deepEqual(resolveWhitelabelOverrides(null), NO_WHITELABEL_OVERRIDES)
  assert.deepEqual(resolveWhitelabelOverrides({ error: "not found" }), NO_WHITELABEL_OVERRIDES)
  assert.equal(resolveWhitelabelOverrides(undefined).enabled, false)
})

test("a disabled integration ignores configured values", () => {
  const resolved = resolveWhitelabelOverrides({
    enabled: false,
    brand_name: "Acme",
    logo: { url: "https://example.com/logo.png" },
    text_replacements: [{ find: "Open-Chat", replace: "Acme" }],
  })
  assert.deepEqual(resolved, NO_WHITELABEL_OVERRIDES)
})

test("an enabled payload exposes only the configured slots", () => {
  const resolved = resolveWhitelabelOverrides({
    enabled: true,
    revision: 12,
    brand_name: "Acme AI",
    version_line: "by Acme · beta-{version}",
    logo: { url: "https://cdn.example.com/acme.png", alt: "Acme" },
    typewriter: [{ model: "acme-small", prompt: "Q", completion: "A" }],
    text_replacements: [{ find: "Open-Chat", replace: "Acme" }],
  })
  assert.equal(resolved.enabled, true)
  assert.equal(resolved.brandName, "Acme AI")
  assert.equal(resolved.versionLine, "by Acme · beta-{version}")
  assert.deepEqual(resolved.logo, { url: "https://cdn.example.com/acme.png", alt: "Acme" })
  assert.deepEqual(resolved.typewriter, [{ model: "acme-small", prompt: "Q", completion: "A" }])
  assert.deepEqual(resolved.textReplacements, [{ find: "Open-Chat", replace: "Acme" }])
})

test("an enabled payload with no usable slot is still a no-op", () => {
  assert.deepEqual(resolveWhitelabelOverrides({ enabled: true }), NO_WHITELABEL_OVERRIDES)
  assert.deepEqual(
    resolveWhitelabelOverrides({ enabled: true, brand_name: "   ", logo: { url: "javascript:alert(1)" } }),
    NO_WHITELABEL_OVERRIDES,
  )
})

test("unsafe logo URLs are rejected", () => {
  assert.equal(resolveWhitelabelLogoURL("https://example.com/a.png"), "https://example.com/a.png")
  assert.equal(resolveWhitelabelLogoURL("http://example.com/a.png"), "http://example.com/a.png")
  assert.equal(resolveWhitelabelLogoURL("/assets/a.png"), "/assets/a.png")
  assert.equal(resolveWhitelabelLogoURL("javascript:alert(1)"), undefined)
  assert.equal(resolveWhitelabelLogoURL("data:image/png;base64,AAAA"), undefined)
  assert.equal(resolveWhitelabelLogoURL("//evil.example.com/a.png"), undefined)
  assert.equal(resolveWhitelabelLogoURL("logo.png"), undefined)
  assert.equal(resolveWhitelabelLogoURL("https://example.com/a.png);background:url(//evil"), undefined)
  assert.equal(resolveWhitelabelLogoURL('https://example.com/a"b.png'), undefined)
  assert.equal(resolveWhitelabelLogoURL("https://example.com/a`b.png"), undefined)
  assert.equal(resolveWhitelabelLogoURL(42), undefined)
})

test("malformed typewriter and replacement entries are dropped", () => {
  const resolved = resolveWhitelabelOverrides({
    enabled: true,
    typewriter: [
      { model: "m", prompt: "p" },
      { model: "m", prompt: "p", completion: "c" },
      "not a slide",
    ],
    text_replacements: [
      { find: "", replace: "x" },
      { find: "same", replace: "same" },
      { find: "Open-Chat", replace: "Acme" },
      { find: "Open-Chat", replace: "Acme duplicate" },
    ],
  })
  assert.deepEqual(resolved.typewriter, [{ model: "m", prompt: "p", completion: "c" }])
  assert.deepEqual(resolved.textReplacements, [{ find: "Open-Chat", replace: "Acme" }])
})

test("version placeholders resolve and never render empty", () => {
  assert.equal(formatWhitelabelVersionLine("by Acme · beta-{version}", "1.2.3"), "by Acme · beta-1.2.3")
  assert.equal(formatWhitelabelVersionLine("by Acme", "1.2.3"), "by Acme")
  assert.equal(formatWhitelabelVersionLine("beta-{version}", undefined), "beta-…")
  assert.equal(formatWhitelabelVersionLine("beta-{version}-{version}", "9"), "beta-9-9")
})

test("text replacements only match whole nodes and keep surrounding whitespace", () => {
  const replacements = [{ find: "Open-Chat", replace: "Acme" }]
  assert.equal(replaceWhitelabelText("Open-Chat", replacements), "Acme")
  assert.equal(replaceWhitelabelText(" Open-Chat ", replacements), " Acme ")
  assert.equal(replaceWhitelabelText("Open-Chat is great", replacements), "Open-Chat is great")
  assert.equal(replaceWhitelabelText("Acme", replacements), "Acme")
  assert.equal(replaceWhitelabelText("Open-Chat", undefined), "Open-Chat")
  assert.equal(replaceWhitelabelText("", replacements), "")
})

test("the replacement layer only runs on public marketing routes", () => {
  assert.equal(isWhitelabelTextReplacementRoute("/"), true)
  assert.equal(isWhitelabelTextReplacementRoute("/overview"), true)
  assert.equal(isWhitelabelTextReplacementRoute("/overview/"), true)
  assert.equal(isWhitelabelTextReplacementRoute("/faq_page?x=1"), true)
  assert.equal(isWhitelabelTextReplacementRoute("/landing"), false)
  assert.equal(isWhitelabelTextReplacementRoute("/landing/modern/overview"), false)
  assert.equal(isWhitelabelTextReplacementRoute("/chat"), false)
  assert.equal(isWhitelabelTextReplacementRoute("/chat/abc"), false)
  assert.equal(isWhitelabelTextReplacementRoute("/integrations/whitelabel/settings"), false)
  assert.equal(isWhitelabelTextReplacementRoute("/profile"), false)
  assert.equal(isWhitelabelTextReplacementRoute(undefined), false)
})

test("the attribution footer only appears while a logo override is effective", () => {
  assert.equal(shouldShowWhitelabelAttribution(NO_WHITELABEL_OVERRIDES), false)
  assert.equal(shouldShowWhitelabelAttribution({ enabled: true }), false)
  assert.equal(shouldShowWhitelabelAttribution({ enabled: true, brandName: "Acme" }), false)
  assert.equal(
    shouldShowWhitelabelAttribution({ enabled: true, versionLine: "by Acme" }),
    false,
  )
  assert.equal(
    shouldShowWhitelabelAttribution({
      enabled: true,
      logo: { url: "/public/whitelabel/logo?v=1781560000" },
    }),
    true,
  )
  assert.equal(
    shouldShowWhitelabelAttribution({
      enabled: false,
      logo: { url: "/public/whitelabel/logo?v=1781560000" },
    }),
    false,
  )
})

test("a resolved payload with a logo override shows the attribution ahead of the stock value", () => {
  const resolved = resolveWhitelabelOverrides({
    enabled: true,
    logo: { url: "https://cdn.example.com/acme.png", alt: "Acme" },
  })
  assert.equal(shouldShowWhitelabelAttribution(resolved), true)

  // The stock logo URL is accepted, but it is still no override.
  assert.equal(
    shouldShowWhitelabelAttribution(resolveWhitelabelOverrides({ enabled: true, brand_name: "Acme" })),
    false,
  )
})

test("the attribution points at msgmate.io and keeps the stock copy", () => {
  assert.equal(WHITELABEL_ATTRIBUTION_HREF, "https://msgmate.io")
  assert.equal(WHITELABEL_ATTRIBUTION_LABEL, "Powered by open-source Open Chat")
  // An admin replacement must never rewrite the attribution itself; the
  // component carries `data-whitelabel-skip`, and the replacement function only
  // applies to whole text nodes it is given, never to this constant.
  assert.equal(
    replaceWhitelabelText(WHITELABEL_ATTRIBUTION_LABEL, [
      { find: "Open Chat", replace: "Acme" },
    ]),
    WHITELABEL_ATTRIBUTION_LABEL,
  )
})

test("the corner quick link can be hidden, repointed or relabelled", () => {
  const hidden = resolveWhitelabelOverrides({ enabled: true, home_link: { hidden: true } })
  assert.deepEqual(hidden.homeLink, { hidden: true })
  assert.equal(whitelabelHomeLinkHidden(hidden), true)
  assert.equal(whitelabelHomeLinkURL(hidden), undefined)
  assert.equal(whitelabelHomeLinkLabel(hidden), undefined)

  const repointed = resolveWhitelabelOverrides({
    enabled: true,
    home_link: { url: "https://home.little-world.com", label: "Little World" },
  })
  assert.deepEqual(repointed.homeLink, {
    url: "https://home.little-world.com",
    label: "Little World",
  })
  assert.equal(whitelabelHomeLinkHidden(repointed), false)
  assert.equal(whitelabelHomeLinkURL(repointed), "https://home.little-world.com")
  assert.equal(whitelabelHomeLinkLabel(repointed), "Little World")

  // A same-origin path is a valid destination too; a label-only override keeps
  // the stock /overview target.
  const labelOnly = resolveWhitelabelOverrides({ enabled: true, home_link: { label: "Home" } })
  assert.deepEqual(labelOnly.homeLink, { label: "Home" })
  assert.equal(whitelabelHomeLinkURL(labelOnly), undefined)
  assert.equal(whitelabelHomeLinkLabel(labelOnly), "Home")
  assert.equal(
    whitelabelHomeLinkURL(resolveWhitelabelOverrides({ enabled: true, home_link: { url: "/home" } })),
    "/home",
  )
})

test("unsafe or empty quick-link values degrade to the stock button", () => {
  assert.equal(resolveWhitelabelLinkURL("https://home.little-world.com"), "https://home.little-world.com")
  assert.equal(resolveWhitelabelLinkURL("/overview"), "/overview")
  assert.equal(resolveWhitelabelLinkURL("javascript:alert(1)"), undefined)
  assert.equal(resolveWhitelabelLinkURL("data:text/html,<script>alert(1)</script>"), undefined)
  assert.equal(resolveWhitelabelLinkURL("//evil.example.com"), undefined)
  assert.equal(resolveWhitelabelLinkURL("home.little-world.com"), undefined)
  assert.equal(resolveWhitelabelLinkURL('https://example.com/a"b'), undefined)
  assert.equal(resolveWhitelabelLinkURL(42), undefined)

  assert.deepEqual(
    resolveWhitelabelOverrides({ enabled: true, home_link: { url: "javascript:alert(1)" } }),
    NO_WHITELABEL_OVERRIDES,
  )
  assert.deepEqual(
    resolveWhitelabelOverrides({ enabled: true, home_link: { hidden: false } }),
    NO_WHITELABEL_OVERRIDES,
  )
  // At least one usable slot keeps the payload alive when the quick link is the
  // only override.
  const onlyQuickLink = resolveWhitelabelOverrides({
    enabled: true,
    home_link: { url: "https://home.little-world.com" },
  })
  assert.equal(onlyQuickLink.enabled, true)
  assert.equal(whitelabelHomeLinkURL(onlyQuickLink), "https://home.little-world.com")
})

test("quick-link helpers are inert while the integration is disabled", () => {
  const disabled = resolveWhitelabelOverrides({
    enabled: false,
    home_link: { url: "https://home.little-world.com", label: "Home" },
  })
  assert.equal(disabled.homeLink, undefined)
  assert.equal(whitelabelHomeLinkHidden(disabled), false)
  assert.equal(whitelabelHomeLinkURL(disabled), undefined)
  assert.equal(whitelabelHomeLinkLabel(disabled), undefined)
})

test("brand and logo helpers fall back to the stock value", () => {  assert.equal(whitelabelBrandName(NO_WHITELABEL_OVERRIDES, "Open-Chat"), "Open-Chat")
  assert.equal(whitelabelBrandName({ enabled: true, brandName: "Acme" }, "Open-Chat"), "Acme")
  assert.equal(whitelabelBrandName({ enabled: true }, "Open-Chat"), "Open-Chat")
  assert.equal(
    whitelabelLogoURL({ enabled: true, logo: { url: "/public/whitelabel/logo?v=1" } }),
    "/public/whitelabel/logo?v=1",
  )
  assert.equal(whitelabelLogoURL(NO_WHITELABEL_OVERRIDES), undefined)
  assert.equal(whitelabelLogoURL({ enabled: true }), undefined)
})
