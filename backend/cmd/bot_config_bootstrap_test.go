package cmd

import (
	"backend/database"
	"backend/server/util"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

func setupBotConfigTestDB(t *testing.T) *database.DBConfig {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "bot_config_test.db")
	config := &database.DBConfig{
		Backend:  "sqlite",
		FilePath: dbPath,
		Debug:    false,
		ResetDB:  true,
	}
	return config
}

func writeBotConfigFile(t *testing.T, payload map[string]interface{}) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bot.json")
	content, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("failed to marshal bot payload: %v", err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("failed to write bot config file: %v", err)
	}
	return path
}

func TestApplyBotBootstrapConfigFilesCreatesRuntimeAndContact(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username":    "owner_support_bot",
			"password":    "BotPass1!",
			"name":        "support_bot",
			"description": "Support bot",
			"is_public":   false,
			"is_active":   true,
		},
		"default_shared_config": map[string]interface{}{
			"model":       "qwen3-4b-instruct-2507_vllm",
			"temperature": 0.2,
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("applyBotBootstrapConfigFiles failed: %v", err)
	}

	owner, err := findUserByUsername(DB, "owner_user")
	if err != nil {
		t.Fatalf("failed to resolve owner user: %v", err)
	}

	botUser, err := findUserByUsername(DB, "owner_support_bot")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	if !botUser.IsAutomated {
		t.Fatalf("expected bot user to be automated")
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", owner.ID, "support_bot").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load bot runtime config: %v", err)
	}
	if runtime.BotUserId != botUser.ID {
		t.Fatalf("expected runtime bot_user_id=%d, got %d", botUser.ID, runtime.BotUserId)
	}

	var shared map[string]interface{}
	if err := json.Unmarshal(runtime.DefaultSharedConfig, &shared); err != nil {
		t.Fatalf("failed to decode default_shared_config: %v", err)
	}
	if shared["model"] != "qwen3-4b-instruct-2507_vllm" {
		t.Fatalf("unexpected model in default_shared_config: %v", shared["model"])
	}

	var contact database.Contact
	if err := DB.Where("owning_user_id = ? AND contact_user_id = ?", owner.ID, botUser.ID).First(&contact).Error; err != nil {
		t.Fatalf("expected owner->bot contact to exist: %v", err)
	}
}

func TestApplyBotBootstrapConfigFilesRequiresOwner(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "missing_owner",
		"bot": map[string]interface{}{
			"username": "orphan_bot",
			"password": "BotPass1!",
			"name":     "orphan_bot",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	err := applyBotBootstrapConfigFiles(DB, []string{path}, false)
	if err == nil {
		t.Fatalf("expected missing owner error")
	}
	if !strings.Contains(err.Error(), "owner user must already exist") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyBotBootstrapConfigFilesIsIdempotent(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username": "owner_support_bot",
			"password": "BotPass1!",
			"name":     "support_bot",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("second apply failed: %v", err)
	}

	owner, err := findUserByUsername(DB, "owner_user")
	if err != nil {
		t.Fatalf("failed to resolve owner user: %v", err)
	}
	bot, err := findUserByUsername(DB, "owner_support_bot")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}

	var runtimeCount int64
	DB.Model(&database.BotRuntimeConfig{}).Where("owner_user_id = ? AND name = ?", owner.ID, "support_bot").Count(&runtimeCount)
	if runtimeCount != 1 {
		t.Fatalf("expected one runtime config row, got %d", runtimeCount)
	}

	var contactCount int64
	DB.Model(&database.Contact{}).Where("owning_user_id = ? AND contact_user_id = ?", owner.ID, bot.ID).Count(&contactCount)
	if contactCount != 1 {
		t.Fatalf("expected one owner->bot contact row, got %d", contactCount)
	}
}

