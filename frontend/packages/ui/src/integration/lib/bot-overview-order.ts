// Ordering rules for the bots / entities overview (ci#1253).
//
// The overview merges three sources into a single list: the user's own bots,
// bots that arrived through a contact share and public bots. Historically the
// list was ranked by that provenance (`sourceOwned` -> `sourceContact` ->
// `sourcePublic`) and then sorted purely alphabetically, so ad-hoc contacts
// interleaved with the fleet that a configured integration bootstrapped for the
// user.
//
// This module is the single, React-free home of the ordering so the Vike pages
// and the unit tests share exactly the same comparator. The order is:
//
//   1. provenance bucket: owned -> contact -> public -> everything else
//   2. bots provided by a configured integration before ad-hoc ones (a bot
//      created by a compiled integration's bootstrap config carries
//      `integration_name`)
//   3. automated before people
//   4. name, locale-aware
//
// Keep it dependency-free: no React, no fetch, no DOM.

/** The provenance flags the overview derives for every merged entry. */
export type OverviewEntryProvenance = {
  /** The bot is owned by the signed-in user. */
  sourceOwned?: boolean;
  /** The bot is in the signed-in user's contacts. */
  sourcePublic?: boolean;
  /** The bot was returned by the public bots listing. */
  sourceContact?: boolean;
};

/** Minimal shape the comparator needs; the overview entry is a superset. */
export type OverviewOrderableEntry = OverviewEntryProvenance & {
  name: string;
  /** Bots the user can chat with, versus plain people from the contacts list. */
  isAutomated?: boolean;
  /**
   * Backend integration name of a bot that was bootstrapped by a compiled
   * integration, e.g. `kubernetes`. Undefined for ad-hoc bots.
   */
  integrationName?: string;
};

/**
 * Provenance bucket: own bots first, then contact shares, then public bots and
 * finally everything that is only reachable through the raw listing.
 */
export function overviewEntrySourceRank(entry: OverviewEntryProvenance): number {
  if (entry.sourceOwned) {
    return 0;
  }
  if (entry.sourceContact) {
    return 1;
  }
  if (entry.sourcePublic) {
    return 2;
  }
  return 3;
}

/**
 * Whether the entry was provided by a configured (compiled) integration rather
 * than created ad-hoc by a user.
 */
export function isIntegrationProvidedEntry(entry: Pick<OverviewOrderableEntry, "integrationName">): boolean {
  return Boolean(entry.integrationName && entry.integrationName.trim().length > 0);
}

/**
 * Comparator for the overview list. Stable and total: it always returns a
 * definite order between two given entries.
 */
export function compareOverviewEntries(a: OverviewOrderableEntry, b: OverviewOrderableEntry): number {
  const sourceRankDiff = overviewEntrySourceRank(a) - overviewEntrySourceRank(b);
  if (sourceRankDiff !== 0) {
    return sourceRankDiff;
  }

  const integrationDiff =
    (isIntegrationProvidedEntry(a) ? 0 : 1) - (isIntegrationProvidedEntry(b) ? 0 : 1);
  if (integrationDiff !== 0) {
    return integrationDiff;
  }

  if (Boolean(a.isAutomated) !== Boolean(b.isAutomated)) {
    return a.isAutomated ? -1 : 1;
  }

  return a.name.localeCompare(b.name);
}

/**
 * Returns a new array ordered by {@link compareOverviewEntries}. The overview
 * sorts a merged list, so the input is never mutated.
 */
export function sortOverviewEntries<T extends OverviewOrderableEntry>(entries: readonly T[]): T[] {
  return [...entries].sort(compareOverviewEntries);
}
