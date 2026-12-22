import { memo, useState } from "react";
import { Pin } from "lucide-react";
import { cn } from "../../lib/utils";
import { OnlineIndicator } from "./OnlineIndicator";
import { ChatSettings } from "./ChatSettings";
import { TypewriterLabel } from "./TypewriterLabel";
import { Card } from "../card";
import { Button } from "../button";
import { Text, TextTypes } from "../text";

function DotsHorizontal({ className }: { className?: string }) {
  return (
    <svg
      className={className ?? "size-4 text-muted-foreground"}
      width="20"
      height="20"
      viewBox="0 0 20 20"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
    >
      <path
        d="M5 10C5 10.8284 4.32843 11.5 3.5 11.5C2.67157 11.5 2 10.8284 2 10C2 9.17157 2.67157 8.5 3.5 8.5C4.32843 8.5 5 9.17157 5 10ZM11.5 10C11.5 10.8284 10.8284 11.5 10 11.5C9.17157 11.5 8.5 10.8284 8.5 10C8.5 9.17157 9.17157 8.5 10 8.5C10.8284 8.5 11.5 9.17157 11.5 10ZM17.5 11.5C18.3284 11.5 19 10.8284 19 10C19 9.17157 18.3284 8.5 17.5 8.5C16.6716 8.5 16 9.17157 16 10C16 10.8284 16.6716 11.5 17.5 11.5Z"
        fill="currentColor"
        fillRule="evenodd"
        clipRule="evenodd"
      />
    </svg>
  );
}

export function ChatItem({
  chat,
  isSelected = false,
  onDeleted,
}: {
  chat: {
    uuid: string;
    partner?: { first_name?: string; second_name?: string; is_bot?: boolean; is_online?: boolean };
    settings?: { title?: string };
    newest_message?: { text?: string };
    pinned?: boolean;
  };
  isSelected?: boolean;
  onDeleted?: (chatUUID: string) => void;
}) {
  const [settingsOpen, setSettingsOpen] = useState(false);
  const title = chat?.settings?.title
    ? chat.settings.title
    : `${chat.partner?.first_name ?? ""} ${chat.partner?.second_name ?? ""}`.trim();

  return (
    <ChatSettings chat={chat} open={settingsOpen} setOpen={setSettingsOpen} onDeleted={onDeleted}>
      {({ Trigger }) => (
        <Card
          className={cn(
            "chat-list-row",
            settingsOpen && "pointer-events-none",
            isSelected && "chat-list-row--selected"
          )}
          onClick={() => {
            if (!settingsOpen) {
              // TODO: navigate
            }
          }}
        >
          <div className="relative px-2 py-1.5">
            <div className="flex items-start gap-2 pr-8">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <Text type={TextTypes.Body6} tag="span" bold className="truncate">
                    <TypewriterLabel text={title} />
                  </Text>
                  {!chat?.partner?.is_bot ? (
                    <OnlineIndicator isOnline={chat?.partner?.is_online ?? false} />
                  ) : null}
                </div>
                <Text type={TextTypes.Body7} color="muted" className="truncate">
                  {chat.newest_message?.text}
                </Text>
              </div>
            </div>
            <div className="absolute right-1 top-1/2 -translate-y-1/2">
              <Trigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="size-7 shrink-0"
                  onClick={(event) => event.stopPropagation()}
                  aria-label="Chat settings"
                >
                  <DotsHorizontal />
                </Button>
              </Trigger>
            </div>
          </div>
        </Card>
      )}
    </ChatSettings>
  );
}

export type ChatState = "idle" | "active" | "finished" | "failed" | "needs_confirmation";

const CHAT_STATE_DOT_CLASSES: Record<ChatState, string> = {
  idle: "",
  active: "bg-yellow-400 chat-state-dot--glow",
  finished: "bg-green-500",
  failed: "bg-red-500",
  needs_confirmation: "bg-blue-500",
};

const CHAT_STATE_DOT_LABELS: Record<ChatState, string> = {
  idle: "",
  active: "Bot interaction running",
  finished: "AI completion done",
  failed: "Error occurred in the interaction",
  needs_confirmation: "User confirmation required",
};