func TestApplyBotBootstrapConfigFilesDoesNotOverwriteExistingRuntime(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	initialPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username":    "owner_support_bot",
			"password":    "BotPass1!",
			"name":        "support_bot",
			"description": "Initial description",
			"is_public":   false,
			"is_active":   true,
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	overwriteAttemptPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username":    "owner_support_bot",
			"password":    "BotPass1!",
			"name":        "support_bot",
			"description": "Overwritten description",
			"is_public":   true,
			"is_active":   false,
		},
		"default_shared_config": map[string]interface{}{
			"model": "gpt-4.1",
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{initialPath}, false); err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if err := applyBotBootstrapConfigFiles(DB, []string{overwriteAttemptPath}, false); err != nil {
		t.Fatalf("second apply failed: %v", err)
	}

	owner, err := findUserByUsername(DB, "owner_user")
	if err != nil {
		t.Fatalf("failed to resolve owner user: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", owner.ID, "support_bot").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load bot runtime config: %v", err)
	}

	if runtime.Description != "Initial description" {
		t.Fatalf("expected original description to be preserved, got %q", runtime.Description)
	}
	if runtime.IsPublic {
		t.Fatalf("expected original is_public=false to be preserved")
	}
	if !runtime.IsActive {
		t.Fatalf("expected original is_active=true to be preserved")
	}

	var shared map[string]interface{}
	if err := json.Unmarshal(runtime.DefaultSharedConfig, &shared); err != nil {
		t.Fatalf("failed to decode default_shared_config: %v", err)
	}
	if shared["model"] != "qwen3-4b-instruct-2507_vllm" {
		t.Fatalf("expected original model to be preserved, got %v", shared["model"])
	}
}

func TestApplyBotBootstrapConfigFilesOverwritesExistingRuntimeWhenEnabled(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	initialPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username":    "owner_support_bot",
			"password":    "BotPass1!",
			"name":        "support_bot",
			"description": "Initial description",
			"is_public":   false,
			"is_active":   true,
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	overwritePath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username":    "owner_support_bot",
			"password":    "BotPass1!",
			"name":        "support_bot",
			"description": "Updated description",
			"is_public":   true,
			"is_active":   false,
		},
		"default_shared_config": map[string]interface{}{
			"model": "claude-opus-4-8",
		},
		"overwrite_if_exists": true,
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{initialPath}, false); err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if err := applyBotBootstrapConfigFiles(DB, []string{overwritePath}, false); err != nil {
		t.Fatalf("second apply failed: %v", err)
	}

	owner, err := findUserByUsername(DB, "owner_user")
	if err != nil {
		t.Fatalf("failed to resolve owner user: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", owner.ID, "support_bot").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load bot runtime config: %v", err)
	}

	if runtime.Description != "Updated description" {
		t.Fatalf("expected description to be overwritten, got %q", runtime.Description)
	}
	if !runtime.IsPublic {
		t.Fatalf("expected is_public=true after overwrite")
	}
	if runtime.IsActive {
		t.Fatalf("expected is_active=false after overwrite")
	}

	var shared map[string]interface{}
	if err := json.Unmarshal(runtime.DefaultSharedConfig, &shared); err != nil {
		t.Fatalf("failed to decode default_shared_config: %v", err)
	}
	if shared["model"] != "claude-opus-4-8" {
		t.Fatalf("expected model to be overwritten, got %v", shared["model"])
	}
}

func TestApplyBotBootstrapConfigFilesAllowsMissingPasswordForExistingBot(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}
	if err, bot := util.CreateUser(DB, "existing_bot_user", "BotPass1!", false); err != nil {
		t.Fatalf("failed to create existing bot user: %v", err)
	} else {
		bot.IsAutomated = false
		if saveErr := DB.Save(bot).Error; saveErr != nil {
			t.Fatalf("failed to update existing bot user: %v", saveErr)
		}
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username": "existing_bot_user",
			"name":     "support_bot",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("applyBotBootstrapConfigFiles failed: %v", err)
	}

	bot, err := findUserByUsername(DB, "existing_bot_user")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	if !bot.IsAutomated {
		t.Fatalf("expected existing bot user to be marked automated")
	}
}

func TestApplyBotBootstrapConfigFilesMissingPasswordRequiresExistingBot(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username": "missing_bot_user",
			"name":     "support_bot",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	err := applyBotBootstrapConfigFiles(DB, []string{path}, false)
	if err == nil {
		t.Fatalf("expected missing existing bot error")
	}
	if !strings.Contains(err.Error(), "bot.password omitted") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyBotBootstrapConfigFilesSupportsBotEmail(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username": "owner_support_bot",
			"password": "BotPass1!",
			"name":     "support_bot",
			"email":    "owner+support-bot@example.com",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("applyBotBootstrapConfigFiles failed: %v", err)
	}

	bot, err := findUserByUsername(DB, "owner_support_bot")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	if bot.Email != "owner+support-bot@example.com" {
		t.Fatalf("expected bot email to be updated, got %q", bot.Email)
	}
}

