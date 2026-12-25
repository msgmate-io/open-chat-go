package integrationsettings

import (
	"testing"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

func TestValidateConfigDocumentAcceptsLegacyDockerSandboxAlias(t *testing.T) {
	def := integrationinterface.Definition{
		Name: "msgmate_sandboxes",
		RuntimeEnvVars: []integrationinterface.RuntimeEnvVar{
			{Key: "OCI_MSGMATE_SANDBOXES_BACKEND"},
			{Key: "OCI_MSGMATE_SANDBOXES_KUBECONFIG", Sensitive: true},
		},
		RuntimeConfigAliases: []integrationinterface.RuntimeConfigAlias{
			{JSONKey: "backend", EnvKey: "OCI_MSGMATE_SANDBOXES_BACKEND"},
			{JSONKey: "kubeconfig", EnvKey: "OCI_MSGMATE_SANDBOXES_KUBECONFIG"},
		},
	}
	root := map[string]interface{}{
		"integrations": map[string]interface{}{
			"docker_sandbox": map[string]interface{}{
				"backend":    "kubernetes",
				"kubeconfig": "secret-yaml",
			},
		},
	}
	if errs := ValidateConfigDocument(root, []integrationinterface.Definition{def}); len(errs) != 0 {
		t.Fatalf("legacy integrations.docker_sandbox must validate against canonical definition, got %v", errs)
	}
	redacted := RedactConfig(root, nil, []integrationinterface.Definition{def})
	section := redacted["integrations"].(map[string]interface{})["docker_sandbox"].(map[string]interface{})
	if section["kubeconfig"] != RedactedValue {
		t.Fatalf("legacy section sensitive key was not redacted: %v", section["kubeconfig"])
	}
}
