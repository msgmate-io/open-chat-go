// Unit tests for the overview ordering rule (ci#1253).
//
// `.mts` on purpose, like `accountManagementGate.node.mts`: the frontend
// `tsconfig.json` only includes `**/*.ts`/`**/*.tsx`, so this DOM-less
// `node --test` suite stays out of the build typecheck and runs directly on
// node >= 22 via type stripping:
//
//   node --test frontend/lib/entityOrdering.node.mts
//
// The ordering itself lives in `entityOrdering.ts` (no React import) so it is
// testable without a jsdom / Testing-Library harness, which this package does
// not have.
import test from "node:test"
import assert from "node:assert/strict"

import {
  compareOverviewEntries,
  entityIntegrationTier,
  entitySourceRank,
  sortOverviewEntries,
  type OverviewOrderFields,
} from "./entityOrdering.ts"

function entry(overrides: Partial<OverviewOrderFields> & { name: string }): OverviewOrderFields {
  return {
    isAutomated: true,
    sourceOwned: false,
    sourcePublic: false,
    sourceContact: false,
    ...overrides,
  }
}

const names = (entries: OverviewOrderFields[]): string[] => entries.map((e) => e.name)

test("source rank keeps owned, then contacts, then public", () => {
  assert.equal(entitySourceRank(entry({ name: "a", sourceOwned: true })), 0)
  assert.equal(entitySourceRank(entry({ name: "a", sourceContact: true })), 1)
  assert.equal(entitySourceRank(entry({ name: "a", sourcePublic: true })), 2)
  assert.equal(entitySourceRank(entry({ name: "a" })), 3)
})

test("integration tier only accepts a real integration name", () => {
  assert.equal(entityIntegrationTier(entry({ name: "a", integrationName: "coding" })), 0)
  assert.equal(entityIntegrationTier(entry({ name: "a", integrationName: "   " })), 1)
  assert.equal(entityIntegrationTier(entry({ name: "a" })), 1)
})

test("configured integration bots lead over alphabetically earlier ad-hoc contacts", () => {
  const sorted = sortOverviewEntries([
    // An ad-hoc contact bot that sorts before every configured bot.
    entry({ name: "Aaron Helper", sourceContact: true }),
    entry({ name: "Zed Sandbox", sourceOwned: true, integrationName: "sandbox" }),
    entry({ name: "Coder", sourceOwned: true, integrationName: "coding" }),
  ])

  assert.deepEqual(names(sorted), ["Coder", "Zed Sandbox", "Aaron Helper"])
})

test("the integration tier ranks above automated-vs-person and name inside a bucket", () => {
  const sorted = sortOverviewEntries([
    entry({ name: "Ada", sourceOwned: true }),
    entry({ name: "Zoe Fleet", sourceOwned: true, integrationName: "coding" }),
    entry({ name: "Bob Person", sourceOwned: true, isAutomated: false }),
  ])

  assert.deepEqual(names(sorted), ["Zoe Fleet", "Ada", "Bob Person"])
})

test("the configured fleet leads even over alphabetically earlier owned bots", () => {
  const sorted = sortOverviewEntries([
    entry({ name: "Ad-hoc Bot", sourceOwned: true }),
    entry({ name: "Zulu Fleet Bot", sourceOwned: true, integrationName: "coding" }),
  ])

  assert.deepEqual(names(sorted), ["Zulu Fleet Bot", "Ad-hoc Bot"])
})

test("integration bots lead regardless of the source bucket they landed in", () => {
  const sorted = sortOverviewEntries([
    entry({ name: "My Own Bot", sourceOwned: true }),
    entry({ name: "Contact Bot", sourceContact: true }),
    entry({ name: "Public Fleet Bot", sourcePublic: true, integrationName: "coding" }),
  ])

  assert.deepEqual(names(sorted), ["Public Fleet Bot", "My Own Bot", "Contact Bot"])
})

test("blank integration_name does not jump the queue", () => {
  const sorted = sortOverviewEntries([
    entry({ name: "Zeta", sourceOwned: true, integrationName: "  " }),
    entry({ name: "Alpha", sourceOwned: true }),
  ])

  assert.deepEqual(names(sorted), ["Alpha", "Zeta"])
})

test("ties fall back to a stable alphabetical order and input is not mutated", () => {
  const input = [
    entry({ name: "zeta", integrationName: "coding" }),
    entry({ name: "alpha", integrationName: "coding" }),
  ]
  const snapshot = names(input)

  const sorted = sortOverviewEntries(input)

  assert.deepEqual(names(sorted), ["alpha", "zeta"])
  assert.deepEqual(names(input), snapshot)
  assert.notEqual(sorted, input)
  assert.equal(compareOverviewEntries(input[0], input[1]), compareOverviewEntries(input[1], input[0]) * -1)
})

test("the sort is total and deterministic for a mixed fleet", () => {
  const sorted = sortOverviewEntries([
    entry({ name: "Public Bot", sourcePublic: true }),
    entry({ name: "Contact Bot", sourceContact: true }),
    entry({ name: "Mine", sourceOwned: true }),
    entry({ name: "Fleet Bot", sourceOwned: true, integrationName: "coding" }),
    entry({ name: "Person", sourceOwned: true, isAutomated: false }),
  ])

  assert.deepEqual(names(sorted), ["Fleet Bot", "Mine", "Person", "Contact Bot", "Public Bot"])
})