export const ChatStateDot = memo(function ChatStateDot({
  state,
  tracked = false,
  loading = false,
}: {
  state?: string
  // `tracked` marks a chat that will carry a state indicator (an automated /
  // bot chat). Its dot slot is always reserved – even while the state is still
  // loading or resolves to idle – so the row does not shift sideways when the
  // batch state request lands (ci#579).
  tracked?: boolean
  loading?: boolean
}) {
  if (!tracked) {
    return null
  }
  const knownState = (Object.keys(CHAT_STATE_DOT_CLASSES) as ChatState[]).includes(state as ChatState)
    ? (state as ChatState)
    : "idle";
  const dotClasses = CHAT_STATE_DOT_CLASSES[knownState];
  // An unresolved state during the initial fetch renders a pulsing placeholder
  // in the reserved slot; a resolved idle state leaves the slot empty.
  const placeholder = loading && !dotClasses;
  if (!dotClasses && !placeholder) {
    return <span className="chat-state-dot size-2 shrink-0 rounded-full" aria-hidden="true" />;
  }
  return (
    <span
      aria-label={dotClasses ? CHAT_STATE_DOT_LABELS[knownState] : undefined}
      title={dotClasses ? CHAT_STATE_DOT_LABELS[knownState] : undefined}
      aria-hidden={dotClasses ? undefined : "true"}
      data-chat-state-placeholder={placeholder ? "true" : undefined}
      className={cn(
        "chat-state-dot size-2 shrink-0 rounded-full",
        dotClasses,
        placeholder && "animate-pulse bg-muted-foreground/30",
      )}
    />
  );
});

export const ChatItemCompact = memo(function ChatItemCompact({
  chat = null,
  isSelected = false,
  navigateTo = () => {},
  state,
  stateTracked = false,
  stateLoading = false,
  tags,
  onDeleted,
}: {
  chat: {
    uuid?: string;
    settings?: { title?: string };
    latest_message?: { text?: string };
    pinned?: boolean;
  } | null;
  isSelected?: boolean;
  navigateTo: (to: string) => void;
  state?: string;
  stateTracked?: boolean;
  stateLoading?: boolean;
  tags?: string[];
  onDeleted?: (chatUUID: string) => void;
}) {
  const [settingsOpen, setSettingsOpen] = useState(false);
  const title = chat?.settings?.title?.trim();
  const content = chat?.latest_message?.text || "No messages yet";
  const visibleTags = (tags ?? []).filter((tag) => tag.trim().length > 0);
  const shownTags = visibleTags.slice(0, 3);
  const hiddenTagCount = visibleTags.length - shownTags.length;

  return (
    <ChatSettings chat={chat} open={settingsOpen} setOpen={setSettingsOpen} onDeleted={onDeleted}>
      {({ Trigger }) => (
        <Card
          data-chat-uuid={chat?.uuid}
          className={cn(
            "chat-list-row",
            settingsOpen && "pointer-events-none",
            isSelected && "chat-list-row--selected"
          )}
          onClick={() => {
            if (!settingsOpen && chat?.uuid) {
              navigateTo(`/chat/${chat.uuid}`);
            }
          }}
        >
          <div className="relative flex items-center gap-2 px-2 py-1.5">
            <ChatStateDot state={state} tracked={stateTracked} loading={stateLoading} />
            <div className="min-w-0 flex-1 pr-8">
              {/* Keep the label component mounted while the chat is unlabeled so
                  a label that arrives later (e.g. from the internal-automations
                  chat-labeling bot) animates in instead of mounting settled. */}
              <div className={cn("flex items-center gap-1", !title && "hidden")}>
                {chat?.pinned ? <Pin className="size-3 shrink-0 text-primary" aria-hidden="true" /> : null}
                <Text type={TextTypes.Body6} tag="span" bold className="block min-w-0 truncate">
                  <TypewriterLabel text={title ?? ""} />
                </Text>
              </div>
              {title ? (
                <Text type={TextTypes.Body7} color="muted" className="block truncate">
                  {content}
                </Text>
              ) : (
                <Text type={TextTypes.Body6} tag="span" className="block min-w-0 truncate">
                  {content}
                </Text>
              )}
            </div>
            {shownTags.length > 0 ? (
              <div className="pointer-events-none absolute right-8 top-1 flex max-w-[60%] flex-nowrap items-center justify-end gap-1 overflow-hidden">
                {shownTags.map((tag) => (
                  <span
                    key={tag}
                    className="inline-block min-w-0 shrink truncate rounded-full border border-border/70 bg-secondary px-1.5 py-0 text-[8px] font-medium uppercase leading-4 tracking-wide text-muted-foreground"
                  >
                    {tag}
                  </span>
                ))}
                {hiddenTagCount > 0 ? (
                  <span className="shrink-0 text-[8px] leading-4 text-muted-foreground">+{hiddenTagCount}</span>
                ) : null}
              </div>
            ) : null}
            <div className="absolute right-1 top-1/2 -translate-y-1/2">
              <Trigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="size-7 shrink-0"
                  onClick={(event) => event.stopPropagation()}
                  aria-label="Chat settings"
                >
                  <DotsHorizontal />
                </Button>
              </Trigger>
            </div>
          </div>
        </Card>
      )}
    </ChatSettings>
  );
});
