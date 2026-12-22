import { useEffect, useMemo, useState } from "react";
import type { ToolCallLike } from "./toolCallSummary";

/**
 * ci#1283: the transcript list carries a compact tool-call summary (identity,
 * status and byte sizes) and keeps the large arguments/results in
 * `message_tool_call_details`. The detail endpoint hydrates one message's full
 * tool calls on demand. These helpers detect when a persisted message still
 * needs that hydration, fetch it once per message, and merge the full payload
 * back into the summary the frontend renders.
 */

export interface MessageToolCallDetailsResponse {
  message_uuid?: string;
  tool_calls?: unknown[];
  truncated?: boolean;
}

type ToolCallRecord = Record<string, unknown>;

function asCallRecord(value: unknown): ToolCallRecord | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  return value as ToolCallRecord;
}

function hasOwn(call: ToolCallRecord, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(call, key);
}

/** True when any call is a compact summary whose blobs live in the detail table. */
export function needsToolCallDetails(toolCalls: unknown): boolean {
  if (!Array.isArray(toolCalls) || toolCalls.length === 0) return false;
  return toolCalls.some((raw) => {
    const call = asCallRecord(raw);
    if (!call) return false;
    const hasInlineBlob = hasOwn(call, "arguments") || hasOwn(call, "result");
    const hasSummaryMarker =
      hasOwn(call, "arguments_bytes") ||
      hasOwn(call, "result_bytes") ||
      call.arguments_truncated === true ||
      call.result_truncated === true;
    // `error` alone is not a blob; a summary with only metadata and byte
    // markers is exactly what SplitMessageToolCalls writes off the hot row.
    return hasSummaryMarker && !hasInlineBlob;
  });
}

export function mergeHydratedToolCalls<T extends ToolCallLike>(
  summary: T[],
  details: unknown,
): T[] {
  if (!Array.isArray(details) || details.length === 0) return summary;
  const merged: T[] = summary.map((call, index) => {
    const detail = asCallRecord(details[index]);
    if (!detail) return call;
    return { ...(call as unknown as ToolCallRecord), ...detail } as unknown as T;
  });
  for (let index = summary.length; index < details.length; index += 1) {
    const detail = asCallRecord(details[index]);
    if (detail) merged.push(detail as unknown as T);
  }
  return merged;
}

export async function fetchMessageToolCallDetails(
  chatUUID: string,
  messageUUID: string,
  init?: RequestInit,
): Promise<ToolCallLike[]> {
  const response = await fetch(
    `/api/v1/chats/${encodeURIComponent(chatUUID)}/messages/${encodeURIComponent(messageUUID)}/tool-calls`,
    { credentials: "include", ...init },
  );
  if (!response.ok) {
    throw new Error(`Failed to load tool-call details (${response.status})`);
  }
  const body = (await response.json()) as MessageToolCallDetailsResponse | null;
  if (!body || !Array.isArray(body.tool_calls)) return [];
  return body.tool_calls.filter(
    (entry): entry is ToolCallLike => asCallRecord(entry) !== null,
  ) as ToolCallLike[];
}

function callSignature(call: ToolCallLike): string {
  const record = call as unknown as ToolCallRecord;
  return [
    record.id ?? "",
    record.name ?? "",
    record.status ?? "",
    record.arguments_bytes ?? "",
    record.result_bytes ?? "",
    record.result_truncated === true ? "1" : "0",
  ].join(":");
}

function summarySignature(calls: ToolCallLike[]): string {
  return calls.map(callSignature).join("|");
}

interface CacheEntry {
  signature: string;
  promise: Promise<ToolCallLike[]>;
}

const detailCache = new Map<string, CacheEntry>();

// Real persisted messages always have a UUID. Synthetic frontend rows (the
// `partial_` stream bubble, folded `interaction_start_...` groups) have no
// server row to hydrate and a fetch would just 400.
const MESSAGE_UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Test helper: forget cached detail requests between cases. */
export function clearMessageToolCallDetailsCache(): void {
  detailCache.clear();
}

export function useMessageToolCallDetails({
  chatUUID,
  messageUUID,
  toolCalls,
}: {
  chatUUID?: string;
  messageUUID?: string;
  toolCalls: ToolCallLike[];
}): ToolCallLike[] {
  const calls = toolCalls ?? [];
  const signature = useMemo(() => summarySignature(calls), [calls]);
  const needs = Boolean(
    chatUUID &&
      messageUUID &&
      MESSAGE_UUID_RE.test(String(messageUUID)) &&
      needsToolCallDetails(calls),
  );
  const cacheKey = needs ? `${chatUUID}:${messageUUID}` : "";
  const requestKey = needs ? `${cacheKey}:${signature}` : "";
  const [resolved, setResolved] = useState<{ key: string; calls: ToolCallLike[] } | null>(
    null,
  );

  useEffect(() => {
    if (!needs || !chatUUID || !messageUUID || !requestKey) return;
    let entry = detailCache.get(cacheKey);
    if (entry && entry.signature !== signature) {
      entry = undefined;
    }
    if (!entry) {
      const promise = fetchMessageToolCallDetails(chatUUID, messageUUID).catch((error) => {
        const current = detailCache.get(cacheKey);
        if (current && current.promise === promise) {
          detailCache.delete(cacheKey);
        }
        throw error;
      });
      entry = { signature, promise };
      detailCache.set(cacheKey, entry);
    }

    let alive = true;
    entry.promise
      .then((details) => {
        if (alive) {
          setResolved({ key: requestKey, calls: details });
        }
      })
      .catch(() => {
        // Keep rendering the summary; a failed detail load must not break the
        // transcript and the cache entry is removed above so a remount retries.
      });
    return () => {
      alive = false;
    };
  }, [needs, chatUUID, messageUUID, cacheKey, requestKey, signature]);

  const hasResolved = Boolean(resolved && resolved.key === requestKey);
  return useMemo(() => {
    if (!hasResolved || !resolved) return calls;
    return mergeHydratedToolCalls(calls, resolved.calls);
  }, [calls, hasResolved, resolved]);
}
