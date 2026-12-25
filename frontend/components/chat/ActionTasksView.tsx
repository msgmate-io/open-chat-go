import { useEffect, useMemo, useState } from "react";
import useSWR from "swr";
import {
  ACTION_TASKS_PAGE_SIZE,
  Badge,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ChatUIMessageExtras,
  ConfirmableActionWidget,
  LoadingSpinner,
  Text,
  TextTypes,
  actionTasksFeedKey,
  actionTasksPendingTotal,
  extractConfirmableActionsFromMeta,
  mergeConfirmableAction,
  nextActionTasksOffset,
  optimisticResolveActionTaskKey,
  revalidateChatData,
  shouldReanchorActionTasksOffset,
  type ChatUIToolCall,
} from "@open-chat-go/ui";
import { cn, fetcher } from "@/lib/utils";
import { AdminActionTasksWidget } from "@/components/chat/AdminActionTasksWidget";

type ActionTaskAction = {
  kind: string;
  action_id?: string;
  title?: string;
  description?: string;
  target_tool_name?: string;
  danger_level?: string;
  reason?: string;
  input?: Record<string, unknown>;
  confirm_label?: string;
  continue_after_execute?: boolean;
  requires_admin_password?: boolean;
  admin_password_prompt?: string;
  // ci#735: a rejected interaction confirmation stays in the stack so it can be
  // voided and re-dispatched; rejected/rerunnable mark it, rerun_of/rerun_count
  // carry the re-run bookkeeping.
  rejected?: boolean;
  rerunnable?: boolean;
  rerun_of?: string;
  rerun_count?: number;
};

type ActionTaskPartner = {
  uuid: string;
  name: string;
  username?: string;
  contact_token?: string;
  is_automated: boolean;
};

type ActionTaskRow = {
  task_key: string;
  chat_uuid: string;
  chat_type: string;
  partner: ActionTaskPartner;
  message_uuid: string;
  message_text: string;
  message_send_at: string;
  message_meta: Record<string, unknown>;
  tool_calls: ChatUIToolCall[];
  actions: ActionTaskAction[];
  reason: string;
};

type ActionTasksResponse = {
  count: number;
  // The paged backend response also carries `total`/`limit`/`offset`/`has_more`;
  // older servers only send `count`/`rows`, so the extra fields stay optional.
  total?: number;
  limit?: number;
  offset?: number;
  has_more?: boolean;
  rows: ActionTaskRow[];
};

type PreviewMessage = {
  uuid: string;
  sender_uuid: string;
  sender_is_automated: boolean;
  data_type: string;
  text: string;
};

type PreviewResponse = {
  rows: PreviewMessage[];
};

type SelfUser = {
  uuid?: string;
  is_admin?: boolean;
};

const ACTION_LABELS: Record<string, string> = {
  confirmable_action: "Confirmable action",
  opencode_permission: "OpenCode permission",
  opencode_needs_action: "OpenCode needs action",
  interaction_confirmation: "Interaction confirmation",
  runtime_selection: "Runtime selection",
  tool_confirmation: "Tool confirmation",
};

function formatTimestamp(raw: string): string {
  const date = new Date(raw);
  if (Number.isNaN(date.getTime())) {
    return "";
  }
  return date.toLocaleString();
}

function MessagePreview({
  chatUUID,
  selfUUID,
}: {
  chatUUID: string;
  selfUUID?: string;
}) {
  const { data, isLoading } = useSWR<PreviewResponse>(
    `/api/v1/chats/${chatUUID}/messages/list?limit=6`,
    fetcher,
    { revalidateOnFocus: false },
  );

  const rows = useMemo(() => {
    const items = [...(data?.rows ?? [])];
    // Messages come back newest-first; show them chronologically.
    return items.reverse().filter((row) => row.data_type !== "event");
  }, [data]);

  if (isLoading) {
    return (
      <div className="flex h-20 items-center justify-center">
        <LoadingSpinner />
      </div>
    );
  }

  if (rows.length === 0) {
    return (
      <Text type={TextTypes.Body7} color="muted">
        No recent messages.
      </Text>
    );
  }

  return (
    <div className="flex flex-col gap-1.5">
      {rows.map((row) => {
        const isSelf = Boolean(selfUUID && row.sender_uuid === selfUUID);
        const text = row.text?.trim() || (row.data_type !== "text" ? `[${row.data_type}]` : "");
        return (
          <div key={row.uuid} className={cn("flex", isSelf ? "justify-end" : "justify-start")}>
            <div
              className={cn(
                "max-w-[85%] truncate rounded-lg px-2.5 py-1 text-xs",
                isSelf ? "bg-primary/10 text-foreground" : "bg-muted text-muted-foreground",
              )}
            >
              {text || "…"}
            </div>
          </div>
        );
      })}
    </div>
  );
}

