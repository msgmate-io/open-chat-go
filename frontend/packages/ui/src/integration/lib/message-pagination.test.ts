// Unit tests for the cursor-paginated transcript cache (ci#1273).
//
// The acceptance criteria for the paged transcript path are:
//  - the first paint asks for exactly one page and the compact projection,
//  - "load earlier" appends one page without touching already-rendered rows,
//  - a message that arrives between two page fetches never duplicates or skips
//    a row (stable (created_at, id) ordering, deterministic tie-break),
//  - the reading position survives the prepend (scrollHeight delta).

import { describe, expect, it } from "vitest";

import {
  FIRST_PAGE_KEY,
  LOAD_EARLIER_THRESHOLD_PX,
  MESSAGE_PAGE_SIZE,
  canLoadEarlier,
  earlierPageQuery,
  emptyMessagePageCache,
  firstPageQuery,
  isScrolledToTop,
  mergeMessagePage,
  messageRowKey,
  normalizeMessageListResponse,
  scrollAnchorAfterPrepend,
  type MessagePageCache,
  type MessageRow,
} from "./message-pagination";

function row(id: number, created_at?: string): MessageRow {
  return { uuid: `m-${id}`, id, created_at: created_at ?? `2026-01-01T00:00:${String(id).padStart(2, "0")}Z` };
}

function page(rows: MessageRow[], next_before: string | null) {
  return { rows, next_before };
}

/** Newest-first transcript of `count` rows, ids descending like the endpoint. */
function transcript(count: number): MessageRow[] {
  return Array.from({ length: count }, (_, index) => row(count - index));
}

describe("first paint", () => {
  it("requests exactly one page with the compact projection", () => {
    expect(firstPageQuery()).toBe(`limit=${MESSAGE_PAGE_SIZE}&fields=compact`);
    expect(firstPageQuery(20)).toBe("limit=20&fields=compact");
  });

  it("clamps a bogus limit back to the page size", () => {
    expect(firstPageQuery(0)).toBe(`limit=${MESSAGE_PAGE_SIZE}&fields=compact`);
    expect(firstPageQuery(Number.NaN)).toBe(`limit=${MESSAGE_PAGE_SIZE}&fields=compact`);
    expect(firstPageQuery(-5)).toBe(`limit=${MESSAGE_PAGE_SIZE}&fields=compact`);
  });

  it("takes at most 40 rows from the response", () => {
    const cache = mergeMessagePage(emptyMessagePageCache(), FIRST_PAGE_KEY, page(transcript(40), "cursor-a"));
    expect(cache.rows).toHaveLength(40);
    expect(cache.rows[0].id).toBe(40);
    expect(cache.nextBefore).toBe("cursor-a");
  });

  it("marks the transcript as complete when the endpoint says so", () => {
    const cache = mergeMessagePage(emptyMessagePageCache(), FIRST_PAGE_KEY, page(transcript(3), null));
    expect(cache.nextBefore).toBeNull();
    expect(canLoadEarlier(cache)).toBe(false);
  });
});

describe("load earlier", () => {
  it("addresses the next page by cursor", () => {
    expect(earlierPageQuery("cursor-a")).toBe(
      `limit=${MESSAGE_PAGE_SIZE}&fields=compact&before=cursor-a`,
    );
    // The cursor may be a base64 created_at|id token, so it has to be encoded.
    expect(earlierPageQuery("2026-01-01T00:00:01Z|7")).toBe(
      `limit=${MESSAGE_PAGE_SIZE}&fields=compact&before=2026-01-01T00%3A00%3A01Z%7C7`,
    );
  });

  it("appends older rows below the already-rendered rows", () => {
    let cache = mergeMessagePage(emptyMessagePageCache(), FIRST_PAGE_KEY, page(transcript(3), "cursor-a"));
    const before = cache.rows.map((r) => messageRowKey(r));

    cache = mergeMessagePage(cache, "cursor-a", page([row(0), row(-1)], "cursor-b"));

    expect(cache.rows.map((r) => r.id)).toEqual([3, 2, 1, 0, -1]);
    // Already-rendered rows keep their identity: React must not re-render them.
    expect(cache.rows.slice(0, 3).map((r) => messageRowKey(r))).toEqual(before);
    expect(cache.nextBefore).toBe("cursor-b");
    expect(canLoadEarlier(cache)).toBe(true);
  });

  it("keeps every loaded page keyed by the cursor that produced it", () => {
    let cache = mergeMessagePage(emptyMessagePageCache(), FIRST_PAGE_KEY, page([row(5), row(4)], "cursor-a"));
    cache = mergeMessagePage(cache, "cursor-a", page([row(3), row(2)], "cursor-b"));
    expect(Object.keys(cache.pages).sort()).toEqual(["__first__", "cursor-a"].sort());
    expect(cache.pages[FIRST_PAGE_KEY].map((r) => r.id)).toEqual([5, 4]);
    expect(cache.pages["cursor-a"].map((r) => r.id)).toEqual([3, 2]);
  });

  it("is not loadable while a page request is in flight", () => {
    const cache: MessagePageCache = { ...emptyMessagePageCache(), nextBefore: "cursor-a", loading: true };
    expect(canLoadEarlier(cache)).toBe(false);
  });
});

