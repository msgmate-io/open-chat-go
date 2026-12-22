package server

import "testing"

// TestCoreOwnedPublicRouteSkipsIntegrationDocumentation guards the route
// documentation of core endpoints (the TUI lists the CLI-auth core routes it
// calls) from being mounted as integration handlers, which collides with the
// core registration in BackendRouting and panics at server startup.
func TestCoreOwnedPublicRouteSkipsIntegrationDocumentation(t *testing.T) {
	for _, pattern := range []string{
		"GET /api/user/cli-auth",
		"GET /api/user/cli-auth/poll",
		"GET /api/version",
		"/api/version",
	} {
		if !coreOwnsPublicRoute(pattern) {
			t.Errorf("coreOwnedPublicRoute(%q) = false, want true", pattern)
		}
	}
	for _, pattern := range []string{
		"GET /api/v1/integrations/tui/sessions",
		"POST /api/v1/user/register",
		"GET /public/landing-variant",
	} {
		if coreOwnsPublicRoute(pattern) {
			t.Errorf("coreOwnedPublicRoute(%q) = true, want false", pattern)
		}
	}
}
