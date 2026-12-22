import useSWR, { mutate } from "swr"
import { MessageItem } from "./MessageItem"
import { startStreamingSnapshotPoll } from "./streamingSnapshotPollLoop"
import React, { useEffect, useState, useRef, forwardRef, useCallback, type ReactNode } from 'react';
import { CollapseIndicator } from "../CollapseIndicator";
import { usePartialMessageStore } from "./PartialMessages";
import { useAddPartialMessage, usePartialMessage, useRemovePartialMessage } from "./PartialMessages.selectors";
import { createScrollPin } from "./scrollPin";
import { shouldApplyStreamingSnapshot, streamingSnapshotPayload } from "./streamingHydration";
import { useSidePanelCollapse } from "./ChatBase";
import { BotDisplay, Button, DropdownMenuItem, MessageInputWithFiles, Text, TextTypes } from "@open-chat-go/ui";
import { InteractionChatInfo } from "./InteractionChatInfo";
import { resolveChatUIExtensionForChat, type ChatUIContext, type ChatUISendPayload } from "./chat-ui/index";
import { buildChatRunCommand } from "../../lib/open-chat-run";
import { TranscriptHistory } from "./TranscriptHistory";
import { MessageInputOptionsMenuItems } from "./MessageInputOptionsButton";
import { APIRequestError, fetcher, cn } from "../../lib/utils";
import { revalidateChatData } from "../../lib/chat-cache";
import { WEBSOCKET_RECONNECTED_EVENT } from "../../lib/websocket";
import { chatDiagnostics, isDocumentHidden } from "./chat-diagnostics";
import {
    buildSendMessageBody,
    type BotReplyDeliveryMode,
} from "../../../lib/delivery-mode";
import { useBreakpoint } from "../utils";
import { navigate } from "vike/client/router";
import { Mic } from "lucide-react";
import { PullToRefresh } from "../PullToRefresh";
import { Skeleton } from "../../../components/skeleton";
import {
    INTERACTION_STATUS_POST_SEND_FAST_WINDOW_MS,
    interactionStatusRefreshInterval,
    type InteractionStatusLike,
} from "./interactionStatusPolling";
import {
    isInteractionStartPartialMessage,
    isInteractionStartPendingMessage,
    resolveChatTurnStatus,
} from "../../lib/status-indicator";

const ScrollButton = React.memo(({ scrollRef }: { scrollRef: React.RefObject<HTMLDivElement> }) => {
    const [shouldShow, setShouldShow] = useState(false);
    const scrollTimeoutRef = useRef<NodeJS.Timeout | null>(null);

    const scrollToBottom = () => {
        if (scrollRef.current) {
            const scrollElement = scrollRef.current;
            const maxScroll = scrollElement.scrollHeight - scrollElement.clientHeight;
            scrollElement.scrollTo({
                top: maxScroll,
                behavior: 'smooth'
            });
        }
    };

    const handleScroll = useCallback(() => {
        if (!scrollRef.current) return;
        
        if (scrollTimeoutRef.current) {
            clearTimeout(scrollTimeoutRef.current);
        }
        
        scrollTimeoutRef.current = setTimeout(() => {
            const { scrollTop, scrollHeight, clientHeight } = scrollRef.current!;
            const distance = Math.abs(scrollHeight - clientHeight - scrollTop);
            setShouldShow(distance >= 150);
        }, 100);
    }, []);

    useEffect(() => {
        const scrollElement = scrollRef.current;
        if (!scrollElement) return;
        // ci#1280: a hidden tab cannot be scrolled by the user, so the scroll
        // listener (and its debounce timer) is detached while the document is
        // hidden and re-attached on the next visibility change.
        const sync = () => {
            if (typeof document === "undefined") return;
            if (document.hidden) {
                scrollElement.removeEventListener('scroll', handleScroll);
                if (scrollTimeoutRef.current) {
                    clearTimeout(scrollTimeoutRef.current);
                    scrollTimeoutRef.current = null;
                }
                return;
            }
            scrollElement.removeEventListener('scroll', handleScroll);
            scrollElement.addEventListener('scroll', handleScroll);
        };
        sync();
        document.addEventListener("visibilitychange", sync);
        return () => {
            document.removeEventListener("visibilitychange", sync);
            scrollElement.removeEventListener('scroll', handleScroll);
        };
    }, [handleScroll]);

    useEffect(() => {
        return () => {
            if (scrollTimeoutRef.current) {
                clearTimeout(scrollTimeoutRef.current);
            }
        };
    }, []);

    return (
        <button 
            onClick={scrollToBottom}
            className={`fixed bottom-36 right-8 bg-primary text-primary-foreground hover:bg-primary/90 rounded-full p-3 shadow-lg transition-all duration-300 transform ${
                shouldShow ? 'opacity-100 pointer-events-auto translate-y-0' : 'opacity-0 pointer-events-none translate-y-4'
            }`}
        >
            <svg className="w-6 h-6" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M19 14l-7 7m0 0l-7-7m7 7V3" />
            </svg>
        </button>
    );
});