function InteractionConfirmationControls({
  task,
  busy,
  onResolved,
  onError,
}: {
  task: ActionTaskRow;
  busy: boolean;
  onResolved: (task: ActionTaskRow) => void;
  onError: (message: string) => void;
}) {
  const [deciding, setDeciding] = useState<"approve" | "reject" | "rerun" | null>(null);

  // ci#735: a rejected interaction confirmation is no longer a dead end - the
  // backend keeps it in the stack with rejected/rerunnable set so the user can
  // void the rejection and re-dispatch the interaction.
  const rejectedAction = task.actions.find(
    (action) => action.kind === "interaction_confirmation" && action.rejected,
  );
  const isRejected = Boolean(rejectedAction);

  const decide = async (decision: "approve" | "reject" | "rerun") => {
    setDeciding(decision);
    try {
      const response = await fetch(
        `/api/v1/chats/${task.chat_uuid}/messages/${task.message_uuid}/interaction-confirmation/${decision}`,
        { method: "POST" },
      );
      if (!response.ok) {
        onError(
          (await response.text()) ||
            (decision === "rerun" ? "Failed to re-run interaction." : "Failed to resolve confirmation."),
        );
        return;
      }
      const payload = await response
        .json()
        .catch(() => null as { interaction_chat_uuid?: string } | null);
      onResolved(task);
      // Approving an interaction confirmation starts a NEW, separate interaction
      // chat (which is what actually runs the confirmed interaction / re-review).
      // Open it instead of leaving the user on the resolved confirmation gate.
      const interactionChatUUID = payload?.interaction_chat_uuid;
      if (interactionChatUUID && interactionChatUUID !== task.chat_uuid) {
        window.location.href = `/chat/${interactionChatUUID}`;
      }
    } catch (error) {
      onError(error instanceof Error ? error.message : "Failed to resolve confirmation.");
    } finally {
      setDeciding(null);
    }
  };

  if (isRejected) {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <Text type={TextTypes.Body7} color="muted">
          Rejected
          {rejectedAction?.rerun_count ? ` · re-run ${rejectedAction.rerun_count}×` : ""}
        </Text>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => decide("rerun")}
          disabled={busy || deciding !== null}
        >
          Re-run interaction
        </Button>
      </div>
    );
  }

  return (
    <div className="flex items-center gap-2">
      <Button type="button" size="sm" onClick={() => decide("approve")} disabled={busy || deciding !== null}>
        Approve
      </Button>
      <Button
        type="button"
        size="sm"
        variant="outline"
        onClick={() => decide("reject")}
        disabled={busy || deciding !== null}
      >
        Reject
      </Button>
    </div>
  );
}

