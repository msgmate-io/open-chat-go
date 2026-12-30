package server

import (
	"backend/database"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMatchBrowserTokenRoute(t *testing.T) {
	cases := []struct {
		method    string
		path      string
		wantScope string
		wantOK    bool
	}{
		{http.MethodGet, "/bots/list", database.ScopeBotsRead, true},
		{http.MethodGet, "/api/v1/bots/list", database.ScopeBotsRead, true},
		{http.MethodGet, "/bots/some-bot-uuid", database.ScopeBotsRead, true},
		{http.MethodPatch, "/bots/some-bot-uuid", database.ScopeBotsWrite, true},
		{http.MethodPut, "/bots/some-bot-uuid/config", database.ScopeBotsWrite, true},
		{http.MethodGet, "/models", database.ScopeBotsRead, true},
		{http.MethodGet, "/api/v1/models", database.ScopeBotsRead, true},
		{http.MethodGet, "/tools", database.ScopeBotsRead, true},
		{http.MethodGet, "/integrations/mcp/servers", database.ScopeBotsRead, true},
		{http.MethodGet, "/api/v1/integrations/mcp/servers", database.ScopeBotsRead, true},
		{http.MethodGet, "/chats/list", database.ScopeInteractionsList, true},
		{http.MethodGet, "/chats/chat-uuid", database.ScopeInteractionsRead, true},
		{http.MethodGet, "/chats/chat-uuid/messages/list", database.ScopeInteractionsRead, true},
		{http.MethodGet, "/chats/chat-uuid/messages/msg-uuid/tool-calls", database.ScopeInteractionsRead, true},
		{http.MethodGet, "/chats/chat-uuid/status", database.ScopeInteractionsRead, true},
		{http.MethodGet, "/api/v1/chats/chat-uuid/status", database.ScopeInteractionsRead, true},
		{http.MethodPost, "/mcp", database.ScopeInteractionsMCP, true},
		{http.MethodPost, "/api/v1/mcp", database.ScopeInteractionsMCP, true},
		{http.MethodPost, "/integrations/docs/mcp", database.ScopeInteractionsMCP, true},
		{http.MethodGet, "/user/self", "", true},

		// default deny
		{http.MethodGet, "/mcp", "", false},
		{http.MethodPost, "/bots", "", false},
		{http.MethodDelete, "/bots/some-bot-uuid", "", false},
		{http.MethodPost, "/bots/some-bot-uuid/interactions", "", false},
		{http.MethodPost, "/chats/create", "", false},
		{http.MethodPost, "/chats/chat-uuid/messages/send", "", false},
		{http.MethodGet, "/contacts/list", "", false},
		{http.MethodPost, "/user/access-tokens", "", false},
		{http.MethodPost, "/user/browser-token", "", false},
		{http.MethodGet, "/user/permissions", "", false},
		{http.MethodGet, "/admin/users", "", false},
		{http.MethodGet, "/metrics", "", false},
		{http.MethodGet, "/integrations/list", "", false},
		{http.MethodPost, "/files/upload", "", false},
		{http.MethodGet, "/connect", "", false},
		{http.MethodGet, "/chats/chat-uuid/contact", "", false},
		{http.MethodGet, "/bots/list/extra", "", false},
		{http.MethodPost, "/bots/list", "", false},

		// catalog sibling routes stay default-deny
		{http.MethodGet, "/models/some-model-uuid", "", false},
		{http.MethodPost, "/models", "", false},
		{http.MethodGet, "/tools/some-tool", "", false},
		{http.MethodGet, "/tools/typing", "", false},
		{http.MethodGet, "/integrations/mcp/templates", "", false},
		{http.MethodGet, "/integrations/mcp/servers/some-server", "", false},
	}

	for _, tc := range cases {
		scope, ok := matchBrowserTokenRoute(tc.method, tc.path)
		if ok != tc.wantOK || scope != tc.wantScope {
			t.Errorf("matchBrowserTokenRoute(%q, %q) = (%q, %v), want (%q, %v)",
				tc.method, tc.path, scope, ok, tc.wantScope, tc.wantOK)
		}
	}
}

func TestMatchRestrictedTokenRoute(t *testing.T) {
	cases := []struct {
		audience string
		method   string
		path     string
		wantOK   bool
	}{
		// browser-api keeps its existing allowlist
		{database.AudienceBrowserAPI, http.MethodGet, "/user/self", true},
		{database.AudienceBrowserAPI, http.MethodPost, "/chats/chat-uuid/messages/send", false},

		// coder-tui can attach to and post in the bound chat
		{database.AudienceCoderTUI, http.MethodGet, "/user/self", true},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid", true},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/messages/list", true},
		{database.AudienceCoderTUI, http.MethodGet, "/api/v1/chats/chat-uuid/messages/list", true},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/messages/msg-uuid/tool-calls", true},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/messages/send", true},
		{database.AudienceCoderTUI, http.MethodGet, "/contacts/default-bot", true},

		// coder-tui can drive the inline confirmations it renders
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/messages/msg-uuid/confirm-actions/act/execute", true},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/messages/msg-uuid/confirm-actions/act/reject", true},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/messages/msg-uuid/confirm-actions/act/execute", false},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/messages/msg-uuid/confirm-actions/act/execute/extra", false},

		// ci#521: the usability overhaul needs live turn state, so the
		// coder-tui audience can also read the interaction status, hydrate the
		// in-flight streaming snapshot and stop a turn.
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/status", true},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/messages/streaming", true},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/signals/interrupt", true},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/signals/stop", true},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/messages/streaming/extra", false},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/signals/interrupt", false},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/status", false},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/messages/streaming", false},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/signals/interrupt/extra", false},
		{database.AudienceCoderTUI, http.MethodPost, "/chats/chat-uuid/signals", false},

		// ci#1107: the palette commands `:models`, `:tools` and `:bots` need
		// the read-only catalogs, so the coder-tui audience may read them.
		// They are plain reads scoped to the acting user, and the sibling
		// routes stay default-deny.
		{database.AudienceCoderTUI, http.MethodGet, "/models", true},
		{database.AudienceCoderTUI, http.MethodGet, "/api/v1/models", true},
		{database.AudienceCoderTUI, http.MethodGet, "/tools", true},
		{database.AudienceCoderTUI, http.MethodGet, "/bots/list", true},
		{database.AudienceCoderTUI, http.MethodGet, "/api/v1/bots/list", true},
		{database.AudienceCoderTUI, http.MethodGet, "/models/some-model-uuid", false},
		{database.AudienceCoderTUI, http.MethodPost, "/models", false},
		{database.AudienceCoderTUI, http.MethodGet, "/tools/some-tool", false},
		{database.AudienceCoderTUI, http.MethodPost, "/tools", false},
		{database.AudienceCoderTUI, http.MethodPost, "/bots/list", false},
		{database.AudienceCoderTUI, http.MethodGet, "/bots/some-bot-uuid", false},
		{database.AudienceCoderTUI, http.MethodPatch, "/bots/some-bot-uuid", false},
		{database.AudienceCoderTUI, http.MethodPut, "/bots/some-bot-uuid/config", false},

		// coder-tui is still default-deny elsewhere
		{database.AudienceCoderTUI, http.MethodPost, "/chats/create", false},
		{database.AudienceCoderTUI, http.MethodGet, "/contacts/list", false},
		{database.AudienceCoderTUI, http.MethodGet, "/admin/users", false},
		{database.AudienceCoderTUI, http.MethodPost, "/user/access-tokens", false},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/contact", false},
		{database.AudienceCoderTUI, http.MethodGet, "/chats/chat-uuid/messages/list/extra", false},

		// mcp-interaction may only reach the read-only interaction MCP endpoint
		{database.AudienceMCPInteraction, http.MethodPost, "/mcp", true},
		{database.AudienceMCPInteraction, http.MethodPost, "/api/v1/mcp", true},
		{database.AudienceMCPInteraction, http.MethodPost, "/integrations/docs/mcp", true},
		{database.AudienceMCPInteraction, http.MethodPost, "/api/v1/integrations/docs/mcp", true},
		{database.AudienceMCPInteraction, http.MethodGet, "/user/self", false},
		{database.AudienceMCPInteraction, http.MethodGet, "/chats/chat-uuid/messages/list", false},
		{database.AudienceMCPInteraction, http.MethodPost, "/chats/chat-uuid/messages/send", false},
		{database.AudienceMCPInteraction, http.MethodGet, "/admin/users", false},
		{database.AudienceMCPInteraction, http.MethodPost, "/bots/bot/config", false},

		// coder-mcp may dispatch and manage agent interactions, plus the
		// hive-mind read/influence surface; it cannot reach unrelated APIs.
		{database.AudienceCoderMCP, http.MethodGet, "/bots/list", true},
		{database.AudienceCoderMCP, http.MethodPost, "/agents/dispatch", true},
		{database.AudienceCoderMCP, http.MethodGet, "/agents/interactions", true},
		{database.AudienceCoderMCP, http.MethodGet, "/agents/interactions/chat-uuid", true},
		{database.AudienceCoderMCP, http.MethodPost, "/agents/interactions/chat-uuid/continue", true},
		{database.AudienceCoderMCP, http.MethodPost, "/agents/interactions/chat-uuid/stop", true},
		{database.AudienceCoderMCP, http.MethodGet, "/integrations/hive_mind/lookup", true},
		{database.AudienceCoderMCP, http.MethodGet, "/integrations/hive_mind/observations", true},
		{database.AudienceCoderMCP, http.MethodGet, "/integrations/hive_mind/observations/obs-uuid", true},
		{database.AudienceCoderMCP, http.MethodPost, "/integrations/hive_mind/influences", true},
		{database.AudienceCoderMCP, http.MethodPost, "/chats/create", false},
		{database.AudienceCoderMCP, http.MethodGet, "/contacts/list", false},
		{database.AudienceCoderMCP, http.MethodGet, "/admin/users", false},
		{database.AudienceCoderMCP, http.MethodPost, "/user/access-tokens", false},
		{database.AudienceCoderMCP, http.MethodGet, "/agents/interactions/chat-uuid/extra", false},
		{database.AudienceCoderMCP, http.MethodGet, "/agents/dispatch", false},

		// unknown audiences never resolve
		{"something-else", http.MethodGet, "/user/self", false},
		{"", http.MethodGet, "/user/self", false},
	}

	for _, tc := range cases {
		_, ok := matchRestrictedTokenRoute(tc.audience, tc.method, tc.path)
		if ok != tc.wantOK {
			t.Errorf("matchRestrictedTokenRoute(%q, %q, %q) = (%v), want %v",
				tc.audience, tc.method, tc.path, ok, tc.wantOK)
		}
	}
}

