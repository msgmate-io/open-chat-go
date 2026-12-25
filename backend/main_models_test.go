package backend

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"backend/runtimecfg"
)

func TestLoadOpenChatConfigModelsSectionNormalizes(t *testing.T) {
	raw := []byte(`
models:
  extra:
    - title: Model A
      description: first model
      model_id: vendor/model-a
      bot_usernames: [bot, helper]
      is_public: false
      configuration:
        backend: openrouter
        endpoint: https://openrouter.ai/api/v1
        context: 10
        temperature: 0.7
        tools: [tool_a, tool_b]
    - title: Model B
      configuration:
        model: vendor/model-b
        backend: openai
  allowlist:
    - ' vendor/model-a '
    - vendor/model-b
    - vendor/model-a
    - ''
    - '   '
`)
	cfg, err := loadOpenChatConfig(raw, "models yaml")
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected models section: %v", err)
	}
	if cfg.Models == nil {
		t.Fatal("expected models section to be decoded")
	}
	if len(cfg.Models.Extra) != 2 {
		t.Fatalf("expected 2 extra models, got %d", len(cfg.Models.Extra))
	}
	first := cfg.Models.Extra[0]
	if first.ModelID != "vendor/model-a" || first.Configuration["model"] != "vendor/model-a" {
		t.Fatalf("model_id was not normalized into configuration.model: %#v", first)
	}
	if first.Configuration["backend"] != "openrouter" || first.Configuration["endpoint"] != "https://openrouter.ai/api/v1" {
		t.Fatalf("configuration mapping not preserved: %#v", first.Configuration)
	}
	if first.IsPublic == nil || *first.IsPublic {
		t.Fatalf("expected is_public=false to be preserved, got %#v", first.IsPublic)
	}
	if !reflect.DeepEqual(first.BotUsernames, []string{"bot", "helper"}) {
		t.Fatalf("bot_usernames mismatch: %#v", first.BotUsernames)
	}
	second := cfg.Models.Extra[1]
	if second.ModelID != "vendor/model-b" || second.Configuration["model"] != "vendor/model-b" {
		t.Fatalf("configuration.model was not promoted to model_id: %#v", second)
	}
	if second.IsPublic != nil {
		t.Fatalf("absent is_public must stay unset, got %#v", *second.IsPublic)
	}
	if !reflect.DeepEqual(cfg.Models.Allowlist, []string{"vendor/model-a", "vendor/model-b"}) {
		t.Fatalf("allowlist not normalized/deduplicated: %#v", cfg.Models.Allowlist)
	}
	if !cfg.Models.ExtraConfigured {
		t.Fatal("expected models.extra to be marked configured")
	}
}

func TestLoadOpenChatConfigModelsValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{
			name: "model_id mismatch",
			raw: `models:
  extra:
    - title: Mismatch
      model_id: vendor/one
      configuration:
        model: vendor/two
`,
			wantErr: "does not match configuration.model",
		},
		{
			name: "missing model id",
			raw: `models:
  extra:
    - title: Missing
      configuration:
        backend: openai
`,
			wantErr: "model_id or configuration.model is required",
		},
		{
			name: "unknown entry field",
			raw: `models:
  extra:
    - title: Unknown
      model_id: vendor/x
      not_a_field: true
`,
			wantErr: "not_a_field",
		},
		{
			name: "unknown models field",
			raw: `models:
  extras:
    - title: Unknown
`,
			wantErr: "extras",
		},
		{
			name: "configuration not mapping",
			raw: `models:
  extra:
    - title: BadConfig
      model_id: vendor/x
      configuration: "not-a-mapping"
`,
			wantErr: "configuration",
		},
		{
			name: "configuration model not string",
			raw: `models:
  extra:
    - title: BadModel
      configuration:
        model: 123
`,
			wantErr: "configuration.model must be a string",
		},
		{
			name: "allowlist not list",
			raw: `models:
  allowlist: vendor/x
`,
			wantErr: "allowlist",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadOpenChatConfig([]byte(tc.raw), "models validation")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestLoadOpenChatConfigModelsThroughIncludeFileAndAnchors(t *testing.T) {
	dir := t.TempDir()
	writeIncludeTestFile(t, dir, "prompts/model.md", "model system prompt\n")
	writeIncludeTestFile(t, dir, "models/extra.yaml", `- title: Included Model
  description: via include
  model_id: $anchors.model_id
  bot_usernames: [bot]
  is_public: true
  configuration:
    backend: openrouter
    endpoint: https://openrouter.ai/api/v1
    system_prompt: $file.prompts/model.md
`)
	writeIncludeTestFile(t, dir, "models/allowlist.yaml", `- $anchors.model_id
`)
	raw := []byte(`anchors:
  model_id: vendor/included-model
models:
  extra: $include.models/extra.yaml
  allowlist: $include.models/allowlist.yaml
`)
	cfg, err := loadOpenChatConfig(raw, filepath.Join(dir, "open-chat.yaml"))
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected models includes: %v", err)
	}
	if cfg.Models == nil || len(cfg.Models.Extra) != 1 {
		t.Fatalf("models include not decoded: %#v", cfg.Models)
	}
	entry := cfg.Models.Extra[0]
	if entry.ModelID != "vendor/included-model" || entry.Configuration["model"] != "vendor/included-model" {
		t.Fatalf("anchors/include not resolved in model_id: %#v", entry)
	}
	if entry.Configuration["system_prompt"] != "model system prompt\n" {
		t.Fatalf("$file. inside included models fragment did not resolve: %#v", entry.Configuration)
	}
	if !reflect.DeepEqual(cfg.Models.Allowlist, []string{"vendor/included-model"}) {
		t.Fatalf("allowlist include/anchors did not resolve: %#v", cfg.Models.Allowlist)
	}
}

