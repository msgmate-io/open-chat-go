package cmd

import (
	"backend/database"
	"backend/server/util"
	"path/filepath"
	"testing"
)

func setupBootstrapUserTestDB(t *testing.T) *database.DBConfig {
	t.Helper()
	return &database.DBConfig{
		Backend:  "sqlite",
		FilePath: filepath.Join(t.TempDir(), "bootstrap_user_test.db"),
		Debug:    false,
		ResetDB:  true,
	}
}

func TestEnsureBootstrapUserSingletonAdminRenamesConflictingUsername(t *testing.T) {
	DB := database.SetupTestDatabase(t, *setupBootstrapUserTestDB(t))

	if err, _ := util.CreateUser(DB, "admin", "LegacyPass1!", false); err != nil {
		t.Fatalf("failed to create conflicting user: %v", err)
	}

	admin, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:            "root-credentials",
		Credentials:      "legacyadmin:StrongPass1!",
		IsAdmin:          true,
		SingletonAdmin:   true,
		ValidateStrength: false,
	})
	if err != nil {
		t.Fatalf("ensureBootstrapUser failed: %v", err)
	}
	if admin == nil {
		t.Fatalf("expected admin user")
	}
	if admin.Username != "admin" {
		t.Fatalf("expected singleton admin username to be 'admin', got %q", admin.Username)
	}

	var usersWithAdminUsername int64
	if err := DB.Model(&database.User{}).Where("username = ?", "admin").Count(&usersWithAdminUsername).Error; err != nil {
		t.Fatalf("failed to count admin usernames: %v", err)
	}
	if usersWithAdminUsername != 1 {
		t.Fatalf("expected exactly one user with username 'admin', got %d", usersWithAdminUsername)
	}

	var renamedLegacy database.User
	if err := DB.Where("is_admin = ?", false).First(&renamedLegacy).Error; err != nil {
		t.Fatalf("failed to load renamed legacy user: %v", err)
	}
	if renamedLegacy.Username == "admin" {
		t.Fatalf("expected conflicting legacy username to be auto-renamed")
	}
}

// A legacy account seeded before the password policy existed must not crash a
// later boot just because an unrelated config change re-runs the bootstrap seed:
// the declared password is never stored for an existing account, so it must not
// be validated either. A *new* account with a weak password is not created
// either, but its invalid password must only warn and skip that single user
// instead of crash-looping the whole deployment.
func TestEnsureBootstrapUserOnlyValidatesPasswordsItStores(t *testing.T) {
	DB := database.SetupTestDatabase(t, *setupBootstrapUserTestDB(t))

	if err, _ := util.CreateUser(DB, "legacy-user", "LegacyPass1!", false); err != nil {
		t.Fatalf("failed to create legacy user: %v", err)
	}

	if _, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:            "bootstrap.users[0] (legacy-user)",
		Credentials:      "legacy-user:weak",
		ValidateStrength: true,
	}); err != nil {
		t.Fatalf("an existing account's declared password must not be re-validated: %v", err)
	}

	// A NEW account with a weak password is skipped (warn), never a boot error.
	skipped, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:            "bootstrap.users[1] (fresh-user)",
		Credentials:      "fresh-user:weak",
		ValidateStrength: true,
	})
	if err != nil {
		t.Fatalf("a weak password of a NEW account must skip that user, not fail the boot: %v", err)
	}
	if skipped != nil {
		t.Fatalf("expected the weak-password new user to be skipped, got %+v", skipped)
	}
	var freshCount int64
	if err := DB.Model(&database.User{}).Where("username = ?", "fresh-user").Count(&freshCount).Error; err != nil {
		t.Fatalf("failed to count users: %v", err)
	}
	if freshCount != 0 {
		t.Fatalf("expected no fresh-user to be created from a weak password, found %d", freshCount)
	}
}

// The singleton admin keeps its existing usable hash, so a weak declared
// password must not block startup; a fresh admin row is still validated.
func TestEnsureBootstrapUserSingletonAdminOnlyValidatesWhenItStores(t *testing.T) {
	DB := database.SetupTestDatabase(t, *setupBootstrapUserTestDB(t))

	// Fresh database: the weak declared password must not create the user, but
	// it must not fail the boot either - warn, skip that one user, keep booting.
	skipped, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:            "root-credentials",
		Credentials:      "admin:weak",
		IsAdmin:          true,
		SingletonAdmin:   true,
		ValidateStrength: true,
	})
	if err != nil {
		t.Fatalf("a weak bootstrap password must warn and skip the user, not fail the boot: %v", err)
	}
	if skipped != nil {
		t.Fatalf("expected the weak-password bootstrap user to be skipped, got %+v", skipped)
	}
	var skippedCount int64
	if err := DB.Model(&database.User{}).Where("username = ?", "admin").Count(&skippedCount).Error; err != nil {
		t.Fatalf("failed to count users: %v", err)
	}
	if skippedCount != 0 {
		t.Fatalf("expected no admin user to be created from a weak password, found %d", skippedCount)
	}

	// Create a usable admin hash, then re-declare a weak password: no write, so
	// no validation.
	admin, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:            "root-credentials",
		Credentials:      "admin:StrongPass1!",
		IsAdmin:          true,
		SingletonAdmin:   true,
		ValidateStrength: true,
	})
	if err != nil {
		t.Fatalf("failed to create the singleton admin: %v", err)
	}
	before := admin.PasswordHash

	if _, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:            "root-credentials",
		Credentials:      "admin:weak",
		IsAdmin:          true,
		SingletonAdmin:   true,
		ValidateStrength: true,
	}); err != nil {
		t.Fatalf("an existing admin's declared password must not be re-validated: %v", err)
	}

	var reloaded database.User
	if err := DB.First(&reloaded, admin.ID).Error; err != nil {
		t.Fatalf("failed to reload admin: %v", err)
	}
	if reloaded.PasswordHash != before {
		t.Fatalf("the existing admin password hash must be preserved")
	}
}
