package server

// Some stuff stolen from 'https://github.com/dreamsofcode-io/nethttp'
import (
	"backend/database"
	"backend/integrations"
	"backend/runtimecfg"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"gorm.io/gorm"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"backend/logging"
)

type Middleware func(http.Handler) http.Handler

func CreateStack(xs ...Middleware) Middleware {
	return func(next http.Handler) http.Handler {
		for i := len(xs) - 1; i >= 0; i-- {
			x := xs[i]
			next = x(next)
		}

		return next
	}
}

type wrappedWriter struct {
	http.ResponseWriter
	statusCode int
}

func (w *wrappedWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *wrappedWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *wrappedWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}

	return hijacker.Hijack()
}

func (w *wrappedWriter) Push(target string, opts *http.PushOptions) error {
	pusher, ok := w.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}

	return pusher.Push(target, opts)
}

func (w *wrappedWriter) WriteHeader(statusCode int) {
	w.ResponseWriter.WriteHeader(statusCode)
	w.statusCode = statusCode
}

func Logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		wrapped := &wrappedWriter{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		next.ServeHTTP(wrapped, r)

		logging.Infof("%v %v %v %v", wrapped.statusCode, r.Method, r.URL.Path, time.Since(start))

		if jsonData := r.Context().Value("json"); jsonData != nil {
			logging.Debugf("JSON Body: %v", jsonData)
		}
	})
}

func APINoCacheMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestURI := ""
		if r != nil {
			requestURI = strings.TrimSpace(r.RequestURI)
		}
		isAPIPath := r != nil && (r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/"))
		isAPIRequestURI := requestURI == "/api" || strings.HasPrefix(requestURI, "/api/")
		if isAPIPath || isAPIRequestURI {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
		}
		next.ServeHTTP(w, r)
	})
}

const UserContextKey = "user"

func UserFromContext(ctx context.Context) *database.User {
	user, ok := ctx.Value(UserContextKey).(*database.User)
	if !ok {
		return nil
	}
	return user
}

// authBusyRetryPolicy bounds how long an authentication lookup retries a
// transient SQLite lock. The startup bootstrap policy (20 attempts, up to 5s
// backoff) is deliberately generous but far too slow for a live request path,
// so the auth path uses a short, bounded budget instead.
var authBusyRetryPolicy = database.BusyRetryPolicy{
	Attempts:     3,
	InitialDelay: 50 * time.Millisecond,
	MaxDelay:     250 * time.Millisecond,
}

// runAuthQuery runs one authentication-path database operation, retrying it
// while SQLite reports transient lock contention ("database is locked" /
// SQLITE_BUSY). Without this, a momentary write lock on the shared database
// file makes a token/user lookup return no rows, which the auth middleware
// cannot distinguish from a genuinely invalid credential and therefore reports
// as a hard 403 - i.e. a transient backend hiccup is surfaced as an
// authentication failure (open-chat-go-ci#854).
func runAuthQuery(label string, operation func() error) error {
	return database.RetryOnBusyWithPolicy(context.Background(), authBusyRetryPolicy, label, operation)
}