func TestApplyBotBootstrapConfigFilesSupportsAdditionalOwners(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "primary_owner", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create primary owner user: %v", err)
	}
	if err, _ := util.CreateUser(DB, "secondary_owner", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create secondary owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":     "primary_owner",
		"additional_owners": []string{"secondary_owner"},
		"bot": map[string]interface{}{
			"username": "owner_support_bot",
			"password": "BotPass1!",
			"name":     "support_bot",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("applyBotBootstrapConfigFiles failed: %v", err)
	}

	primaryOwner, err := findUserByUsername(DB, "primary_owner")
	if err != nil {
		t.Fatalf("failed to resolve primary owner: %v", err)
	}
	secondaryOwner, err := findUserByUsername(DB, "secondary_owner")
	if err != nil {
		t.Fatalf("failed to resolve secondary owner: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", primaryOwner.ID, "support_bot").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load bot runtime config: %v", err)
	}

	var ownershipCount int64
	if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ?", runtime.ID).Count(&ownershipCount).Error; err != nil {
		t.Fatalf("failed to count runtime owner rows: %v", err)
	}
	if ownershipCount != 2 {
		t.Fatalf("expected two runtime owner rows, got %d", ownershipCount)
	}

	for _, ownerID := range []uint{primaryOwner.ID, secondaryOwner.ID} {
		var count int64
		if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ? AND user_id = ?", runtime.ID, ownerID).Count(&count).Error; err != nil {
			t.Fatalf("failed to verify runtime owner row for owner_id=%d: %v", ownerID, err)
		}
		if count != 1 {
			t.Fatalf("expected one runtime owner row for owner_id=%d, got %d", ownerID, count)
		}
	}
}

func TestApplyBotBootstrapConfigFilesAllowsSinglePrimaryOwner(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "fallback_owner", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create fallback owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "fallback_owner",
		"bot": map[string]interface{}{
			"username": "owner_support_bot",
			"password": "BotPass1!",
			"name":     "support_bot",
		},
		"default_shared_config": map[string]interface{}{
			"model": "qwen3-4b-instruct-2507_vllm",
		},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("applyBotBootstrapConfigFiles failed: %v", err)
	}

	owner, err := findUserByUsername(DB, "fallback_owner")
	if err != nil {
		t.Fatalf("failed to resolve fallback owner user: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", owner.ID, "support_bot").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load bot runtime config: %v", err)
	}
}

func TestApplyIntegrationBotBootstrapConfigsCreatesDedicatedRandomPasswordBot(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	admin, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:          "root-credentials",
		Credentials:    "admin:AdminPass1!",
		IsAdmin:        true,
		SingletonAdmin: true,
	})
	if err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	configs := []extiface.BotBootstrapConfig{
		{
			PrimaryOwner: "admin",
			Bot: extiface.BotIdentityConfig{
				Username: "ssh-bot-test",
				Password: "random",
				Name:     "ssh_bot_runtime_test",
			},
			DefaultSharedConfig: map[string]interface{}{
				"tools": []string{"ssh_list_accessible_servers"},
			},
			OverwriteIfExists: true,
		},
	}

	if err := applyIntegrationBotBootstrapConfigs(DB, "integration:ssh.bot_bootstrap_configs", configs, false); err != nil {
		t.Fatalf("applyIntegrationBotBootstrapConfigs failed: %v", err)
	}

	botUser, err := findUserByUsername(DB, "ssh-bot-test")
	if err != nil {
		t.Fatalf("failed to resolve ssh bot user: %v", err)
	}
	if !botUser.IsAutomated {
		t.Fatalf("expected integration bot user to be automated")
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", admin.ID, "ssh_bot_runtime_test").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load integration bot runtime: %v", err)
	}
	if runtime.BotUserId != botUser.ID {
		t.Fatalf("expected runtime bot user id %d, got %d", botUser.ID, runtime.BotUserId)
	}
}

