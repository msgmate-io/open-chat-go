/**
 * interaction_start row folding.
 *
 * The server persists every interaction_start step as two audit rows: an
 * assistant tool-call row (meta_data.interaction_start + one tool_calls entry
 * whose status starts as "ongoing") and an assistant result row (the same
 * meta_data.tool_call_id/status plus the raw tool result JSON as `text`).
 * Neither row is a chat message the user typed or the model narrated; showing
 * the result row as ordinary Markdown leaks raw tool JSON into the transcript
 * and leaves the call row stuck in "running".
 *
 * Fold a contiguous startup block into one synthetic assistant message whose
 * tool_calls carry the completed result/status. The transcript then renders the
 * startup as a normal collapsible tool-call group (one row per step), with no
 * raw JSON bubbles and no "working" footer.
 */

export interface InteractionStartRowLike {
  uuid?: string;
  sender_uuid?: string;
  sender_is_automated?: boolean;
  data_type?: string;
  text?: string;
  send_at?: string;
  reasoning?: unknown[];
  meta_data?: Record<string, any> | null;
  tool_calls?: any[];
}

const COMPLETED_STATUSES = new Set([
  "succeeded",
  "success",
  "completed",
  "done",
  "failed",
  "error",
  "cancelled",
  "interrupted",
]);

const ARGUMENT_KEYS = [
  "command",
  "commands",
  "cwd",
  "path",
  "pattern",
  "include",
  "url",
  "query",
  "action",
  "remote_url",
  "repository",
  "ref",
  "depth",
  "submodules",
  "mode",
  "workspace",
  "workspace_uuid",
  "model",
  "interaction",
  "auto_sandbox",
];

function asRecord(value: unknown): Record<string, any> | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  return value as Record<string, any>;
}

export function isInteractionStartMetadata(meta: unknown): boolean {
  const record = asRecord(meta);
  const startup = asRecord(record?.interaction_start);
  return Boolean(startup);
}

export function isInteractionStartRow(row: InteractionStartRowLike | null | undefined): boolean {
  return Boolean(row && isInteractionStartMetadata(row.meta_data));
}

export function isInteractionStartGroupMessage(message: {
  meta_data?: any;
} | null | undefined): boolean {
  return Boolean(message?.meta_data?.interaction_start_group);
}

/**
 * A startup result row has the step metadata plus the tool_call_id/status and
 * no tool_calls of its own (the call was persisted in the preceding row).
 */
export function isInteractionStartResultRow(row: InteractionStartRowLike | null | undefined): boolean {
  if (!row || !isInteractionStartRow(row)) return false;
  const toolCalls = Array.isArray(row.tool_calls) ? row.tool_calls : [];
  if (toolCalls.length > 0) return false;
  const meta = asRecord(row.meta_data);
  if (!meta) return false;
  return Boolean(meta.tool_call_id) || (typeof meta.status === "string" && meta.status.length > 0);
}

/** Parse a persisted tool result: JSON becomes structured data, text stays text. */
export function decodeInteractionStartResult(value: unknown): unknown {
  if (typeof value !== "string") return value;
  const trimmed = value.trim();
  if (!trimmed) return "";
  if (
    (trimmed.startsWith("{") && trimmed.endsWith("}")) ||
    (trimmed.startsWith("[") && trimmed.endsWith("]"))
  ) {
    try {
      return JSON.parse(trimmed);
    } catch {
      return value;
    }
  }
  return value;
}

function normaliseStatus(value: unknown, fallback: string): string {
  if (typeof value !== "string") return fallback;
  const trimmed = value.trim().toLowerCase();
  if (!trimmed) return fallback;
  if (trimmed === "error") return "failed";
  if (trimmed === "success" || trimmed === "completed" || trimmed === "done") return "succeeded";
  if (trimmed === "interrupted") return "cancelled";
  return trimmed;
}

function isSettled(call: Record<string, any>): boolean {
  const status = normaliseStatus(call.status, "ongoing");
  if (COMPLETED_STATUSES.has(status) || status === "succeeded" || status === "failed" || status === "cancelled") {
    return true;
  }
  return call.result !== undefined || call.error !== undefined;
}

function deriveArguments(result: unknown): Record<string, any> | undefined {
  const record = asRecord(result);
  if (!record) return undefined;
  const derived: Record<string, any> = {};
  for (const key of ARGUMENT_KEYS) {
    if (record[key] !== undefined && record[key] !== null && record[key] !== "") {
      derived[key] = record[key];
    }
  }
  if (Object.keys(derived).length === 0) return undefined;
  return derived;
}

interface StartupRun {
  firstRow: InteractionStartRowLike;
  lastRow: InteractionStartRowLike;
  calls: Array<Record<string, any>>;
  callsById: Map<string, Record<string, any>>;
  steps: Array<{ step?: string; tool?: string }>;
}

function newRun(row: InteractionStartRowLike): StartupRun {
  return {
    firstRow: row,
    lastRow: row,
    calls: [],
    callsById: new Map(),
    steps: [],
  };
}

