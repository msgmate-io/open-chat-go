package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProductLandingPageVariant is the monorepo half of the landing-page *variant*
// model (ci#858 follow-up): the private product_landing_pages integration owns
// one page set per variant (a modern marketing landing, the preserved technical
// landing, and any preview set), and this table records which set is currently
// active plus the routes each set serves.
//
// Exactly one variant per integration is active. The active variant is rendered
// at the public landing routes (/ and /overview); inactive variants stay
// previewable under /landing/<variant>/<route> so a redesign can be reviewed
// before it becomes the default.
//
// The table is soft-deletable via Model, so every "ensure/activate" path uses an
// upsert that revives a tombstone instead of inserting (ci#1154).
type ProductLandingPageVariant struct {
	Model
	IntegrationId string `json:"integration_id" gorm:"type:varchar(128);index;uniqueIndex:idx_product_landing_variant_integration_name"`
	// Name is the alternate_name used in preview URLs
	// (/landing/<name>/<route>).
	Name        string `json:"name" gorm:"type:varchar(64);uniqueIndex:idx_product_landing_variant_integration_name"`
	Label       string `json:"label" gorm:"type:varchar(120)"`
	Description string `json:"description" gorm:"type:text"`
	// Routes is the ordered JSON array of {route,label,description} entries this
	// variant can serve. The integration repo is the source of truth for the
	// page markup; this list lets the settings UI (and the preview shell) know
	// what a variant offers without reading its source.
	Routes    json.RawMessage `json:"routes" gorm:"type:jsonb"`
	Active    bool            `json:"active" gorm:"default:false;index"`
	SortOrder int             `json:"sort_order" gorm:"default:0"`
	UpdatedBy string          `json:"updated_by" gorm:"type:varchar(128)"`
}

// TableName keeps the table name stable for migrations and ops queries.
func (ProductLandingPageVariant) TableName() string {
	return "product_landing_page_variants"
}

const (
	// ProductLandingVariantModern is the default active landing: the modern
	// marketing surface.
	ProductLandingVariantModern = "modern"

	// ProductLandingVariantTechnicalLanding preserves the previous technical
	// overview page so its content stays available and maintainable.
	ProductLandingVariantTechnicalLanding = "technical_landing"

	// ProductLandingVariantNameMaxLength caps an alternate_name (it is a URL
	// path segment).
	ProductLandingVariantNameMaxLength = 64

	// ProductLandingVariantLabelMaxLength caps the display label.
	ProductLandingVariantLabelMaxLength = 120
)

// ErrUnknownProductLandingVariant is returned when a variant name is not one of
// the seeded variants.
var ErrUnknownProductLandingVariant = errors.New("unknown product landing page variant")

// ErrProductLandingVariantUnresolvable is returned when no active variant can be
// determined (an empty/corrupt table); callers fall back to the modern default.
var ErrProductLandingVariantUnresolvable = errors.New("no active product landing page variant")

func landingVariantRoutes(entries ...ProductLandingVariantRoute) json.RawMessage {
	raw, err := json.Marshal(entries)
	if err != nil {
		// Static data: a marshal failure is a programming error, not runtime
		// input. Panic keeps the seed from silently shipping empty routes.
		panic(err)
	}
	return raw
}