function TaskCard({
  task,
  selfUUID,
  busy,
  onResolved,
  onError,
  onOpen,
  onSkip,
  onDismiss,
}: {
  task: ActionTaskRow;
  selfUUID?: string;
  busy: boolean;
  onResolved: (task: ActionTaskRow) => void;
  onError: (message: string) => void;
  onOpen: (task: ActionTaskRow) => void;
  onSkip: () => void;
  onDismiss: (task: ActionTaskRow) => void;
}) {
  const confirmableActions = task.actions.filter(
    (action) => action.kind === "confirmable_action" && action.action_id && action.target_tool_name,
  );
  // The action-tasks summary drops the proposed params; the full proposal is in
  // the message meta_data. Merge it back by action_id so the preview renders the
  // edit text/tool args/context exactly like the inline chat widget (ci#489).
  const metaConfirmableActions = extractConfirmableActionsFromMeta(task.message_meta);
  const hasInteractionConfirmation = task.actions.some(
    (action) => action.kind === "interaction_confirmation",
  );

  return (
    <Card className="w-full border-border/70 bg-card shadow-md">
      <CardHeader className="gap-2 pb-3">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <CardTitle className="truncate text-base">
              {task.partner?.name || task.partner?.username || "Unknown"}
            </CardTitle>
            <CardDescription className="truncate">
              {task.partner?.is_automated ? "Bot" : "Contact"} · {task.chat_type.replace(":", " / ")} ·{" "}
              {formatTimestamp(task.message_send_at)}
            </CardDescription>
          </div>
          <div className="flex shrink-0 flex-wrap justify-end gap-1">
            {task.actions.map((action, index) => (
              <Badge key={`${action.kind}-${index}`} variant="secondary">
                {ACTION_LABELS[action.kind] ?? action.kind}
              </Badge>
            ))}
          </div>
        </div>
      </CardHeader>
      <CardContent className="space-y-3 pt-0">
        <div className="rounded-lg border border-border/60 bg-muted/20 p-3">
          <MessagePreview chatUUID={task.chat_uuid} selfUUID={selfUUID} />
        </div>

        {task.message_text?.trim() ? (
          <Text type={TextTypes.Body7} color="muted" className="line-clamp-3">
            {task.message_text}
          </Text>
        ) : null}

        {confirmableActions.map((action) => {
          const widgetAction = mergeConfirmableAction(action, metaConfirmableActions);
          if (!widgetAction) {
            return null;
          }
          return (
            <ConfirmableActionWidget
              key={`${task.task_key}-${widgetAction.action_id}`}
              chatUUID={task.chat_uuid}
              messageUUID={task.message_uuid}
              action={widgetAction}
              onExecuted={() => onResolved(task)}
            />
          );
        })}

        <ChatUIMessageExtras
          toolCalls={task.tool_calls ?? []}
          meta={task.message_meta ?? {}}
          chatUUID={task.chat_uuid}
          messageUUID={task.message_uuid}
          onMutate={() => onResolved(task)}
        />

        {hasInteractionConfirmation ? (
          <InteractionConfirmationControls task={task} busy={busy} onResolved={onResolved} onError={onError} />
        ) : null}

        <div className="flex flex-wrap items-center gap-2 pt-1">
          <Button type="button" size="sm" variant="outline" onClick={() => onOpen(task)}>
            Open chat
          </Button>
          <Button type="button" size="sm" variant="ghost" onClick={() => onSkip()}>
            Skip
          </Button>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="text-muted-foreground"
            onClick={() => onDismiss(task)}
            disabled={busy}
          >
            Ignore / mark completed
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

export function ActionTasksView({ navigateTo }: { navigateTo: (to: string) => void }) {
  // Admins get a second, opt-in tab for the cross-account feed. It must never be
  // mounted on the default view: the `scope=all` scan walks every user's chats,
  // and mounting it here on page load made the whole "Actions required" view
  // appear to hang while the admin-wide scan ran.
  const [activeTab, setActiveTab] = useState<"mine" | "all">("mine");
  // One page per poll (ci#801): the endpoint used to serialize the whole pending
  // backlog on every 5s revalidation, and this view only ever renders a handful
  // of cards. The key carries the window, so SWR keeps one cache entry per
  // offset while `isActionTasksKey` still matches every variant by prefix.
  const [offset, setOffset] = useState(0);
  const feedKey = actionTasksFeedKey(offset, ACTION_TASKS_PAGE_SIZE);
  const { data, error: loadError, isLoading, mutate } = useSWR<ActionTasksResponse>(
    feedKey,
    fetcher,
    {
      // ci#1270: 15 s is enough for the action list; live changes arrive via the
      // websocket invalidation, and the server scan is expensive.
      refreshInterval: () => (typeof document !== "undefined" && document.hidden ? 0 : 15000),
      revalidateOnFocus: true,
      // Keep the drained window on screen while the next one loads, so walking
      // forward does not flash the full-page spinner.
      keepPreviousData: true,
    },
  );
  const { data: selfUser } = useSWR<SelfUser>("/api/v1/user/self", fetcher, {
    revalidateOnFocus: false,
  });

  const [dismissed, setDismissed] = useState<Set<string>>(() => new Set());
  const [index, setIndex] = useState(0);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const isAdmin = Boolean(selfUser?.is_admin);
  const showAdminTab = isAdmin && activeTab === "all";

  const visibleTasks = useMemo(
    () => (data?.rows ?? []).filter((task) => !dismissed.has(task.task_key)),
    [data?.rows, dismissed],
  );
  // `total` is the server-side pending count, not the rows we happen to hold, so
  // the badge and the "Task x / N" counter stay correct while the window walks
  // forward (and while other clients resolve tasks behind our back).
  const total = actionTasksPendingTotal(data, visibleTasks.length);
  const safeIndex = visibleTasks.length > 0 ? Math.min(index, visibleTasks.length - 1) : 0;
  const current = visibleTasks[safeIndex];
  // With `keepPreviousData` the response can still describe the window we just
  // left; that offset (not the one we are switching to) is what the rendered
  // rows belong to, so both the counter and the walk below read it.
  const loadedOffset = typeof data?.offset === "number" ? data.offset : 0;

  useEffect(() => {
    if (index > 0 && index >= visibleTasks.length) {
      setIndex(visibleTasks.length > 0 ? visibleTasks.length - 1 : 0);
    }
  }, [index, visibleTasks.length]);

  // Walk to the next window once the loaded one is drained, and re-anchor at the
  // first page if the feed shrank below our cursor. `nextActionTasksOffset` is
  // monotonic and only fires on `has_more`, so this cannot ping-pong; the
  // `loadedOffset === offset` guard keeps a still-loading window (whose rows come
  // from the previous page) from being drained and skipped.
  useEffect(() => {
    if (!data || loadedOffset !== offset) {
      return;
    }
    if (shouldReanchorActionTasksOffset(offset, total)) {
      setOffset(0);
      setIndex(0);
      return;
    }
    const next = nextActionTasksOffset({
      offset,
      limit: data.limit ?? ACTION_TASKS_PAGE_SIZE,
      total,
      hasMore: data.has_more === true,
      windowRemaining: visibleTasks.length,
    });
    if (next !== null) {
      setOffset(next);
      setIndex(0);
    }
  }, [data, loadedOffset, offset, total, visibleTasks.length]);

  const refresh = () => {
    setOffset(0);
    setIndex(0);
    setDismissed(new Set());
    void mutate();
  };

  const markResolved = (task: ActionTaskRow) => {
    setDismissed((previous) => {
      const next = new Set(previous);
      next.add(task.task_key);
      return next;
    });
    // Drop the task from every action-task feed immediately — the local
    // `dismissed` set only hides it in this view, so without this the sidebar
    // count badge (and any other mounted feed) kept the resolved task until the
    // next poll and the card could reappear on a sidebar click (ci#726).
    void optimisticResolveActionTaskKey(task.task_key);
    void mutate();
    // Resolving a task changes the chat state and preview, so refresh the
    // derived chat caches (list, state dots, action-task feeds) too.
    void revalidateChatData(task.chat_uuid);
  };

  const dismissTask = async (task: ActionTaskRow) => {
    setBusy(true);
    setActionError(null);
    try {
      const response = await fetch(`/api/v1/chats/${task.chat_uuid}/action-tasks/dismiss`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ message_uuid: task.message_uuid }),
      });
      if (!response.ok) {
        setActionError((await response.text()) || "Failed to dismiss task.");
        return;
      }
      markResolved(task);
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "Failed to dismiss task.");
    } finally {
      setBusy(false);
    }
  };

  const skipTask = () => {
    setActionError(null);
    setIndex((value) => (visibleTasks.length > 0 ? (value + 1) % visibleTasks.length : 0));
  };

  const openChat = (task: ActionTaskRow) => {
    navigateTo(`/chat/${task.chat_uuid}`);
  };

  const peeks = visibleTasks.slice(safeIndex + 1, safeIndex + 3);

  return (
    <div className="mx-auto h-full w-full max-w-3xl space-y-4 overflow-y-auto px-4 py-6 md:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <Text type={TextTypes.Heading6} tag="h1" bold>
            Actions required
          </Text>
          <Text type={TextTypes.Body7} color="muted" className="mt-1">
            {showAdminTab
              ? "Pending actions across every account (admin view)."
              : "Chats and interactions currently waiting on you."}
          </Text>
        </div>
        <div className="flex items-center gap-2">
          {!showAdminTab && total > 0 ? <Badge variant="secondary">{total} pending</Badge> : null}
          {!showAdminTab ? (
            <Button type="button" size="sm" variant="outline" onClick={refresh}>
              Refresh
            </Button>
          ) : null}
        </div>
      </div>

      {isAdmin ? (
        <div
          role="tablist"
          aria-label="Action task scope"
          className="flex w-full items-center gap-1 rounded-lg border border-border/70 bg-muted/40 p-1"
        >
          <Button
            type="button"
            role="tab"
            aria-selected={activeTab === "mine"}
            size="sm"
            variant={activeTab === "mine" ? "secondary" : "ghost"}
            className="flex-1"
            onClick={() => setActiveTab("mine")}
          >
            My actions
          </Button>
          <Button
            type="button"
            role="tab"
            aria-selected={activeTab === "all"}
            size="sm"
            variant={activeTab === "all" ? "secondary" : "ghost"}
            className="flex-1"
            onClick={() => setActiveTab("all")}
          >
            All users
            <Badge variant="outline" className="ml-2 text-[10px]">
              Admin
            </Badge>
          </Button>
        </div>
      ) : null}

      {showAdminTab ? (
        // Mounted only while this tab is active: the cross-account feed is the
        // expensive one and must not run on the default view.
        <AdminActionTasksWidget navigateTo={navigateTo} />
      ) : (
        <>
          {actionError ? (
            <Card className="border-destructive/30 bg-destructive/5">
              <CardContent className="pt-4">
                <Text type={TextTypes.Body7} color="destructive">
                  {actionError}
                </Text>
              </CardContent>
            </Card>
          ) : null}

          {isLoading || (loadedOffset !== offset && !current) ? (
            <div className="flex h-40 items-center justify-center">
              <LoadingSpinner />
            </div>
          ) : loadError ? (
            <Card className="border-destructive/30 bg-destructive/5">
              <CardHeader>
                <CardTitle className="text-base">Could not load action tasks</CardTitle>
                <CardDescription>Reload the page or try again in a moment.</CardDescription>
              </CardHeader>
            </Card>
          ) : !current ? (
            <Card className="border-dashed border-border/70 bg-muted/30">
              <CardHeader>
                <CardTitle className="text-lg">You&apos;re all caught up</CardTitle>
                <CardDescription>No interactions currently require your action.</CardDescription>
              </CardHeader>
            </Card>
          ) : (
            <div className="space-y-3">
              <div className="flex items-center justify-between">
                <Text type={TextTypes.Body7} color="muted">
                  Task {Math.min(loadedOffset + safeIndex + 1, Math.max(total, 1))} / {total}
                </Text>
                {total > 1 ? (
                  <Button type="button" size="sm" variant="ghost" onClick={skipTask}>
                    Next task
                  </Button>
                ) : null}
              </div>

              <div className="relative pb-3">
                {peeks[1] ? (
                  <div className="pointer-events-none absolute inset-0 translate-y-3 scale-[0.97] rounded-xl border border-border/50 bg-card/50" />
                ) : null}
                {peeks[0] ? (
                  <div className="pointer-events-none absolute inset-0 translate-y-1.5 scale-[0.985] rounded-xl border border-border/60 bg-card/70" />
                ) : null}
                <div className="relative z-10">
                  <TaskCard
                    task={current}
                    selfUUID={selfUser?.uuid}
                    busy={busy}
                    onResolved={markResolved}
                    onError={setActionError}
                    onOpen={openChat}
                    onSkip={skipTask}
                    onDismiss={dismissTask}
                  />
                </div>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}