func TestApplyIntegrationBotBootstrapConfigsNeverOverwritesExistingRuntime(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	owner, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:          "root-credentials",
		Credentials:    "admin:AdminPass1!",
		IsAdmin:        true,
		SingletonAdmin: true,
	})
	if err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	initial := []extiface.BotBootstrapConfig{{
		PrimaryOwner: "admin",
		Bot: extiface.BotIdentityConfig{
			Username:    "ssh-bot-test-2",
			Password:    "random",
			Name:        "ssh_bot_runtime_test_2",
			Description: "initial",
		},
		DefaultSharedConfig: map[string]interface{}{"tools": []string{"ssh_list_accessible_servers"}},
	}}
	if err := applyIntegrationBotBootstrapConfigs(DB, "integration:ssh.bot_bootstrap_configs", initial, false); err != nil {
		t.Fatalf("first integration apply failed: %v", err)
	}

	updated := []extiface.BotBootstrapConfig{{
		PrimaryOwner: "admin",
		Bot: extiface.BotIdentityConfig{
			Username:    "ssh-bot-test-2",
			Password:    "random",
			Name:        "ssh_bot_runtime_test_2",
			Description: "updated",
		},
		DefaultSharedConfig: map[string]interface{}{"tools": []string{"ssh_exec_command_run_short"}},
		OverwriteIfExists:   true,
	}}
	if err := applyIntegrationBotBootstrapConfigs(DB, "integration:ssh.bot_bootstrap_configs", updated, false); err != nil {
		t.Fatalf("second integration apply failed: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("owner_user_id = ? AND name = ?", owner.ID, "ssh_bot_runtime_test_2").First(&runtime).Error; err != nil {
		t.Fatalf("failed to load runtime: %v", err)
	}
	if runtime.Description != "initial" {
		t.Fatalf("expected integration defaults to not overwrite description, got %q", runtime.Description)
	}
}

func TestApplyIntegrationBotBootstrapConfigsRestrictsAllowedModelBackends(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if _, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:          "root-credentials",
		Credentials:    "admin:AdminPass1!",
		IsAdmin:        true,
		SingletonAdmin: true,
	}); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	insertDefaultModel := func(title string, backend string) {
		cfg := map[string]interface{}{
			"model":    title,
			"backend":  backend,
			"endpoint": "https://example.invalid/v1",
		}
		raw, _ := json.Marshal(cfg)
		row := database.ModelConfig{
			Title:         title,
			Description:   title,
			ModelID:       title,
			Configuration: raw,
			IsDefault:     true,
		}
		if err := DB.Create(&row).Error; err != nil {
			t.Fatalf("failed to create model config %s: %v", title, err)
		}
	}

	insertDefaultModel("test-openai", "openai")
	insertDefaultModel("test-litellm", "litellm")
	insertDefaultModel("test-ollama", "ollama")

	configs := []extiface.BotBootstrapConfig{{
		PrimaryOwner: "admin",
		Bot: extiface.BotIdentityConfig{
			Username: "ssh-bot-test-models",
			Password: "random",
			Name:     "ssh_bot_models_runtime",
		},
		DefaultSharedConfig:  map[string]interface{}{"tools": []string{"ssh_list_accessible_servers"}},
		AllowedModelBackends: []string{"litellm", "ollama"},
	}}
	if err := applyIntegrationBotBootstrapConfigs(DB, "integration:ssh.bot_bootstrap_configs", configs, false); err != nil {
		t.Fatalf("applyIntegrationBotBootstrapConfigs failed: %v", err)
	}

	botUser, err := findUserByUsername(DB, "ssh-bot-test-models")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	assigned, err := database.GetModelConfigsForBot(DB, botUser.Name)
	if err != nil {
		t.Fatalf("GetModelConfigsForBot failed: %v", err)
	}

	backends := map[string]struct{}{}
	for _, row := range assigned {
		cfg := map[string]interface{}{}
		if err := json.Unmarshal(row.Configuration, &cfg); err != nil {
			continue
		}
		backend, _ := cfg["backend"].(string)
		backend = strings.ToLower(strings.TrimSpace(backend))
		if backend != "" {
			backends[backend] = struct{}{}
		}
	}

	if _, ok := backends["litellm"]; !ok {
		t.Fatalf("expected litellm models assigned")
	}
	if _, ok := backends["ollama"]; !ok {
		t.Fatalf("expected ollama models assigned")
	}
	if _, ok := backends["openai"]; ok {
		t.Fatalf("expected openai models to be excluded by allowed_model_backends")
	}
}