func TestLoadOpenChatConfigModelsFromJSON(t *testing.T) {
	raw := []byte(`{"models":{"extra":[{"title":"JSON Model","model_id":"vendor/json","configuration":{"backend":"openai","model":"vendor/json"}}],"allowlist":["vendor/json"]}}`)
	cfg, err := loadOpenChatConfig(raw, "models json")
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected JSON models section: %v", err)
	}
	if cfg.Models == nil || len(cfg.Models.Extra) != 1 || cfg.Models.Extra[0].ModelID != "vendor/json" {
		t.Fatalf("JSON models section not decoded: %#v", cfg.Models)
	}
}

func TestLoadOpenChatConfigWithoutModelsLeavesDefaultsEmpty(t *testing.T) {
	cfg, err := loadOpenChatConfig([]byte("env:\n  A: b\n"), "no models")
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected config: %v", err)
	}
	if cfg.Models != nil {
		t.Fatalf("expected absent models section to leave Models nil, got %#v", cfg.Models)
	}
}

func TestOpenChatModelsSecretRefsFailClosedAndResolve(t *testing.T) {
	fresh := &runtimecfg.ModelDefaults{Extra: []runtimecfg.ModelConfigEntry{{
		ModelID:       "vendor/missing",
		Configuration: map[string]interface{}{"model": "vendor/missing", "api_key": map[string]interface{}{"$tvault": "missing"}},
	}}}
	if err := resolveModelDefaultsSecretRefs(fresh, map[string]string{}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected dangling models $tvault ref to fail, got %v", err)
	}
	models := &runtimecfg.ModelDefaults{
		Extra: []runtimecfg.ModelConfigEntry{
			{
				Title:   "Secret Model",
				ModelID: "vendor/secret",
				Configuration: map[string]interface{}{
					"model":   "vendor/secret",
					"backend": "openrouter",
					"nested": map[string]interface{}{
						"api_key": map[string]interface{}{"$tvault": "ref1"},
					},
				},
			},
		},
	}
	cfg := openChatConfig{Models: models}
	refs := collectNeededConfigSecretRefs(cfg)
	if len(refs) != 1 || refs[0] != "ref1" {
		t.Fatalf("models $tvault ref not collected: %#v", refs)
	}
	if err := resolveModelDefaultsSecretRefs(models, map[string]string{"ref1": "decrypted-key"}); err != nil {
		t.Fatalf("resolveModelDefaultsSecretRefs: %v", err)
	}
	nested := models.Extra[0].Configuration["nested"].(map[string]interface{})
	if nested["api_key"] != "decrypted-key" {
		t.Fatalf("models $tvault marker not resolved: %#v", nested)
	}
}

func TestModelsIncludeUsesRootConfigDir(t *testing.T) {
	dir := t.TempDir()
	// Source in a nested path simulates config_version_control returning
	// <checkout>/open-chat.yaml: includes resolve against the checkout root.
	checkout := filepath.Join(dir, "checkout")
	if err := os.MkdirAll(filepath.Join(checkout, "models"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "open-chat.yaml"), []byte("models:\n  extra: $include.models/extra.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "models", "extra.yaml"), []byte("- title: M\n  model_id: vendor/m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(checkout, "open-chat.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadOpenChatConfig(raw, filepath.Join(checkout, "open-chat.yaml"))
	if err != nil {
		t.Fatalf("config from checkout path did not resolve includes: %v", err)
	}
	if cfg.Models == nil || len(cfg.Models.Extra) != 1 || cfg.Models.Extra[0].ModelID != "vendor/m" {
		t.Fatalf("unexpected models from checkout config: %#v", cfg.Models)
	}
}