func TestCORSMiddlewarePreflightAndHeaders(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := CORSMiddleware([]string{"https://admin.example.com"})(inner)

	t.Run("allowed preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/bots/list", nil)
		req.Header.Set("Origin", "https://admin.example.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected 204 preflight response, got %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://admin.example.com" {
			t.Fatalf("unexpected Access-Control-Allow-Origin: %q", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Headers"); got == "" {
			t.Fatalf("expected Access-Control-Allow-Headers to be set")
		}
		if got := rec.Header().Get("Vary"); got != "Origin" {
			t.Fatalf("expected Vary: Origin, got %q", got)
		}
	})

	t.Run("disallowed preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/bots/list", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for disallowed preflight, got %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected no Access-Control-Allow-Origin, got %q", got)
		}
	})

	t.Run("allowed simple request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/list", nil)
		req.Header.Set("Origin", "https://admin.example.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected request to pass through, got %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://admin.example.com" {
			t.Fatalf("unexpected Access-Control-Allow-Origin: %q", got)
		}
	})

	t.Run("disallowed origin gets no CORS headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/list", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected server-side processing to continue, got %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected no Access-Control-Allow-Origin for disallowed origin, got %q", got)
		}
	})

	t.Run("empty allowlist never sets CORS headers", func(t *testing.T) {
		emptyHandler := CORSMiddleware(nil)(inner)
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/bots/list", nil)
		req.Header.Set("Origin", "https://admin.example.com")
		rec := httptest.NewRecorder()
		emptyHandler.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected no Access-Control-Allow-Origin with empty allowlist, got %q", got)
		}
		if rec.Code == http.StatusNoContent {
			t.Fatalf("expected preflight to fall through to the wrapped handler with empty allowlist")
		}
	})

	t.Run("same-origin request without Origin header passes", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/list", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected same-origin request to pass, got %d", rec.Code)
		}
	})
}
