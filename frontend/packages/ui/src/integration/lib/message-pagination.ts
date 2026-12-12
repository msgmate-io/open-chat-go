// Cursor-paginated transcript cache for the message list endpoint (ci#1273).
//
// The list endpoint used to be requested with no parameters, so a long chat
// could never scroll past the first page: every reload fetched page 1 again and
// there was no way to ask for older rows. This module keeps the pages the client
// has loaded ordered newest-first, tracks the cursor that addresses the oldest
// loaded row, and merges a freshly fetched page without touching the rows that
// are already rendered.
//
// Kept free of React/DOM so it can be unit-tested in node.

/** Default first paint: the endpoint's own default window. */
export const MESSAGE_PAGE_SIZE = 40;

/** `next_before` of a page, or null when the transcript has no older rows. */
export type MessageCursor = string | null;

export interface MessageRow {
  uuid?: string;
  id?: number;
  created_at?: string;
  [key: string]: unknown;
}

export interface MessageListResponse {
  rows?: MessageRow[];
  next_before?: MessageCursor;
  /** Legacy offset paging fields, still emitted for one release. */
  total_pages?: number;
  limit?: number;
  page?: number;
}

export interface MessagePageCache {
  /** Newest-first rows, pages concatenated in that order. */
  rows: MessageRow[];
  /** Cursor that addresses the oldest loaded row (null = nothing older). */
  nextBefore: MessageCursor;
  /** Pages keyed by the cursor that produced them, so "load earlier" is free on re-open. */
  pages: Record<string, MessageRow[]>;
  /** True while a cursor page request is in flight. */
  loading: boolean;
}

export function emptyMessagePageCache(): MessagePageCache {
  return { rows: [], nextBefore: null, pages: {}, loading: false };
}

/** Stable identity of a row, used to de-duplicate page boundaries. */
export function messageRowKey(row: MessageRow | null | undefined): string | null {
  if (!row) return null;
  if (typeof row.uuid === "string" && row.uuid.length > 0) return row.uuid;
  if (typeof row.id === "number") return String(row.id);
  return null;
}

/** Cache key for the newest page. */
export const FIRST_PAGE_KEY = "__first__";

/**
 * mergeMessagePage appends one page to the cache.
 *
 * `cursor` is the `before` value that produced the page (FIRST_PAGE_KEY for the
 * newest page). Rows already present are dropped rather than re-added: a message
 * inserted between two page fetches shifts nothing under keyset paging, but a
 * client that refreshes page 1 while older pages are loaded would otherwise
 * duplicate the boundary row. The already-loaded rows keep their identity so
 * React does not re-render rows the user is currently reading.
 */
export function mergeMessagePage(
  cache: MessagePageCache,
  cursor: string,
  page: MessageListResponse,
): MessagePageCache {
  const incoming = Array.isArray(page.rows) ? page.rows : [];
  const seen = new Set<string>();
  cache.rows.forEach((row) => {
    const key = messageRowKey(row);
    if (key) seen.add(key);
  });

  const fresh: MessageRow[] = [];
  incoming.forEach((row) => {
    const key = messageRowKey(row);
    if (key) {
      if (seen.has(key)) return;
      seen.add(key);
    }
    fresh.push(row);
  });

  // The newest page replaces the head of the list: newly arrived messages belong
  // in front of everything the user already had. Older cursor pages append.
  const rows =
    cursor === FIRST_PAGE_KEY ? [...fresh, ...cache.rows] : [...cache.rows, ...fresh];

  const pages = { ...cache.pages, [cursor]: incoming };
  // Only the response of the most recently requested page may advance the
  // cursor: a stale page-1 revalidation must not point `next_before` back at the
  // middle of the transcript and make "load earlier" skip rows.
  const nextBefore =
    cursor === FIRST_PAGE_KEY && Object.keys(cache.pages).some((key) => key !== FIRST_PAGE_KEY)
      ? cache.nextBefore
      : normalizeNextBefore(page.next_before);

  return { rows, nextBefore, pages, loading: false };
}

function normalizeNextBefore(value: unknown): MessageCursor {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

/** Number of rows a first paint must request: exactly one page. */
export function firstPageQuery(limit: number = MESSAGE_PAGE_SIZE): string {
  return `limit=${sanitizeLimit(limit)}&fields=compact`;
}

/** Query for the next older page, addressed by the cursor. */
export function earlierPageQuery(
  cursor: string,
  limit: number = MESSAGE_PAGE_SIZE,
): string {
  return `limit=${sanitizeLimit(limit)}&fields=compact&before=${encodeURIComponent(cursor)}`;
}

function sanitizeLimit(limit: number): number {
  if (!Number.isFinite(limit) || limit <= 0) return MESSAGE_PAGE_SIZE;
  return Math.floor(limit);
}

/** True when the cache holds a cursor page that has not been fetched yet. */
export function canLoadEarlier(cache: MessagePageCache): boolean {
  return Boolean(cache.nextBefore) && !cache.loading;
}

/**
 * scrollAnchorAfterPrepend keeps the reading position stable when older rows are
 * inserted above the viewport: everything shifts down by the height that was
 * added, so the element under the cursor stays where it was. Returns the delta to
 * add to `scrollTop` (0 when the container was already scrolled or nothing was
 * added).
 */
export function scrollAnchorAfterPrepend(
  scrollHeightBefore: number,
  scrollHeightAfter: number,
): number {
  if (!Number.isFinite(scrollHeightBefore) || !Number.isFinite(scrollHeightAfter)) {
    return 0;
  }
  const delta = scrollHeightAfter - scrollHeightBefore;
  return delta > 0 ? delta : 0;
}

/**
 * isScrolledToTop reports whether the "load earlier" trigger should fire. A small
 * slack keeps a trackpad flick or a momentum scroll from needing an exact 0.
 */
export const LOAD_EARLIER_THRESHOLD_PX = 48;

export function isScrolledToTop(
  scrollTop: number,
  threshold: number = LOAD_EARLIER_THRESHOLD_PX,
): boolean {
  if (!Number.isFinite(scrollTop)) return false;
  return scrollTop <= Math.max(0, threshold);
}

/**
 * normalizeMessageListResponse adapts a list response to the cache shape. The
 * compact projection omits `content` for text rows; the detail endpoint keeps the
 * full row, so a client that needs the full body re-fetches that one message
 * instead of re-fetching the transcript.
 */
export function normalizeMessageListResponse(
  raw: MessageListResponse | null | undefined,
): MessageListResponse {
  if (!raw || typeof raw !== "object") return { rows: [], next_before: null };
  return {
    ...raw,
    rows: Array.isArray(raw.rows) ? raw.rows : [],
    next_before: normalizeNextBefore(raw.next_before),
  };
}