func TestSyncBotsInheritingDefaultModelAccess(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	raw, _ := json.Marshal(map[string]interface{}{"model": "shared-model", "backend": "openai"})
	if err := DB.Create(&database.ModelConfig{
		Title:         "shared-model",
		Description:   "shared-model",
		ModelID:       "shared-model",
		Configuration: raw,
		BotUsernames:  database.StringSliceJSON{"bot"},
		IsDefault:     true,
	}).Error; err != nil {
		t.Fatalf("failed to create model config: %v", err)
	}

	configs := []extiface.BotBootstrapConfig{
		{
			Bot: extiface.BotIdentityConfig{
				Username: "ssh-bot",
				Name:     "ssh_integration_bot",
			},
			InheritDefaultBotModels: true,
		},
		{
			Bot: extiface.BotIdentityConfig{
				Username: "unrelated-bot",
				Name:     "unrelated_bot",
			},
		},
	}
	if err := syncBotsInheritingDefaultModelAccess(DB, "bot", configs); err != nil {
		t.Fatalf("failed syncing inherited model access: %v", err)
	}

	assigned, err := database.GetModelConfigsForBot(DB, "ssh_integration_bot")
	if err != nil || len(assigned) != 1 || assigned[0].ModelID != "shared-model" {
		t.Fatalf("expected inherited model assignment, rows=%+v err=%v", assigned, err)
	}
	unrelated, err := database.GetModelConfigsForBot(DB, "unrelated_bot")
	if err != nil || len(unrelated) != 0 {
		t.Fatalf("expected unrelated bot assignments to remain unchanged, rows=%+v err=%v", unrelated, err)
	}
}

func TestSyncBotsInheritingDefaultModelAccessResolvesBotUser(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	raw, _ := json.Marshal(map[string]interface{}{"model": "shared-model", "backend": "openai"})
	if err := DB.Create(&database.ModelConfig{
		Title:         "shared-model",
		Description:   "shared-model",
		ModelID:       "shared-model",
		Configuration: raw,
		BotUsernames:  database.StringSliceJSON{"bot", "ssh_integration_bot"},
		IsDefault:     true,
	}).Error; err != nil {
		t.Fatalf("failed to create model config: %v", err)
	}

	if _, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:       "inherit-test-bot",
		Credentials: "inherit-test-bot:inherit-test-bot-password",
		IsAutomated: true,
	}); err != nil {
		t.Fatalf("failed creating bot user: %v", err)
	}

	configs := []extiface.BotBootstrapConfig{{
		Bot: extiface.BotIdentityConfig{
			Username: "inherit-test-bot",
			Name:     "inherit_test_bot_runtime",
		},
		InheritDefaultBotModels: true,
	}}
	if err := syncBotsInheritingDefaultModelAccess(DB, "bot", configs); err != nil {
		t.Fatalf("failed syncing inherited model access: %v", err)
	}

	botUser, err := findUserByUsername(DB, "inherit-test-bot")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	assigned, err := database.GetModelConfigsForBot(DB, botUser.Name)
	if err != nil || len(assigned) != 1 || assigned[0].ModelID != "shared-model" {
		t.Fatalf("expected inherited model assignment keyed by resolved bot name %q, rows=%+v err=%v", botUser.Name, assigned, err)
	}

	stale, err := database.GetModelConfigsForBot(DB, "inherit_test_bot_runtime")
	if err != nil || len(stale) != 0 {
		t.Fatalf("expected stale legacy assignment key to be cleaned up, rows=%+v err=%v", stale, err)
	}
}