export function MessagesScroll({ 
    chatUUID,
    user,
    hideInput = false,
    footerSlot = null,
    messages,
    chat,
    mutateMessages,
    onRefresh,
    onMessageSent,
}: {
    messages: any,
    chat: any,
    chatUUID: string | null,
    user: any,
    hideInput: boolean;
    footerSlot?: ReactNode;
    mutateMessages: any;
    onRefresh?: () => void | Promise<unknown>;
    /** Fired after a message was accepted, so the parent can re-accelerate its status poll. */
    onMessageSent?: () => void;
}) {
    const [text, setText] = useState("");
    // Narrow selectors only: `usePartialMessageStore()` (whole store) re-rendered
    // this view on every streamed delta of every chat. A per-chat selector keeps
    // a delta to chat B from touching chat A's transcript at all.
    const partialMessage = usePartialMessage(chatUUID ?? undefined);
    const removePartialMessage = useRemovePartialMessage();
    const addPartialMessage = useAddPartialMessage();
    const [isSendingMessage, setIsSendingMessage] = useState(false)
    // ci#1760: a message sent into a chat whose interaction_start pipeline has
    // not completed yet is held by the server (hidden from the transcript) and
    // released only after the startup rows. Keep the optimistic bubble locally
    // as pending instead of prepending it into the persisted transcript, so the
    // startup tool rows always stay before the user message.
    const [pendingStartupMessages, setPendingStartupMessages] = useState<any[]>([])

    const scrollRef = useRef<HTMLDivElement>(null) as React.RefObject<HTMLDivElement>;
    const inputRef = useRef<HTMLTextAreaElement>(null);
    // Only keep the viewport pinned to the newest message while the user is
    // already at the bottom. Once they scroll up to read older messages we stop
    // forcing them back down as new streamed content arrives.
    const shouldAutoScrollRef = useRef(true);
    const AUTO_SCROLL_THRESHOLD = 150;
    
    const shouldLoadIntegrations = Boolean(chatUUID && chat?.partner?.is_automated);

    // Hydrate a mid-stream snapshot after a page reload: while a bot reply is
    // still streaming, the DB keeps a throttled snapshot so progress is not
    // lost when the client reconnects.
    const hydrateStreamingSnapshot = useCallback(async () => {
        if (!chatUUID) return;
        try {
            const res = await fetch(`/api/v1/chats/${chatUUID}/messages/streaming`, {
                credentials: "include",
            });
            if (res.status === 204 || !res.ok) return;
            const snapshot = await res.json();
            if (!snapshot?.session_id) return;
            const existing = usePartialMessageStore.getState().partialMessages[chatUUID];
            // ci#1272: apply a snapshot exactly once. A bubble that already
            // covers this session at this `seq` is left alone (re-applying it is
            // what duplicated the in-flight text), a new session or a higher
            // `seq` replaces the bubble, and a stale snapshot is dropped.
            if (!shouldApplyStreamingSnapshot(existing, snapshot)) return;
            const payload = streamingSnapshotPayload(snapshot);
            addPartialMessage(chatUUID, {
                ...payload,
                meta_data: { partial_phase: "responding" },
            }, snapshot.session_id);
        } catch {
            // Hydration is best-effort only.
        }
    }, [chatUUID, addPartialMessage]);

    // ci#1272 acceptance 3: if the socket is down (or never connected) when
    // the page loads, no deltas arrive and the rehydrated bubble would freeze.
    // While a partial bubble for this chat is still in flight, poll the
    // persisted snapshot every 3 s and refresh the transcript with it, then
    // stop as soon as the bubble is gone (final message landed) or the tick
    // budget (~5 min) is used up. Re-hydrating is idempotent:
    // `shouldApplyStreamingSnapshot` drops snapshots that are not newer, so
    // live text is never rolled back.
    useEffect(() => {
        if (!chatUUID) return undefined;
        const MAX_POLL_TICKS = 100;
        let ticks = 0;
        const loop = startStreamingSnapshotPoll<null>({
            isActive: () =>
                ticks < MAX_POLL_TICKS &&
                Boolean(
                    usePartialMessageStore.getState().partialMessages[chatUUID],
                ),
            fetchSnapshot: async () => {
                ticks += 1;
                await hydrateStreamingSnapshot();
                // Pick up the final persisted message without a manual reload.
                void mutateMessages?.();
                return null;
            },
            applySnapshot: () => undefined,
        });
        return () => loop.stop();
    }, [chatUUID, hydrateStreamingSnapshot, mutateMessages]);

    // ci#1105: a reconnected socket cannot replay frames emitted while it was
    // down. Re-fetch the streaming snapshot and the transcript so a tab that
    // lost the socket catches up instead of rendering a stale partial reply.
    useEffect(() => {
        if (typeof window === "undefined") return;
        const onReconnected = () => {
            chatDiagnostics.record("socket:reconnect");
            void hydrateStreamingSnapshot();
            void mutateMessages();
        };
        window.addEventListener(WEBSOCKET_RECONNECTED_EVENT, onReconnected);
        return () => window.removeEventListener(WEBSOCKET_RECONNECTED_EVENT, onReconnected);
    }, [hydrateStreamingSnapshot, mutateMessages]);

    const { data: integrations, mutate: mutateIntegrations } = useSWR<{ rows?: Array<{ name: string }> }>(
        shouldLoadIntegrations ? "/api/v1/integrations/list" : null,
        fetcher,
    );
    const isVoiceIntegrationEnabled = Boolean(
        integrations?.rows?.some((integration) => integration.name === "voice")
    );
    const { isSm } = useBreakpoint("sm");
    const leftPannelCollapsed = useSidePanelCollapse(state => state.isCollapsed);
    const onToggleCollapse = useSidePanelCollapse(state => state.toggle);
    const onSidebarButtonClick = isSm ? onToggleCollapse : () => navigate("/chat");

    // Track whether the user is parked at the bottom. This runs on every scroll
    // (including programmatic ones) so the pin state always reflects where the
    // viewport actually is.
    const handleMessagesScroll = useCallback(() => {
        const scrollElement = scrollRef.current;
        if (!scrollElement) return;
        const distance = Math.abs(
            scrollElement.scrollHeight - scrollElement.clientHeight - scrollElement.scrollTop,
        );
        shouldAutoScrollRef.current = distance < AUTO_SCROLL_THRESHOLD;
    }, []);

    // Native pull-to-refresh: reload the page's own fetches (message list and the
    // integration catalog) on top of the parent's chat/user/status reload.
    const handlePullRefresh = useCallback(async () => {
        await Promise.all([
            onRefresh?.(),
            mutateMessages(),
            mutateIntegrations(),
        ]);
    }, [onRefresh, mutateMessages, mutateIntegrations]);

    // Re-pin to the bottom whenever a different chat is opened.
    useEffect(() => {
        shouldAutoScrollRef.current = true;
        setPendingStartupMessages([]);
    }, [chatUUID]);

    // Reconcile the optimistic pending startup bubbles with the persisted
    // transcript: the server broadcasts a new_message when the message is
    // promoted (same UUID), and a failed startup surfaces an error row/state.
    // Clearing on those existing events avoids any timer/poll.
    useEffect(() => {
        if (pendingStartupMessages.length === 0) return;
        const rows = messages?.rows ?? [];
        const visibleUUIDs = new Set(rows.map((row: any) => row?.uuid).filter(Boolean));
        const failed =
            rows.length > 0 && rows[0]?.meta_data?.error === true
                ? true
                : (chat as any)?.status?.state === "failed";
        setPendingStartupMessages((prev) => {
            if (failed) return prev.length === 0 ? prev : [];
            const next = prev.filter((msg) => !visibleUUIDs.has(msg.uuid));
            return next.length === prev.length ? prev : next;
        });
    }, [messages, chat, pendingStartupMessages.length]);

    const visibleRows = messages?.rows ?? [];
    const visibleRowUUIDs = new Set(visibleRows.map((row: any) => row?.uuid).filter(Boolean));
    const visiblePendingStartupMessages = pendingStartupMessages.filter(
        (msg) => !visibleRowUUIDs.has(msg.uuid),
    );
    // The server streams interaction_start progress through the same partial
    // channel as a model reply, but every startup step is also persisted as an
    // audit row (folded into one tool-call group by the transcript). Hide the
    // partial startup bubble so the calls are never rendered twice; the
    // persisted rows update over new_message as each step starts/finishes.
    const isInteractionStartPartial = isInteractionStartPartialMessage(partialMessage);
    const renderedPartialMessage = isInteractionStartPartial ? null : partialMessage;

    // One rAF-coalesced pin for the whole transcript. A streamed reply produces
    // dozens of state updates per second; a scroll write per update forces a
    // layout flush each time. Scheduling at most one write per animation frame
    // keeps streaming smooth, and nothing is scheduled while the user has
    // scrolled away from the bottom, so reading history is never interrupted.
    const scrollPinRef = useRef<ReturnType<typeof createScrollPin> | null>(null);
    if (scrollPinRef.current === null) {
        scrollPinRef.current = createScrollPin({
            getElement: () => scrollRef.current,
            shouldPin: () => shouldAutoScrollRef.current,
        });
    }

    useEffect(() => {
        // ci#1280: no layout work for a tab nobody sees; the pin resumes on the
        // next visibility change (and the buffered deltas are applied then).
        if (isDocumentHidden()) return;
        scrollPinRef.current?.schedule();
    }, [messages, partialMessage]);

    useEffect(() => {
        if (typeof document === "undefined") return;
        const onVisible = () => {
            if (!isDocumentHidden()) scrollPinRef.current?.schedule();
        };
        document.addEventListener("visibilitychange", onVisible);
        return () => document.removeEventListener("visibilitychange", onVisible);
    }, []);

    useEffect(() => () => scrollPinRef.current?.cancel(), []);

    const onSendMessage = async (
        payload?: ChatUISendPayload | Array<{ file_id: string; display_name?: string }>,
        deliveryMode?: BotReplyDeliveryMode,
    ) => {
        // ci#656: normalise into an explicit shape (the union is narrowed here,
        // once) and let the shared helper decide which fields go on the wire.
        // The explicit `deliveryMode` argument wins; a chat UI extension may
        // still carry one inside its `ChatUISendPayload`.
        const normalized = Array.isArray(payload)
            ? { text, attachments: payload, toolInit: undefined, deliveryMode: undefined }
            : {
                  text: payload?.text ?? text,
                  toolInit: payload?.tool_init,
                  attachments: payload?.attachments,
                  deliveryMode: payload?.delivery_mode,
              };

        const messageData = buildSendMessageBody({
            text: normalized.text?.trim(),
            attachments: normalized.attachments,
            toolInit: normalized.toolInit,
            deliveryMode: deliveryMode ?? normalized.deliveryMode,
        });

        if (!messageData.text && !messageData.attachments) return;

        chatDiagnostics.record(`send chat=${chatUUID ?? "?"} chars=${(normalized.text ?? "").length}`);

        setIsSendingMessage(true);
        try {
            const response = await fetch(`/api/v1/chats/${chatUUID}/messages/send`, {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify(messageData)
            });

            if (!response.ok) {
                const errorText = await response.text();
                console.error('Failed to send message:', errorText);
                return;
            }

            const newMessage = await response.json();
            
            // Ensure the new message has the correct structure for the mutation
            const messageWithAttachments = {
                ...newMessage,
                meta_data: newMessage.meta_data || {}
            };
            
            // Sending a message always snaps the viewport back to the bottom.
            shouldAutoScrollRef.current = true;
            if (isInteractionStartPendingMessage(messageWithAttachments)) {
                // The server holds the message hidden until interaction_start
                // completed; render it as pending after the startup rows and
                // let the websocket new_message (or failure row) reconcile it.
                setPendingStartupMessages((prev) => [...prev, messageWithAttachments]);
            } else {
                mutateMessages({
                    ...messages,
                    rows: [messageWithAttachments, ...(messages?.rows ?? [])]
                }, false);
            }

            // The new user message changes the sidebar preview and moves the
            // chat into the active state; refresh the derived caches so the
            // list and state dots update without waiting for the next poll.
            void revalidateChatData(chatUUID);

            // ci#1089: the status poll may be backed off (the previous turn
            // finished), so re-accelerate it instead of missing this turn's
            // active -> inactive edge.
            onMessageSent?.();
            
            // Clear input after successful send
            setText('');
        } catch (error) {
            console.error('Error sending message:', error);
        } finally {
            setIsSendingMessage(false);
        }
    };

    const onStopBotResponse = () => {
        fetch(`/api/v1/chats/${chatUUID}/signals/interrupt`, {
            method: "POST",
        })
    }
    
    // One in-place status widget for the opening of a bot turn: the chat-level
    // queue/booting lifecycle and an empty in-flight partial message are merged
    // into a SINGLE placeholder row, so a "queued" bubble and a "booting"
    // bubble can never be rendered side by side. Once the turn produces content
    // the placeholder resolves to null and the row disappears.
    const partialQueuePending =
        (renderedPartialMessage as any)?.meta_data?.queue_state === "queued" ||
        String((renderedPartialMessage as any)?.uuid ?? "").startsWith("queued_");
    // While interaction_start is running (pending user bubble and/or the hidden
    // startup partial), the persisted startup tool group is the only status
    // surface: do not stack a second "booting"/"queued" placeholder below it.
    const suppressTurnStatus =
        isInteractionStartPartial || visiblePendingStartupMessages.length > 0;
    const turnStatus =
        chatUUID && chat && user && !suppressTurnStatus
            ? resolveChatTurnStatus({
                  isActive: Boolean((chat as any)?.status?.is_active),
                  source: (chat as any)?.status?.source ?? null,
                  state: (chat as any)?.status?.state ?? null,
                  queuePendingMessage: Boolean(partialQueuePending),
                  hasText: (renderedPartialMessage?.text?.length ?? 0) > 0,
                  hasThoughts: (renderedPartialMessage?.thoughts?.length ?? 0) > 0,
                  toolCallCount: renderedPartialMessage?.tool_calls?.length ?? 0,
              })
            : null;
    const statusPlaceholder = turnStatus
        ? {
              kind: turnStatus.kind,
              message: {
                  uuid: `status_${chatUUID}`,
                  text: "",
                  thoughts: [],
                  meta_data:
                      turnStatus.kind === "queued"
                          ? { queue_state: "queued", finished: false }
                          : { finished: false },
                  tool_calls: [],
                  is_generating: true,
              },
          }
        : null;
    const hasPartialMessage = chatUUID ? (
        (renderedPartialMessage?.text?.length ?? 0) > 0 ||
        (renderedPartialMessage?.thoughts?.length ?? 0) > 0 ||
        (renderedPartialMessage?.tool_calls?.length ?? 0) > 0
    ) : false;

    const isBotResponding =
        hasPartialMessage ||
        isInteractionStartPartial ||
        Boolean((chat as any)?.status?.is_active) ||
        visiblePendingStartupMessages.length > 0;

    const chatUIContext: ChatUIContext = {
        chatUUID,
        chat,
        user,
        messages,
        status: (chat as any)?.status ?? null,
        isBotResponding,
        stopBotResponse: onStopBotResponse,
        contact: null,
        selectedModel: "",
        selectedModelConfig: {},
        onSendMessage: (payload) => {
            void onSendMessage(payload);
        },
        isLoading: isSendingMessage,
        navigateTo: (to) => navigate(to),
    };
    // chat_backend selects the chat UI extension; legacy chats stored the chat
    // backend name in backend, so fall back to it. An extension may also match
    // by predicate for chats that never set a chat_backend key.
    const uiExtension = resolveChatUIExtensionForChat({
        chatBackend: chat?.config?.chat_backend ?? chat?.config?.backend,
        chat,
    });

    const renderMessages = () => {
        if (!messages || !chat || !user) {
            return <MessagesSkeleton />;
        }

        if ((messages.rows?.length || 0) === 0) {
            if (statusPlaceholder || visiblePendingStartupMessages.length > 0) {
                return null;
            }
            return (
                <div className="mx-auto my-6 w-full max-w-2xl">
                    <div className="rounded-2xl border border-border/70 bg-card/80 px-5 py-6 text-center shadow-sm">
                        <Text type={TextTypes.Heading6} tag="h2" bold>
                            There are no messages in this chat yet
                        </Text>
                        <Text type={TextTypes.Body6} color="muted" className="mt-2">
                            Send the first message to begin chatting.
                        </Text>
                    </div>
                </div>
            );
        }

        // The nodes are computed (and cache-hit) inside the memoised history
        // list, so a delta re-render does not rebuild the transcript here.
        return (
            <TranscriptHistory
                rows={messages.rows}
                chat={chat}
                chatUUID={chatUUID || undefined}
                userUUID={user?.uuid}
                groupConsecutive={Boolean(uiExtension?.groupConsecutiveMessages)}
                suppressConfirmableEvents={Boolean(uiExtension?.inlineConfirmableActions)}
                interactionState={(chat as any)?.status?.state}
            />
        );
    };
    return (
        <div className="chat-messages-column">
            <div className="chat-details-region">
                {uiExtension?.ChatDetails ? (
                    <uiExtension.ChatDetails
                        ctx={chatUIContext}
                        showMobileHeaderControls={Boolean(isSm && chat?.chat_type === "interaction")}
                        leftPannelCollapsed={leftPannelCollapsed}
                        onToggleSidebar={onSidebarButtonClick}
                    />
                ) : (
                    <InteractionChatInfo
                        chat={chat}
                        user={user}
                        showMobileHeaderControls={Boolean(isSm && chat?.chat_type === "interaction")}
                        leftPannelCollapsed={leftPannelCollapsed}
                        onToggleSidebar={onSidebarButtonClick}
                    />
                )}
            </div>
            <PullToRefresh
                onRefresh={handlePullRefresh}
                scrollRef={scrollRef}
                scrollClassName="scrollbar-hidden flex min-h-0 flex-1 flex-col gap-3 overflow-x-hidden overflow-y-auto px-2 pb-3 pt-12 md:px-4 md:pb-4"
                scrollProps={{
                    onScroll: handleMessagesScroll,
                    style: {
                        paddingBottom: "calc(0.75rem + var(--openchat-safe-bottom, 0px))",
                    },
                }}
            >
                {renderMessages()}
                {chatUUID && chat && user && visiblePendingStartupMessages.map((pendingMsg) => (
                    <MessageItem
                        key={`pending_startup_${pendingMsg.uuid}`}
                        message={{
                            ...pendingMsg,
                            meta_data: {
                                ...(pendingMsg.meta_data || {}),
                                interaction_start_pending: true,
                            },
                        }}
                        chat={chat}
                        chatUUID={chatUUID || undefined}
                        selfIsSender={true}
                        isBotChat={true}
                        interactionState={(chat as any)?.status?.state}
                    />
                ))}
                {chatUUID && chat && user && statusPlaceholder && (
                    <MessageItem
                        key={`status_${chatUUID}`}
                        message={statusPlaceholder.message}
                        chat={chat}
                        chatUUID={chatUUID || undefined}
                        selfIsSender={false}
                        isBotChat={true}
                        interactionState={(chat as any)?.status?.state}
                    />
                )}
                {chatUUID && chat && user && !statusPlaceholder && renderedPartialMessage && (
                    <MessageItem 
                        key={`msg_${chatUUID}`} 
                        message={{
                            uuid: `partial_${chatUUID}`,
                            text: renderedPartialMessage.text || '',
                            thoughts: renderedPartialMessage.thoughts || [],
                            meta_data: renderedPartialMessage.meta_data,
                            tool_calls: renderedPartialMessage.tool_calls,
                            is_generating: renderedPartialMessage.meta_data?.finished !== true
                        }} 
                        chat={chat} 
                        chatUUID={chatUUID || undefined}
                        selfIsSender={
                            renderedPartialMessage.meta_data?.partial_sender === "user"
                                ? true
                                : Boolean((chat as any)?.sender_uuid && user?.uuid === (chat as any).sender_uuid)
                        } 
                        isBotChat={true} 
                        interactionState={(chat as any)?.status?.state}
                    />
                )}
            </PullToRefresh>
            <ScrollButton scrollRef={scrollRef} />
            {!hideInput &&
                (() => {
                    const input = uiExtension?.MessageInput;
                    const isPreStart = input?.isPreStart(chatUIContext) ?? false;
                    const PreStartComponent = isPreStart ? input?.PreStart : undefined;
                    const ActiveComponent = !isPreStart ? input?.Active : undefined;
                    if (PreStartComponent) {
                        return (
                            <PreStartComponent ctx={chatUIContext} text={text} setText={setText} />
                        );
                    }
                    if (ActiveComponent) {
                        return (
                            <ActiveComponent ctx={chatUIContext} text={text} setText={setText} />
                        );
                    }
                    return (
                        <MessageInputWithFiles
                            text={text}
                            setText={setText}
                            isLoading={isSendingMessage}
                            isBotResponding={isBotResponding}
                            stopBotResponse={onStopBotResponse}
                            onSendMessage={onSendMessage}
                            ref={inputRef}
                            botConfig={chat?.config}
                            footerMenuItems={
                                <>
                                    {isVoiceIntegrationEnabled ? (
                                        <DropdownMenuItem
                                            onClick={() => {
                                                if (!chatUUID) {
                                                    return;
                                                }
                                                navigate(`/integrations/voice/chat/${encodeURIComponent(chatUUID)}`);
                                            }}
                                            className="gap-2"
                                        >
                                            <Mic className="size-4" />
                                            Voice session
                                        </DropdownMenuItem>
                                    ) : null}
                                    {chat?.partner?.is_automated || chat?.partner?.is_bot ? (
                                        <MessageInputOptionsMenuItems
                                            getCommand={() => buildChatRunCommand(chat, text)}
                                        />
                                    ) : null}
                                </>
                            }
                        />
                    );
                })()}
            {hideInput && footerSlot}
        </div>
    );
}


