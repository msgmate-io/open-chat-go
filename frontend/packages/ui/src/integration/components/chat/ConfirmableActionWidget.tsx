import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { AlertTriangle, Check, ChevronDown, Loader2 } from "lucide-react";
import { cn } from "../../lib/utils";
import {
  Button,
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  Text,
  TextTypes,
  Checkbox,
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  Input,
} from "@open-chat-go/ui";
import { ToolValueText } from "./ToolCallDetail";

export type ConfirmableAction = {
  action_id: string;
  target_tool_name: string;
  status?: "pending" | "executed" | "failed" | "rejected" | "cancelled";
  input?: Record<string, unknown>;
  title?: string;
  description?: string;
  confirm_label?: string;
  danger_level?: "low" | "medium" | "high" | string;
  result?: unknown;
  execution_error?: string;
  continue_after_execute?: boolean;
  requires_admin_password?: boolean;
  admin_password_prompt?: string;
};

type ConfirmableActionExecuteResponse = {
  success: boolean;
  status?: string;
  error?: string;
};

export type ConfirmableActionExecuteBody = {
  input: Record<string, unknown>;
  continue_after_execute: boolean;
  admin_password?: string;
};

/**
 * Build the execute request body. For an action whose confirmation policy
 * requires admin-password step-up, the password must be non-empty and is sent
 * only as the top-level admin_password field; normal actions never gain that
 * field, keeping their request byte-compatible.
 */
export function buildConfirmableActionExecuteBody(
  action: ConfirmableAction,
  input: Record<string, unknown>,
  continueAfterExecute: boolean,
  adminPassword: string,
): { body: ConfirmableActionExecuteBody | null; error?: string } {
  if (action.requires_admin_password && adminPassword.trim() === "") {
    return { body: null, error: "Admin password is required to execute this action." };
  }
  const body: ConfirmableActionExecuteBody = {
    input,
    continue_after_execute: continueAfterExecute,
  };
  if (action.requires_admin_password) {
    body.admin_password = adminPassword;
  }
  return { body };
}

/**
 * POST the execute request and normalize the server response into a retryable
 * failure message. A wrong admin password returns 401 JSON with an `error`
 * field; the response is passed back so the widget can keep the action pending
 * and show the inline error.
 */
export async function postConfirmableActionExecute(
  chatUUID: string,
  messageUUID: string,
  actionID: string,
  body: ConfirmableActionExecuteBody,
): Promise<{
  response: Response;
  payload?: ConfirmableActionExecuteResponse;
  failureMessage: string;
}> {
  const response = await fetch(
    `/api/v1/chats/${chatUUID}/messages/${messageUUID}/confirm-actions/${actionID}/execute`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
  );
  let payload: ConfirmableActionExecuteResponse | undefined;
  let failureMessage = "Execution failed.";
  const contentType = (response.headers.get("content-type") || "").toLowerCase();
  if (contentType.includes("application/json")) {
    try {
      payload = (await response.json()) as ConfirmableActionExecuteResponse;
      if (payload?.error) {
        failureMessage = payload.error;
      }
    } catch {
      // Keep the generic failure message when the body is not valid JSON.
    }
  } else {
    const textMessage = await response.text();
    if (textMessage.trim() !== "") {
      failureMessage = textMessage;
    }
  }
  return { response, payload, failureMessage };
}

/**
 * The control object handed to `extraActions` so an integration can offer a
 * per-action alternative (eg "switch to autonomous") and then run the pending
 * action with the same semantics as the built-in Confirm and execute button.
 */
export type ConfirmableActionExtraControls = {
  /** Execute the pending action with the currently proposed input. */
  execute: () => Promise<void>;
  /** True while an execute/reject request is in flight. */
  busy: boolean;
};

function isCoderFileAction(action: ConfirmableAction): boolean {
  const name = (action.target_tool_name || "").toLowerCase();
  return name === "coder_edit" || name === "coder_write";
}