func TestApplyBotBootstrapConfigFilesReusesRuntimeForExistingBotUser(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupDatabase(*config)

	if err, _ := util.CreateUser(DB, "owner_user", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	initialPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username": "existing_lead_bot",
			"password": "BotPass1!",
			"name":     "old_runtime_name",
		},
		"default_shared_config": map[string]interface{}{"model": "old-model"},
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{initialPath}, false); err != nil {
		t.Fatalf("initial apply failed: %v", err)
	}

	renamedPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "owner_user",
		"bot": map[string]interface{}{
			"username": "existing_lead_bot",
			"password": "BotPass1!",
			"name":     "new_runtime_name",
		},
		"default_shared_config": map[string]interface{}{"model": "new-model"},
		"overwrite_if_exists":   true,
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{renamedPath}, false); err != nil {
		t.Fatalf("renamed apply must reuse the existing runtime, got: %v", err)
	}

	botUser, err := findUserByUsername(DB, "existing_lead_bot")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	var count int64
	if err := DB.Model(&database.BotRuntimeConfig{}).Where("bot_user_id = ?", botUser.ID).Count(&count).Error; err != nil {
		t.Fatalf("failed to count runtimes: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly one runtime for bot_user_id=%d, got %d", botUser.ID, count)
	}
	var runtime database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ?", botUser.ID).First(&runtime).Error; err != nil {
		t.Fatalf("failed to load runtime: %v", err)
	}
	var shared map[string]interface{}
	if err := json.Unmarshal(runtime.DefaultSharedConfig, &shared); err != nil {
		t.Fatalf("failed to decode config: %v", err)
	}
	if shared["model"] != "new-model" {
		t.Fatalf("expected overwrite to reach the existing runtime, got model %v", shared["model"])
	}
}

func TestApplyBotBootstrapConfigFilesTransfersPrimaryOwner(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "old_owner", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create old owner: %v", err)
	}
	if err, _ := util.CreateUser(DB, "new_owner", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create new owner: %v", err)
	}
	oldOwner, err := findUserByUsername(DB, "old_owner")
	if err != nil {
		t.Fatalf("failed to resolve old owner: %v", err)
	}
	newOwner, err := findUserByUsername(DB, "new_owner")
	if err != nil {
		t.Fatalf("failed to resolve new owner: %v", err)
	}

	initialPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "old_owner",
		"bot": map[string]interface{}{
			"username": "transfer_bot",
			"password": "BotPass1!",
			"name":     "transfer_bot",
		},
		"default_shared_config": map[string]interface{}{"model": "old-model"},
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{initialPath}, false); err != nil {
		t.Fatalf("initial apply failed: %v", err)
	}

	transferPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "new_owner",
		"bot": map[string]interface{}{
			"username": "transfer_bot",
			"password": "BotPass1!",
			"name":     "transfer_bot",
		},
		"default_shared_config": map[string]interface{}{"model": "new-model"},
		"overwrite_if_exists":   true,
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{transferPath}, false); err != nil {
		t.Fatalf("transfer apply failed: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ?", mustBotUserID(t, DB, "transfer_bot")).First(&runtime).Error; err != nil {
		t.Fatalf("failed to load runtime: %v", err)
	}
	if runtime.OwnerUserId != newOwner.ID {
		t.Fatalf("expected owner_user_id=%d after transfer, got %d", newOwner.ID, runtime.OwnerUserId)
	}

	var oldGrant int64
	if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ? AND user_id = ?", runtime.ID, oldOwner.ID).Count(&oldGrant).Error; err != nil {
		t.Fatalf("failed to count old owner grant: %v", err)
	}
	if oldGrant != 0 {
		t.Fatalf("expected old primary owner grant to be removed, got %d rows", oldGrant)
	}
	var newGrant int64
	if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ? AND user_id = ?", runtime.ID, newOwner.ID).Count(&newGrant).Error; err != nil {
		t.Fatalf("failed to count new owner grant: %v", err)
	}
	if newGrant != 1 {
		t.Fatalf("expected new primary owner grant, got %d rows", newGrant)
	}

	var totalGrants int64
	if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ?", runtime.ID).Count(&totalGrants).Error; err != nil {
		t.Fatalf("failed to count runtime owner rows: %v", err)
	}
	if totalGrants != 1 {
		t.Fatalf("expected only the new primary owner to hold a grant, got %d rows", totalGrants)
	}

	// Re-applying the same config must be idempotent: the runtime keeps the
	// configured owner and never resurrects the dropped grant.
	if err := applyBotBootstrapConfigFiles(DB, []string{transferPath}, false); err != nil {
		t.Fatalf("re-applying the transfer config failed: %v", err)
	}
	var reapplied database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ?", runtime.BotUserId).First(&reapplied).Error; err != nil {
		t.Fatalf("failed to reload runtime: %v", err)
	}
	if reapplied.OwnerUserId != newOwner.ID {
		t.Fatalf("expected owner_user_id=%d after re-apply, got %d", newOwner.ID, reapplied.OwnerUserId)
	}
	if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ?", runtime.ID).Count(&totalGrants).Error; err != nil {
		t.Fatalf("failed to recount runtime owner rows: %v", err)
	}
	if totalGrants != 1 {
		t.Fatalf("expected one runtime owner row after re-apply, got %d", totalGrants)
	}
}

