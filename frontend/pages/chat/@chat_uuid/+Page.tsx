import { useEffect } from "react";
import { usePageContext } from "vike-react/usePageContext";
import { ChatBase } from "@open-chat-go/ui";
import { MessagesView } from "@open-chat-go/ui";
import { navigate } from 'vike/client/router'
import { WebsocketHandler } from "@open-chat-go/ui";
import {
  ChatDiagnosticsOverlay,
  ChatViewErrorBoundary,
  installChatDiagnostics,
} from "@open-chat-go/ui";

export default function ChatPage() {
    const pageContext = usePageContext();
    const chatUUID = pageContext.routeParams.chat_uuid;

    // ci#1280: start the diagnostics session (breadcrumb ring + crash marker
    // beacon) once per page load and expose `window.__openchat_diag`.
    useEffect(() => installChatDiagnostics(), []);

  return <>
      <ChatBase chatUUID={chatUUID} navigateTo={(to: string) => {navigate(to)}}>
        {/* ci#1280: a thrown render inside the transcript must degrade to a
            recoverable panel instead of a blank "Aw, Snap!" tab. */}
        <ChatViewErrorBoundary route={`/chat/${chatUUID}`} chatUUID={chatUUID}>
          <MessagesView chatUUID={chatUUID} />
        </ChatViewErrorBoundary>
      </ChatBase>
      <WebsocketHandler />
      <ChatDiagnosticsOverlay chatUUID={chatUUID} />
    </>
}
