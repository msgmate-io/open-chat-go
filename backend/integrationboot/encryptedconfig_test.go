package integrationboot

import "testing"

func TestEncryptedConfigSupportDeclarations(t *testing.T) {
	ClearEncryptedConfigSupportForTests()
	t.Cleanup(ClearEncryptedConfigSupportForTests)

	RegisterEncryptedConfigSupport("Docker_Sandbox", "Kubeconfig")
	RegisterEncryptedConfigSupport("example", "scope.*", "*")
	if !IntegrationSupportsEncryptedConfigKey("docker_sandbox", "kubeconfig") {
		t.Fatalf("expected exact declaration match")
	}
	if !IntegrationSupportsEncryptedConfigKey("example", "anything") {
		t.Fatalf("expected wildcard declaration match")
	}
	if !IntegrationSupportsEncryptedConfigKey("example", "scope.child") {
		t.Fatalf("expected glob declaration match")
	}
	if IntegrationSupportsEncryptedConfigKey("docker_sandbox", "other") {
		t.Fatalf("unexpected match for undeclared key")
	}
	decls := EncryptedConfigDeclarations()
	if len(decls) != 2 || decls[0].Integration != "docker_sandbox" || decls[1].Integration != "example" {
		t.Fatalf("unexpected declarations: %#v", decls)
	}
}

func TestEncryptedConfigSupportCanonicalAndLegacyAlias(t *testing.T) {
	ClearEncryptedConfigSupportForTests()
	t.Cleanup(ClearEncryptedConfigSupportForTests)

	RegisterEncryptedConfigSupport("msgmate_sandboxes", "kubeconfig")
	RegisterEncryptedConfigSupport("docker_sandbox", "kubeconfig")
	if !IntegrationSupportsEncryptedConfigKey("msgmate_sandboxes", "kubeconfig") {
		t.Fatal("canonical msgmate_sandboxes.kubeconfig must be declared")
	}
	if !IntegrationSupportsEncryptedConfigKey("docker_sandbox", "kubeconfig") {
		t.Fatal("legacy docker_sandbox.kubeconfig alias must stay declared")
	}
}
