package server

import (
	"net/http"
	"strings"

	"backend/runtimecfg"

	"gorm.io/gorm"
)

// The site root ("/") is the app entry by default.
//
// A deployment can opt into the product landing being the *server-rendered*
// document for the root: `OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT` (declared by
// the private product_landing_pages integration, default false). When it is on,
// an anonymous GET of "/" is answered with the active landing's prerendered
// markup - the URL stays "/", there is no 30x and no client-side navigate().
//
// The core names the setting and the *route contract* only; the landing markup,
// the active variant and the per-variant documents all live in the integration.
const productLandingServeAtRootEnvKey = "OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT"

// rootLandingDocumentRoute is the generic public ServerExtension route an
// integration contributes to supply the document served at the root. A build
// without such an integration never registers it, so the root falls back to the
// app entry.
const rootLandingDocumentRoute = "GET /public/landing-root"

// rootLandingDocumentPath is the path the root handler dispatches to for that
// route (the route is mounted on the same serve mux as the handler).
const rootLandingDocumentPath = "/public/landing-root"

// productLandingServeAtRootEnabled reports the resolved deployment setting.
// Unknown/unset means off: the app entry keeps the root.
func productLandingServeAtRootEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(runtimecfg.GetAll()[productLandingServeAtRootEnvKey].Value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// shouldServeRootLanding reports whether this request must be answered with the
// integration's landing document instead of the app entry.
//
// Signed-in visitors are excluded: the server resolves the session with the
// same rule FrontendAuthMiddleware uses to decide whether a visitor is
// anonymous, so "/" keeps the app entry for a signed-in user. A session lookup
// error also keeps the app entry - the root must never fail open onto the
// public landing document for a visitor the server cannot classify.
func shouldServeRootLanding(r *http.Request, db *gorm.DB, landingAvailable bool) bool {
	if !landingAvailable {
		return false
	}
	if r.Method != http.MethodGet {
		return false
	}
	if !productLandingServeAtRootEnabled() {
		return false
	}
	if _, authorized, err := resolveValidSessionFromRequest(db, r); err != nil {
		return false
	} else if authorized {
		return false
	}
	return true
}

// serveRootLandingDocument dispatches the root request to the integration's
// public landing-document route. The request stays a "/" response as far as the
// client is concerned: only the internal path is rewritten.
func serveRootLandingDocument(w http.ResponseWriter, r *http.Request, landing http.Handler) {
	dispatch := r.Clone(r.Context())
	dispatch.URL.Path = rootLandingDocumentPath
	dispatch.URL.RawPath = ""
	dispatch.URL.RawQuery = ""
	dispatch.RequestURI = rootLandingDocumentPath

	// The document is chosen per request (active variant, who is signed in), so
	// a shared cache must never replay one visitor's response for another.
	w.Header().Set("Vary", "Cookie")
	w.Header().Set("Cache-Control", "no-cache, private")
	landing.ServeHTTP(w, dispatch)
}
