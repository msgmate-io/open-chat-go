package integrations

import (
	"encoding/json"
	"net/http"
	"strings"

	"backend/database"
	"backend/runtimecfg"

	"gorm.io/gorm"
)

// productLandingRootRedirectEnvKey is the setting the private
// product_landing_pages integration declares (RuntimeEnvVar with the same key,
// alias `integrations.product_landing_pages.root_redirect`). The core only reads
// the resolved value to publish it alongside the active variant; the setting
// itself, its default and its documentation live in the integration.
const productLandingRootRedirectEnvKey = "OCI_PRODUCT_LANDING_PAGES_ROOT_REDIRECT"

func productLandingTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// PublicProductLandingVariant reports which landing-page variant is active.
//
// The landing pages are public pages, so the active variant name and the route
// list cannot sit behind the authenticated API: an anonymous visitor must render
// the same (currently active) landing the operators switched to. The handler is
// registered on the root mux (not under /api/v1) and exposes only public page
// metadata - never operator identity or drafts' markup.
//
//	@Summary      Public active landing variant
//	@Description  Returns the active landing-page variant and the routes every variant serves.
//	@Tags         integrations
//	@Produce      json
//	@Success      200 {object} productLandingVariantListResponse
//	@Router       /public/landing-variant [get]
func PublicProductLandingVariant(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		resp := productLandingVariantListResponse{
			IntegrationId: database.ProductLandingPageIntegrationID,
			PreviewBase:   "/landing",
			Rows:          []productLandingVariantRow{},
		}
		if db != nil {
			if err := database.SeedProductLandingPageVariants(db); err == nil {
				if rows, err := database.ListProductLandingPageVariants(db); err == nil {
					for _, row := range rows {
						if row.Active {
							resp.Active = row.Name
						}
						resp.Rows = append(resp.Rows, productLandingVariantToRow(row))
					}
				}
			}
		}
		// Never leave the frontend without a variant: an unseeded/failed read
		// falls back to the modern default (the static page set is bundled).
		if resp.Active == "" {
			resp.Active = database.ProductLandingVariantModern
		}
		resp.RedirectRoot = productLandingTruthy(runtimecfg.GetAll()[productLandingRootRedirectEnvKey].Value)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		json.NewEncoder(w).Encode(resp)
	}
}
