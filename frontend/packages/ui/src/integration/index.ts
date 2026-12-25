// Integration-facing React surface.
//
// This module hosts the UI building blocks that integration-owned Vike pages
// (and the per-backend chat extensions) compile against. It is re-exported from
// the package root (`@open-chat-go/ui`) so integration repositories can import
// everything they need from a single, stable specifier without depending on the
// public `./frontend` application internals.
//
// Keep this file's exports additive: external integration repos depend on them.

// --- primitives / widgets -------------------------------------------------
export { DataTable } from "./components/DataTable";
export { DropdownSelect, type DropdownSelectItem } from "./components/DropdownSelect";
export { IntegrationPageShell } from "./components/IntegrationPageShell";
export { OpenInAppWidget } from "./components/OpenInAppWidget";
export { MsgmateTokenIcon } from "./components/MsgmateTokenIcon";
export { SshShellTerminal } from "./components/SshShellTerminal";
export { ToolInitFields } from "./components/ToolInitFields";
export { PullToRefresh, type PullToRefreshProps } from "./components/PullToRefresh";

export { IntegrationOverviewView } from "./components/chat/IntegrationOverviewView";
// GFM-aware markdown renderer shared by the integration overview README and
// integration-owned docs pages (`remark-gfm` tables, task lists, autolinks).
export { IntegrationMarkdown } from "./components/IntegrationMarkdown";
export { AdminAccessGate } from "./components/admin/AdminAccessGate";
export { ModelsCatalogView } from "./components/models/ModelsCatalogView";

// --- chat core ------------------------------------------------------------
export { ChatBase, useSidePanelCollapse } from "./components/chat/ChatBase";
export { MessagesView, MessagesScroll } from "./components/chat/MessagesView";
export { VoiceChatPage } from "./components/chat/VoiceChatPage";
// `PendingMessageItem` and `ShinyText` are already exported from the base
// chat barrel; this module must not re-export them.
export {
  MessageItem,
  UserMessageItem,
  BotMessageItem,
  MessageMarkdown,
  MessageLink,
} from "./components/chat/MessageItem";
export { ConfirmableActionWidget } from "./components/chat/ConfirmableActionWidget";
export type { ConfirmableAction, ConfirmableActionExtraControls } from "./components/chat/ConfirmableActionWidget";
export {
  mergeConfirmableAction,
  extractConfirmableActionsFromMeta,
  type ActionTaskActionSummary,
} from "./components/chat/actionTasks";
export { ToolCallDetail, ToolKeyValueTable, ToolValueText } from "./components/chat/ToolCallDetail";
export {
  isCompletedToolStatus,
  resolveToolCallStatus,
  summarizeToolCalls,
  toolCallCategory,
  toolCallDurationMs,
  toolCallStartedAtMs,
  toolCallSummary,
  toolCallTimelineIndex,
  toolDisplayLabel,
  toolResultPreview,
  formatToolDuration,
  toolStatusBadgeClasses,
  toolStatusDotClasses,
  toolStatusLabel,
  type ToolCallCategory,
  type ToolCallLike,
  type ToolCallStatus,
  type ToolCallSummary,
} from "./components/chat/toolCallSummary";
export {
  buildTurnBlocks,
  parseTurnTimeline,
  // ci#876: an extension body that renders the turn's reasoning itself needs the
  // canonical resolver too. A message hydrated mid-stream from the streaming
  // snapshot carries the reasoning but no `meta_data.timeline`, and re-deriving
  // the steps/think-tag fallback in the integration would drift from the core.
  resolveTurnThoughts,
  type TurnBlock,
  type TurnThoughtBlock,
  type TurnToolCallBlock,
  type TurnThoughtsInput,
} from "./components/chat/turnTimeline";
export { ProviderRetryEventWidget, resolveProviderRetryEvent, type ProviderRetryEvent } from "./components/chat/ProviderRetryEventWidget";
export {
  ChatDetailsDialog,
  ChatDetailsDialogHeader,
  InteractionChatInfo,
} from "./components/chat/InteractionChatInfo";
export { ChatInfoBits, type ChatInfoBit } from "./components/chat/ChatInfoBits";
export {
  ChatDetailsPanel,
  ToolDetailsDialog,
  CHAT_DETAILS_TABS,
  normalizeToolName,
  toolSlug,
  toolTitle,
  type ChatDetailsTabId,
  type ChatToolRow,
  type ChatMCPServerRow,
} from "./components/chat/ChatDetailsPanel";
export { MessageInputOptionsMenuItems } from "./components/chat/MessageInputOptionsButton";
export {
  usePartialMessageStore,
  type PartialMessage,
  type PartialMessageState,
} from "./components/chat/PartialMessages";
export { WebsocketHandler, WebsocketHandlerBase } from "./components/WebsocketHandler";
// --- chat resilience / diagnostics (ci#1280) ------------------------------
export { ChatViewErrorBoundary, ChatDiagnosticsOverlay } from "./components/chat/ChatErrorBoundary";
export type { ChatViewErrorBoundaryProps } from "./components/chat/ChatErrorBoundary";
export {
  BREADCRUMB_LIMIT,
  DIAGNOSTICS_GLOBAL_KEY,
  DIAGNOSTICS_STORAGE_KEY,
  chatDiagnostics,
  createBreadcrumbRing,
  createChatDiagnostics,
  createRateCounter,
  createVisibilityGate,
  installChatDiagnostics,
  isDiagnosticsModeEnabled,
  isDocumentHidden,
} from "./components/chat/chat-diagnostics";
export type {
  Breadcrumb,
  ChatDiagnostics,
  ChatDiagnosticsErrorReport,
  ChatDiagnosticsSnapshot,
  PreviousSessionReport,
  VisibilityGate,
} from "./components/chat/chat-diagnostics";