type AdminViewParticipant = {
    uuid?: string;
    name?: string;
    username?: string;
    is_automated?: boolean;
};

// pickImpersonationTarget returns the participant an admin should impersonate to
// act on another user's chat: the non-automated participant that is not the
// acting admin, falling back to any non-admin participant.
function pickImpersonationTarget(
    adminView: { user1?: AdminViewParticipant; user2?: AdminViewParticipant } | undefined,
    selfUUID?: string,
): AdminViewParticipant | undefined {
    if (!adminView) {
        return undefined;
    }
    const participants = [adminView.user1, adminView.user2].filter(
        (participant): participant is AdminViewParticipant => Boolean(participant?.uuid),
    );
    const notSelf = participants.filter((participant) => participant.uuid !== selfUUID);
    const humans = notSelf.filter((participant) => !participant.is_automated);
    return humans[0] ?? notSelf[0];
}

// AdminImpersonateButton lets an admin assume the identity of a chat
// participant directly from the admin-view bar, so they can resolve that
// user's pending confirmation as the user. It is only rendered when the
// account-management integration (which owns the impersonation endpoints) is
// available.
function AdminImpersonateButton({
    target,
    chatUUID,
}: {
    target?: AdminViewParticipant;
    chatUUID: string | null;
}) {
    const { data: integrations } = useSWR<{ rows?: Array<{ name?: string }> }>(
        "/api/v1/integrations/list",
        fetcher,
        { revalidateOnFocus: false },
    );
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const accountManagementAvailable = Boolean(
        integrations?.rows?.some((integration) => integration.name === "account_management"),
    );
    if (!target?.uuid || !accountManagementAvailable) {
        return null;
    }

    const targetName = target.name || target.username || "user";
    const start = async () => {
        setBusy(true);
        setError(null);
        try {
            const response = await fetch(
                "/api/v1/integrations/account_management/impersonation/start",
                {
                    method: "POST",
                    credentials: "include",
                    headers: { "Content-Type": "application/json" },
                    body: JSON.stringify({ user_uuid: target.uuid }),
                },
            );
            if (!response.ok) {
                setError((await response.text()).trim() || "Failed to start impersonation.");
                return;
            }
            window.location.href = chatUUID ? `/chat/${chatUUID}` : "/chat";
        } catch (err) {
            setError(err instanceof Error ? err.message : "Failed to start impersonation.");
        } finally {
            setBusy(false);
        }
    };

    return (
        <span className="inline-flex flex-wrap items-center justify-center gap-2">
            <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 border-black/40 bg-transparent px-2.5 text-xs text-black hover:bg-black/10"
                disabled={busy}
                onClick={() => void start()}
            >
                {busy ? "Impersonating…" : `Impersonate ${targetName}`}
            </Button>
            {error ? <span className="text-xs font-medium text-red-800">{error}</span> : null}
        </span>
    );
}

