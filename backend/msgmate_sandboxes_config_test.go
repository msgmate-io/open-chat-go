package backend

import (
	"strings"
	"testing"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

func init() {
	// Register a minimal canonical definition before any test triggers
	// integrations.EnsureLoaded(). Full-profile builds already compile the real
	// integration definition, so leave it untouched when present.
	if _, ok := integrationinterface.Get("msgmate_sandboxes"); ok {
		return
	}
	if err := integrationinterface.Register(integrationinterface.Definition{
		Name: "msgmate_sandboxes",
		RuntimeEnvVars: []integrationinterface.RuntimeEnvVar{
			{Key: "OCI_MSGMATE_SANDBOXES_BACKEND"},
		},
		RuntimeConfigAliases: []integrationinterface.RuntimeConfigAlias{
			{JSONKey: "backend", EnvKey: "OCI_MSGMATE_SANDBOXES_BACKEND"},
		},
	}); err != nil && !strings.Contains(err.Error(), "already registered") {
		panic(err)
	}
}

func TestFlattenConfigEnvAcceptsLegacyDockerSandboxIntegrationKey(t *testing.T) {

	cfg := openChatConfig{Integrations: map[string]map[string]interface{}{
		"docker_sandbox": {"backend": "docker"},
	}}
	updates, err := flattenConfigEnv(cfg, nil)
	if err != nil {
		t.Fatalf("legacy integrations.docker_sandbox must still map to canonical env: %v", err)
	}
	if got := updates["OCI_MSGMATE_SANDBOXES_BACKEND"]; got != "docker" {
		t.Fatalf("OCI_MSGMATE_SANDBOXES_BACKEND = %q, want docker", got)
	}

	// When both sections are present the canonical msgmate_sandboxes section wins.
	cfg = openChatConfig{Integrations: map[string]map[string]interface{}{
		"docker_sandbox":    {"backend": "docker"},
		"msgmate_sandboxes": {"backend": "kubernetes"},
	}}
	updates, err = flattenConfigEnv(cfg, nil)
	if err != nil {
		t.Fatalf("canonical + legacy integration sections must be accepted: %v", err)
	}
	if got := updates["OCI_MSGMATE_SANDBOXES_BACKEND"]; got != "kubernetes" {
		t.Fatalf("canonical integration section must win over legacy alias, got %q", got)
	}
}

func TestLoadOpenChatConfigAcceptsCanonicalAndLegacySandboxBootstrap(t *testing.T) {
	canonicalRaw := []byte(`
bootstrap:
  msgmate_sandboxes:
    owner: admin
    sandboxes:
      - name: canonical-box
        template: minimal
`)
	cfg, err := loadOpenChatConfig(canonicalRaw, "bootstrap.msgmate_sandboxes")
	if err != nil {
		t.Fatalf("bootstrap.msgmate_sandboxes rejected: %v", err)
	}
	out := toOpenChatBootstrapRuntime(cfg)
	if len(out.MsgmateSandboxesDefaultOwners) != 1 || out.MsgmateSandboxesDefaultOwners[0] != "admin" {
		t.Fatalf("MsgmateSandboxesDefaultOwners = %+v, want [admin]", out.MsgmateSandboxesDefaultOwners)
	}
	if len(out.MsgmateSandboxesSpecs) != 1 || !strings.Contains(out.MsgmateSandboxesSpecs[0], "canonical-box") {
		t.Fatalf("MsgmateSandboxesSpecs = %+v, want canonical-box spec", out.MsgmateSandboxesSpecs)
	}

	legacyRaw := []byte(`
bootstrap:
  docker_sandbox:
    owner: admin
    sandboxes:
      - name: legacy-box
        template: minimal
`)
	cfg, err = loadOpenChatConfig(legacyRaw, "bootstrap.docker_sandbox")
	if err != nil {
		t.Fatalf("legacy bootstrap.docker_sandbox must still be accepted: %v", err)
	}
	out = toOpenChatBootstrapRuntime(cfg)
	if len(out.MsgmateSandboxesSpecs) != 1 || !strings.Contains(out.MsgmateSandboxesSpecs[0], "legacy-box") {
		t.Fatalf("legacy bootstrap.docker_sandbox not mapped to sandbox specs: %+v", out.MsgmateSandboxesSpecs)
	}

	bothRaw := []byte(`
bootstrap:
  docker_sandbox:
    sandboxes:
      - name: legacy-box
  msgmate_sandboxes:
    sandboxes:
      - name: canonical-box
`)
	cfg, err = loadOpenChatConfig(bothRaw, "bootstrap both")
	if err != nil {
		t.Fatalf("canonical + legacy bootstrap sections rejected: %v", err)
	}
	out = toOpenChatBootstrapRuntime(cfg)
	if len(out.MsgmateSandboxesSpecs) != 1 || !strings.Contains(out.MsgmateSandboxesSpecs[0], "canonical-box") {
		t.Fatalf("canonical bootstrap section must win over legacy alias: %+v", out.MsgmateSandboxesSpecs)
	}
}
