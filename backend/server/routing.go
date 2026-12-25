package server

import (
	"backend/api/admin"
	"backend/api/bots"
	"backend/api/chats"
	"backend/api/contacts"
	"backend/api/files"
	apiintegrations "backend/api/integrations"
	"backend/api/metrics"
	"backend/api/models"
	"backend/api/reference"
	"backend/api/tools"
	"backend/api/user"
	"backend/api/websocket"
	"backend/integrations"
	"backend/obs"
	"backend/runtimecfg"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hibiken/asynq"
	"gorm.io/gorm"

	"backend/logging"
)

//go:embed all:frontend routes.json swagger.json
var frontendFS embed.FS
var hashedAssetPattern = regexp.MustCompile(`\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9]+$`)

func setFrontendAssetCacheHeaders(w http.ResponseWriter, requestPath string) {
	if w == nil {
		return
	}
	cleanPath := strings.TrimSpace(requestPath)
	if !strings.HasPrefix(cleanPath, "/assets/") {
		return
	}

	if hashedAssetPattern.MatchString(cleanPath) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}

	w.Header().Set("Cache-Control", "public, max-age=86400")
}

func ProxyRequestHandler(proxy *httputil.ReverseProxy, url *url.URL, endpoint string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		// fmt.Printf("[ TinyRP ] Request received at %s at %s\n", r.URL, time.Now().UTC())
		// Update the headers to allow for SSL redirection
		r.URL.Host = url.Host
		r.URL.Scheme = url.Scheme
		r.Header.Set("X-Forwarded-Host", r.Header.Get("Host"))
		r.Host = url.Host
		//trim reverseProxyRoutePrefix
		path := r.URL.Path
		r.URL.Path = strings.TrimLeft(path, endpoint)
		// Note that ServeHttp is non blocking and uses a go routine under the hood
		// fmt.Printf("[ TinyRP ] Redirecting request to %s at %s\n", r.URL, time.Now().UTC())
		proxy.ServeHTTP(w, r)
	}
}

func dbMiddleware(db *gorm.DB) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), "db", db)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func websocketMiddleware(ch *websocket.WebSocketHandler) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), "websocket", ch)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func queueMiddleware(queueClient *asynq.Client, queueInspector *asynq.Inspector) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), "asynq_client", queueClient)
			ctx = context.WithValue(ctx, "asynq_inspector", queueInspector)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func getFrontendRoutes() ([]string, error) {
	content, err := frontendFS.ReadFile("routes.json")
	if err != nil {
		return nil, fmt.Errorf("error reading routes.json: %w", err)
	}

	var routes []string
	if err := json.Unmarshal(content, &routes); err != nil {
		return nil, fmt.Errorf("error parsing routes.json: %w", err)
	}

	return routes, nil
}

func ServeFrontendRoute(route string, pathEnding string) func(http.ResponseWriter, *http.Request) {
	fsys, err := fs.Sub(frontendFS, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	fileServer := http.FileServer(http.FS(fsys))

	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(pathEnding, ".json") && strings.HasSuffix(r.URL.Path, ".pageContext.json") {
			pathValues := pathValuesFromRoute(route, r)
			for key, value := range pathValues {
				pathValues[key] = trimPageContextSuffix(value)
			}
			serveFrontendRouteFile(route, "/index.pageContext.json", pathValues, w, r)
			return
		}

		if !strings.HasSuffix(pathEnding, ".json") {
			accept := r.Header.Get("Accept")
			if !strings.Contains(accept, "text/html") {
				setFrontendAssetCacheHeaders(w, r.URL.Path)
				fileServer.ServeHTTP(w, r)
				return
			}
		}

		pathValues := pathValuesFromRoute(route, r)
		serveFrontendRouteFile(route, pathEnding, pathValues, w, r)
	}
}

// canonicalIntegrationOverviewRedirect decides whether an exact
// `/integrations/<name>` request should be sent to the canonical trailing-slash
// overview URL.
//
// Integration overviews are served by the `/integrations/{integration_name}`
// frontend route, whose document lives at `/integrations/<name>/`. A request
// without the trailing slash used to depend on incidental static-directory
// handling, so it could 404 (or return a relative redirect) for an integration
// that has no page directory of its own. An integration that registers a page
// at the exact no-slash path (e.g. company_workspace) keeps that page: only a
// path with no exact integration-owned route is redirected.
func canonicalIntegrationOverviewRedirect(requestPath string, integrationFrontendRoutes map[string]struct{}) (string, bool) {
	if !strings.HasPrefix(requestPath, "/integrations/") || strings.HasSuffix(requestPath, "/") {
		return "", false
	}
	rest := strings.TrimPrefix(requestPath, "/integrations/")
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	if _, exact := integrationFrontendRoutes[requestPath]; exact {
		return "", false
	}
	return requestPath + "/", true
}

// deprecatedIntegrationRouteAliases maps historical integration route prefixes
// to their canonical identity. Requests under the legacy prefix are redirected
// (with their suffix and query preserved) before any auth or file-server
// handler runs, so bookmarks and persisted links to the old overview and pages
// land on the canonical MsgMate Sandboxes URLs.
var deprecatedIntegrationRouteAliases = []struct {
	legacy    string
	canonical string
}{
	{legacy: "docker_sandbox", canonical: "msgmate_sandboxes"},
}

// deprecatedIntegrationRouteRedirect returns the canonical URL for a request
// under a deprecated integration route alias, if any.
func deprecatedIntegrationRouteRedirect(requestPath string) (string, bool) {
	for _, alias := range deprecatedIntegrationRouteAliases {
		legacyPrefix := "/integrations/" + alias.legacy
		if requestPath != legacyPrefix && !strings.HasPrefix(requestPath, legacyPrefix+"/") {
			continue
		}
		suffix := strings.TrimPrefix(requestPath, legacyPrefix)
		if suffix == "" {
			suffix = "/"
		}
		return "/integrations/" + alias.canonical + suffix, true
	}
	return "", false
}

func deprecatedIntegrationRouteHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if targetPath, ok := deprecatedIntegrationRouteRedirect(r.URL.Path); ok {
			target := targetPath
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// canonicalIntegrationOverviewHandler runs the deprecated-alias and canonical
// redirects *before* the route's auth and file-server handler. The dynamic
// `/integrations/{name}` route is registered on the mux, so a check only in the
// SPA fallback is never reached: the auth middleware would redirect an
// anonymous text/html request to /login, and the file server would answer `*/*`
// with its own relative directory redirect. Wrapping the registered handler
// keeps one absolute 301 for every Accept.
func canonicalIntegrationOverviewHandler(next http.Handler, integrationFrontendRoutes map[string]struct{}) http.Handler {
	return deprecatedIntegrationRouteHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if canonicalPath, ok := canonicalIntegrationOverviewRedirect(r.URL.Path, integrationFrontendRoutes); ok {
			target := canonicalPath
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// ci#1150: account creation is not a core page. The `/sign-up` route is
// contributed as a frontend page by the account_management integration, so on a
// server without that integration nothing registers it and the request used to
// fall through to `/404`. Instead we now serve the *tracked landing shell* from
// the index route and let the client pick the register tab from the pathname
// (see frontend/lib/accountManagement.ts + LandingPage), which is what turns
// /sign-up into a real "this server has no account creation" page.
const signUpLandingShellPath = "/sign-up"

// signUpLandingShellMapping maps a `/sign-up` request onto the files of the
// index (landing) route. It returns ok=false for every other path and for
// requests whose route was actually registered by an integration, so this is a
// pure fallback decision and is unit-testable without an embedded frontend.
func signUpLandingShellMapping(requestPath string) (route string, pathEnding string, ok bool) {
	isPageContext := strings.HasSuffix(requestPath, ".pageContext.json")
	logicalPath := requestPath
	if isPageContext {
		logicalPath = strings.TrimSuffix(logicalPath, ".pageContext.json")
		logicalPath = strings.TrimSuffix(logicalPath, "/index")
	}
	if len(logicalPath) > 1 {
		logicalPath = strings.TrimSuffix(logicalPath, "/")
	}
	if logicalPath != signUpLandingShellPath {
		return "", "", false
	}
	// Route "/" makes serveFrontendRouteFile resolve files relative to the
	// frontend root, i.e. index.html / index.pageContext.json of the landing page.
	if isPageContext {
		return "/", "index.pageContext.json", true
	}
	return "/", "index.html", true
}

// serveSignUpLandingShell answers `/sign-up` (and its Vike pageContext request)
// with the tracked landing shell when no integration contributes an account
// creation page, i.e. when /sign-up is absent from the resolved frontend route
// table. It is only reached from the SPA fallback handler, after the regular
// route resolution (including every integration-contributed Root route) had no
// match.
func serveSignUpLandingShell(integrationFrontendRoutes map[string]struct{}, w http.ResponseWriter, r *http.Request) bool {
	route, pathEnding, ok := signUpLandingShellMapping(r.URL.Path)
	if !ok {
		return false
	}
	if _, contributed := integrationFrontendRoutes[signUpLandingShellPath]; contributed {
		return false
	}
	return serveFrontendRouteFile(route, pathEnding, map[string]string{}, w, r)
}

func pathValuesFromRoute(route string, r *http.Request) map[string]string {
	regMatch := regexp.MustCompile(`{(.*?)}`)
	pathValues := make(map[string]string)
	matches := regMatch.FindAllStringSubmatch(route, -1)
	for _, match := range matches {
		if val := r.PathValue(match[1]); val != "" {
			pathValues[match[1]] = val
		} else {
			logging.Warnf("Warning: No value found for path parameter %s", match[1])
			pathValues[match[1]] = match[1]
		}
	}
	return pathValues
}

func trimPageContextSuffix(value string) string {
	value = strings.TrimSuffix(value, "/index.pageContext.json")
	value = strings.TrimSuffix(value, ".pageContext.json")
	if strings.HasSuffix(value, "/") && value != "/" {
		value = strings.TrimSuffix(value, "/")
	}
	return value
}

func serveFrontendRouteFile(route string, pathEnding string, pathValues map[string]string, w http.ResponseWriter, r *http.Request) bool {
	fsys, err := fs.Sub(frontendFS, "frontend")
	if err != nil {
		logging.Debugf("%v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return false
	}

	cleanRoute := strings.TrimPrefix(route, "/")
	staticFile := fmt.Sprintf("%s%s", cleanRoute, pathEnding)
	indexFile, err := fsys.Open(staticFile)
	if err != nil {
		logging.Errorf("Error opening %s for route %s: %v", pathEnding, cleanRoute, err)
		http.Error(w, "Page Not Found", http.StatusNotFound)
		return false
	}
	defer indexFile.Close()

	content, err := io.ReadAll(indexFile)
	if err != nil {
		logging.Debugf("%v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return false
	}

	for key, value := range pathValues {
		content = bytes.Replace(content, []byte(fmt.Sprintf("{%s}", key)), []byte(value), -1)
	}

	contentType := "text/html; charset=utf-8"
	if strings.HasSuffix(pathEnding, ".json") {
		contentType = "application/json; charset=utf-8"
	}

	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, filepath.Base(pathEnding), time.Time{}, bytes.NewReader(content))
	return true
}

func tryServeFrontendPageContext(routes []string, w http.ResponseWriter, r *http.Request) bool {
	requestPath := r.URL.Path
	if !strings.HasSuffix(requestPath, ".pageContext.json") {
		return false
	}

	logicalPath := strings.TrimSuffix(requestPath, ".pageContext.json")
	logicalPath = strings.TrimSuffix(logicalPath, "/index")
	if strings.HasSuffix(logicalPath, "/") && logicalPath != "/" {
		logicalPath = strings.TrimSuffix(logicalPath, "/")
	}
	if logicalPath == "" {
		logicalPath = "/"
	}

	type routeCandidate struct {
		route      string
		pathValues map[string]string
	}

	best := routeCandidate{}
	found := false
	for _, route := range routes {
		pathValues, ok := matchRequestPathToRoute(route, logicalPath)
		if !ok {
			continue
		}
		if !found || isRouteMoreSpecific(route, best.route) {
			best = routeCandidate{route: route, pathValues: pathValues}
			found = true
		}
	}

	if !found {
		return false
	}

	return serveFrontendRouteFile(best.route, "/index.pageContext.json", best.pathValues, w, r)
}

func matchRequestPathToRoute(routePattern string, requestPath string) (map[string]string, bool) {
	patternSegments := routeSegments(routePattern)
	pathSegments := routeSegments(requestPath)
	if len(patternSegments) != len(pathSegments) {
		return nil, false
	}

	pathValues := map[string]string{}
	for i := range patternSegments {
		routeSegment := patternSegments[i]
		pathSegment := pathSegments[i]

		if strings.HasPrefix(routeSegment, "{") && strings.HasSuffix(routeSegment, "}") {
			param := strings.TrimSuffix(strings.TrimPrefix(routeSegment, "{"), "}")
			if param != "" {
				pathValues[param] = pathSegment
			}
			continue
		}

		if routeSegment != pathSegment {
			return nil, false
		}
	}

	return pathValues, true
}

func routeSegments(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return []string{}
	}
	return strings.Split(trimmed, "/")
}

func isRouteMoreSpecific(a string, b string) bool {
	aSeg := routeSegments(a)
	bSeg := routeSegments(b)

	aDynamic := 0
	for _, segment := range aSeg {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			aDynamic++
		}
	}
	bDynamic := 0
	for _, segment := range bSeg {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			bDynamic++
		}
	}

	if aDynamic != bDynamic {
		return aDynamic < bDynamic
	}

	if len(aSeg) != len(bSeg) {
		return len(aSeg) > len(bSeg)
	}

	return a < b
}

type mobileAPIWSProxyConfig struct {
	Enabled bool
	Target  string
}

func resolveMobileAPIWSProxyConfig() mobileAPIWSProxyConfig {
	values := runtimecfg.GetAll()
	routeRaw := strings.TrimSpace(values["MOBILE_ROUTE_API_WS_TO_UPSTREAM"].Value)
	if !strings.EqualFold(routeRaw, "true") {
		return mobileAPIWSProxyConfig{}
	}

	target := strings.TrimSpace(values["MOBILE_UPSTREAM_URL"].Value)
	if target == "" {
		target = "https://msgmate.io"
	}

	return mobileAPIWSProxyConfig{
		Enabled: true,
		Target:  target,
	}
}

func pathFromRoutePattern(pattern string) string {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, " "); idx >= 0 {
		return strings.TrimSpace(trimmed[idx+1:])
	}
	return trimmed
}