const MAX_LOAD_RETRIES = 4;

// Placeholder bubbles shown while the chat/user/message fetches are in flight.
// The alternating side matches the real message layout so the composer and
// scroll position do not jump once the messages arrive.
const MessagesSkeleton = () => (
    <div className="flex w-full flex-col gap-3" aria-hidden="true">
        {Array.from({ length: 6 }).map((_, index) => {
            const isUser = index % 2 === 1;
            return (
                <div key={index} className={cn("flex w-full px-1", isUser ? "justify-end" : "justify-start")}>
                    <Skeleton
                        className={cn(
                            "rounded-2xl",
                            isUser ? "h-14 w-3/5" : "h-20 w-4/5",
                        )}
                    />
                </div>
            );
        })}
    </div>
);

export function MessagesView({ 
        chatUUID = null, 
        hideInput = false,
        footerSlot = null,
    }: {
        chatUUID: string | null,
        hideInput?: boolean,
        footerSlot?: ReactNode,
    }) {

    const { data: chat, error: chatError, mutate: reloadChat } = useSWR(`/api/v1/chats/${chatUUID}`, fetcher)
    const { data: messages, error: messagesError, mutate: mutateMessages } = useSWR(`/api/v1/chats/${chatUUID}/messages/list`, fetcher)
    const { data: user, error: userError, mutate: reloadUser } = useSWR(`/api/v1/user/self`, fetcher)
    const isAutomatedPartner = Boolean(chat?.partner?.is_automated || chat?.partner?.is_bot);
    const shouldPollStatus = Boolean(chatUUID && chat?.chat_type === "interaction" && isAutomatedPartner);
    // ci#1089: keep a long session cheap. The status poll used to run at the
    // live cadence (800ms) for the whole lifetime of the chat, and every tick
    // re-renders the whole transcript, so a coder session got slower the longer
    // it stayed open. Back off once the interaction finished and stop entirely
    // while the tab is hidden (SWR revalidates on focus).
    const [isDocumentHidden, setIsDocumentHidden] = useState<boolean>(
        () => typeof document !== "undefined" && document.hidden,
    );
    // Sending a message re-accelerates the poll for a bounded window: right
    // after a send the interaction has not flipped to active yet, so a
    // backed-off poll would miss the active window of a short turn.
    const [postSendFastUntil, setPostSendFastUntil] = useState(0);
    const onMessageSent = useCallback(() => {
        setPostSendFastUntil(Date.now() + INTERACTION_STATUS_POST_SEND_FAST_WINDOW_MS);
    }, []);
    useEffect(() => {
        if (typeof document === "undefined") {
            return;
        }
        const onVisibilityChange = () => setIsDocumentHidden(document.hidden);
        document.addEventListener("visibilitychange", onVisibilityChange);
        return () => document.removeEventListener("visibilitychange", onVisibilityChange);
    }, []);
    const { data: interactionStatus, mutate: mutateInteractionStatus } = useSWR<InteractionStatusLike>(
        shouldPollStatus ? `/api/v1/chats/${chatUUID}/status` : null,
        fetcher,
        {
            // Called by SWR on every tick, so a status (or visibility) change
            // takes effect on the next interval instead of restarting the timer
            // through a setState-in-effect loop.
            refreshInterval: (): number =>
                interactionStatusRefreshInterval(interactionStatus, {
                    documentHidden: isDocumentHidden,
                    postSendFastUntil,
                }),
            revalidateOnFocus: true,
        }
    );

    const chatWithStatus = chat ? { ...chat, status: interactionStatus } : chat;
    const leftPannelCollapsed = useSidePanelCollapse(state => state.isCollapsed);
    const onToggleCollapse = useSidePanelCollapse(state => state.toggle);
    const { isSm } = useBreakpoint("sm");
    const onSidebarButtonClick = isSm ? onToggleCollapse : () => navigate("/chat");

    // Hidden tabs pause SWR polling, so explicitly revalidate the interaction
    // status when the tab becomes visible again.
    useEffect(() => {
        if (typeof document === "undefined") {
            return;
        }
        const onVisibilityChange = () => {
            if (!document.hidden) {
                mutateInteractionStatus();
            }
        };
        document.addEventListener("visibilitychange", onVisibilityChange);
        return () => document.removeEventListener("visibilitychange", onVisibilityChange);
    }, [mutateInteractionStatus]);

    // ci#1105: after a websocket reconnect, reload the transcript and status so
    // messages that landed while the socket was down are not missed.
    useEffect(() => {
        if (typeof window === "undefined") {
            return;
        }
        const onReconnected = () => {
            void mutateMessages();
            void mutateInteractionStatus();
            void revalidateChatData(chatUUID);
        };
        window.addEventListener(WEBSOCKET_RECONNECTED_EVENT, onReconnected);
        return () => window.removeEventListener(WEBSOCKET_RECONNECTED_EVENT, onReconnected);
    }, [chatUUID, mutateMessages, mutateInteractionStatus]);

    // Without a websocket the final bot message only lands in the DB once the
    // interaction becomes inactive, so refetch on the active -> inactive edge.
    const wasInteractionActiveRef = useRef(false);
    useEffect(() => {
        const isActive = Boolean((interactionStatus as any)?.is_active);
        if (wasInteractionActiveRef.current && !isActive) {
            // Refresh the message list plus the sidebar preview, state dot and
            // action-task feeds so a finished interaction is reflected without
            // a manual reload (relevant for clients without a websocket).
            void revalidateChatData(chatUUID);
        }
        wasInteractionActiveRef.current = isActive;
    }, [interactionStatus, chatUUID]);

    // Native pull-to-refresh: revalidate every fetch this page renders - the
    // chat, its messages, the current user, the interaction status and the
    // chat-derived sidebar caches.
    const handlePullRefresh = useCallback(async () => {
        await Promise.all([
            reloadChat(),
            mutateMessages(),
            reloadUser(),
            mutateInteractionStatus(),
            revalidateChatData(chatUUID),
        ]);
    }, [reloadChat, mutateMessages, reloadUser, mutateInteractionStatus, chatUUID]);

    const hasLoadError = Boolean(chatError || messagesError || userError);
    const isOfflineCacheMiss = [chatError, messagesError, userError].some((error) => {
        if (!(error instanceof APIRequestError)) {
            return false;
        }
        return error.code === "mobile_device_offline";
    });

    // A transient 4xx/5xx on a just-created chat must not immediately surface as
    // a hard error. Keep the spinner and retry with backoff before giving up.
    const isDataMissing = !chat || !messages || !user;
    const [loadRetryCount, setLoadRetryCount] = useState(0);
    const [loadingRetryExhausted, setLoadingRetryExhausted] = useState(false);

    useEffect(() => {
        if (!hasLoadError || !isDataMissing) {
            if (!hasLoadError) {
                setLoadRetryCount(0);
                setLoadingRetryExhausted(false);
            }
            return;
        }
        if (isOfflineCacheMiss || loadRetryCount >= MAX_LOAD_RETRIES) {
            setLoadingRetryExhausted(true);
            return;
        }
        const delay = Math.min(400 * 2 ** loadRetryCount, 4000);
        const timer = setTimeout(() => {
            setLoadRetryCount((count) => count + 1);
            reloadChat();
            mutateMessages();
            reloadUser();
        }, delay);
        return () => clearTimeout(timer);
    }, [hasLoadError, isDataMissing, isOfflineCacheMiss, loadRetryCount, reloadChat, mutateMessages, reloadUser]);

    const showLoadError = isOfflineCacheMiss || (hasLoadError && loadingRetryExhausted);

    if (showLoadError) {
        return (
            <div className="flex h-full w-full flex-col items-center justify-center gap-3 px-4 text-center">
                <Text type={TextTypes.Body5} bold>
                    {isOfflineCacheMiss ? "This chat is not available offline yet." : "Could not load this chat yet."}
                </Text>
                <Text type={TextTypes.Body6} color="muted">
                    {isOfflineCacheMiss
                        ? "Reconnect once to load this chat, then it can be opened again while offline."
                        : "This can happen briefly right after login while session data is still being picked up."}
                </Text>
                <div className="flex items-center gap-2">
                    <Button
                        size="sm"
                        onClick={() => {
                            reloadChat();
                            mutateMessages();
                            reloadUser();
                        }}
                    >
                        Retry
                    </Button>
                    {isOfflineCacheMiss ? (
                        <Button size="sm" variant="outline" onClick={() => navigate("/chat")}>
                            Back to chats
                        </Button>
                    ) : null}
                </div>
            </div>
        );
    }

    return (
        <div className="flex h-full min-h-0 w-full flex-col items-center px-2 md:px-4">
            {chat?.admin_view ? (
                <div className="mb-1 flex w-full flex-wrap items-center justify-center gap-x-2 gap-y-1 rounded-md bg-amber-500/90 px-4 py-2 text-center text-sm font-medium text-black">
                    <span>
                        Admin view: rendering the chat between{" "}
                        <strong>{chat.admin_view.user1?.name || chat.admin_view.user1?.username || "user"}</strong> and{" "}
                        <strong>{chat.admin_view.user2?.name || chat.admin_view.user2?.username || "user"}</strong>. You
                        are not a participant in this chat.
                    </span>
                    <AdminImpersonateButton
                        target={pickImpersonationTarget(chat.admin_view, (user as any)?.uuid)}
                        chatUUID={chatUUID}
                    />
                </div>
            ) : null}
            {!(chat?.chat_type === "interaction") ? (
                <div className="absolute left-0 top-0 z-40 ml-2 mt-2 flex items-center gap-1.5 rounded-xl border border-border/60 bg-card/90 px-1.5 py-1 shadow-sm backdrop-blur-sm md:ml-3 md:mt-3 md:gap-2 md:px-2">
                    {leftPannelCollapsed ? (
                        <CollapseIndicator
                            leftPannelCollapsed={leftPannelCollapsed}
                            onToggleCollapse={onSidebarButtonClick}
                        />
                    ) : null}
                    <BotDisplay selectedModel={chat?.config?.model} className="max-w-[11rem] px-2 py-1 text-xs md:max-w-[18rem] md:px-3 md:py-2 md:text-sm" />
                </div>
            ) : null}
                <MessagesScroll
                    chatUUID={chatUUID}
                    user={user}
                    hideInput={hideInput}
                    footerSlot={footerSlot}
                    messages={messages}
                    chat={chatWithStatus}
                    mutateMessages={mutateMessages}
                    onRefresh={handlePullRefresh}
                    onMessageSent={onMessageSent}
                />
        </div>
    );
}
