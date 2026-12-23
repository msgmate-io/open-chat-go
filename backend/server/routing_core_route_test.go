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

func TestIntegrationRouteAllowsRootMount(t *testing.T) {
	cases := []struct {
		name string
		auth []string
		want bool
	}{
		{name: "public route", auth: nil, want: true},
		{name: "capability route", auth: []string{"capability"}, want: true},
		{name: "admin route", auth: []string{"admin"}, want: false},
		{name: "session route", auth: []string{"SessionAuth"}, want: false},
		{name: "admin and capability", auth: []string{"admin", "capability"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := integrationRouteAllowsRootMount(tc.auth); got != tc.want {
				t.Fatalf("integrationRouteAllowsRootMount(%v) = %v, want %v", tc.auth, got, tc.want)
			}
		})
	}
}
