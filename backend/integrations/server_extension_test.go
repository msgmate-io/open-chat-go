package integrations

import (
	"net/http"
	"net/http/httptest"
	"testing"

	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

// withRegistry replaces the loaded integration registry for one test and
// restores it afterwards, so the generic ServerExtension seam can be exercised
// without depending on which integrations are compiled in.
func withRegistry(t *testing.T, defs ...extiface.Definition) {
	t.Helper()
	registryMu.Lock()
	previousRegistry := registry
	previousLoaded := loaded
	registry = map[string]extiface.Definition{}
	for _, def := range defs {
		registry[normalizeIntegrationName(def.Name)] = def
	}
	loaded = true
	registryMu.Unlock()
	t.Cleanup(func() {
		registryMu.Lock()
		registry = previousRegistry
		loaded = previousLoaded
		registryMu.Unlock()
	})
}

// TestServerExtensionIsGeneric proves the core consumes models, migrations and
// routes from a ServerExtension without knowing which integration declared them:
// a public route lands on the root mux, a private one on the API mux.
func TestServerExtensionIsGeneric(t *testing.T) {
	type extensionModel struct {
		ID uint `gorm:"primarykey"`
	}
	migrationRan := false
	withRegistry(t, extiface.Definition{
		Name: "some_generic_integration",
		ServerExtension: &extiface.ServerExtension{
			Models: []interface{}{&extensionModel{}},
			Migrations: []extiface.Migration{{
				Name: "seed_generic_rows",
				Run:  func(*gorm.DB) error { migrationRan = true; return nil },
			}},
			Routes: []extiface.ExtensionRoute{
				{
					Pattern: "GET /generic/private",
					Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) },
				},
				{
					Pattern: "GET /generic/public",
					Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) },
					Public:  true,
				},
			},
		},
	})

	models := AdditionalModels()
	if len(models) != 1 {
		t.Fatalf("expected the extension model to be auto-migrated, got %d models", len(models))
	}
	if _, ok := models[0].(*extensionModel); !ok {
		t.Fatalf("expected *extensionModel, got %T", models[0])
	}

	migrations := AdditionalMigrations()
	if len(migrations) != 1 || migrations[0].Name != "seed_generic_rows" {
		t.Fatalf("expected the extension migration, got %+v", migrations)
	}
	if err := migrations[0].Run(nil); err != nil {
		t.Fatalf("run extension migration: %v", err)
	}
	if !migrationRan {
		t.Fatal("extension migration did not run")
	}

	public := PublicRoutes()
	if len(public) != 1 || public[0] != "GET /generic/public" {
		t.Fatalf("expected only the public extension route, got %v", public)
	}

	v1 := http.NewServeMux()
	root := http.NewServeMux()
	RegisterRoutes(v1, root)

	privateRec := httptest.NewRecorder()
	v1.ServeHTTP(privateRec, httptest.NewRequest(http.MethodGet, "/generic/private", nil))
	if privateRec.Code != http.StatusTeapot {
		t.Fatalf("expected the authenticated route on the API mux, got %d", privateRec.Code)
	}

	publicRec := httptest.NewRecorder()
	root.ServeHTTP(publicRec, httptest.NewRequest(http.MethodGet, "/generic/public", nil))
	if publicRec.Code != http.StatusAccepted {
		t.Fatalf("expected the public route on the root mux, got %d", publicRec.Code)
	}

	// The private route must not be reachable from the public mux.
	leakRec := httptest.NewRecorder()
	root.ServeHTTP(leakRec, httptest.NewRequest(http.MethodGet, "/generic/private", nil))
	if leakRec.Code != http.StatusNotFound {
		t.Fatalf("private route leaked onto the root mux: %d", leakRec.Code)
	}
}

// TestServerExtensionAbsentIsNoop proves the seam is optional: a build where no
// integration contributes one registers nothing.
func TestServerExtensionAbsentIsNoop(t *testing.T) {
	withRegistry(t, extiface.Definition{Name: "plain_integration"})

	if models := AdditionalModels(); len(models) != 0 {
		t.Fatalf("expected no models, got %d", len(models))
	}
	if migrations := AdditionalMigrations(); len(migrations) != 0 {
		t.Fatalf("expected no migrations, got %d", len(migrations))
	}
	if public := PublicRoutes(); len(public) != 0 {
		t.Fatalf("expected no public routes, got %v", public)
	}
}
