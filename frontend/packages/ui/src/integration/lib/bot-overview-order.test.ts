import { describe, expect, it } from "vitest";
import {
  compareOverviewEntries,
  isIntegrationProvidedEntry,
  overviewEntrySourceRank,
  sortOverviewEntries,
  type OverviewOrderableEntry,
} from "./bot-overview-order";

function entry(overrides: Partial<OverviewOrderableEntry> & { name: string }): OverviewOrderableEntry {
  return {
    isAutomated: true,
    sourceOwned: false,
    sourcePublic: false,
    sourceContact: false,
    ...overrides,
  };
}

describe("overviewEntrySourceRank", () => {
  it("ranks owned before contact before public before unlisted", () => {
    expect(overviewEntrySourceRank({ sourceOwned: true })).toBe(0);
    expect(overviewEntrySourceRank({ sourceContact: true })).toBe(1);
    expect(overviewEntrySourceRank({ sourcePublic: true })).toBe(2);
    expect(overviewEntrySourceRank({})).toBe(3);
  });

  it("prefers the strongest provenance flag when several are set", () => {
    expect(overviewEntrySourceRank({ sourceOwned: true, sourceContact: true, sourcePublic: true })).toBe(0);
    expect(overviewEntrySourceRank({ sourceContact: true, sourcePublic: true })).toBe(1);
  });
});

describe("isIntegrationProvidedEntry", () => {
  it("treats a bot with a non-empty integration name as integration provided", () => {
    expect(isIntegrationProvidedEntry({ integrationName: "kubernetes" })).toBe(true);
  });

  it("treats missing and blank integration names as ad-hoc", () => {
    expect(isIntegrationProvidedEntry({})).toBe(false);
    expect(isIntegrationProvidedEntry({ integrationName: "" })).toBe(false);
    expect(isIntegrationProvidedEntry({ integrationName: "   " })).toBe(false);
  });
});

describe("compareOverviewEntries", () => {
  it("leads integration bots ahead of an alphabetically earlier ad-hoc contact", () => {
    const adHoc = entry({ name: "Aaa Ad Hoc Bot", sourceContact: true });
    const integration = entry({ name: "Zzz Kubernetes Bot", sourceContact: true, integrationName: "kubernetes" });

    expect(sortOverviewEntries([adHoc, integration]).map((row) => row.name)).toEqual([
      "Zzz Kubernetes Bot",
      "Aaa Ad Hoc Bot",
    ]);
  });

  it("keeps the provenance bucket ahead of the integration preference", () => {
    const ownedAdHoc = entry({ name: "Zulu Owned", sourceOwned: true });
    const contactIntegration = entry({ name: "Alpha Contact", sourceContact: true, integrationName: "kubernetes" });

    expect(compareOverviewEntries(ownedAdHoc, contactIntegration)).toBeLessThan(0);
  });

  it("groups all integration bots before all ad-hoc bots inside one bucket", () => {
    const rows = [
      entry({ name: "Ad Hoc One", sourceOwned: true }),
      entry({ name: "Integration Z", sourceOwned: true, integrationName: "zammad" }),
      entry({ name: "Ad Hoc Two", sourceOwned: true }),
      entry({ name: "Integration K", sourceOwned: true, integrationName: "kubernetes" }),
    ];

    expect(sortOverviewEntries(rows).map((row) => row.name)).toEqual([
      "Integration K",
      "Integration Z",
      "Ad Hoc One",
      "Ad Hoc Two",
    ]);
  });

  it("falls back to automated-before-people and then locale-aware name order", () => {
    const person = entry({ name: "Alice Person", isAutomated: false });
    const botB = entry({ name: "Bob Bot" });
    const botA = entry({ name: "alice bot" });

    expect(sortOverviewEntries([person, botB, botA]).map((row) => row.name)).toEqual([
      "alice bot",
      "Bob Bot",
      "Alice Person",
    ]);
  });

  it("is a total order: equal entries compare as zero and sorting is stable", () => {
    const a = entry({ name: "Same" });
    const b = entry({ name: "Same" });

    expect(compareOverviewEntries(a, b)).toBe(0);
    expect(sortOverviewEntries([a, b])).toEqual([a, b]);
  });
});

describe("sortOverviewEntries", () => {
  it("does not mutate the input array", () => {
    const rows = [entry({ name: "b" }), entry({ name: "a" })];
    const snapshot = [...rows];

    const sorted = sortOverviewEntries(rows);

    expect(rows).toEqual(snapshot);
    expect(sorted).not.toBe(rows);
    expect(sorted.map((row) => row.name)).toEqual(["a", "b"]);
  });
});