// commandSummary surfaces the command/path a confirmable action will run so the
// widget shows what is about to be executed, even before it is expanded.
function commandSummary(action: ConfirmableAction, input: Record<string, unknown> | null): string {
  const source = input ?? action.input ?? null;
  if (!source || typeof source !== "object" || Array.isArray(source)) {
    return "";
  }
  const command = typeof source.command === "string" ? source.command.trim() : "";
  if (command) {
    return command;
  }
  if (Array.isArray(source.commands)) {
    const commands = source.commands.map((item) => String(item)).filter((item) => item.trim() !== "");
    if (commands.length > 0) {
      return commands.join("\n");
    }
  }
  const path = typeof source.path === "string" ? source.path.trim() : "";
  const gitAction = typeof source.action === "string" ? source.action.trim() : "";
  const message = typeof source.message === "string" ? source.message.trim() : "";
  if (gitAction) {
    if (gitAction === "commit" && message) return `git commit -m "${message}"`;
    return path ? `git ${gitAction} ${path}` : `git ${gitAction}`;
  }
  if (isCoderFileAction(action) && path) {
    return path;
  }
  return "";
}

function confirmStatusLabel(status: ConfirmableAction["status"]): string {
  switch (status) {
    case "executed":
      return "done";
    case "failed":
      return "failed";
    case "rejected":
      return "rejected";
    case "cancelled":
      return "cancelled";
    default:
      return "confirm";
  }
}

function confirmStatusClasses(status: ConfirmableAction["status"]): string {
  switch (status) {
    case "executed":
      return "border-emerald-500/30 text-emerald-700";
    case "failed":
      return "border-rose-500/30 text-rose-700";
    case "rejected":
    case "cancelled":
      return "border-border text-muted-foreground";
    default:
      return "border-amber-500/30 text-amber-700";
  }
}

// CoderFilePreview renders a lightweight edit/write preview for the native
// coding-agent integration: a monospace view with removed lines (red) and added
// lines (green). It intentionally avoids a diff dependency and degrades to a
// plain added-content view for overwrites.
function CoderFilePreview({ input }: { input: Record<string, unknown> }) {
  const path = typeof input.path === "string" ? input.path : "";
  const oldString = typeof input.old_string === "string" ? input.old_string : "";
  const newString = typeof input.new_string === "string" ? input.new_string : "";
  const content = typeof input.content === "string" ? input.content : "";
  const isOverwrite = oldString === "" && content !== "";

  const oldLines = oldString ? oldString.replace(/\n$/, "").split("\n") : [];
  const newLines = isOverwrite ? content.replace(/\n$/, "").split("\n") : newString.replace(/\n$/, "").split("\n");

  return (
    <div className="rounded-md border border-border/60 bg-muted/30">
      <div className="border-b border-border/60 px-2 py-1 font-mono text-[11px] text-muted-foreground">
        {isOverwrite ? "overwrite" : "edit"} {path || "(no path)"}
      </div>
      <pre className="scrollbar-hidden max-h-64 overflow-auto p-2 text-xs leading-5">
        {oldLines.map((line, index) => (
          <div key={`old-${index}`} className="whitespace-pre-wrap break-all bg-red-500/10 text-red-600 dark:text-red-400">
            {"- "}
            {line}
          </div>
        ))}
        {newLines.map((line, index) => (
          <div key={`new-${index}`} className="whitespace-pre-wrap break-all bg-emerald-500/10 text-emerald-700 dark:text-emerald-400">
            {"+ "}
            {line}
          </div>
        ))}
      </pre>
    </div>
  );
}

