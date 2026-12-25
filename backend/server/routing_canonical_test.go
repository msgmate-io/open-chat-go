package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCanonicalIntegrationOverviewRedirect(t *testing.T) {
	tests := []struct {
		name                      string
		requestPath               string
		integrationFrontendRoutes map[string]struct{}
		wantPath                  string
		wantOK                    bool
	}{
		{
			name:        "no-slash overview redirects",
			requestPath: "/integrations/product_landing_pages",
			wantPath:    "/integrations/product_landing_pages/",
			wantOK:      true,
		},
		{
			name:        "already canonical",
			requestPath: "/integrations/product_landing_pages/",
		},
		{
			name:        "integrations root is not an overview",
			requestPath: "/integrations",
		},
		{
			name:        "deeper page is not the overview",
			requestPath: "/integrations/product_landing_pages/settings",
		},
		{
			name:        "unrelated route",
			requestPath: "/chat",
		},
		{
			name:                      "exact integration-owned page keeps the no-slash path",
			requestPath:               "/integrations/company_workspace",
			integrationFrontendRoutes: map[string]struct{}{"/integrations/company_workspace": {}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotOK := canonicalIntegrationOverviewRedirect(tc.requestPath, tc.integrationFrontendRoutes)
			if gotPath != tc.wantPath || gotOK != tc.wantOK {
				t.Fatalf("canonicalIntegrationOverviewRedirect(%q) = (%q, %v), want (%q, %v)",
					tc.requestPath, gotPath, gotOK, tc.wantPath, tc.wantOK)
			}
		})
	}
}

func TestCanonicalIntegrationOverviewHandlerRunsBeforeNext(t *testing.T) {
	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})
	handler := canonicalIntegrationOverviewHandler(next, map[string]struct{}{})

	req := httptest.NewRequest(http.MethodGet, "/integrations/product_landing_pages?tab=pages", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if nextCalled {
		t.Fatal("the wrapped handler ran instead of the canonical redirect")
	}
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMovedPermanently)
	}
	if got, want := rec.Header().Get("Location"), "/integrations/product_landing_pages/?tab=pages"; got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}

	req = httptest.NewRequest(http.MethodGet, "/integrations/company_workspace", nil)
	rec = httptest.NewRecorder()
	canonicalIntegrationOverviewHandler(next, map[string]struct{}{"/integrations/company_workspace": {}}).ServeHTTP(rec, req)
	if !nextCalled {
		t.Fatal("an exact integration-owned page must reach the route handler")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestDeprecatedIntegrationRouteRedirect(t *testing.T) {
	tests := []struct {
		requestPath string
		wantPath    string
		wantOK      bool
	}{
		{requestPath: "/integrations/docker_sandbox", wantPath: "/integrations/msgmate_sandboxes/", wantOK: true},
		{requestPath: "/integrations/docker_sandbox/", wantPath: "/integrations/msgmate_sandboxes/", wantOK: true},
		{requestPath: "/integrations/docker_sandbox/sandboxes", wantPath: "/integrations/msgmate_sandboxes/sandboxes", wantOK: true},
		{requestPath: "/integrations/docker_sandbox/sandboxes/add", wantPath: "/integrations/msgmate_sandboxes/sandboxes/add", wantOK: true},
		{requestPath: "/integrations/msgmate_sandboxes/", wantPath: "", wantOK: false},
		{requestPath: "/integrations/docker_sandbox_other", wantPath: "", wantOK: false},
		{requestPath: "/chat", wantPath: "", wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.requestPath, func(t *testing.T) {
			gotPath, gotOK := deprecatedIntegrationRouteRedirect(tc.requestPath)
			if gotPath != tc.wantPath || gotOK != tc.wantOK {
				t.Fatalf("deprecatedIntegrationRouteRedirect(%q) = (%q, %v), want (%q, %v)",
					tc.requestPath, gotPath, gotOK, tc.wantPath, tc.wantOK)
			}
		})
	}
}

func TestDeprecatedIntegrationRouteHandlerRedirectsBeforeNext(t *testing.T) {
	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})
	handler := deprecatedIntegrationRouteHandler(next)

	req := httptest.NewRequest(http.MethodGet, "/integrations/docker_sandbox/sandboxes?tab=1", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if nextCalled {
		t.Fatal("next handler ran instead of the legacy integration redirect")
	}
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMovedPermanently)
	}
	if got, want := rec.Header().Get("Location"), "/integrations/msgmate_sandboxes/sandboxes?tab=1"; got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}

	req = httptest.NewRequest(http.MethodGet, "/integrations/docker_sandbox/", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if got, want := rec.Header().Get("Location"), "/integrations/msgmate_sandboxes/"; got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}
}