function appendStep(run: StartupRun, meta: Record<string, any> | null): void {
  const startup = asRecord(meta?.interaction_start);
  if (!startup) return;
  const step = typeof startup.step === "string" ? startup.step : undefined;
  const tool = typeof startup.tool === "string" ? startup.tool : undefined;
  if (!step && !tool) return;
  if (run.steps.some((entry) => entry.step === step && entry.tool === tool)) return;
  run.steps.push({ step, tool });
}

function addCallEntry(
  run: StartupRun,
  call: Record<string, any>,
  meta: Record<string, any> | null,
): Record<string, any> {
  const startup = asRecord(meta?.interaction_start);
  const id =
    (typeof call.id === "string" && call.id) ||
    (typeof meta?.tool_call_id === "string" && meta.tool_call_id) ||
    `interaction_start_call_${run.calls.length}`;
  const entry: Record<string, any> = {
    ...call,
    id,
    name: call.name || startup?.tool || "tool",
  };
  if (!entry.status) {
    entry.status = normaliseStatus(meta?.status, "ongoing");
  } else {
    entry.status = normaliseStatus(entry.status, "ongoing");
  }
  run.calls.push(entry);
  run.callsById.set(id, entry);
  return entry;
}

function applyResult(
  run: StartupRun,
  row: InteractionStartRowLike,
  meta: Record<string, any>,
): void {
  const callId = typeof meta.tool_call_id === "string" ? meta.tool_call_id : "";
  let entry = callId ? run.callsById.get(callId) : undefined;
  if (!entry) {
    const startup = asRecord(meta.interaction_start);
    entry = addCallEntry(
      run,
      {
        id: callId || `interaction_start_call_${run.calls.length}`,
        name: startup?.tool || "tool",
        status: normaliseStatus(meta.status, "ongoing"),
      },
      meta,
    );
  }
  const decoded = decodeInteractionStartResult(row.text);
  if (decoded !== undefined && decoded !== null && !(typeof decoded === "string" && decoded.trim() === "")) {
    entry.result = decoded;
  }
  entry.status = normaliseStatus(meta.status, meta.error ? "failed" : "succeeded");
  if (meta.error !== undefined && meta.error !== null && meta.error !== "") {
    entry.error = typeof meta.error === "string" ? meta.error : String(meta.error);
    entry.status = "failed";
  }
  if (entry.arguments === undefined) {
    const derived = deriveArguments(entry.result);
    if (derived) entry.arguments = derived;
  }
}

function syntheticMessageFromRun(run: StartupRun): InteractionStartRowLike {
  const calls = run.calls.length > 0 ? run.calls : [];
  const finished = calls.length > 0 && calls.every(isSettled);
  const first = run.firstRow;
  return {
    uuid: `interaction_start_${first.uuid || "startup"}`,
    sender_uuid: first.sender_uuid,
    sender_is_automated: first.sender_is_automated ?? true,
    data_type: "text",
    text: "",
    send_at: run.lastRow.send_at || first.send_at || "",
    reasoning: [],
    tool_calls: calls,
    meta_data: {
      finished,
      interaction_start_group: true,
      interaction_start_steps: run.steps,
      context: { exclude: true },
    },
  };
}

/**
 * Fold consecutive interaction_start call/result rows into one synthetic
 * assistant message. Input is oldest-first, the same order buildMessageGroups
 * expects. Non-startup rows pass through unchanged and flush the current run.
 */
export function foldInteractionStartRows<T extends InteractionStartRowLike>(rows: T[]): Array<T | InteractionStartRowLike> {
  const output: Array<T | InteractionStartRowLike> = [];
  let run: StartupRun | null = null;

  const flush = () => {
    if (!run) return;
    output.push(syntheticMessageFromRun(run));
    run = null;
  };

  for (const row of rows) {
    if (!isInteractionStartRow(row)) {
      flush();
      output.push(row);
      continue;
    }
    if (run && run.firstRow.sender_uuid !== row.sender_uuid) {
      flush();
    }
    if (!run) run = newRun(row);
    run.lastRow = row;
    const meta = asRecord(row.meta_data);
    appendStep(run, meta);

    if (isInteractionStartResultRow(row)) {
      if (meta) applyResult(run, row, meta);
      continue;
    }

    const toolCalls = Array.isArray(row.tool_calls) ? row.tool_calls : [];
    if (toolCalls.length > 0) {
      for (const raw of toolCalls) {
        const call = asRecord(raw);
        if (call) addCallEntry(run, call, meta);
      }
      continue;
    }

    // A result-shaped row with no tool_calls array at all (only status/text)
    // still must not render its raw JSON as a chat message.
    if (meta && (meta.tool_call_id || meta.status || row.text)) {
      applyResult(run, row, meta);
      continue;
    }
    // Unknown interaction_start row: keep it out of the raw transcript.
  }
  flush();
  return output;
}