func resolveUserFromBearerToken(DB *gorm.DB, r *http.Request) (*database.User, *database.AccessToken, bool) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader == "" || !strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		return nil, nil, false
	}
	rawToken := strings.TrimSpace(authHeader[7:])
	if rawToken == "" {
		return nil, nil, false
	}
	h := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(h[:])

	var accessToken database.AccessToken
	if err := runAuthQuery("auth: access token lookup", func() error {
		return DB.Where("token_hash = ?", tokenHash).First(&accessToken).Error
	}); err != nil {
		return nil, nil, false
	}
	if accessToken.RevokedAt != nil {
		return nil, nil, false
	}
	if accessToken.ExpiresAt != nil && accessToken.ExpiresAt.Before(time.Now()) {
		return nil, nil, false
	}

	// Restricted (audience-bound) tokens are default-deny: they are only
	// valid on explicitly allowlisted routes and must carry the required
	// scope for the route.
	if strings.TrimSpace(accessToken.Audience) != "" {
		requiredScope, routeAllowed := matchRestrictedTokenRoute(accessToken.Audience, r.Method, r.URL.Path)
		if !routeAllowed {
			return nil, nil, false
		}
		if requiredScope != "" && !accessToken.HasScope(requiredScope) {
			return nil, nil, false
		}
	}

	// Tokens derived from a parent credential (e.g. exchanged browser
	// tokens) become invalid as soon as the parent is revoked or expired.
	if accessToken.ParentTokenId != nil {
		var parent database.AccessToken
		if err := runAuthQuery("auth: parent token lookup", func() error {
			return DB.First(&parent, "id = ?", *accessToken.ParentTokenId).Error
		}); err != nil {
			return nil, nil, false
		}
		if parent.RevokedAt != nil {
			return nil, nil, false
		}
		if parent.ExpiresAt != nil && parent.ExpiresAt.Before(time.Now()) {
			return nil, nil, false
		}
	}

	var user database.User
	if err := runAuthQuery("auth: user lookup", func() error {
		return DB.First(&user, "id = ?", accessToken.UserId).Error
	}); err != nil {
		return nil, nil, false
	}
	// EnsureAccountStateRowForUser performs an idempotent write on every bearer
	// request, so it is a prime source of transient lock contention under load.
	if err := runAuthQuery("auth: ensure account state", func() error {
		return database.EnsureAccountStateRowForUser(DB, &user)
	}); err != nil {
		return nil, nil, false
	}

	now := time.Now()
	DB.Model(&database.AccessToken{}).Where("id = ?", accessToken.ID).Update("last_used_at", &now)

	return &user, &accessToken, true
}

func sessionTokensFromRequest(r *http.Request) []string {
	if r == nil {
		return nil
	}

	tokens := make([]string, 0)
	seen := map[string]struct{}{}
	for _, cookie := range r.Cookies() {
		if cookie.Name != "session_id" {
			continue
		}
		token := strings.TrimSpace(cookie.Value)
		if token == "" {
			continue
		}
		if _, exists := seen[token]; exists {
			continue
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}

	return tokens
}

func resolveValidSessionFromRequest(DB *gorm.DB, r *http.Request) (*database.Session, bool, error) {
	if DB == nil {
		return nil, false, nil
	}

	now := time.Now()
	for _, token := range sessionTokensFromRequest(r) {
		var session database.Session
		if err := DB.First(&session, "token = ?", token).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				continue
			}
			return nil, false, err
		}
		if session.Expiry.Before(now) {
			continue
		}
		return &session, true, nil
	}

	return nil, false, nil
}

// ImpersonatorContextKey holds the admin user behind an active impersonation.
// It is only set when the request carries a valid admin
// "oc_impersonator_session" cookie alongside an impersonated session.
const ImpersonatorContextKey = "impersonator"

// ImpersonatorFromContext returns the admin user when the request is an
// impersonation session.
func ImpersonatorFromContext(ctx context.Context) (*database.User, bool) {
	if ctx == nil {
		return nil, false
	}
	user, ok := ctx.Value(ImpersonatorContextKey).(*database.User)
	return user, ok && user != nil
}

// resolveImpersonatorFromRequest loads the admin behind an active impersonation
// from the "oc_impersonator_session" cookie. The cookie must reference a valid,
// unexpired session owned by an admin.
func resolveImpersonatorFromRequest(DB *gorm.DB, r *http.Request) (*database.User, bool) {
	if DB == nil || r == nil {
		return nil, false
	}
	token := ""
	for _, cookie := range r.Cookies() {
		if cookie.Name != "oc_impersonator_session" {
			continue
		}
		if value := strings.TrimSpace(cookie.Value); value != "" {
			token = value
			break
		}
	}
	if token == "" {
		return nil, false
	}
	var session database.Session
	if err := DB.First(&session, "token = ?", token).Error; err != nil {
		return nil, false
	}
	if session.Expiry.Before(time.Now()) {
		return nil, false
	}
	var admin database.User
	if err := DB.First(&admin, "id = ?", session.UserId).Error; err != nil {
		return nil, false
	}
	if !admin.IsAdmin {
		return nil, false
	}
	return &admin, true
}

func isEmailVerificationExemptAPIPath(path string) bool {
	switch path {
	case "/api/v1/user/self", "/api/v1/user/logout", "/api/v1/integrations/account_management/email-verification/status", "/api/v1/integrations/account_management/email-verification/request", "/api/v1/integrations/account_management/email-verification/verify":
		return true
	default:
		return false
	}
}