describe("cursor stability", () => {
  it("does not duplicate the boundary row when a page is fetched twice", () => {
    let cache = mergeMessagePage(emptyMessagePageCache(), FIRST_PAGE_KEY, page([row(3), row(2)], "cursor-a"));
    cache = mergeMessagePage(cache, "cursor-a", page([row(2), row(1)], "cursor-b"));
    cache = mergeMessagePage(cache, "cursor-a", page([row(2), row(1)], "cursor-b"));
    expect(cache.rows.map((r) => r.id)).toEqual([3, 2, 1]);
  });

  it("prepends messages that arrived while older pages were loaded, without duplicates", () => {
    let cache = mergeMessagePage(emptyMessagePageCache(), FIRST_PAGE_KEY, page([row(3), row(2)], "cursor-a"));
    cache = mergeMessagePage(cache, "cursor-a", page([row(1), row(0)], null));

    // A new message lands in the chat; the client revalidates page 1.
    cache = mergeMessagePage(cache, FIRST_PAGE_KEY, page([row(4), row(3)], "cursor-newest-head"));

    expect(cache.rows.map((r) => r.id)).toEqual([4, 3, 2, 1, 0]);
    // A stale page-1 revalidation must not rewind the cursor into the middle of
    // the transcript: that would make "load earlier" skip rows.
    expect(cache.nextBefore).toBeNull();
  });

  it("never skips or repeats a row across the whole transcript", () => {
    const all = transcript(120);
    let cache = emptyMessagePageCache();
    let cursor: string | null = FIRST_PAGE_KEY;
    let offset = 0;

    while (cursor) {
      const slice = all.slice(offset, offset + MESSAGE_PAGE_SIZE);
      offset += slice.length;
      const next: string | null = offset < all.length ? `cursor-${offset}` : null;
      cache = mergeMessagePage(cache, cursor, page(slice, next));
      cursor = next;
    }

    expect(cache.rows.map((r) => r.id)).toEqual(all.map((r) => r.id));
    expect(new Set(cache.rows.map((r) => r.id)).size).toBe(all.length);
  });

  it("uses uuid then id as the row identity, with a deterministic tie-break", () => {
    expect(messageRowKey({ uuid: "abc", id: 7 })).toBe("abc");
    expect(messageRowKey({ id: 7 })).toBe("7");
    expect(messageRowKey({})).toBeNull();
    expect(messageRowKey(null)).toBeNull();

    // Two rows sharing a created_at still dedupe by id.
    const cache = mergeMessagePage(
      emptyMessagePageCache(),
      FIRST_PAGE_KEY,
      page([row(2, "2026-01-01T00:00:00Z"), row(1, "2026-01-01T00:00:00Z")], "cursor-a"),
    );
    expect(cache.rows.map((r) => r.id)).toEqual([2, 1]);
  });
});

describe("scroll preservation", () => {
  it("offsets scrollTop by the height that was prepended", () => {
    expect(scrollAnchorAfterPrepend(1200, 1800)).toBe(600);
  });

  it("ignores shrinking or non-finite heights", () => {
    expect(scrollAnchorAfterPrepend(1800, 1200)).toBe(0);
    expect(scrollAnchorAfterPrepend(Number.NaN, 1200)).toBe(0);
    expect(scrollAnchorAfterPrepend(1200, Number.POSITIVE_INFINITY)).toBe(0);
  });

  it("fires the trigger near the top and not further down", () => {
    expect(isScrolledToTop(0)).toBe(true);
    expect(isScrolledToTop(LOAD_EARLIER_THRESHOLD_PX)).toBe(true);
    expect(isScrolledToTop(LOAD_EARLIER_THRESHOLD_PX + 1)).toBe(false);
    expect(isScrolledToTop(900)).toBe(false);
  });
});

describe("response normalisation", () => {
  it("tolerates a missing body, rows and cursor", () => {
    expect(normalizeMessageListResponse(null)).toEqual({ rows: [], next_before: null });
    expect(normalizeMessageListResponse({})).toEqual({ rows: [], next_before: null });
    expect(normalizeMessageListResponse({ rows: undefined, next_before: "  " })).toEqual({
      rows: [],
      next_before: null,
    });
  });

  it("keeps the legacy offset fields alongside the cursor fields", () => {
    const normalised = normalizeMessageListResponse({
      rows: [row(1)],
      next_before: " cursor-a ",
      total_pages: 12,
      limit: 40,
      page: 1,
    });
    expect(normalised.next_before).toBe("cursor-a");
    expect(normalised.total_pages).toBe(12);
    expect(normalised.rows).toHaveLength(1);
  });
});
