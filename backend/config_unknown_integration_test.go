package backend

import "testing"

// A server config written for a newer image must not fatal-loop an older one.
//
// ci.msgmate.io went fully down (backend CrashLoopBackOff, 503 at the ingress)
// because the server config was moved to the canonical `msgmate_sandboxes`
// integration key while the deployed image still predated it:
//
//	config integrations.msgmate_sandboxes: integration has no declared runtime
//	env vars or is unknown
//
// An unknown integration section or an undeclared key inside a known section is
// now skipped with a warning, so the deployment keeps serving with the
// integration's built-in defaults instead of refusing to boot. Genuine errors
// (secret resolution, malformed values) stay fatal.
func TestFlattenConfigEnvIgnoresUnknownIntegrationSections(t *testing.T) {
	cfg := openChatConfig{Integrations: map[string]map[string]interface{}{
		"an_integration_this_build_does_not_declare": {"backend": "kubernetes"},
	}}
	updates, err := flattenConfigEnv(cfg, nil)
	if err != nil {
		t.Fatalf("unknown integration section must not fail the boot: %v", err)
	}
	if len(updates) != 0 {
		t.Fatalf("unknown integration section produced env updates: %#v", updates)
	}
}

func TestFlattenConfigEnvSkipsUndeclaredKeyAndKeepsKnownOnes(t *testing.T) {
	cfg := openChatConfig{Integrations: map[string]map[string]interface{}{
		"msgmate_sandboxes": {
			"backend":              "kubernetes",
			"not_a_declared_key_x": "value",
		},
	}}
	updates, err := flattenConfigEnv(cfg, nil)
	if err != nil {
		t.Fatalf("undeclared keys must not fail the boot: %v", err)
	}
	if got := updates["OCI_MSGMATE_SANDBOXES_BACKEND"]; got != "kubernetes" {
		t.Fatalf("declared key was dropped: OCI_MSGMATE_SANDBOXES_BACKEND = %q", got)
	}
	if _, present := updates["OCI_MSGMATE_SANDBOXES_NOT_A_DECLARED_KEY_X"]; present {
		t.Fatal("undeclared key was mapped instead of being skipped")
	}
}