// ProductLandingVariantRoute is one route a variant serves. `Route` is the
// public path (e.g. /framework); the integration renders it with the variant's
// page set.
type ProductLandingVariantRoute struct {
	Route       string `json:"route"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

var landingVariantCommonRoutes = []ProductLandingVariantRoute{
	{Route: "/overview", Label: "Overview", Description: "Entry hub for the landing pages."},
	{Route: "/company_ai_integration", Label: "AI integration", Description: "Open-Chat as a self-hosted company AI layer."},
	{Route: "/framework", Label: "AI framework", Description: "Embed Open-Chat through a typed API and generated clients."},
	{Route: "/evaluations_and_benchmarks", Label: "Benchmarks", Description: "Evaluations, benchmarks and release gates."},
	{Route: "/faq_page", Label: "FAQ", Description: "Hosting, data, licensing and pricing questions."},
}

// ProductLandingVariantDefaults is the ordered seed set. The modern variant is
// active on a fresh install; the technical landing is kept as a maintained
// alternate so the earlier overview content never gets lost.
var ProductLandingVariantDefaults = []ProductLandingPageVariant{
	{
		IntegrationId: ProductLandingPageIntegrationID,
		Name:          ProductLandingVariantModern,
		Label:         "Modern marketing landing",
		Description:   "Cinematic marketing surface: hero, product value props, comparison and team pages.",
		Routes: landingVariantRoutes(append(append([]ProductLandingVariantRoute{},
			landingVariantCommonRoutes...),
			ProductLandingVariantRoute{Route: "/compare", Label: "Comparison", Description: "How Open-Chat compares to other platforms."},
			ProductLandingVariantRoute{Route: "/team", Label: "Team", Description: "How Open-Chat is maintained: roles and working in the open."},
		)...),
		Active:    true,
		SortOrder: 10,
	},
	{
		IntegrationId: ProductLandingPageIntegrationID,
		Name:          ProductLandingVariantTechnicalLanding,
		Label:         "Technical landing (preserved)",
		Description:   "The previous technical overview: product-page hub, architecture and deployment detail. Maintained as an alternate landing.",
		Routes: landingVariantRoutes(append([]ProductLandingVariantRoute{},
			landingVariantCommonRoutes...)...),
		Active:    false,
		SortOrder: 20,
	},
}

// ProductLandingVariantNames returns the seeded variant names in default order.
func ProductLandingVariantNames() []string {
	names := make([]string, 0, len(ProductLandingVariantDefaults))
	for _, def := range ProductLandingVariantDefaults {
		names = append(names, def.Name)
	}
	return names
}

// IsKnownProductLandingVariant reports whether name is a seeded variant.
func IsKnownProductLandingVariant(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	for _, def := range ProductLandingVariantDefaults {
		if def.Name == normalized {
			return true
		}
	}
	return false
}

// SeedProductLandingPageVariants ensures every default variant exists without
// overwriting operator changes (label/description/routes stay as edited, and the
// active flag is never reset), then guarantees exactly one active variant:
// when none is active, the modern default is activated.
func SeedProductLandingPageVariants(db *gorm.DB) error {
	if db == nil {
		return errors.New("nil database")
	}
	for _, def := range ProductLandingVariantDefaults {
		row := def
		// The active flag is owned by ActivateProductLandingPageVariant; the
		// seed only gives a brand-new row the default flag.
		if err := upsertProductLandingVariantRow(db, &row); err != nil {
			return fmt.Errorf("seed product landing variant %q: %w", def.Name, err)
		}
	}

	var activeCount int64
	if err := db.Model(&ProductLandingPageVariant{}).
		Where("integration_id = ? AND active = ?", ProductLandingPageIntegrationID, true).
		Count(&activeCount).Error; err != nil {
		return fmt.Errorf("count active product landing variants: %w", err)
	}
	if activeCount == 0 {
		if err := ActivateProductLandingPageVariant(db, ProductLandingVariantModern, "seed"); err != nil {
			return fmt.Errorf("activate default product landing variant: %w", err)
		}
	}
	return nil
}

// upsertProductLandingVariantRow inserts `row` and, when the (integration, name)
// row already exists (including a soft-deleted tombstone the unique index still
// covers), only revives it - operator edits are never overwritten.
func upsertProductLandingVariantRow(db *gorm.DB, row *ProductLandingPageVariant) error {
	now := time.Now()
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "integration_id"}, {Name: "name"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"deleted_at": nil,
			"updated_at": now,
		}),
	}).Create(row).Error
}

// ActivateProductLandingPageVariant makes `name` the single active variant.
// The switch is transactional: every other variant of the integration is
// deactivated first, so a crash cannot leave two active variants behind.
func ActivateProductLandingPageVariant(db *gorm.DB, name, updatedBy string) error {
	if db == nil {
		return errors.New("nil database")
	}
	normalized := strings.ToLower(strings.TrimSpace(name))
	if !IsKnownProductLandingVariant(normalized) {
		return fmt.Errorf("%w: %q", ErrUnknownProductLandingVariant, name)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ProductLandingPageVariant{}).
			Where("integration_id = ? AND active = ?", ProductLandingPageIntegrationID, true).
			Updates(map[string]interface{}{
				"active":     false,
				"updated_by": updatedBy,
				"updated_at": time.Now(),
			}).Error; err != nil {
			return fmt.Errorf("deactivate product landing variants: %w", err)
		}
		result := tx.Model(&ProductLandingPageVariant{}).
			Where("integration_id = ? AND name = ?", ProductLandingPageIntegrationID, normalized).
			Updates(map[string]interface{}{
				"active":     true,
				"updated_by": updatedBy,
				"updated_at": time.Now(),
			})
		if result.Error != nil {
			return fmt.Errorf("activate product landing variant %q: %w", normalized, result.Error)
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("%w: %q", ErrUnknownProductLandingVariant, name)
		}
		return nil
	})
}

// ActiveProductLandingPageVariant returns the single active variant. When the
// table has no active row (e.g. a fresh install before the seed ran) it reports
// ErrProductLandingVariantUnresolvable and callers fall back to the modern
// default rather than failing the request.
func ActiveProductLandingPageVariant(db *gorm.DB) (ProductLandingPageVariant, error) {
	if db == nil {
		return ProductLandingPageVariant{}, errors.New("nil database")
	}
	var row ProductLandingPageVariant
	err := db.Where("integration_id = ? AND active = ?", ProductLandingPageIntegrationID, true).
		Order("sort_order asc, id asc").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ProductLandingPageVariant{}, ErrProductLandingVariantUnresolvable
	}
	if err != nil {
		return ProductLandingPageVariant{}, err
	}
	return row, nil
}

// ListProductLandingPageVariants returns every variant in display order.
func ListProductLandingPageVariants(db *gorm.DB) ([]ProductLandingPageVariant, error) {
	if db == nil {
		return nil, errors.New("nil database")
	}
	rows := make([]ProductLandingPageVariant, 0, len(ProductLandingVariantDefaults))
	if err := db.Where("integration_id = ?", ProductLandingPageIntegrationID).
		Order("sort_order asc, id asc").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// SeedProductLandingPageVariantsMigration seeds the default landing variants
// once the table exists. It is a FunctionMigration so it can sit right after the
// table migration and re-run harmlessly on every boot.
type SeedProductLandingPageVariantsMigration struct{}

func (SeedProductLandingPageVariantsMigration) Migrate(db *gorm.DB) error {
	return SeedProductLandingPageVariants(db)
}