// TestApplyBotBootstrapConfigFilesKeepsPreviousOwnerListedAsAdditionalOwner pins
// the other half of the ownership transfer: dropping the previous primary
// owner's grant must not happen when that identity is still explicitly
// configured as an additional owner (ci#1109).
func TestApplyBotBootstrapConfigFilesKeepsPreviousOwnerListedAsAdditionalOwner(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "previous_primary", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create previous primary owner: %v", err)
	}
	if err, _ := util.CreateUser(DB, "next_primary", "OwnerPass1!", false); err != nil {
		t.Fatalf("failed to create next primary owner: %v", err)
	}
	previousPrimary, err := findUserByUsername(DB, "previous_primary")
	if err != nil {
		t.Fatalf("failed to resolve previous primary owner: %v", err)
	}
	nextPrimary, err := findUserByUsername(DB, "next_primary")
	if err != nil {
		t.Fatalf("failed to resolve next primary owner: %v", err)
	}

	initialPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "previous_primary",
		"bot": map[string]interface{}{
			"username": "demoted_bot",
			"password": "BotPass1!",
			"name":     "demoted_bot",
		},
		"default_shared_config": map[string]interface{}{"model": "old-model"},
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{initialPath}, false); err != nil {
		t.Fatalf("initial apply failed: %v", err)
	}

	demotePath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":     "next_primary",
		"additional_owners": []string{"previous_primary"},
		"bot": map[string]interface{}{
			"username": "demoted_bot",
			"password": "BotPass1!",
			"name":     "demoted_bot",
		},
		"default_shared_config": map[string]interface{}{"model": "new-model"},
		"overwrite_if_exists":   true,
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{demotePath}, false); err != nil {
		t.Fatalf("demotion apply failed: %v", err)
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ?", mustBotUserID(t, DB, "demoted_bot")).First(&runtime).Error; err != nil {
		t.Fatalf("failed to load runtime: %v", err)
	}
	if runtime.OwnerUserId != nextPrimary.ID {
		t.Fatalf("expected owner_user_id=%d after demotion, got %d", nextPrimary.ID, runtime.OwnerUserId)
	}

	for _, ownerID := range []uint{nextPrimary.ID, previousPrimary.ID} {
		var count int64
		if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ? AND user_id = ?", runtime.ID, ownerID).Count(&count).Error; err != nil {
			t.Fatalf("failed to count runtime owner rows for owner_id=%d: %v", ownerID, err)
		}
		if count != 1 {
			t.Fatalf("expected exactly one runtime owner row for owner_id=%d, got %d", ownerID, count)
		}
	}

	var totalGrants int64
	if err := DB.Model(&database.BotRuntimeOwner{}).Where("bot_runtime_config_id = ?", runtime.ID).Count(&totalGrants).Error; err != nil {
		t.Fatalf("failed to count runtime owner rows: %v", err)
	}
	if totalGrants != 2 {
		t.Fatalf("expected primary plus retained additional owner grants, got %d rows", totalGrants)
	}
}

func mustBotUserID(t *testing.T, DB *gorm.DB, username string) uint {
	t.Helper()
	botUser, err := findUserByUsername(DB, username)
	if err != nil {
		t.Fatalf("failed to resolve bot user %q: %v", username, err)
	}
	return botUser.ID
}

// documentedIsAutomatedBotConfig mirrors the published bot config example in
// frontend/components/docs/configExamples.ts, which sets `bot.is_automated`.
const documentedIsAutomatedBotConfig = `{
	"primary_owner": "admin",
	"overwrite_if_exists": true,
	"bot": {
		"username": "support-bot",
		"name": "Support Bot",
		"email": "support-bot@example.com",
		"is_automated": true,
		"password": "BotPass1!"
	},
	"default_shared_config": {
		"model": "qwen3-4b-instruct-2507_vllm"
	}
}`

