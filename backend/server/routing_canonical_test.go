package server

import "testing"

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