func isAPIOrWSPath(path string) bool {
	path = strings.TrimSpace(path)
	return strings.HasPrefix(path, "/api") || strings.HasPrefix(path, "/ws")
}

func tryServeFrontendHTMLRoute(routes []string, w http.ResponseWriter, r *http.Request) bool {
	logicalPath := r.URL.Path
	if logicalPath == "" {
		logicalPath = "/"
	}
	if strings.HasSuffix(logicalPath, "/") && logicalPath != "/" {
		logicalPath = strings.TrimSuffix(logicalPath, "/")
	}

	type routeCandidate struct {
		route      string
		pathValues map[string]string
	}

	best := routeCandidate{}
	found := false
	for _, route := range routes {
		pathValues, ok := matchRequestPathToRoute(route, logicalPath)
		if !ok {
			continue
		}
		if !found || isRouteMoreSpecific(route, best.route) {
			best = routeCandidate{route: route, pathValues: pathValues}
			found = true
		}
	}

	if !found {
		return false
	}

	return serveFrontendRouteFile(best.route, "/index.html", best.pathValues, w, r)
}

// coreOwnsPublicRoute reports whether a route documented by an integration's
// APIRouteDocs is actually registered by the core server on the root mux. An
// integration may document a core endpoint it calls (for example the TUI lists
// the CLI-auth routes it uses), but that entry is documentation only: mounting
// it on the integration root mux would collide with the core registration and
// panic at startup. Keep this list in sync with the unauthenticated core
// routes registered in BackendRouting.
func coreOwnsPublicRoute(routePattern string) bool {
	switch strings.TrimSpace(routePattern) {
	case "GET /api/version", "/api/version",
		"GET /api/user/cli-auth", "GET /api/user/cli-auth/poll":
		return true
	}
	return false
}

// integrationRouteAllowsRootMount reports whether an integration's documented
// API route should be mounted on the unauthenticated root mux. Empty
// RequiredAuth means a public route; a route whose only declared auth is
// "capability" is also mounted there because its handler validates a single-use
// capability token itself (for example a sandbox fetching its edit wrapper),
// so requiring a browser session cookie would make the capability unreachable.
func integrationRouteAllowsRootMount(requiredAuth []string) bool {
	if len(requiredAuth) == 0 {
		return true
	}
	return len(requiredAuth) == 1 && strings.EqualFold(strings.TrimSpace(requiredAuth[0]), "capability")
}