// TestBotBootstrapConfigAcceptsIsAutomated is the ci#1246 regression test: the
// documented `bot.is_automated` key must decode under the strict decoder
// instead of failing the whole bootstrap (and with it the backend startup) with
// `json: unknown field "is_automated"`.
func TestBotBootstrapConfigAcceptsIsAutomated(t *testing.T) {
	file, err := decodeBotBootstrapConfigFile([]byte(documentedIsAutomatedBotConfig), "inline[0]")
	if err != nil {
		t.Fatalf("documented bot config with is_automated must decode, got error: %v", err)
	}
	if file.Bot.IsAutomated == nil || !*file.Bot.IsAutomated {
		t.Fatalf("expected decoded bot.is_automated to round-trip as true, got %v", file.Bot.IsAutomated)
	}
	if file.Bot.Username != "support-bot" {
		t.Fatalf("expected bot.username to round-trip, got %q", file.Bot.Username)
	}

	cfg, err := decodePolicyTestConfig(t, documentedIsAutomatedBotConfig)
	if err != nil {
		t.Fatalf("documented bot config with is_automated must decode, got error: %v", err)
	}
	if cfg.Bot.Username != "support-bot" || cfg.Bot.Email != "support-bot@example.com" {
		t.Fatalf("expected bot identity to survive decoding is_automated, got %+v", cfg.Bot)
	}
}

// TestBotBootstrapConfigRejectsNonAutomatedBot pins the meaning of the accepted
// key: a bot account is always automated, so an explicit false fails the boot
// with an actionable error rather than being silently swallowed.
func TestBotBootstrapConfigRejectsNonAutomatedBot(t *testing.T) {
	raw := strings.Replace(documentedIsAutomatedBotConfig, `"is_automated": true`, `"is_automated": false`, 1)
	_, err := decodePolicyTestConfig(t, raw)
	if err == nil {
		t.Fatalf("expected bot.is_automated=false to be rejected")
	}
	if !strings.Contains(err.Error(), "is_automated") {
		t.Fatalf("expected the error to name is_automated, got %v", err)
	}
	if strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected a validation error, not a strict-decoder error, got %v", err)
	}
}

// TestBotBootstrapConfigStillRejectsUnknownFields guards the strict decoder:
// accepting is_automated must not weaken DisallowUnknownFields().
func TestBotBootstrapConfigStillRejectsUnknownFields(t *testing.T) {
	raw := strings.Replace(documentedIsAutomatedBotConfig, `"is_automated": true`, `"is_automated": true, "not_a_real_key": 1`, 1)
	_, err := decodePolicyTestConfig(t, raw)
	if err == nil {
		t.Fatalf("expected an unknown bot field to be rejected")
	}
	if !strings.Contains(err.Error(), `unknown field "not_a_real_key"`) {
		t.Fatalf("expected a strict-decoder unknown-field error, got %v", err)
	}

	// The legacy host-level key must not leak into the bot block either.
	topLevel := strings.Replace(documentedIsAutomatedBotConfig, `"primary_owner": "admin",`, `"primary_owner": "admin", "is_automated": true,`, 1)
	if _, err := decodePolicyTestConfig(t, topLevel); err == nil {
		t.Fatalf("expected a top-level is_automated key to be rejected")
	}
}

// TestApplyBotBootstrapConfigFilesAcceptsIsAutomated proves the documented key
// no longer aborts bootstrap apply and that the bot user row it describes is
// created as an automated account.
func TestApplyBotBootstrapConfigFilesAcceptsIsAutomated(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create owner user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "admin",
		"bot": map[string]interface{}{
			"username":     "support_bot",
			"password":     "BotPass1!",
			"name":         "support_bot",
			"is_automated": true,
		},
		"default_shared_config": map[string]interface{}{"model": "qwen3-4b-instruct-2507_vllm"},
	})

	if err := applyBotBootstrapConfigFiles(DB, []string{path}, false); err != nil {
		t.Fatalf("applyBotBootstrapConfigFiles with is_automated failed: %v", err)
	}

	botUser, err := findUserByUsername(DB, "support_bot")
	if err != nil {
		t.Fatalf("failed to resolve bot user: %v", err)
	}
	if !botUser.IsAutomated {
		t.Fatalf("expected bot user created from a config with is_automated=true to be automated")
	}
}
