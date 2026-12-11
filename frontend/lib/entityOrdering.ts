/**
 * ci#1253 — default ordering of the bots / contacts overview.
 *
 * The overview merges three sources (your own bots, your contacts and public
 * bots) into one list. It used to sort by *source rank* and then purely
 * alphabetically, so an ad-hoc contact bot whose name sorts early ("Alice's
 * helper") interleaved with — and pushed down — the configured development
 * fleet that the integration bot bootstrap provisions ("Coder", "Sandbox", ...).
 *
 * The order is therefore, in this priority:
 *
 *   0. integration bots — rows whose `integration_name` was resolved by the
 *                         backend from an integration's bot bootstrap config
 *                         come first, so the provisioned fleet leads the page;
 *   1. source rank      — then owned, contacts, public, and the rest;
 *   2. automated        — bots before people inside the same bucket;
 *   3. name             — alphabetical, deterministic fallback.
 *
 * Pure and dependency free on purpose: it is unit tested without a DOM
 * (`entityOrdering.node.mts`), because the overview component itself needs the
 * whole Vike/React/SWR stack.
 */

/** The subset of an overview row that decides its position in the list. */
export type OverviewOrderFields = {
  name: string
  isAutomated: boolean
  /** Compiled integration whose bot bootstrap declared this row, if any. */
  integrationName?: string
  sourceOwned: boolean
  sourcePublic: boolean
  sourceContact: boolean
}

/**
 * Integration tier: `0` for a bot provisioned by a configured integration, `1`
 * for everything else. A blank/whitespace `integration_name` counts as absent so
 * a half-populated payload cannot claim the fleet position.
 */
export function entityIntegrationTier(entry: OverviewOrderFields): number {
  return typeof entry.integrationName === "string" && entry.integrationName.trim().length > 0 ? 0 : 1
}

/**
 * Source rank: owned bots first, then contacts, then public bots, then the
 * remainder. Exported so the merge in the component and the ordering rule cannot
 * drift apart.
 */
export function entitySourceRank(entry: OverviewOrderFields): number {
  if (entry.sourceOwned) {
    return 0
  }
  if (entry.sourceContact) {
    return 1
  }
  if (entry.sourcePublic) {
    return 2
  }
  return 3
}

/** Comparator implementing the ordering documented at the top of this file. */
export function compareOverviewEntries(a: OverviewOrderFields, b: OverviewOrderFields): number {
  const integrationDiff = entityIntegrationTier(a) - entityIntegrationTier(b)
  if (integrationDiff !== 0) {
    return integrationDiff
  }

  const rankDiff = entitySourceRank(a) - entitySourceRank(b)
  if (rankDiff !== 0) {
    return rankDiff
  }

  if (a.isAutomated !== b.isAutomated) {
    return a.isAutomated ? -1 : 1
  }

  return a.name.localeCompare(b.name)
}

/** Non-mutating sort of overview rows into render order. */
export function sortOverviewEntries<T extends OverviewOrderFields>(entries: readonly T[]): T[] {
  return [...entries].sort(compareOverviewEntries)
}
