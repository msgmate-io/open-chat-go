package integrations

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"backend/database"
	"backend/server/util"
)

// This file exposes the landing-page *variant* model (ci#858 follow-up). A
// variant is one complete landing-page set (the modern marketing landing, the
// preserved technical landing, ...). Exactly one variant is active and serves
// the public landing routes; the others remain previewable under
// /landing/<variant>/<route>.
//
// Reads are available to every authenticated user (the public pages and the
// preview shell need to know what is active). Activation is admin-only.

type productLandingVariantRow struct {
	Name        string          `json:"name"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Routes      json.RawMessage `json:"routes"`
	Active      bool            `json:"active"`
	SortOrder   int             `json:"sort_order"`
	UpdatedBy   string          `json:"updated_by"`
	UpdatedAt   string          `json:"updated_at"`
}

type productLandingVariantListResponse struct {
	IntegrationId string                     `json:"integration_id"`
	Active        string                     `json:"active"`
	Rows          []productLandingVariantRow `json:"rows"`
	PreviewBase   string                     `json:"preview_base"`
	// RedirectRoot mirrors the integration's opt-in `root_redirect` setting:
	// when true, a direct (hard) visit to "/" by an anonymous visitor is routed
	// to the active landing entry page. Default false.
	RedirectRoot bool `json:"redirect_root"`
}

type productLandingVariantActivateResponse struct {
	IntegrationId string                   `json:"integration_id"`
	Active        string                   `json:"active"`
	Row           productLandingVariantRow `json:"row"`
}

func productLandingVariantToRow(row database.ProductLandingPageVariant) productLandingVariantRow {
	routes := row.Routes
	if len(routes) == 0 {
		routes = json.RawMessage("[]")
	}
	return productLandingVariantRow{
		Name:        row.Name,
		Label:       row.Label,
		Description: row.Description,
		Routes:      routes,
		Active:      row.Active,
		SortOrder:   row.SortOrder,
		UpdatedBy:   row.UpdatedBy,
		UpdatedAt:   row.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
}

// ListProductLandingPageVariants returns every seeded landing variant plus which
// one is active.
//
//	@Summary      List product landing page variants
//	@Description  Returns the landing-page variants (page sets), their routes and the active one.
//	@Tags         integrations
//	@Produce      json
//	@Success      200 {object} productLandingVariantListResponse
//	@Router       /api/v1/integrations/product_landing_pages/variants [get]
func (h *IntegrationsHandler) ListProductLandingPageVariants(w http.ResponseWriter, r *http.Request) {
	DB, _, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}
	// Self-heal a database that predates the seed migration: a fresh checkout or
	// a restored dump still gets the complete default variant set on first read.
	if err := database.SeedProductLandingPageVariants(DB); err != nil {
		http.Error(w, "Failed to ensure product landing variant defaults", http.StatusInternalServerError)
		return
	}

	rows, err := database.ListProductLandingPageVariants(DB)
	if err != nil {
		http.Error(w, "Unable to list landing variants", http.StatusInternalServerError)
		return
	}
	resp := productLandingVariantListResponse{
		IntegrationId: database.ProductLandingPageIntegrationID,
		Rows:          make([]productLandingVariantRow, 0, len(rows)),
		PreviewBase:   "/landing",
	}
	for _, row := range rows {
		if row.Active {
			resp.Active = row.Name
		}
		resp.Rows = append(resp.Rows, productLandingVariantToRow(row))
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// ActivateProductLandingPageVariant switches the active landing variant. The
// switch is transactional (exactly one active afterwards) and the previous
// variant stays available under /landing/<variant>/<route>.
//
//	@Summary      Activate a product landing page variant
//	@Description  Makes one landing-page variant the active one served at the public landing routes.
//	@Tags         integrations
//	@Produce      json
//	@Success      200 {object} productLandingVariantActivateResponse
//	@Router       /api/v1/admin/integrations/product_landing_pages/variants/{name}/activate [post]
func (h *IntegrationsHandler) ActivateProductLandingPageVariant(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}
	if user == nil || !user.IsAdmin {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		http.Error(w, "variant name is required", http.StatusBadRequest)
		return
	}
	if err := database.ActivateProductLandingPageVariant(DB, name, user.Username); err != nil {
		switch {
		case errors.Is(err, database.ErrUnknownProductLandingVariant):
			http.Error(w, err.Error(), http.StatusNotFound)
		default:
			http.Error(w, "Unable to activate landing variant", http.StatusInternalServerError)
		}
		return
	}
	var row database.ProductLandingPageVariant
	if err := DB.Where("integration_id = ? AND name = ?", database.ProductLandingPageIntegrationID, strings.ToLower(strings.TrimSpace(name))).
		First(&row).Error; err != nil {
		http.Error(w, "Activated variant could not be read back", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(productLandingVariantActivateResponse{
		IntegrationId: database.ProductLandingPageIntegrationID,
		Active:        row.Name,
		Row:           productLandingVariantToRow(row),
	})
}