export function ConfirmableActionWidget({
  chatUUID,
  messageUUID,
  action,
  executionBlockedReason,
  autoExpand,
  onExecuted,
  extraActions,
}: {
  chatUUID: string;
  messageUUID: string;
  action: ConfirmableAction;
  executionBlockedReason?: string;
  /**
   * When true, expand the widget because it is the latest blocking
   * (unconfirmed) action in the chat. The user can still collapse it manually;
   * it is only force-opened when it becomes the latest blocking action.
   */
  autoExpand?: boolean;
  onExecuted?: () => void;
  /**
   * Optional extra controls rendered in the pending action's button row, after
   * Confirm/Reject. It is passed a small control object so an integration can
   * offer a per-action alternative that changes how the *chat* handles
   * confirmations and then run the pending action itself — e.g. the msgmate
   * coder's "switch to autonomous" (trust the chat so no further confirmation is
   * asked, ci#548). Only called for a pending action, so the core hardcodes no
   * integration-specific policy.
   */
  extraActions?: (controls: ConfirmableActionExtraControls) => ReactNode;
}) {
  const [inputText] = useState(JSON.stringify(action.input ?? {}, null, 2));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [open, setOpen] = useState(autoExpand ?? (action.status ?? "pending") === "pending");
  const autoExpandRef = useRef(autoExpand);
  useEffect(() => {
    if (autoExpand === true && autoExpandRef.current !== true) {
      setOpen(true);
    }
    autoExpandRef.current = autoExpand;
  }, [autoExpand]);
  const [continueAfterExecute, setContinueAfterExecute] = useState(Boolean(action.continue_after_execute));
  const [adminPassword, setAdminPassword] = useState("");
  const [unlockOpen, setUnlockOpen] = useState(false);
  const [unlockPassphrase, setUnlockPassphrase] = useState("");
  const [unlockBusy, setUnlockBusy] = useState(false);
  const [unlockError, setUnlockError] = useState<string | null>(null);

  const status = action.status ?? "pending";
  const isPending = (action.status ?? "pending") === "pending";
  const isExecuted = status === "executed";
  const isDanger = action.danger_level === "high";
  const executionBlocked = !!executionBlockedReason;

  const parsedInput = useMemo(() => {
    try {
      return JSON.parse(inputText) as Record<string, unknown>;
    } catch {
      return null;
    }
  }, [inputText]);

  const inputPreview = useMemo(() => {
    const source = parsedInput ?? action.input ?? {};
    if (!source || typeof source !== "object" || Array.isArray(source)) {
      return "No params";
    }
    const entries = Object.entries(source as Record<string, unknown>);
    if (entries.length === 0) return "No params";
    const first = entries[0];
    const firstValue = typeof first[1] === "string" ? first[1] : JSON.stringify(first[1]);
    if (entries.length === 1) {
      return `${first[0]}: ${firstValue}`;
    }
    return `${first[0]}: ${firstValue} +${entries.length - 1} more`;
  }, [action.input, parsedInput]);

  const commandText = useMemo(
    () => commandSummary(action, parsedInput),
    [action, parsedInput],
  );

  const serverUUID = useMemo(() => {
    const source = parsedInput ?? action.input;
    if (!source || typeof source !== "object" || Array.isArray(source)) {
      return "";
    }
    const raw = (source as Record<string, unknown>).server_uuid;
    return typeof raw === "string" ? raw.trim() : "";
  }, [action.input, parsedInput]);

  const resultText = useMemo(() => {
    if (action.result === undefined || action.result === null) return "";
    if (typeof action.result === "string") return action.result;
    try {
      return JSON.stringify(action.result, null, 2);
    } catch {
      return String(action.result);
    }
  }, [action.result]);

  const resultPreview = useMemo(() => {
    if (!resultText) return "No output";
    const compact = resultText.replace(/\s+/g, " ").trim();
    if (compact.length <= 80) return compact;
    return `${compact.slice(0, 80)}...`;
  }, [resultText]);

  const isUnlockRequiredError = (message: string) => message.toLowerCase().includes("unlock") && message.toLowerCase().includes("passphrase");

  const executeAction = async () => {
    if (!parsedInput) {
      setError("Input must be valid JSON.");
      return;
    }
    if (executionBlocked) {
      setError(executionBlockedReason || "Action cannot be executed yet.");
      return;
    }
    const built = buildConfirmableActionExecuteBody(
      action,
      parsedInput,
      continueAfterExecute,
      adminPassword,
    );
    if (!built.body) {
      setError(built.error || "Admin password is required to execute this action.");
      if (action.requires_admin_password) {
        setAdminPassword("");
      }
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const { response, payload, failureMessage } = await postConfirmableActionExecute(
        chatUUID,
        messageUUID,
        action.action_id,
        built.body,
      );
      if (response.ok && payload?.success) {
        onExecuted?.();
        return;
      }
      setError(failureMessage);
      if (serverUUID && isUnlockRequiredError(failureMessage)) {
        setUnlockOpen(true);
      }
      if (!response.ok) {
        if (response.status === 409) {
          onExecuted?.();
        }
        return;
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Execution failed");
    } finally {
      setBusy(false);
      if (action.requires_admin_password) {
        // Clear the step-up password after every attempt; never persist it.
        setAdminPassword("");
      }
    }
  };

  const rejectAction = async () => {
    setBusy(true);
    setError(null);
    try {
      const response = await fetch(
        `/api/v1/chats/${chatUUID}/messages/${messageUUID}/confirm-actions/${action.action_id}/reject`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({}),
        }
      );
      if (response.ok) {
        onExecuted?.();
        return;
      }
      let failureMessage = "Rejection failed.";
      const contentType = (response.headers.get("content-type") || "").toLowerCase();
      if (contentType.includes("application/json")) {
        const payload = (await response.json()) as ConfirmableActionExecuteResponse;
        if (payload.error) {
          failureMessage = payload.error;
        }
      } else {
        const textMessage = await response.text();
        if (textMessage.trim() !== "") {
          failureMessage = textMessage;
        }
      }
      setError(failureMessage);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Rejection failed");
    } finally {
      setBusy(false);
    }
  };

  const unlockAndRetry = async () => {
    if (!serverUUID) {
      setUnlockError("This action has no server_uuid to unlock.");
      return;
    }
    if (!unlockPassphrase.trim()) {
      setUnlockError("Passphrase is required.");
      return;
    }
    setUnlockBusy(true);
    setUnlockError(null);
    try {
      const response = await fetch(`/api/v1/integrations/ssh/servers/${encodeURIComponent(serverUUID)}/unlock`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ passphrase: unlockPassphrase, chat_uuid: chatUUID }),
      });
      if (!response.ok) {
        const message = await response.text();
        throw new Error(message || "Failed to unlock SSH key.");
      }
      setUnlockOpen(false);
      setUnlockPassphrase("");
      setError(null);
      await executeAction();
    } catch (err) {
      setUnlockError(err instanceof Error ? err.message : "Failed to unlock SSH key.");
    } finally {
      setUnlockBusy(false);
    }
  };

  return (
    <Collapsible open={open} onOpenChange={setOpen} id={`confirmable-action-${action.action_id}`}>
      <div className="mt-2 rounded-lg border border-border/70 bg-card/60 p-2">
        <CollapsibleTrigger className="flex w-full items-start gap-2 text-left text-sm hover:opacity-90">
          <span className="mt-0.5 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
            Confirm
          </span>
          <code className="min-w-0 break-all text-xs">{action.target_tool_name}</code>
          {commandText ? (
            <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted-foreground">
              {commandText}
            </span>
          ) : null}
          <span
            className={cn(
              "ml-auto shrink-0 rounded border px-1 py-px text-[10px] uppercase tracking-wide",
              confirmStatusClasses(status)
            )}
          >
            {confirmStatusLabel(status)}
          </span>
          {isDanger ? <AlertTriangle className="mt-0.5 size-3.5 text-amber-500" /> : null}
          <ChevronDown className={`mt-0.5 size-4 shrink-0 transition-transform ${open ? "rotate-180" : ""}`} />
        </CollapsibleTrigger>

        <CollapsibleContent className="CollapsibleContent transition-all duration-300">
          <div className="mt-2 space-y-2">
            <Text type={TextTypes.Body7} color="muted">
              {action.description || `Execute tool '${action.target_tool_name}' after review.`}
            </Text>

            {commandText && !isCoderFileAction(action) ? (
              <pre className="scrollbar-hidden max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border/60 bg-background/60 p-2 font-mono text-[11px] leading-5">
                {commandText}
              </pre>
            ) : null}

            {isPending && isCoderFileAction(action) ? (
              <CoderFilePreview input={(parsedInput ?? action.input ?? {}) as Record<string, unknown>} />
            ) : null}

            {isPending ? (
              <>
                <Collapsible id={`confirmable-action-input-${action.action_id}`}>
                  <CollapsibleTrigger className="flex w-full items-center justify-between rounded-md border border-border/60 bg-muted/20 px-2 py-1.5 text-xs text-muted-foreground hover:bg-muted/30">
                    <span className="shrink-0 font-medium">Proposed params</span>
                    <span className="ml-2 min-w-0 flex-1 truncate text-right">{inputPreview}</span>
                  </CollapsibleTrigger>
                  <CollapsibleContent className="CollapsibleContent transition-all duration-300">
                    <div className="mt-1 rounded-md border border-border/60 bg-muted/30 p-2">
                      <ToolValueText value={parsedInput ?? action.input ?? {}} />
                    </div>
                  </CollapsibleContent>
                </Collapsible>

                {action.requires_admin_password ? (
                  <div className="space-y-1 rounded-md border border-amber-500/30 bg-amber-500/5 p-2">
                    <label
                      htmlFor={`confirmable-action-admin-password-${action.action_id}`}
                      className="block"
                    >
                      <Text type={TextTypes.Body7} color="muted">
                        {action.admin_password_prompt ||
                          "Enter your admin account password to confirm this action."}
                      </Text>
                    </label>
                    <Input
                      id={`confirmable-action-admin-password-${action.action_id}`}
                      type="password"
                      autoComplete="current-password"
                      placeholder="Admin account password"
                      value={adminPassword}
                      onChange={(event) => setAdminPassword(event.target.value)}
                      disabled={busy || executionBlocked}
                    />
                    <Text type={TextTypes.Body7} color="muted" className="text-[11px]">
                      Verified by the server for this action only; never sent to the model or stored in the chat.
                    </Text>
                  </div>
                ) : null}

                {executionBlocked ? (
                  <Text type={TextTypes.Body7} color="destructive">{executionBlockedReason}</Text>
                ) : null}
              </>
            ) : null}

            {error ? <Text type={TextTypes.Body7} color="destructive">{error}</Text> : null}
            {action.execution_error ? <Text type={TextTypes.Body7} color="destructive">{action.execution_error}</Text> : null}

            {serverUUID && (error || action.execution_error) && isUnlockRequiredError(`${error || ""}\n${action.execution_error || ""}`) ? (
              <Button type="button" size="sm" variant="outline" onClick={() => setUnlockOpen(true)} disabled={busy}>
                Unlock SSH key
              </Button>
            ) : null}

            {isExecuted ? (
              <Collapsible id={`confirmable-action-result-${action.action_id}`}>
                <CollapsibleTrigger className="flex w-full items-center justify-between rounded-md border border-border/60 bg-muted/20 px-2 py-1.5 text-xs text-muted-foreground hover:bg-muted/30">
                  <span className="shrink-0 font-medium"><Check className="mr-1 inline size-3" />Execution result</span>
                  <span className="ml-2 min-w-0 flex-1 truncate text-right">{resultPreview}</span>
                </CollapsibleTrigger>
                <CollapsibleContent className="CollapsibleContent transition-all duration-300">
                  {action.result !== undefined && action.result !== null ? (
                    <div className="mt-1">
                      <ToolValueText value={action.result} />
                    </div>
                  ) : (
                    <pre className="mt-1 max-h-56 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border/60 bg-muted/30 p-2 text-xs leading-5">
                      <code>{resultText || "No output"}</code>
                    </pre>
                  )}
                </CollapsibleContent>
              </Collapsible>
            ) : null}

            {isPending ? (
              <div className="flex flex-nowrap items-center gap-2">
                <label className="flex min-w-0 items-center gap-1.5">
                  <Checkbox
                    checked={continueAfterExecute}
                    onCheckedChange={(checked) => setContinueAfterExecute(checked === true)}
                    disabled={busy || executionBlocked}
                  />
                  <Text type={TextTypes.Body7} color="muted" className="truncate text-[11px]">
                    Continue after execution
                  </Text>
                </label>
                <div className="ml-auto flex shrink-0 items-center gap-2">
                  <Button type="button" size="sm" className="whitespace-nowrap" onClick={executeAction} disabled={busy || !parsedInput || executionBlocked}>
                    {busy ? <Loader2 className="mr-1 size-4 animate-spin" /> : null}
                    {action.confirm_label || "Confirm and execute"}
                  </Button>
                  <Button type="button" size="sm" variant="outline" className="whitespace-nowrap" onClick={rejectAction} disabled={busy || executionBlocked}>
                    Reject
                  </Button>
                </div>
              </div>
            ) : null}

            {isPending && extraActions ? (
              <div className="flex flex-wrap items-center gap-2">{extraActions({ execute: executeAction, busy })}</div>
            ) : null}
          </div>
        </CollapsibleContent>
      </div>

      <Dialog open={unlockOpen} onOpenChange={setUnlockOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Unlock SSH Key</DialogTitle>
          </DialogHeader>
          <div className="space-y-3">
            <Text type={TextTypes.Body6} color="muted">
              Enter the SSH key passphrase to unlock this server for this chat.
            </Text>
            <Input
              type="password"
              value={unlockPassphrase}
              onChange={(event) => setUnlockPassphrase(event.target.value)}
              placeholder="SSH key passphrase"
              disabled={unlockBusy}
            />
            {unlockError ? <Text type={TextTypes.Body7} color="destructive">{unlockError}</Text> : null}
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setUnlockOpen(false)} disabled={unlockBusy}>Cancel</Button>
              <Button onClick={unlockAndRetry} disabled={unlockBusy}>{unlockBusy ? "Unlocking..." : "Unlock and retry"}</Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
    </Collapsible>
  );
}
