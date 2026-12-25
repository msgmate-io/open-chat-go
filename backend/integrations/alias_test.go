package integrations

import "testing"

func TestResolveIntegrationNameAlias(t *testing.T) {
	if got, legacy := ResolveIntegrationNameAlias("docker_sandbox"); got != "msgmate_sandboxes" || !legacy {
		t.Fatalf("ResolveIntegrationNameAlias(docker_sandbox) = (%q, %v), want (msgmate_sandboxes, true)", got, legacy)
	}
	if got, legacy := ResolveIntegrationNameAlias(" MSGMATE_SANDBOXES "); got != "msgmate_sandboxes" || legacy {
		t.Fatalf("ResolveIntegrationNameAlias(canonical) = (%q, %v), want (msgmate_sandboxes, false)", got, legacy)
	}
}
