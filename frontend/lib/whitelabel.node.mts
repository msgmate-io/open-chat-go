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
  formatWhitelabelVersionLine,
  isWhitelabelTextReplacementRoute,
  replaceWhitelabelText,
  resolveWhitelabelLogoURL,
  resolveWhitelabelOverrides,
  whitelabelBrandName,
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

test("brand and logo helpers fall back to the stock value", () => {
  assert.equal(whitelabelBrandName(NO_WHITELABEL_OVERRIDES, "Open-Chat"), "Open-Chat")
  assert.equal(whitelabelBrandName({ enabled: true, brandName: "Acme" }, "Open-Chat"), "Acme")
  assert.equal(whitelabelBrandName({ enabled: true }, "Open-Chat"), "Open-Chat")
  assert.equal(
    whitelabelLogoURL({ enabled: true, logo: { url: "/public/whitelabel/logo?v=1" } }),
    "/public/whitelabel/logo?v=1",
  )
  assert.equal(whitelabelLogoURL(NO_WHITELABEL_OVERRIDES), undefined)
  assert.equal(whitelabelLogoURL({ enabled: true }), undefined)
})