func BackendRouting(
	DB *gorm.DB,
	queueClient *asynq.Client,
	queueInspector *asynq.Inspector,
	asynqUIHandler http.Handler,
	debug bool,
	frontendProxy string,
	sessionCookieDomain string,
	signupRequiresAdminApproval bool,
) (*http.ServeMux, *websocket.WebSocketHandler) {
	mux := http.NewServeMux()
	v1PrivateApis := http.NewServeMux()
	websocketMux := http.NewServeMux()

	userHandler := &user.UserHandler{
		DB:                          DB,
		CookieDomain:                sessionCookieDomain,
		SignupRequiresAdminApproval: signupRequiresAdminApproval,
	}
	chatsHandler := &chats.ChatsHandler{}
	contactsHandler := &contacts.ContactsHander{}
	metricsHandler := &metrics.MetricsHandler{}
	websocketHandler := websocket.NewWebSocketHandler()
	filesHandler := &files.FilesHandler{}
	integrationsHandler := &apiintegrations.IntegrationsHandler{}
	toolsHandler := &tools.ToolsHandler{}
	mcpServerHandler := &tools.MCPServerHandler{}
	modelsHandler := &models.ModelsHandler{}
	botsHandler := &bots.BotsHandler{}

	v1PrivateApis.HandleFunc("GET /chats/list", chatsHandler.List)
	v1PrivateApis.HandleFunc("GET /chats/tags", chatsHandler.ListTags)
	// ci#1274: the five endpoints the chat client polls are instrumented with a
	// per-route latency histogram so a 4-9 s action-tasks poll or an
	// un-paginated transcript fetch shows up on /metrics instead of only in the
	// logs. The labels are the static route patterns (obs.Route*) and are
	// asserted against this file by server latency_route_test.go.
	v1PrivateApis.HandleFunc(obs.RouteMessagesList, obs.HotRoute(obs.RouteMessagesList, chatsHandler.ListMessages))
	v1PrivateApis.HandleFunc(obs.RouteStreamingMessage, obs.HotRoute(obs.RouteStreamingMessage, chatsHandler.GetStreamingMessage))
	// ci#1283: tool-call arguments/results live in message_tool_call_details, so
	// the transcript list only carries the compact summary and an expanded
	// widget fetches its full payload on demand.
	v1PrivateApis.HandleFunc("GET /chats/{chat_uuid}/messages/{message_uuid}/tool-calls", chatsHandler.GetMessageToolCalls)
	v1PrivateApis.HandleFunc("GET /chats/{chat_uuid}", chatsHandler.GetChat)
	v1PrivateApis.HandleFunc("DELETE /chats/{chat_uuid}", chatsHandler.Delete)
	v1PrivateApis.HandleFunc("PUT /chats/{chat_uuid}/settings", chatsHandler.UpdateSettings)
	v1PrivateApis.HandleFunc("PUT /chats/{chat_uuid}/pin", chatsHandler.UpdatePin)
	v1PrivateApis.HandleFunc(obs.RouteChatStatus, obs.HotRoute(obs.RouteChatStatus, chatsHandler.GetInteractionStatus))
	v1PrivateApis.HandleFunc(obs.RouteChatStates, obs.HotRoute(obs.RouteChatStates, chatsHandler.GetChatStates))
	v1PrivateApis.HandleFunc(obs.RouteActionTasks, obs.HotRoute(obs.RouteActionTasks, chatsHandler.GetActionTasks))
	v1PrivateApis.HandleFunc("POST /chats/action-tasks/dismiss-all", chatsHandler.DismissAllActionTasks)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/action-tasks/dismiss", chatsHandler.DismissActionTask)
	v1PrivateApis.HandleFunc("GET /chats/{chat_uuid}/contact", contactsHandler.GetContactByChatUUID)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/send", chatsHandler.MessageSend)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/rerun", chatsHandler.RerunMessage)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/interaction-confirmation/approve", chatsHandler.ApproveInteractionConfirmation)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/interaction-confirmation/reject", chatsHandler.RejectInteractionConfirmation)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/interaction-confirmation/rerun", chatsHandler.RerunInteractionConfirmation)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/runtime-selector/resolve", chatsHandler.ResolveRuntimeSelector)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/confirm-actions/{action_id}/execute", toolsHandler.ExecuteConfirmableAction)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/messages/{message_uuid}/confirm-actions/{action_id}/reject", toolsHandler.RejectConfirmableAction)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/signals/{signal}", chatsHandler.SignalSendMessage)
	// ci#1101: liveness of the local ssh link a coder TUI runs over. A
	// heartbeat arms a lease; a clean session end stops the interaction right
	// away and an expired lease stops it after the grace period.
	v1PrivateApis.HandleFunc("GET /chats/{chat_uuid}/link", chatsHandler.GetLocalLinkStatus)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/link/heartbeat", chatsHandler.PostLocalLinkHeartbeat)
	v1PrivateApis.HandleFunc("POST /chats/{chat_uuid}/link/end", chatsHandler.PostLocalLinkEnd)
	v1PrivateApis.HandleFunc("POST /chats/create", chatsHandler.Create)
	v1PrivateApis.HandleFunc("POST /bots", botsHandler.Create)
	v1PrivateApis.HandleFunc("GET /bots/list", botsHandler.List)
	v1PrivateApis.HandleFunc("GET /bots/{identifier}", botsHandler.Get)
	v1PrivateApis.HandleFunc("PATCH /bots/{identifier}", botsHandler.Update)
	v1PrivateApis.HandleFunc("PUT /bots/{identifier}/config", botsHandler.SaveConfig)
	v1PrivateApis.HandleFunc("DELETE /bots/{identifier}", botsHandler.Delete)
	v1PrivateApis.HandleFunc("POST /bots/{identifier}/interactions", botsHandler.CreateInteraction)
	// ci#865: canary-facing identity probe for the create-interaction path. It
	// runs the exact acting-user + readable-bot resolution the POST handler
	// performs, without creating an interaction, so the Live Runtime Canary can
	// distinguish an identity-lookup failure from a backend create-interaction
	// failure.
	v1PrivateApis.HandleFunc("GET /bots/{identifier}/probe-create-interaction", botsHandler.ProbeCreateInteractionIdentity)

	// Trusted agent dispatch/management surface. A coding/lead/admin agent (or
	// the hive-mind integration acting for it) starts and manages other agents
	// from inside Open-Chat without the GitHub workflow. The acting user is the
	// session principal, or its owner when the caller is an automated bot.
	v1PrivateApis.HandleFunc("POST /agents/dispatch", botsHandler.AgentDispatch)
	v1PrivateApis.HandleFunc("GET /agents/interactions", botsHandler.AgentList)
	v1PrivateApis.HandleFunc("GET /agents/interactions/{chat_uuid}", botsHandler.AgentGet)
	v1PrivateApis.HandleFunc("POST /agents/interactions/{chat_uuid}/continue", botsHandler.AgentContinue)
	v1PrivateApis.HandleFunc("POST /agents/interactions/{chat_uuid}/stop", botsHandler.AgentStop)
	v1PrivateApis.HandleFunc("POST /agents/interactions/{chat_uuid}/tags", botsHandler.AgentRetag)
	v1PrivateApis.HandleFunc("POST /models", modelsHandler.Create)
	v1PrivateApis.HandleFunc("PATCH /models/{model_uuid}", modelsHandler.Patch)
	v1PrivateApis.HandleFunc("DELETE /models/{model_uuid}", modelsHandler.Delete)

	// Tool execution endpoints (bot users only)
	v1PrivateApis.HandleFunc("POST /interactions/{chat_uuid}/tools/{tool_name}", toolsHandler.ExecuteTool)
	v1PrivateApis.HandleFunc("POST /interactions/{chat_uuid}/tools/{tool_name}/enqueue", toolsHandler.EnqueueTool)
	v1PrivateApis.HandleFunc("GET /interactions/{chat_uuid}/tools", toolsHandler.GetAvailableTools)
	v1PrivateApis.HandleFunc("POST /interactions/{chat_uuid}/tools/init", toolsHandler.StoreToolInitData)

	// Open-Chat MCP server (read-only interaction history) for coding agents.
	v1PrivateApis.HandleFunc("POST /mcp", mcpServerHandler.HandleMCP)

	v1PrivateApis.HandleFunc("POST /contacts/add", contactsHandler.Add)
	v1PrivateApis.HandleFunc("GET  /contacts/list", contactsHandler.List)
	v1PrivateApis.HandleFunc("GET /contacts/default-bot", contactsHandler.GetDefaultBot)
	v1PrivateApis.HandleFunc("POST /contacts/{contact_token}/favorite", contactsHandler.FavoriteContact)
	v1PrivateApis.HandleFunc("GET /contacts/{contact_token}", contactsHandler.GetContactByToken)

	v1PrivateApis.HandleFunc("GET /user/self", userHandler.Self)
	v1PrivateApis.HandleFunc("GET /user/permissions", userHandler.ListPermissions)
	v1PrivateApis.HandleFunc("POST /user/browser-token", userHandler.ExchangeBrowserToken)
	v1PrivateApis.HandleFunc("POST /user/access-tokens", userHandler.CreateAccessToken)
	v1PrivateApis.HandleFunc("GET /user/access-tokens/list", userHandler.ListAccessTokens)
	v1PrivateApis.HandleFunc("POST /user/access-tokens/{token_uuid}/revoke", userHandler.RevokeAccessToken)
	v1PrivateApis.HandleFunc("POST /user/2fa/setup", userHandler.SetupTwoFactor)
	v1PrivateApis.HandleFunc("POST /user/2fa/confirm", userHandler.ConfirmTwoFactor)
	v1PrivateApis.HandleFunc("POST /user/2fa/disable", userHandler.DisableTwoFactor)
	v1PrivateApis.HandleFunc("POST /user/2fa/recovery-codes", userHandler.GenerateNewRecoveryCodes)
	// Linked external identities + password management (ci#1111): one account,
	// one optional password, N linked OIDC/Google identities.
	v1PrivateApis.HandleFunc("POST /user/password", userHandler.SetPassword)
	v1PrivateApis.HandleFunc("GET /user/identities", userHandler.ListIdentities)
	v1PrivateApis.HandleFunc("DELETE /user/identities/{identity_uuid}", userHandler.UnlinkIdentity)
	v1PrivateApis.HandleFunc("GET /admin/users", admin.GetUsersWithDetails)
	v1PrivateApis.HandleFunc("GET /integrations/list", integrationsHandler.List)
	v1PrivateApis.HandleFunc("GET /integrations/{integration_name}/overview", integrationsHandler.Overview)
	v1PrivateApis.HandleFunc("GET /admin/integrations/access/users", integrationsHandler.ListAccessUsers)
	v1PrivateApis.HandleFunc("GET /admin/integrations/access/{user_uuid}", integrationsHandler.GetAccessByUser)
	v1PrivateApis.HandleFunc("POST /admin/integrations/access/{user_uuid}/{integration_name}", integrationsHandler.GrantAccess)
	v1PrivateApis.HandleFunc("DELETE /admin/integrations/access/{user_uuid}/{integration_name}", integrationsHandler.RevokeAccess)
	v1PrivateApis.HandleFunc("GET /admin/docs/tag/{tag}", admin.GetCodeDocByTag)
	v1PrivateApis.HandleFunc("GET /admin/tests/go", admin.GetGoTestsOverview)
	v1PrivateApis.HandleFunc("GET /admin/docs/snapshots/{snapshot}/stats", admin.GetDocsSnapshotStatsByTag)
	v1PrivateApis.HandleFunc("POST /admin/docs/snapshots/{snapshot}/refresh", admin.RefreshDocsSnapshotByTag)
	v1PrivateApis.HandleFunc("GET /admin/docs/snapshots/{snapshot}/data", admin.GetDocsSnapshotDataByTag)
	v1PrivateApis.HandleFunc("POST /admin/docs/snapshots/write", admin.WriteDocsSnapshot)
	v1PrivateApis.HandleFunc("GET /admin/asynq/queues/{queue}/tasks", admin.ListAsynqTasks)
	v1PrivateApis.HandleFunc("GET /admin/asynq/queues/{queue}/tasks/{task_id}", admin.GetAsynqTask)
	v1PrivateApis.HandleFunc("GET /admin/asynq/queues/{queue}/stats", admin.GetAsynqQueueStats)
	v1PrivateApis.HandleFunc("POST /admin/bots/{bot_uuid}/models/selection", admin.UpdateBotModelSelection)
	// Effective native-coder provider admission state (ci#620): the cap that is
	// actually in force plus the current in-flight/queue counts.
	v1PrivateApis.HandleFunc("GET /admin/provider-admission", admin.GetProviderAdmissionStatus)
	// Token / prompt-cache usage overview (ci#910): per-sender prompt vs
	// completion vs cached token totals, so cost spikes and cache regressions
	// are observable.
	v1PrivateApis.HandleFunc("GET /admin/token-usage", admin.GetTokenUsageOverview)
	// Per-ticket token/cost budget report (ci#1366).
	v1PrivateApis.HandleFunc("GET /admin/ticket-efficiency", admin.GetTicketEfficiency)
	// Pool-level DNS/egress readiness gate (ci#613, follow-up of the ci#546
	// shared-sandbox networking design): the verdict a pooled backing sandbox
	// has to pass before it accepts leases, plus the ingestion of the in-pod
	// probe report that decides it.
	v1PrivateApis.HandleFunc("GET /admin/sandbox-pool-egress", admin.GetSandboxPoolEgressStatus)
	// Resolved pool network plan (ci#792, follow-up of the ci#546 shared-sandbox
	// networking design): the isolation mode, the port block geometry and the
	// block/alias each live workspace owns.
	v1PrivateApis.HandleFunc("GET /admin/sandbox-pool-network", admin.GetSandboxPoolNetworkStatus)
	v1PrivateApis.HandleFunc("POST /admin/sandbox-pool-egress/report", admin.IngestSandboxPoolEgressReport)
	v1PrivateApis.HandleFunc("GET /admin/integration-settings", admin.ListIntegrationSettings)
	v1PrivateApis.HandleFunc("GET /admin/integration-settings/{integration_name}", admin.GetIntegrationSettings)
	v1PrivateApis.HandleFunc("PUT /admin/integration-settings/{integration_name}", admin.SaveIntegrationSettings)
	v1PrivateApis.HandleFunc("POST /admin/integration-settings/{integration_name}/reveal", admin.RevealIntegrationSettings)
	v1PrivateApis.HandleFunc("POST /admin/integration-settings/restart", admin.RestartServer)
	v1PrivateApis.HandleFunc("GET /admin/integration-settings/raw", admin.GetRawIntegrationSettings)
	v1PrivateApis.HandleFunc("POST /admin/integration-settings/raw/view", admin.ViewRawIntegrationSettings)
	v1PrivateApis.HandleFunc("POST /admin/integration-settings/raw/validate", admin.ValidateRawIntegrationSettings)
	v1PrivateApis.HandleFunc("PUT /admin/integration-settings/raw", admin.SaveRawIntegrationSettings)
	v1PrivateApis.HandleFunc("POST /admin/integration-settings/mutate", admin.MutateRawIntegrationSettings)
	v1PrivateApis.HandleFunc("POST /admin/integration-settings/raw/download", admin.DownloadRawIntegrationSettings)

	v1PrivateApis.HandleFunc("GET /metrics", metricsHandler.Metrics)
	v1PrivateApis.HandleFunc("GET /metrics/route-latency", metricsHandler.RouteLatencyPrometheus)

	v1PrivateApis.HandleFunc("POST /files/upload", filesHandler.UploadFile)
	v1PrivateApis.HandleFunc("GET /files/{file_id}", filesHandler.GetFile)
	v1PrivateApis.HandleFunc("GET /files/{file_id}/info", filesHandler.GetFileInfo)
	v1PrivateApis.HandleFunc("GET /files/{file_id}/data", filesHandler.GetFileData)
	v1PrivateApis.HandleFunc("DELETE /files/{file_id}", filesHandler.DeleteFile)

	commonMiddlewares := CreateStack(
		CORSMiddleware(runtimecfg.CORSAllowedOrigins()),
		APINoCacheMiddleware,
		dbMiddleware(DB),
		websocketMiddleware(websocketHandler),
		queueMiddleware(queueClient, queueInspector),
	)

	mobileProxyCfg := resolveMobileAPIWSProxyConfig()
	if mobileProxyCfg.Enabled {
		target, parseErr := url.Parse(mobileProxyCfg.Target)
		if parseErr != nil {
			logging.Errorf("Invalid MOBILE_UPSTREAM_URL %q, disabling mobile API/WS proxy: %v", mobileProxyCfg.Target, parseErr)
			mobileProxyCfg.Enabled = false
		} else {
			proxyHandler := commonMiddlewares(Logging(newMobileAPIWSReverseProxy(target)))
			mux.Handle("/api/", proxyHandler)
			mux.Handle("/ws/", proxyHandler)
			logging.Infof("Mobile API/WS proxy enabled: /api and /ws -> %s", mobileProxyCfg.Target)
		}
	}

	integrationRootAPIs := http.NewServeMux()
	integrations.RegisterRoutes(v1PrivateApis, integrationRootAPIs)
	registeredPublicIntegrationRoutes := map[string]struct{}{}
	// Public extension routes an integration declared through the generic
	// ServerExtension seam are mounted on the unauthenticated root mux. Core
	// names no integration here: a build without one simply has no patterns.
	for _, routePattern := range integrations.PublicRoutes() {
		if coreOwnsPublicRoute(routePattern) {
			continue
		}
		if _, exists := registeredPublicIntegrationRoutes[routePattern]; exists {
			continue
		}
		registeredPublicIntegrationRoutes[routePattern] = struct{}{}
		mux.Handle(routePattern, commonMiddlewares(Logging(integrationRootAPIs)))
	}
	for _, def := range integrations.List() {
		for _, routeDoc := range def.APIRouteDocs {
			if !integrationRouteAllowsRootMount(routeDoc.RequiredAuth) {
				continue
			}
			routePattern := strings.TrimSpace(routeDoc.Route)
			if routePattern == "" {
				continue
			}
			if coreOwnsPublicRoute(routePattern) {
				continue
			}
			if mobileProxyCfg.Enabled && isAPIOrWSPath(pathFromRoutePattern(routePattern)) {
				continue
			}
			if _, exists := registeredPublicIntegrationRoutes[routePattern]; exists {
				continue
			}
			registeredPublicIntegrationRoutes[routePattern] = struct{}{}
			mux.Handle(routePattern, commonMiddlewares(Logging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				integrationRootAPIs.ServeHTTP(w, r)
			}))))
		}
	}

	if !mobileProxyCfg.Enabled {
		websocketMux.HandleFunc("/connect", websocketHandler.Connect)
		mux.Handle("GET /ws/interaction/{chat_share_uuid}", commonMiddlewares(Logging(http.HandlerFunc(websocketHandler.ConnectSharedInteraction))))
		mux.Handle("/ws/", http.StripPrefix("/ws", commonMiddlewares(AuthMiddleware(websocketMux))))
		mux.Handle("POST /api/v1/user/login", commonMiddlewares(http.HandlerFunc(userHandler.Login)))
		mux.Handle("POST /api/v1/user/logout", commonMiddlewares(http.HandlerFunc(userHandler.Logout)))
		mux.Handle("GET /api/user/cli-auth", commonMiddlewares(Logging(http.HandlerFunc(userHandler.CLIBrowserAuth))))
		mux.Handle("GET /api/user/cli-auth/poll", commonMiddlewares(Logging(http.HandlerFunc(userHandler.CLIBrowserAuthPoll))))
		mux.Handle("/admin/asynq/ui", commonMiddlewares(AuthMiddleware(http.HandlerFunc(admin.AsynqUIHandler(asynqUIHandler)))))
		mux.Handle("/admin/asynq/ui/", commonMiddlewares(AuthMiddleware(http.HandlerFunc(admin.AsynqUIHandler(asynqUIHandler)))))

		mux.Handle("GET /api/tests/go", commonMiddlewares(Logging(http.HandlerFunc(admin.GetGoTestsOverview))))
		mux.Handle("GET /api/v1/models", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(modelsHandler.List)))))
		mux.Handle("GET /api/v1/models/{model_uuid}", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(modelsHandler.Get)))))
		mux.Handle("GET /api/v1/tools", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(toolsHandler.List)))))
		mux.Handle("GET /api/v1/tools/{tool_name}", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(toolsHandler.Get)))))
		mux.Handle("GET /api/v1/tools/typing", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(toolsHandler.ListTyping)))))
		mux.Handle("GET /api/v1/tools/{tool_name}/typing", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(toolsHandler.GetTyping)))))
		mux.Handle("POST /api/v1/tools/typing/{tool_name}/call/validate", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(toolsHandler.ValidateCallPayload)))))
		mux.Handle("POST /api/v1/tools/typing/{tool_name}/init/validate", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(toolsHandler.ValidateInitPayload)))))
		mux.Handle("POST /api/chat/{chat_uuid}/publish", commonMiddlewares(Logging(AuthMiddleware(http.HandlerFunc(chatsHandler.Publish)))))
		mux.Handle("POST /api/chat/{chat_uuid}/unpublish", commonMiddlewares(Logging(AuthMiddleware(http.HandlerFunc(chatsHandler.Unpublish)))))
		mux.Handle("GET /api/interaction/{chat_share_uuid}", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(chatsHandler.GetSharedInteraction)))))
		mux.Handle("GET /api/interaction/{chat_share_uuid}/messages", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(chatsHandler.ListSharedInteractionMessages)))))
		mux.Handle("GET /api/interaction/{chat_share_uuid}/status", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(chatsHandler.GetSharedInteractionStatus)))))
		mux.Handle("GET /api/interaction/{chat_share_uuid}/access", commonMiddlewares(Logging(OptionalAuthMiddleware(http.HandlerFunc(chatsHandler.GetSharedInteractionAccess)))))
		// The badge is embedded by external consumers (GitHub workflows, the
		// Python client) that derive it from the human-facing interaction share
		// URL, i.e. `/interaction/{uuid}/badge.svg` without the `/api` prefix.
		// Serve it from both paths with the same public handler so existing
		// embeds keep working while `/api/...` stays the canonical URL.
		badgeHandler := commonMiddlewares(Logging(http.HandlerFunc(chatsHandler.GetSharedInteractionBadge)))
		mux.Handle("GET /api/interaction/{chat_share_uuid}/badge.svg", badgeHandler)
		mux.Handle("GET /interaction/{chat_share_uuid}/badge.svg", badgeHandler)

		mux.Handle("/api/v1/", http.StripPrefix("/api/v1", commonMiddlewares(Logging(AuthMiddleware(v1PrivateApis)))))
	} else {
		mux.Handle("/admin/asynq/ui", commonMiddlewares(AuthMiddleware(http.HandlerFunc(admin.AsynqUIHandler(asynqUIHandler)))))
		mux.Handle("/admin/asynq/ui/", commonMiddlewares(AuthMiddleware(http.HandlerFunc(admin.AsynqUIHandler(asynqUIHandler)))))
	}

	if !mobileProxyCfg.Enabled {
		if debug {
			mux.HandleFunc("/api/openapi.json", func(w http.ResponseWriter, r *http.Request) {
				content, readErr := os.ReadFile(filepath.Join("docs", "swagger.json"))
				if readErr != nil {
					http.Error(w, "OpenAPI spec unavailable", http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(content)
			})
			mux.HandleFunc("/reference", reference.ScalarReference)
			mux.HandleFunc("/api/reference", reference.ScalarReference)
		} else {
			// Create swagger reference handler with embedded content
			swaggerContent, err := frontendFS.ReadFile("swagger.json")
			if err != nil {
				logging.Errorf("Warning: Failed to read embedded swagger.json: %v", err)
				mux.HandleFunc("/api/openapi.json", func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "OpenAPI spec unavailable", http.StatusNotFound)
				})
				// Fallback to file-based handler
				mux.HandleFunc("/reference", reference.ScalarReference)
				mux.HandleFunc("/api/reference", reference.ScalarReference)
			} else {
				mux.HandleFunc("/api/openapi.json", func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(swaggerContent)
				})
				// Use embedded content
				swaggerHandler := reference.ScalarReferenceWithContent(string(swaggerContent))
				mux.HandleFunc("/reference", swaggerHandler)
				mux.HandleFunc("/api/reference", swaggerHandler)
			}
		}

		mux.HandleFunc("/api/version", reference.VersionHandler)
	} else {
		mux.HandleFunc("/reference", reference.ScalarReference)
		mux.HandleFunc("/api/reference", reference.ScalarReference)
		logging.Infof("Skipping local /api docs/version handlers because mobile API/WS proxy is enabled")
	}

	// MCP OAuth surface (ci#895 discovery, ci#900 authorization server). These
	// are public and registered outside the mobile-proxy branch so an MCP client
	// can always probe discovery and complete the browser handshake against a
	// hosted deployment.
	mux.Handle("GET /.well-known/oauth-protected-resource", commonMiddlewares(Logging(http.HandlerFunc(userHandler.ProtectedResourceMetadata))))
	mux.Handle("GET /.well-known/oauth-protected-resource/", commonMiddlewares(Logging(http.HandlerFunc(userHandler.ProtectedResourceMetadata))))
	mux.Handle("GET /.well-known/oauth-authorization-server", commonMiddlewares(Logging(http.HandlerFunc(userHandler.AuthorizationServerMetadata))))
	mux.Handle("GET /.well-known/oauth-authorization-server/", commonMiddlewares(Logging(http.HandlerFunc(userHandler.AuthorizationServerMetadata))))
	mux.Handle("POST /register", commonMiddlewares(Logging(http.HandlerFunc(userHandler.RegisterOAuthClient))))
	mux.Handle("GET /authorize", commonMiddlewares(Logging(http.HandlerFunc(userHandler.AuthorizeOAuth))))
	mux.Handle("POST /token", commonMiddlewares(Logging(http.HandlerFunc(userHandler.ExchangeOAuthToken))))

	// ci#739: the public liveness probe. It is registered *outside*
	// AuthMiddleware (and outside the mobile-proxy branch, so a hosted
	// deployment can always be probed) on purpose: the crash watchdog and the
	// ci2 profile's health_http probe poll it unauthenticated, and the 403 the
	// authenticated /api/v1/ mux returned for the undefined path made a healthy
	// host look crashed to a "not 200 means down" watchdog.
	mux.Handle("GET /api/v1/metrics/health", commonMiddlewares(Logging(http.HandlerFunc(metricsHandler.Liveness))))

	registerIntegrationFrontendRoutes := !(debug && strings.TrimSpace(frontendProxy) != "")
	if registerIntegrationFrontendRoutes {
		integrationFrontendWrapper := func(handler http.Handler, isPublic bool) http.Handler {
			if isPublic {
				return commonMiddlewares(handler)
			}
			return commonMiddlewares(FrontendAuthMiddleware(handler))
		}
		if err := integrations.RegisterFrontendRoutes(mux, integrationFrontendWrapper); err != nil {
			log.Fatalf("failed to register integration frontend routes: %v", err)
		}
	} else {
		logging.Infof("Skipping integration frontend route registration in dev proxy mode")
	}

	if frontendProxy == "" {
		routes, err := getFrontendRoutes()
		if err != nil {
			logging.Errorf("Warning: Failed to load routes from routes.json: %v", err)
			routes = []string{}
		}

		integrationFrontendRoutes := map[string]struct{}{}
		for _, integrationDef := range integrations.List() {
			for _, frontendRoute := range integrationDef.FrontendRoutes {
				integrationFrontendRoutes[frontendRoute.Route] = struct{}{}
			}
			for _, frontendPage := range integrationDef.FrontendPages {
				integrationFrontendRoutes[frontendPage.Route] = struct{}{}
			}
			for _, frontendDoc := range integrationDef.FrontendDocs {
				integrationFrontendRoutes[frontendDoc.Route] = struct{}{}
			}
		}

		filteredRoutes := make([]string, 0, len(routes))
		for _, route := range routes {
			if _, reserved := integrationFrontendRoutes[route]; reserved {
				continue
			}
			filteredRoutes = append(filteredRoutes, route)
		}
		routes = filteredRoutes

		for _, route := range routes {
			logging.Debugf("Serving route: %s", route)
			handler := commonMiddlewares(FrontendAuthMiddleware(http.HandlerFunc(ServeFrontendRoute(route, "/index.html"))))
			mux.Handle(route, canonicalIntegrationOverviewHandler(handler, integrationFrontendRoutes))
		}
		mux.Handle("/", commonMiddlewares(FrontendAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if targetPath, ok := deprecatedIntegrationRouteRedirect(r.URL.Path); ok {
				target := targetPath
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, target, http.StatusMovedPermanently)
				return
			}
			if r.URL.Path == "/" {
				// A deployment that opts into the product landing at the root
				// gets the active landing's prerendered document here, for
				// anonymous visitors only (signed-in visitors keep the app
				// entry). The document comes from the generic public
				// ServerExtension route an integration contributes; if no
				// integration provides one, the app entry is served.
				if _, ok := registeredPublicIntegrationRoutes[rootLandingDocumentRoute]; ok &&
					shouldServeRootLanding(r, DB, true) {
					serveRootLandingDocument(w, r, integrationRootAPIs)
					return
				}
				ServeFrontendRoute("/", "index.html")(w, r)
			} else if canonicalPath, ok := canonicalIntegrationOverviewRedirect(r.URL.Path, integrationFrontendRoutes); ok {
				// ci#1450: keep one canonical URL per integration overview; the
				// integrations list and the sidebar link to the trailing slash.
				target := canonicalPath
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, target, http.StatusMovedPermanently)
			} else if tryServeFrontendPageContext(routes, w, r) {
				return
			} else if serveSignUpLandingShell(integrationFrontendRoutes, w, r) {
				// ci#1150: no integration contributes /sign-up on this server, so
				// the tracked landing shell takes over instead of /404.
				return
			} else if tryServeFrontendHTMLRoute(routes, w, r) {
				return
			} else {
				ServeFrontendRoute("/404", ".html")(w, r)
			}
		}))))
	} else {
		proxies := []FrontendProxy{{
			Name:     "frontend",
			Target:   frontendProxy,
			Prefixes: []string{"/"},
		}}

		if err := registerFrontendProxies(mux, proxies, commonMiddlewares); err != nil {
			log.Fatal(err)
		}
	}

	return mux, websocketHandler
}
