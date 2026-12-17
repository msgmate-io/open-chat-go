// Unit tests for the native Google login endpoint selection.
//
// `.mts` for the same reason as `accountManagementGate.node.mts`: the frontend
// tsconfig only includes `**/*.ts`/`**/*.tsx`, so this DOM-less suite runs via
// node's type stripping instead of the Vike build:
//
//   node --test frontend/lib/googleLoginURI.node.mts
import test from "node:test"
import assert from "node:assert/strict"

import {
  GOOGLE_CALLBACK_PATH,
  isLoopbackHostname,
  isLoopbackOrigin,
  resolveGoogleLoginURI,
} from "./googleLoginURI.ts"

const UPSTREAM_URI =
  "https://ci.msgmate.io/api/v1/integrations/account_management/google/signup/callback"

test("isLoopbackHostname accepts loopback addresses only", () => {
  for (const host of ["localhost", "LOCALHOST", "127.0.0.1", "127.1.2.3", "::1", "[::1]"]) {
    assert.equal(isLoopbackHostname(host), true, host)
  }
  for (const host of ["msgmate.io", "ci.msgmate.io", "128.0.0.1", "localhost.evil.com", ""]) {
    assert.equal(isLoopbackHostname(host), false, host)
  }
})

test("isLoopbackOrigin requires an http(s) loopback origin", () => {
  assert.equal(isLoopbackOrigin("http://127.0.0.1:1984"), true)
  assert.equal(isLoopbackOrigin("http://localhost:1984"), true)
  assert.equal(isLoopbackOrigin("https://msgmate.io"), false)
  assert.equal(isLoopbackOrigin("file://127.0.0.1"), false)
  assert.equal(isLoopbackOrigin("not-an-origin"), false)
  assert.equal(isLoopbackOrigin(undefined), false)
})

test("web keeps the server-advertised login URI", () => {
  assert.equal(resolveGoogleLoginURI(UPSTREAM_URI, "https://ci.msgmate.io"), UPSTREAM_URI)
  assert.equal(resolveGoogleLoginURI(UPSTREAM_URI, "https://msgmate.io"), UPSTREAM_URI)
})

test("native app posts the credential to its own loopback origin", () => {
  assert.equal(
    resolveGoogleLoginURI(UPSTREAM_URI, "http://127.0.0.1:1984"),
    "http://127.0.0.1:1984" + GOOGLE_CALLBACK_PATH,
  )
  assert.equal(
    resolveGoogleLoginURI(UPSTREAM_URI, "http://localhost:1984"),
    "http://localhost:1984" + GOOGLE_CALLBACK_PATH,
  )
})

test("native app keeps a non-default callback path advertised by the server", () => {
  const custom = "https://ci.msgmate.io/api/v1/integrations/account_management/google/other"
  assert.equal(
    resolveGoogleLoginURI(custom, "http://127.0.0.1:1984"),
    "http://127.0.0.1:1984/api/v1/integrations/account_management/google/other",
  )
})

test("relative and empty advertisements are handled", () => {
  assert.equal(
    resolveGoogleLoginURI("/api/v1/integrations/account_management/google/signup/callback", "http://127.0.0.1:1984"),
    "http://127.0.0.1:1984" + GOOGLE_CALLBACK_PATH,
  )
  assert.equal(resolveGoogleLoginURI("", "http://127.0.0.1:1984"), undefined)
  assert.equal(resolveGoogleLoginURI(undefined, "http://127.0.0.1:1984"), undefined)
})
