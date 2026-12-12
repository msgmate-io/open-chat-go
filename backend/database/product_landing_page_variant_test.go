package database

import (
	"testing"

	"gorm.io/gorm"
)

func setupLandingVariantDB(t *testing.T) *gorm.DB {
	t.Helper()
	cfg := DBConfig{Backend: "sqlite", FilePath: t.TempDir() + "/landing-variant.db", ResetDB: true}
	return SetupTestDatabase(t, cfg)
}

func TestSeedProductLandingPageVariantsIsIdempotent(t *testing.T) {
	db := setupLandingVariantDB(t)

	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("first seed: %v", err)
	}
	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("second seed: %v", err)
	}

	rows, err := ListProductLandingPageVariants(db)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != len(ProductLandingVariantDefaults) {
		t.Fatalf("expected %d variants after two seeds, got %d", len(ProductLandingVariantDefaults), len(rows))
	}

	active, err := ActiveProductLandingPageVariant(db)
	if err != nil {
		t.Fatalf("active variant: %v", err)
	}
	if active.Name != ProductLandingVariantModern {
		t.Fatalf("expected the modern variant to be active by default, got %q", active.Name)
	}

	var activeCount int64
	if err := db.Model(&ProductLandingPageVariant{}).Where("active = ?", true).Count(&activeCount).Error; err != nil {
		t.Fatalf("count active: %v", err)
	}
	if activeCount != 1 {
		t.Fatalf("expected exactly one active variant, got %d", activeCount)
	}
}

func TestActivateProductLandingPageVariantKeepsExactlyOneActive(t *testing.T) {
	db := setupLandingVariantDB(t)
	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := ActivateProductLandingPageVariant(db, ProductLandingVariantTechnicalLanding, "tester"); err != nil {
		t.Fatalf("activate technical_landing: %v", err)
	}
	active, err := ActiveProductLandingPageVariant(db)
	if err != nil {
		t.Fatalf("active variant: %v", err)
	}
	if active.Name != ProductLandingVariantTechnicalLanding {
		t.Fatalf("expected technical_landing active, got %q", active.Name)
	}
	if active.UpdatedBy != "tester" {
		t.Fatalf("expected updated_by=tester, got %q", active.UpdatedBy)
	}

	// Seeding again must not reset the operator's choice.
	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	active, err = ActiveProductLandingPageVariant(db)
	if err != nil {
		t.Fatalf("active variant after re-seed: %v", err)
	}
	if active.Name != ProductLandingVariantTechnicalLanding {
		t.Fatalf("re-seed reactivated %q; the seed must not reset the active variant", active.Name)
	}

	var activeCount int64
	if err := db.Model(&ProductLandingPageVariant{}).Where("active = ?", true).Count(&activeCount).Error; err != nil {
		t.Fatalf("count active: %v", err)
	}
	if activeCount != 1 {
		t.Fatalf("expected exactly one active variant, got %d", activeCount)
	}
}

func TestActivateProductLandingPageVariantRejectsUnknownName(t *testing.T) {
	db := setupLandingVariantDB(t)
	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := ActivateProductLandingPageVariant(db, "does-not-exist", "tester"); err == nil {
		t.Fatal("expected an error for an unknown variant name")
	}
}

func TestSeedProductLandingPageVariantsRevivesSoftDeletedRow(t *testing.T) {
	db := setupLandingVariantDB(t)
	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Soft-delete the technical landing, as an operator removing it would.
	if err := db.Where("integration_id = ? AND name = ?", ProductLandingPageIntegrationID, ProductLandingVariantTechnicalLanding).
		Delete(&ProductLandingPageVariant{}).Error; err != nil {
		t.Fatalf("soft delete: %v", err)
	}

	if err := SeedProductLandingPageVariants(db); err != nil {
		t.Fatalf("seed after delete: %v", err)
	}

	var count int64
	if err := db.Model(&ProductLandingPageVariant{}).
		Where("integration_id = ? AND name = ?", ProductLandingPageIntegrationID, ProductLandingVariantTechnicalLanding).
		Count(&count).Error; err != nil {
		t.Fatalf("count revived: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected the tombstoned variant to be revived, got %d rows", count)
	}
}
