package integrationsettings

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"backend/runtimecfg"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
)

func validModelsRoot() map[string]interface{} {
	return map[string]interface{}{
		"models": map[string]interface{}{
			"extra": []interface{}{
				map[string]interface{}{
					"title":         "Model A",
					"description":   "desc",
					"model_id":      "vendor/model-a",
					"bot_usernames": []interface{}{"bot"},
					"is_public":     true,
					"configuration": map[string]interface{}{
						"backend":       "openrouter",
						"endpoint":      "https://openrouter.ai/api/v1",
						"model":         "vendor/model-a",
						"temperature":   0.7,
						"system_prompt": "prompt",
						"tools":         []interface{}{"tool_a"},
					},
				},
			},
			"allowlist": []interface{}{"vendor/model-a"},
		},
	}
}

func TestValidateConfigDocumentModels(t *testing.T) {
	defs := []integrationinterface.Definition{rawConfigDefinition()}
	if errs := ValidateConfigDocument(validModelsRoot(), defs); len(errs) != 0 {
		t.Fatalf("expected valid models section, got %v", errs)
	}
	cases := []struct {
		name string
		root map[string]interface{}
		want string
	}{
		{"models not mapping", map[string]interface{}{"models": "nope"}, "models must be a mapping"},
		{"unknown models field", map[string]interface{}{"models": map[string]interface{}{"extras": []interface{}{}}}, "unknown field"},
		{"extra not list", map[string]interface{}{"models": map[string]interface{}{"extra": map[string]interface{}{}}}, "models.extra must be a list"},
		{"entry not mapping", map[string]interface{}{"models": map[string]interface{}{"extra": []interface{}{"nope"}}}, "must be a mapping"},
		{"unknown entry field", map[string]interface{}{"models": map[string]interface{}{"extra": []interface{}{map[string]interface{}{"bogus": true}}}}, "unknown field"},
		{"configuration not mapping", map[string]interface{}{"models": map[string]interface{}{"extra": []interface{}{map[string]interface{}{"configuration": "nope"}}}}, "configuration must be a mapping"},
		{"bot_usernames not list", map[string]interface{}{"models": map[string]interface{}{"extra": []interface{}{map[string]interface{}{"bot_usernames": "bot"}}}}, "must be a list of strings"},
		{"bot_usernames item not string", map[string]interface{}{"models": map[string]interface{}{"extra": []interface{}{map[string]interface{}{"bot_usernames": []interface{}{1}}}}}, "must be a string"},
		{"is_public not bool", map[string]interface{}{"models": map[string]interface{}{"extra": []interface{}{map[string]interface{}{"is_public": "yes"}}}}, "is_public must be a boolean"},
		{"allowlist not list", map[string]interface{}{"models": map[string]interface{}{"allowlist": "vendor/x"}}, "allowlist must be a list of strings"},
		{"allowlist item not string", map[string]interface{}{"models": map[string]interface{}{"allowlist": []interface{}{1}}}, "allowlist[0] must be a string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateConfigDocument(tc.root, defs)
			found := false
			for _, err := range errs {
				if strings.Contains(err, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected error containing %q, got %v", tc.want, errs)
			}
		})
	}
}

// Config include markers (the new server-config layout) and secrets blocks are
// preserved verbatim by the raw config validator instead of being rejected as
// the wrong section shape.
func TestValidateConfigDocumentAcceptsIncludeMarkersAndSecrets(t *testing.T) {
	defs := []integrationinterface.Definition{rawConfigDefinition()}
	root := map[string]interface{}{
		"env":          "$include.env/env.yaml",
		"integrations": "$include.integrations/integrations.yaml",
		"bootstrap":    "$include.bootstrap/bootstrap.yaml",
		"models":       "$include.models/models.yaml",
		"secrets":      "$include.secrets/blocks.yaml",
	}
	if errs := ValidateConfigDocument(root, defs); len(errs) != 0 {
		t.Fatalf("expected include markers and secrets to validate, got %v", errs)
	}
	if errs := ValidateConfigDocument(map[string]interface{}{
		"models": map[string]interface{}{
			"extra":     "$include.models/extra.yaml",
			"allowlist": "$include.models/allowlist.yaml",
		},
	}, defs); len(errs) != 0 {
		t.Fatalf("expected models include markers to validate, got %v", errs)
	}
}