// --- chat cache invalidation ---------------------------------------------
export {
  normalizeCacheKey,
  isChatListKey,
  isChatStatesKey,
  isActionTasksKey,
  isActionTasksCountKey,
  actionTaskKey,
  applyActionTaskResolution,
  applyActionTaskCountDecrement,
  patchActionTasksFeed,
  optimisticResolveActionTask,
  optimisticResolveActionTaskKey,
  revalidateChatsList,
  revalidateChatStates,
  revalidateActionTasks,
  revalidateChat,
  revalidateChatData,
} from "./lib/chat-cache";

// --- action-tasks paging (ci#801) -----------------------------------------
export {
  ACTION_TASKS_ENDPOINT,
  ACTION_TASKS_PAGE_SIZE,
  actionTasksFeedKey,
  actionTasksPendingTotal,
  nextActionTasksOffset,
  shouldReanchorActionTasksOffset,
  type ActionTasksPageMeta,
  type NextActionTasksOffset,
} from "./lib/action-tasks-page";

// --- chat-UI extension seam ----------------------------------------------
export {
  registerChatUIExtension,
  registerChatUIMessageRenderer,
  registerChatSearchAction,
  listChatSearchActions,
  registerChatSidebarHeaderAction,
  listChatSidebarHeaderActions,
  registerChatUIHelper,
  resolveChatUIExtension,
  resolveChatUIExtensionForChat,
  resolveChatUIHelper,
} from "./components/chat/chat-ui/registry";
export type {
  ChatSearchAction,
  ChatSearchActionProps,
  ChatSidebarHeaderAction,
  ChatSidebarHeaderActionProps,
  ChatUIAttachment,
  ChatUIContact,
  ChatUIContext,
  ChatUIDetailsProps,
  ChatUIExtension,
  ChatUIExtensionMatchContext,
  ChatUIInputProps,
  ChatUIMessageBody,
  ChatUIMessageBodyProps,
  ChatUIMessageExtrasProps,
  ChatUIMessageRenderer,
  ChatUISendPayload,
  ChatUIToolCall,
  ChatUIThoughtsProps,
  ChatUIStatusIndicatorProps,
} from "./components/chat/chat-ui/types";
export { ChatUIMessageExtras } from "./components/chat/ChatUIMessageExtras";

// --- layout / theme -------------------------------------------------------
export {
  ResizableTilingLayout,
  StaticDesktopLayout,
  readSavedDesktopLayout,
  useDesktopConfig,
  isMobileViewport,
} from "./components/ResizableTilingLayout";
export { ConnectedThemeSelector } from "./components/ConnectedThemeSelector";
export { useThemeStore } from "./components/ThemeToggle";

// --- generic integration frontend extension seam -------------------------
export * from "./lib/frontend-extensions";
export * from "./hooks/use-integration-frontend";
export { IntegrationFrontendAttribution } from "./components/IntegrationFrontendAttribution";

// --- lib / hooks ----------------------------------------------------------
// Whole-module re-exports for the utility modules: they have no cross-module
// name collisions and integration repos depend on their full surface.
export * from "./lib/utils";
export * from "./lib/page-metadata";
export * from "./hooks/use-current-user";
export * from "./hooks/use-terminal-zoom";
export * from "./hooks/use-panel-zoom";
export * from "./lib/mobile-app";
export * from "./lib/mobile-web";
export * from "./lib/tool-init-registry";
export * from "./lib/tool-init";
export * from "./lib/confirmable-actions";
export * from "./lib/chat-state";
export * from "./lib/pinned-integrations";
export * from "./lib/use-pinned-integration-pages";

export * from "./lib/open-chat-run";
export * from "./lib/terminal-zoom";
export * from "./lib/panel-zoom";
export { default as logoUrl } from "./assets/logo.png?inline";