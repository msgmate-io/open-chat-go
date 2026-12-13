package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"backend/database"
	"backend/runtimecfg"

	"gorm.io/gorm"
)

// setServeAtRoot pins the resolved deployment setting for one test. The helper
// the handler reads is package-level config, so every case restores it.
func setServeAtRoot(t *testing.T, value string) {
	t.Helper()
	previous := runtimecfg.GetAll()
	t.Cleanup(func() { runtimecfg.SetAll(previous) })
	next := make(map[string]runtimecfg.Value, len(previous)+1)
	for key, entry := range previous {
		next[key] = entry
	}
	next[productLandingServeAtRootEnvKey] = runtimecfg.Value{Value: value}
	runtimecfg.SetAll(next)
}

// TestShouldServeRootLanding is the decision table for the server-rendered root
// landing. It is the whole contract: "/" is the landing only for an anonymous
// GET when the deployment opted in *and* an integration actually contributes a
// root document; every other case keeps the app entry, with no redirect.
func TestShouldServeRootLanding(t *testing.T) {
	cases := []struct {
		name        string
		setting     string
		method      string
		available   bool
		db          *gorm.DB
		cookie      *http.Cookie
		wantLanding bool
	}{
		{name: "toggle on, anonymous, available", setting: "true", method: http.MethodGet, available: true, wantLanding: true},
		{name: "toggle default off keeps the app entry", setting: "", method: http.MethodGet, available: true, wantLanding: false},
		{name: "explicit false keeps the app entry", setting: "false", method: http.MethodGet, available: true, wantLanding: false},
		{name: "truthy variants", setting: "ON", method: http.MethodGet, available: true, wantLanding: true},
		{name: "no integration contributes a document", setting: "true", method: http.MethodGet, available: false, wantLanding: false},
		{name: "only GET navigations", setting: "true", method: http.MethodPost, available: true, wantLanding: false},
		{name: "head keeps the app entry", setting: "true", method: http.MethodHead, available: true, wantLanding: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setServeAtRoot(t, tc.setting)
			req := httptest.NewRequest(tc.method, "/", nil)
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			if got := shouldServeRootLanding(req, tc.db, tc.available); got != tc.wantLanding {
				t.Fatalf("shouldServeRootLanding = %v, want %v", got, tc.wantLanding)
			}
		})
	}
}

// TestShouldServeRootLandingKeepsSignedInVisitorsOnTheAppEntry pins the
// signed-in half: auth is resolved on the server (the same rule
// FrontendAuthMiddleware uses), so a visitor with a valid session keeps the app
// entry even when the toggle is on.
func TestShouldServeRootLandingKeepsSignedInVisitorsOnTheAppEntry(t *testing.T) {
	setServeAtRoot(t, "true")

	db := setupMiddlewareTestDB(t)
	user := createMiddlewareTestUser(t, db, "landing-root-signed-in")
	session := database.Session{
		UserId: user.ID,
		Token:  "landing-root-session-token",
		Expiry: time.Now().Add(time.Hour),
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	signedIn := httptest.NewRequest(http.MethodGet, "/", nil)
	signedIn.AddCookie(&http.Cookie{Name: "session_id", Value: session.Token})
	if shouldServeRootLanding(signedIn, db, true) {
		t.Fatal("a signed-in visitor must keep the app entry at /")
	}

	anonymous := httptest.NewRequest(http.MethodGet, "/", nil)
	if !shouldServeRootLanding(anonymous, db, true) {
		t.Fatal("an anonymous visitor must get the server-rendered landing at /")
	}
}

// TestServeRootLandingDocumentStaysAtTheRoot proves the dispatch is in place: the
// landing handler runs, and the request it sees is the internal document route
// while the response headers mark the document uncacheable per visitor.
func TestServeRootLandingDocumentStaysAtTheRoot(t *testing.T) {
	var gotPath string
	landing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<h1>Product overview</h1><a href="/login">Log in</a><a href="/home">Open app</a>`))
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/?utm_source=x", nil)
	serveRootLandingDocument(rec, req, landing)

	if gotPath != rootLandingDocumentPath {
		t.Fatalf("expected the handler to see %q, got %q", rootLandingDocumentPath, gotPath)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Product overview") {
		t.Fatalf("expected landing markup in the body, got %q", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache, private" {
		t.Fatalf("expected a private no-cache header, got %q", cc)
	}
	if vary := rec.Header().Get("Vary"); vary != "Cookie" {
		t.Fatalf("expected Vary: Cookie, got %q", vary)
	}
}