func enforceEmailVerificationForAPI(DB *gorm.DB, r *http.Request, userID uint) error {
	if !database.RequireEmailVerificationFromRuntimeConfig() {
		return nil
	}
	verified, err := database.IsUserEmailVerified(DB, userID)
	if err != nil {
		return err
	}
	if verified {
		return nil
	}
	if isEmailVerificationExemptAPIPath(r.URL.Path) {
		return nil
	}
	return errors.New("email verification required")
}

// enforceAccountNotSuspended blocks requests from accounts the
// account_management integration has administratively suspended. It writes the
// response and returns false when the request must not proceed.
func enforceAccountNotSuspended(DB *gorm.DB, userID uint, w http.ResponseWriter) bool {
	suspended, err := database.IsUserSuspended(DB, userID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "account_state_unavailable", "Unable to load account state")
		return false
	}
	if suspended {
		writeAPIError(w, http.StatusForbidden, "account_suspended", "account suspended")
		return false
	}
	return true
}

func cookieSecureFromRequest(r *http.Request) bool {
	return r != nil && (r.TLS != nil ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Ssl"), "on"))
}

func cookieDomainFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}

	host := strings.TrimSpace(r.Host)
	if host == "" {
		return ""
	}

	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}

	host = strings.Trim(host, "[]")
	if host == "" {
		return ""
	}
	if host == "localhost" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ""
	}

	return host
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	secure := cookieSecureFromRequest(r)

	hostOnlyCookie := &http.Cookie{
		Name:     "session_id",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
	http.SetCookie(w, hostOnlyCookie)

	if domain := cookieDomainFromRequest(r); domain != "" {
		domainCookie := &http.Cookie{
			Name:     "session_id",
			Value:    "",
			Path:     "/",
			Domain:   domain,
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteStrictMode,
		}
		http.SetCookie(w, domainCookie)
	}
}

func AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		DB, ok := r.Context().Value("db").(*gorm.DB)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database")
			return
		}

		if user, accessToken, ok := resolveUserFromBearerToken(DB, r); ok {
			if !enforceAccountNotSuspended(DB, user.ID, w) {
				return
			}
			if err := enforceEmailVerificationForAPI(DB, r, user.ID); err != nil {
				writeAPIError(w, http.StatusForbidden, "email_verification_required", "email verification required")
				return
			}
			ctx := context.WithValue(r.Context(), UserContextKey, user)
			ctx = database.ContextWithAccessToken(ctx, accessToken)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		tokens := sessionTokensFromRequest(r)
		if len(tokens) == 0 {
			writeAPIError(w, http.StatusForbidden, "forbidden", "Forbidden")
			return
		}

		session, found, err := resolveValidSessionFromRequest(DB, r)
		if err != nil {
			writeAPIError(w, http.StatusForbidden, "forbidden", "Forbidden")
			logging.Debugf("%v", err)
			return
		}
		if !found {
			clearSessionCookie(w, r)
			writeAPIError(w, http.StatusForbidden, "invalid_token", "Invalid token")
			return
		}

		var user database.User
		if err := DB.First(&user, "id = ?", session.UserId).Error; err != nil {
			writeAPIError(w, http.StatusForbidden, "forbidden", "Forbidden")
			return
		}
		if err := database.EnsureAccountStateRowForUser(DB, &user); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "account_state_unavailable", "Unable to load user state")
			return
		}
		if !enforceAccountNotSuspended(DB, user.ID, w) {
			return
		}
		if err := enforceEmailVerificationForAPI(DB, r, user.ID); err != nil {
			writeAPIError(w, http.StatusForbidden, "email_verification_required", "email verification required")
			return
		}

		ctx := context.WithValue(r.Context(), UserContextKey, &user)
		if impersonator, ok := resolveImpersonatorFromRequest(DB, r); ok {
			ctx = context.WithValue(ctx, ImpersonatorContextKey, impersonator)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func OptionalAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		DB, ok := r.Context().Value("db").(*gorm.DB)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}

		if user, accessToken, ok := resolveUserFromBearerToken(DB, r); ok {
			ctx := context.WithValue(r.Context(), UserContextKey, user)
			ctx = database.ContextWithAccessToken(ctx, accessToken)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		tokens := sessionTokensFromRequest(r)
		if len(tokens) == 0 {
			next.ServeHTTP(w, r)
			return
		}

		session, found, err := resolveValidSessionFromRequest(DB, r)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if !found {
			next.ServeHTTP(w, r)
			return
		}

		var user database.User
		if err := DB.First(&user, "id = ?", session.UserId).Error; err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if err := database.EnsureAccountStateRowForUser(DB, &user); err != nil {
			next.ServeHTTP(w, r)
			return
		}
		// Suspended accounts are treated as anonymous on optional-auth routes.
		if suspended, err := database.IsUserSuspended(DB, user.ID); err != nil || suspended {
			next.ServeHTTP(w, r)
			return
		}

		ctx := context.WithValue(r.Context(), UserContextKey, &user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// PublicRoutes are the frontend routes an anonymous visitor may load. "/home"
// is the stable app entry (the landing can own "/"), so it has to stay public:
// the app entry itself is what offers the login/sign-up tabs.
var PublicRoutes = []string{
	"/", "/home", "/docs", "/models", "/tools", "/compare", "/team",
	"/interaction", "/interaction_renderer", "/callback", "/signup-request-send",
	"/sign-up", "/email-verification", "/mobile",
	// Public landing pages contributed by the product_landing_pages
	// integration: an anonymous visitor must be able to open (and share) any
	// landing route or variant preview, not be bounced to /login by the
	// frontend auth middleware. The pages themselves are public by definition.
	"/overview", "/framework", "/evaluations_and_benchmarks",
	"/company_ai_integration", "/faq_page", "/landing", "/integrations",
	"/product_landing_pages",
}

func isPublicFrontendRoute(path string) bool {
	for _, route := range PublicRoutes {
		if path == route || strings.HasPrefix(path, route+"/") {
			return true
		}
	}
	return false
}

func FrontendAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(strings.TrimSpace(runtimecfg.GetAll()["MOBILE_ROUTE_API_WS_TO_UPSTREAM"].Value), "true") {
			next.ServeHTTP(w, r)
			return
		}

		accept := r.Header.Get("Accept")
		if !strings.Contains(accept, "text/html") {
			next.ServeHTTP(w, r)
			return
		}

		DB, _ := r.Context().Value("db").(*gorm.DB)
		session, authorized, _ := resolveValidSessionFromRequest(DB, r)
		if !authorized {
			http.SetCookie(w, &http.Cookie{
				Name:     "oc_client_state",
				Value:    "false",
				Path:     "/",
				MaxAge:   0,
				HttpOnly: false,
				Secure:   cookieSecureFromRequest(r),
				SameSite: http.SameSiteStrictMode,
			})
			if isPublicFrontendRoute(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			if r.URL.Path == "/login" {
				next.ServeHTTP(w, r)
				return
			}
			target := r.URL.RequestURI()
			if !strings.HasPrefix(target, "/") {
				target = "/chat"
			}
			escapedTarget := url.QueryEscape(target)
			http.Redirect(w, r, "/login?redirect="+escapedTarget+"&next="+escapedTarget, http.StatusFound)
			return
		}

		http.SetCookie(w, &http.Cookie{
			Name:     "oc_client_state",
			Value:    "true",
			Path:     "/",
			MaxAge:   0,
			HttpOnly: false,
			Secure:   cookieSecureFromRequest(r),
			SameSite: http.SameSiteStrictMode,
		})

		if r.URL.Path == "/login" {
			http.Redirect(w, r, "/chat", http.StatusFound)
			return
		}
		if session == nil {
			next.ServeHTTP(w, r)
			return
		}

		var currentUser database.User
		if err := DB.First(&currentUser, "id = ?", session.UserId).Error; err != nil {
			next.ServeHTTP(w, r)
			return
		}

		if suspended, err := database.IsUserSuspended(DB, currentUser.ID); err == nil && suspended {
			clearSessionCookie(w, r)
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/integrations/") {
			remainder := strings.TrimPrefix(r.URL.Path, "/integrations/")
			parts := strings.SplitN(remainder, "/", 2)
			integrationName := strings.TrimSpace(parts[0])
			if integrationName != "" {
				visible, visErr := integrations.IsVisibleByName(DB, &currentUser, integrationName)
				if visErr == nil && !visible {
					http.Redirect(w, r, "/chat", http.StatusFound)
					return
				}
			}
		}

		if database.RequireEmailVerificationFromRuntimeConfig() {
			verified, verifyErr := database.IsUserEmailVerified(DB, session.UserId)
			if verifyErr == nil && !verified && r.URL.Path != "/email-verification" {
				http.Redirect(w, r, "/email-verification", http.StatusFound)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}
