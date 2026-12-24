package database

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"backend/runtimecfg"
)

func setModelDefaultsForTest(t *testing.T, defaults runtimecfg.ModelDefaults) {
	t.Helper()
	prev := runtimecfg.GetModelDefaults()
	runtimecfg.SetModelDefaults(defaults)
	t.Cleanup(func() {
		runtimecfg.SetModelDefaults(prev)
	})
}

func TestSeedModelConfigsUsesConfigExtraAndAllowlistOverLegacyEnv(t *testing.T) {
	isPublic := false
	defaults := runtimecfg.ModelDefaults{
		Extra: []runtimecfg.ModelConfigEntry{
			{
				Title:        "Config Model",
				Description:  "from models.extra",
				ModelID:      "vendor/config-model",
				BotUsernames: []string{"bot"},
				IsPublic:     &isPublic,
				Configuration: map[string]interface{}{
					"backend":  "openrouter",
					"endpoint": "https://openrouter.ai/api/v1",
					"model":    "vendor/config-model",
				},
			},
		},
		Allowlist: []string{"vendor/config-model", " deepseek/deepseek-v4.1-flash-1017 ", "vendor/config-model"},
	}
	if err := defaults.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	setModelDefaultsForTest(t, defaults)
	setExtraModelsJSONForTest(t, `[{"title":"Legacy Extra","description":"legacy","bot_usernames":["bot"],"configuration":{"model":"legacy/ignored","backend":"openai"}}]`)
	setModelAllowlistForTest(t, "legacy/only")

	DB := SetupTestDatabase(t, DBConfig{
		Backend:  "sqlite",
		FilePath: filepath.Join(t.TempDir(), "config_models.db"),
		Debug:    false,
		ResetDB:  true,
	})
	if err := SeedModelConfigs(DB); err != nil {
		t.Fatalf("SeedModelConfigs failed: %v", err)
	}

	var configRow ModelConfig
	if err := DB.Where("owner_user_id IS NULL AND model_id = ?", "vendor/config-model").First(&configRow).Error; err != nil {
		t.Fatalf("expected models.extra model to be seeded: %v", err)
	}
	if configRow.Title != "Config Model" || configRow.Description != "from models.extra" {
		t.Fatalf("config model metadata mismatch: %+v", configRow)
	}
	if !configRow.IsDefault || configRow.IsPublic {
		t.Fatalf("config model flags: is_default=%v is_public=%v (want true/false)", configRow.IsDefault, configRow.IsPublic)
	}
	if !reflect.DeepEqual(sortedCopy(configRow.BotUsernames), []string{"bot"}) {
		t.Fatalf("config model bot_usernames: %v", []string(configRow.BotUsernames))
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal(configRow.Configuration, &cfg); err != nil {
		t.Fatalf("unmarshal config model configuration: %v", err)
	}
	if cfg["model"] != "vendor/config-model" || cfg["backend"] != "openrouter" {
		t.Fatalf("config model configuration mismatch: %#v", cfg)
	}

	var legacyCount int64
	if err := DB.Model(&ModelConfig{}).Where("owner_user_id IS NULL AND model_id = ?", "legacy/ignored").Count(&legacyCount).Error; err != nil {
		t.Fatalf("count legacy model: %v", err)
	}
	if legacyCount != 0 {
		t.Fatal("legacy EXTRA_MODELS_JSON must not be seeded when models.extra is configured")
	}

	var public []ModelConfig
	if err := DB.Where("is_public = ?", true).Find(&public).Error; err != nil {
		t.Fatalf("load published models: %v", err)
	}
	published := make([]string, 0, len(public))
	for _, row := range public {
		published = append(published, row.ModelID)
	}
	// vendor/config-model was seeded with is_public=false, so the allowlist
	// keeps it default without republishing it; only the allowlisted public
	// default model stays in the public catalogue.
	wantPublished := []string{"deepseek/deepseek-v4.1-flash-1017"}
	if !reflect.DeepEqual(sortedCopy(published), sortedCopy(wantPublished)) {
		t.Fatalf("published models: got %v want %v", sortedCopy(published), sortedCopy(wantPublished))
	}
	var nonAllowlisted ModelConfig
	if err := DB.Where("owner_user_id IS NULL AND model_id = ?", "nvidia/nemotron-3.5-lightning").First(&nonAllowlisted).Error; err != nil {
		t.Fatalf("expected non-allowlisted default model to exist: %v", err)
	}
	if nonAllowlisted.IsPublic || nonAllowlisted.IsDefault {
		t.Fatalf("config allowlist must hide non-allowlisted defaults, got public=%v default=%v", nonAllowlisted.IsPublic, nonAllowlisted.IsDefault)
	}
}

func TestSeedModelConfigsEmptyConfigExtraSuppressesLegacyAndEmptyAllowlistFallsBack(t *testing.T) {
	defaults := runtimecfg.ModelDefaults{Extra: []runtimecfg.ModelConfigEntry{}}
	if err := defaults.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if !defaults.ExtraConfigured {
		t.Fatal("expected an explicit empty extra list to be marked configured")
	}
	setModelDefaultsForTest(t, defaults)
	setExtraModelsJSONForTest(t, `[{"title":"Legacy Extra","description":"legacy","bot_usernames":["bot"],"configuration":{"model":"legacy/ignored","backend":"openai"}}]`)
	setModelAllowlistForTest(t, "deepseek/deepseek-v4.1-flash-1017")

	DB := SetupTestDatabase(t, DBConfig{
		Backend:  "sqlite",
		FilePath: filepath.Join(t.TempDir(), "empty_extra.db"),
		Debug:    false,
		ResetDB:  true,
	})
	if err := SeedModelConfigs(DB); err != nil {
		t.Fatalf("SeedModelConfigs failed: %v", err)
	}
	var legacyCount int64
	if err := DB.Model(&ModelConfig{}).Where("owner_user_id IS NULL AND model_id = ?", "legacy/ignored").Count(&legacyCount).Error; err != nil {
		t.Fatalf("count legacy model: %v", err)
	}
	if legacyCount != 0 {
		t.Fatal("explicit empty models.extra must suppress the legacy EXTRA_MODELS_JSON source")
	}
	var published []string
	if err := DB.Model(&ModelConfig{}).Where("is_public = ?", true).Pluck("model_id", &published).Error; err != nil {
		t.Fatalf("load published model ids: %v", err)
	}
	if !reflect.DeepEqual(sortedCopy(published), []string{"deepseek/deepseek-v4.1-flash-1017"}) {
		t.Fatalf("empty config allowlist must fall back to legacy env, got published %v", published)
	}
}

func TestSeedModelConfigsRejectsMismatchedModelIDFromConfigDefaults(t *testing.T) {
	setModelDefaultsForTest(t, runtimecfg.ModelDefaults{
		Extra: []runtimecfg.ModelConfigEntry{
			{
				Title:   "Broken",
				ModelID: "vendor/one",
				Configuration: map[string]interface{}{
					"model": "vendor/two",
				},
			},
		},
	})
	DB := SetupTestDatabase(t, DBConfig{
		Backend:  "sqlite",
		FilePath: filepath.Join(t.TempDir(), "mismatch.db"),
		Debug:    false,
		ResetDB:  true,
	})
	err := SeedModelConfigs(DB)
	if err == nil || !strings.Contains(err.Error(), "does not match configuration.model") {
		t.Fatalf("expected model_id mismatch error, got %v", err)
	}
}