func TestModelsSurviveRedactRestore(t *testing.T) {
	def := rawConfigDefinition()
	root := validModelsRoot()
	redacted := RedactConfig(root, map[string]runtimecfg.Value{}, []integrationinterface.Definition{def})
	restored := RestoreRedactedConfig(root, redacted, map[string]runtimecfg.Value{}, []integrationinterface.Definition{def})
	if !reflect.DeepEqual(restored["models"], root["models"]) {
		t.Fatalf("models section changed across redact/restore: %#v", restored["models"])
	}
}

func TestBuildRuntimeConfigDocumentIncludesModels(t *testing.T) {
	prev := runtimecfg.GetModelDefaults()
	t.Cleanup(func() { runtimecfg.SetModelDefaults(prev) })
	isPublic := true
	defaults := runtimecfg.ModelDefaults{
		Extra: []runtimecfg.ModelConfigEntry{
			{
				Title:        "Runtime Model",
				Description:  "from runtime state",
				ModelID:      "vendor/runtime",
				BotUsernames: []string{"bot"},
				IsPublic:     &isPublic,
				Configuration: map[string]interface{}{
					"backend": "openrouter",
					"model":   "vendor/runtime",
				},
			},
		},
		Allowlist: []string{"vendor/runtime"},
	}
	if err := defaults.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	runtimecfg.SetModelDefaults(defaults)
	root := BuildRuntimeConfigDocument([]integrationinterface.Definition{rawConfigDefinition()}, map[string]runtimecfg.Value{})
	models, ok := root["models"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected models section in synthesized document, got %#v", root["models"])
	}
	extra, ok := models["extra"].([]interface{})
	if !ok || len(extra) != 1 {
		t.Fatalf("expected one models.extra entry, got %#v", models["extra"])
	}
	entry := extra[0].(map[string]interface{})
	if entry["model_id"] != "vendor/runtime" {
		t.Fatalf("models.extra model_id missing: %#v", entry)
	}
	allowlist := models["allowlist"].([]interface{})
	if len(allowlist) != 1 || allowlist[0] != "vendor/runtime" {
		t.Fatalf("models.allowlist missing: %#v", models["allowlist"])
	}
}

func TestApplyRawConfigDocumentPreservesModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "open-chat.yaml")
	original := `env:
  OCI_DEMO_HOST: orig
models:
  extra:
    - title: Model A
      model_id: vendor/model-a
      bot_usernames: [bot]
      is_public: true
      configuration:
        backend: openrouter
        endpoint: https://openrouter.ai/api/v1
        model: vendor/model-a
  allowlist:
    - vendor/model-a
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := ApplyRawConfigDocument(path, `env:
  OCI_DEMO_HOST: changed
models:
  extra:
    - title: Model A
      model_id: vendor/model-a
      bot_usernames: [bot]
      is_public: true
      configuration:
        backend: openrouter
        endpoint: https://openrouter.ai/api/v1
        model: vendor/model-a
  allowlist:
    - vendor/model-a
`); err != nil {
		t.Fatalf("ApplyRawConfigDocument: %v", err)
	}
	root, _, err := LoadConfigDocument(path)
	if err != nil {
		t.Fatalf("LoadConfigDocument after apply: %v", err)
	}
	models, ok := root["models"].(map[string]interface{})
	if !ok {
		t.Fatalf("models section dropped on save: %#v", root)
	}
	if _, ok := models["extra"]; !ok {
		t.Fatalf("models.extra dropped on save: %#v", models)
	}
	if _, ok := models["allowlist"]; !ok {
		t.Fatalf("models.allowlist dropped on save: %#v", models)
	}
}
