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
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func boolPointer(value bool) *bool { return &value }

// coderStyleInheritableBot mirrors the shape of the msgmate_coder integration's
// default bot: a full coder document nobody wants to repeat by hand.
func coderStyleInheritableBot() []InheritableBotConfig {
	return []InheritableBotConfig{
		{
			IntegrationName: "msgmate_coder",
			Index:           0,
			Config: extiface.BotBootstrapConfig{
				PrimaryOwner: "admin",
				Bot: extiface.BotIdentityConfig{
					Username:    "msgmate-coder-bot",
					Email:       "msgmate-coder-bot@bot.local",
					Password:    "random",
					Name:        "msgmate_coder_bot",
					Description: "Native Open-Chat coding agent",
					IsPublic:    boolPointer(false),
					IsActive:    boolPointer(true),
				},
				DefaultSharedConfig: map[string]interface{}{
					"backend":             "deepinfra",
					"model":               "Qwen/Qwen3.8-27B",
					"coder_mode":          true,
					"persist_tool_init":   true,
					"tool_call_max_total": 400,
					"interaction": map[string]interface{}{
						"mode": "autonomous",
						"budget": map[string]interface{}{
							"max_turns":  10,
							"max_tokens": 100000,
						},
					},
					"tools":         []string{"read", "bash", "git", "hive_lookup"},
					"system_prompt": "You are a coding agent.",
				},
				InheritDefaultBotModels: true,
			},
		},
	}
}

func TestImplementFromBotInheritsIntegrationProvidedBot(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)

	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":      "admin",
		"implement_from_bot": "coder",
		"bot": map[string]interface{}{
			"username": "hard-integration-bot",
			"name":     "Hard Integration Bot",
			"password": "HardIntegrationPass1!",
		},
		"default_shared_config": map[string]interface{}{
			"model": "deepseek/deepseek-v4.1-flash-1017",
		},
	})

	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("applyBotBootstrapConfigFilesWithInheritance failed: %v", err)
	}

	shared := botSharedConfigByName(t, DB, "Hard Integration Bot")

	// Scalar override wins, everything else is inherited from the coder bot.
	if shared["model"] != "deepseek/deepseek-v4.1-flash-1017" {
		t.Fatalf("expected the declared model override, got %#v", shared["model"])
	}
	if shared["backend"] != "deepinfra" || shared["system_prompt"] != "You are a coding agent." {
		t.Fatalf("expected the inherited backend/system_prompt, got %#v / %#v", shared["backend"], shared["system_prompt"])
	}
	if shared["coder_mode"] != true {
		t.Fatalf("expected the inherited coder_mode, got %#v", shared["coder_mode"])
	}
	tools, ok := shared["tools"].([]interface{})
	if !ok || len(tools) != 4 || tools[1] != "bash" {
		t.Fatalf("expected the inherited tools list, got %#v", shared["tools"])
	}

	// Identity is the declared bot's, not the coder bot's.
	if _, err := findUserByUsername(DB, "hard-integration-bot"); err != nil {
		t.Fatalf("expected the declared bot user to exist: %v", err)
	}
	if _, err := findUserByUsername(DB, "msgmate-coder-bot"); err == nil {
		t.Fatalf("inheriting must not create the referenced bot")
	}
}

// TestImplementFromBotResolvesByUsernameNameAndSlug pins the accepted reference
// spellings for an integration-provided bot.
func TestImplementFromBotResolvesByUsernameNameAndSlug(t *testing.T) {
	references := []string{
		"msgmate-coder-bot",               // username
		"msgmate_coder_bot",               // bot name
		"Msgmate Coder Bot",               // name, different punctuation/case
		"coder",                           // integration short slug
		"msgmate-coder",                   // integration slug
		"msgmate-coder/msgmate-coder-bot", // integration-qualified slug
		"msgmate-coder:msgmate_coder_bot", // integration-qualified name
	}
	for _, reference := range references {
		t.Run(reference, func(t *testing.T) {
			config := setupBotConfigTestDB(t)
			DB := database.SetupTestDatabase(t, *config)
			if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
				t.Fatalf("failed to create admin user: %v", err)
			}

			path := writeBotConfigFile(t, map[string]interface{}{
				"primary_owner":      "admin",
				"implement_from_bot": reference,
				"bot": map[string]interface{}{
					"username": "resolved-by-reference-bot",
					"name":     "Resolved By Reference Bot",
					"password": "ResolvedPass1!",
				},
				"default_shared_config": map[string]interface{}{
					"model": "declared/model",
				},
			})
			if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, coderStyleInheritableBot()); err != nil {
				t.Fatalf("reference %q must resolve, got error: %v", reference, err)
			}
			shared := botSharedConfigByName(t, DB, "Resolved By Reference Bot")
			if shared["model"] != "declared/model" || shared["coder_mode"] != true {
				t.Fatalf("reference %q did not inherit the integration bot: %#v", reference, shared)
			}
		})
	}
}

// TestImplementFromBotInheritsExistingDatabaseBot covers the second resolution
// source: a bot that already exists in the database (by username, name and
// slug).
func TestImplementFromBotInheritsExistingDatabaseBot(t *testing.T) {
	references := []string{"seed-bot", "Seed Bot Display", "seed-bot-display"}
	for _, reference := range references {
		t.Run(reference, func(t *testing.T) {
			config := setupBotConfigTestDB(t)
			DB := database.SetupTestDatabase(t, *config)
			if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
				t.Fatalf("failed to create admin user: %v", err)
			}

			seedPath := writeBotConfigFile(t, map[string]interface{}{
				"primary_owner": "admin",
				"bot": map[string]interface{}{
					"username": "seed-bot",
					"name":     "Seed Bot Display",
					"password": "SeedBotPass1!",
				},
				"default_shared_config": map[string]interface{}{
					"model":               "seed/model",
					"system_prompt":       "seed prompt",
					"tool_call_max_total": 64,
					"interaction": map[string]interface{}{
						"mode": "autonomous",
						"budget": map[string]interface{}{
							"max_turns":  5,
							"max_tokens": 4096,
						},
					},
					"tools": []string{"read", "bash"},
				},
			})
			if err := applyBotBootstrapConfigFiles(DB, []string{seedPath}, false); err != nil {
				t.Fatalf("seeding the referenced bot failed: %v", err)
			}

			derivedPath := writeBotConfigFile(t, map[string]interface{}{
				"primary_owner":      "admin",
				"implement_from_bot": reference,
				"bot": map[string]interface{}{
					"username": "derived-bot",
					"name":     "Derived Bot",
					"password": "DerivedBotPass1!",
				},
				"default_shared_config": map[string]interface{}{
					"tools": []string{"custom_tool"},
				},
			})
			if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{derivedPath}, false, nil); err != nil {
				t.Fatalf("reference %q must resolve against the database, got error: %v", reference, err)
			}

			shared := botSharedConfigByName(t, DB, "Derived Bot")
			if shared["model"] != "seed/model" || shared["system_prompt"] != "seed prompt" {
				t.Fatalf("expected the persisted seed config to be inherited, got %#v", shared)
			}
			tools, ok := shared["tools"].([]interface{})
			if !ok || len(tools) != 1 || tools[0] != "custom_tool" {
				t.Fatalf("a declared tools list must replace the inherited one, got %#v", shared["tools"])
			}
		})
	}
}

// TestMergeSharedConfigDeepMerge pins the merge rules: nested maps merge key by
// key, lists and scalars are replaced, null removes.
func TestMergeSharedConfigDeepMerge(t *testing.T) {
	base := map[string]interface{}{
		"model":         "inherited/model",
		"system_prompt": "inherited prompt",
		"obsolete":      "remove me",
		"interaction": map[string]interface{}{
			"mode": "autonomous",
			"budget": map[string]interface{}{
				"max_turns":  10,
				"max_tokens": 100000,
			},
		},
		"tools": []string{"read", "bash", "git"},
	}
	override := map[string]interface{}{
		"model":    "declared/model",
		"tools":    []interface{}{"only_this"},
		"obsolete": nil,
		"interaction": map[string]interface{}{
			"budget": map[string]interface{}{
				"max_turns": 1,
			},
			"mode": nil,
		},
	}

	merged := mergeSharedConfig(base, override)

	if merged["model"] != "declared/model" {
		t.Fatalf("scalar override lost: %#v", merged["model"])
	}
	tools, ok := merged["tools"].([]interface{})
	if !ok || len(tools) != 1 || tools[0] != "only_this" {
		t.Fatalf("a list override must replace, not concatenate: %#v", merged["tools"])
	}
	interaction, ok := merged["interaction"].(map[string]interface{})
	if !ok {
		t.Fatalf("nested map lost: %#v", merged["interaction"])
	}
	if _, exists := interaction["mode"]; exists {
		t.Fatalf("a null nested key must be removed, got %#v", interaction)
	}
	budget, ok := interaction["budget"].(map[string]interface{})
	if !ok || budget["max_turns"] != 1 || budget["max_tokens"] != 100000 {
		t.Fatalf("nested maps must merge key by key, got %#v", interaction["budget"])
	}
	if merged["system_prompt"] != "inherited prompt" {
		t.Fatalf("an undeclared inherited key must survive: %#v", merged["system_prompt"])
	}
	if _, exists := merged["obsolete"]; exists {
		t.Fatalf("a null override must remove an inherited key, got %#v", merged["obsolete"])
	}

	// The inherited base must never be mutated by the merge.
	if base["model"] != "inherited/model" {
		t.Fatalf("merge mutated the inherited config: %#v", base["model"])
	}
	baseInteraction := base["interaction"].(map[string]interface{})
	if baseInteraction["mode"] != "autonomous" {
		t.Fatalf("merge mutated the inherited nested config: %#v", baseInteraction)
	}
}

// TestImplementFromBotNullRemovesInheritedKey proves `null` in the declared
// document drops an inherited key instead of persisting it.
func TestImplementFromBotNullRemovesInheritedKey(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":      "admin",
		"implement_from_bot": "msgmate-coder-bot",
		"bot": map[string]interface{}{
			"username": "no-prompt-bot",
			"name":     "No Prompt Bot",
			"password": "NoPromptPass1!",
		},
		"default_shared_config": map[string]interface{}{
			"system_prompt": nil,
			"tools":         nil,
		},
	})
	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("apply with null overrides failed: %v", err)
	}

	shared := botSharedConfigByName(t, DB, "No Prompt Bot")
	if _, exists := shared["system_prompt"]; exists {
		t.Fatalf("a null system_prompt must remove the inherited key, got %#v", shared["system_prompt"])
	}
	if _, exists := shared["tools"]; exists {
		t.Fatalf("a null tools must remove the inherited key, got %#v", shared["tools"])
	}
	if shared["model"] != "Qwen/Qwen3.8-27B" {
		t.Fatalf("unrelated inherited keys must survive, got %#v", shared["model"])
	}
}

// TestImplementFromBotIdentityAndPasswordAlwaysWin pins that an inherited
// identity/password never reaches the new bot.
func TestImplementFromBotIdentityAndPasswordAlwaysWin(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":      "admin",
		"implement_from_bot": "coder",
		"bot": map[string]interface{}{
			"username": "own-identity-bot",
			"name":     "Own Identity Bot",
			"email":    "own-identity-bot@example.com",
			"password": "OwnIdentityPass1!",
		},
		"default_shared_config": map[string]interface{}{},
	})
	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	botUser, err := findUserByUsername(DB, "own-identity-bot")
	if err != nil {
		t.Fatalf("expected the declared bot user: %v", err)
	}
	if botUser.Username != "own-identity-bot" {
		t.Fatalf("the declared username must win, got %q", botUser.Username)
	}
	var runtime database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ?", botUser.ID).First(&runtime).Error; err != nil {
		t.Fatalf("failed to load the resolved bot runtime config: %v", err)
	}
	if runtime.Name != "Own Identity Bot" {
		t.Fatalf("the declared bot name must win, got %q", runtime.Name)
	}
	if !strings.EqualFold(botUser.Email, "own-identity-bot@example.com") {
		t.Fatalf("the declared email must win, got %q", botUser.Email)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(botUser.PasswordHash), []byte("OwnIdentityPass1!")); err != nil {
		t.Fatalf("the declared password must be stored, got a hash that does not match it: %v", err)
	}
	// The inherited bot declares password "random"; nothing derived from it may
	// be stored, and the referenced identity must not leak either.
	if err := bcrypt.CompareHashAndPassword([]byte(botUser.PasswordHash), []byte("random")); err == nil {
		t.Fatalf("the inherited password must never be stored")
	}
	if strings.EqualFold(botUser.Email, "msgmate-coder-bot@bot.local") {
		t.Fatalf("the inherited email must never be stored")
	}
	if _, err := findUserByUsername(DB, "msgmate-coder-bot"); err == nil {
		t.Fatalf("inheriting must not create the referenced bot user")
	}
}

// TestImplementFromBotUnresolvableReferenceIsAClearError pins the operator
// feedback for a reference nothing can satisfy.
func TestImplementFromBotUnresolvableReferenceIsAClearError(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":      "admin",
		"implement_from_bot": "does-not-exist",
		"bot": map[string]interface{}{
			"username": "orphan-derived-bot",
			"name":     "Orphan Derived Bot",
			"password": "OrphanPass1!",
		},
		"default_shared_config": map[string]interface{}{"model": "x/y"},
	})
	err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, coderStyleInheritableBot())
	if err == nil {
		t.Fatalf("an unresolvable implement_from_bot reference must fail the bootstrap")
	}
	if !strings.Contains(err.Error(), "implement_from_bot") || !strings.Contains(err.Error(), `"does-not-exist"`) {
		t.Fatalf("expected the error to name the key and the reference, got %v", err)
	}
	if !strings.Contains(err.Error(), "could not be resolved") {
		t.Fatalf("expected a clear resolution error, got %v", err)
	}
	if _, lookupErr := findUserByUsername(DB, "orphan-derived-bot"); lookupErr == nil {
		t.Fatalf("a failed resolution must not create the bot")
	}
}

// TestImplementFromBotCycleIsAnError pins that an inheritance cycle fails
// instead of hanging.
func TestImplementFromBotCycleIsAnError(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	path := filepath.Join(t.TempDir(), "cycle.json")
	content, err := json.Marshal([]map[string]interface{}{
		{
			"primary_owner":         "admin",
			"implement_from_bot":    "cycle-b-bot",
			"bot":                   map[string]interface{}{"username": "cycle-a-bot", "name": "Cycle A Bot", "password": "CyclePass1!"},
			"default_shared_config": map[string]interface{}{"model": "x/y"},
		},
		{
			"primary_owner":         "admin",
			"implement_from_bot":    "cycle-c-bot",
			"bot":                   map[string]interface{}{"username": "cycle-b-bot", "name": "Cycle B Bot", "password": "CyclePass1!"},
			"default_shared_config": map[string]interface{}{"model": "x/y"},
		},
		{
			"primary_owner":         "admin",
			"implement_from_bot":    "cycle-a-bot",
			"bot":                   map[string]interface{}{"username": "cycle-c-bot", "name": "Cycle C Bot", "password": "CyclePass1!"},
			"default_shared_config": map[string]interface{}{"model": "x/y"},
		},
	})
	if err != nil {
		t.Fatalf("failed to marshal cycle config: %v", err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("failed to write cycle config: %v", err)
	}

	err = applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, nil)
	if err == nil {
		t.Fatalf("an implement_from_bot cycle must be an error")
	}
	if !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected a cycle error, got %v", err)
	}
}

// TestImplementFromBotInheritsAnotherDeclaredBot covers the in-pass chain: a bot
// may inherit from a bot declared by the same bootstrap pass, and the resolved
// config is the fully merged document, not just the last delta.
func TestImplementFromBotInheritsAnotherDeclaredBot(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	path := filepath.Join(t.TempDir(), "chain.json")
	content, err := json.Marshal([]map[string]interface{}{
		{
			"primary_owner": "admin",
			"bot":           map[string]interface{}{"username": "chain-base-bot", "name": "Chain Base Bot", "password": "ChainPass1!"},
			"default_shared_config": map[string]interface{}{
				"model": "base/model",
				"interaction": map[string]interface{}{
					"mode":   "autonomous",
					"budget": map[string]interface{}{"max_turns": 7},
				},
			},
		},
		{
			"primary_owner":      "admin",
			"implement_from_bot": "chain-base-bot",
			"bot":                map[string]interface{}{"username": "chain-mid-bot", "name": "Chain Mid Bot", "password": "ChainPass1!"},
			"default_shared_config": map[string]interface{}{
				"interaction": map[string]interface{}{"budget": map[string]interface{}{"max_tokens": 512}},
			},
		},
		{
			"primary_owner":      "admin",
			"implement_from_bot": "chain-mid-bot",
			"bot":                map[string]interface{}{"username": "chain-leaf-bot", "name": "Chain Leaf Bot", "password": "ChainPass1!"},
			"default_shared_config": map[string]interface{}{
				"model": "leaf/model",
			},
		},
	})
	if err != nil {
		t.Fatalf("failed to marshal chain config: %v", err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("failed to write chain config: %v", err)
	}

	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, nil); err != nil {
		t.Fatalf("chained inheritance failed: %v", err)
	}

	shared := botSharedConfigByName(t, DB, "Chain Leaf Bot")
	if shared["model"] != "leaf/model" {
		t.Fatalf("expected the leaf override, got %#v", shared["model"])
	}
	interaction, ok := shared["interaction"].(map[string]interface{})
	if !ok || interaction["mode"] != "autonomous" {
		t.Fatalf("expected the fully merged chain, got %#v", shared["interaction"])
	}
	budget, ok := interaction["budget"].(map[string]interface{})
	if !ok || budget["max_turns"] != float64(7) || budget["max_tokens"] != float64(512) {
		t.Fatalf("expected both chain deltas in the merged document, got %#v", interaction["budget"])
	}
}

// TestImplementFromBotRespectsOverwriteIfExists pins that a resolved bot keeps
// the write behaviour of a hand-written one.
func TestImplementFromBotRespectsOverwriteIfExists(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	writeDerived := func(model string, overwrite bool) string {
		return writeBotConfigFile(t, map[string]interface{}{
			"primary_owner":       "admin",
			"implement_from_bot":  "coder",
			"overwrite_if_exists": overwrite,
			"bot": map[string]interface{}{
				"username": "overwrite-derived-bot",
				"name":     "Overwrite Derived Bot",
				"password": "OverwritePass1!",
			},
			"default_shared_config": map[string]interface{}{"model": model},
		})
	}

	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{writeDerived("first/model", false)}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("first apply failed: %v", err)
	}
	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{writeDerived("second/model", false)}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("second apply failed: %v", err)
	}
	if got := botSharedConfigByName(t, DB, "Overwrite Derived Bot")["model"]; got != "first/model" {
		t.Fatalf("overwrite_if_exists=false must keep the first resolved config, got %#v", got)
	}

	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{writeDerived("third/model", true)}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("overwriting apply failed: %v", err)
	}
	shared := botSharedConfigByName(t, DB, "Overwrite Derived Bot")
	if shared["model"] != "third/model" {
		t.Fatalf("overwrite_if_exists=true must replace the resolved config, got %#v", shared["model"])
	}
	if shared["coder_mode"] != true {
		t.Fatalf("the overwritten config must still be the merged document, got %#v", shared)
	}
}

// TestPlainBotWithoutImplementFromBotUnchanged is the regression guard: a bot
// without implement_from_bot is applied exactly as before, with no inheritance
// resolution touching its document.
func TestPlainBotWithoutImplementFromBotUnchanged(t *testing.T) {
	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}

	declared := map[string]interface{}{
		"model":         "plain/model",
		"system_prompt": "plain prompt",
		"tools":         []string{"read"},
		"temperature":   0.3,
		"interaction":   map[string]interface{}{"mode": "autonomous"},
	}
	path := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner": "admin",
		"bot": map[string]interface{}{
			"username": "plain-bot",
			"name":     "Plain Bot",
			"password": "PlainBotPass1!",
		},
		"default_shared_config": declared,
	})

	// The integration bots are present but must stay untouched.
	if err := applyBotBootstrapConfigFilesWithInheritance(DB, []string{path}, false, coderStyleInheritableBot()); err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	shared := botSharedConfigByName(t, DB, "Plain Bot")
	if len(shared) != len(declared) {
		t.Fatalf("a plain bot must persist exactly its declared config, got %#v", shared)
	}
	for key, want := range declared {
		got, exists := shared[key]
		if !exists {
			t.Fatalf("plain bot lost declared key %q: %#v", key, shared)
		}
		switch typed := want.(type) {
		case []string:
			values, ok := got.([]interface{})
			if !ok || len(values) != len(typed) {
				t.Fatalf("plain bot key %q changed: %#v", key, got)
			}
		case float64:
			if value, ok := got.(float64); !ok || value != typed {
				t.Fatalf("plain bot key %q changed: %#v", key, got)
			}
		}
	}

	integration := coderStyleInheritableBot()[0].Config.DefaultSharedConfig
	if tools, ok := integration["tools"].([]string); !ok || len(tools) != 4 {
		t.Fatalf("resolving a plain bot must not mutate the integration config, got %#v", integration["tools"])
	}
}

// TestDecodeImplementFromBotRefRejectsNonString pins the shape rule: the
// reference is a bot username, name or slug, never an object or a number.
func TestDecodeImplementFromBotRefRejectsNonString(t *testing.T) {
	if reference, err := decodeImplementFromBotRef([]byte(`{"primary_owner":"admin"}`)); err != nil || reference != "" {
		t.Fatalf("expected no reference, got %q / %v", reference, err)
	}
	if reference, err := decodeImplementFromBotRef([]byte(`{"implement_from_bot":"  coder  "}`)); err != nil || reference != "coder" {
		t.Fatalf("expected the trimmed reference, got %q / %v", reference, err)
	}
	if _, err := decodeImplementFromBotRef([]byte(`{"implement_from_bot":42}`)); err == nil {
		t.Fatalf("a non-string implement_from_bot must be rejected")
	}
	if _, err := decodeImplementFromBotRef([]byte(`{"implement_from_bot":"  "}`)); err == nil {
		t.Fatalf("an empty implement_from_bot must be rejected")
	}
}

// TestBotBootstrapResolverProvenance pins the source descriptions the resolver
// reports (and logs once per bot): integration first, database second, and a bot
// declared by the same pass third.
func TestBotBootstrapResolverProvenance(t *testing.T) {
	integrationResolver := newBotBootstrapResolver(nil, coderStyleInheritableBot(), nil)
	match, err := integrationResolver.resolveReference("coder", nil)
	if err != nil || match == nil {
		t.Fatalf("expected the integration bot to resolve: %v", err)
	}
	if match.provenance != "integration:msgmate_coder.bot_bootstrap_configs[0]" {
		t.Fatalf("unexpected integration provenance: %q", match.provenance)
	}

	config := setupBotConfigTestDB(t)
	DB := database.SetupTestDatabase(t, *config)
	if err, _ := util.CreateUser(DB, "admin", "AdminPass1!", true); err != nil {
		t.Fatalf("failed to create admin user: %v", err)
	}
	seedPath := writeBotConfigFile(t, map[string]interface{}{
		"primary_owner":         "admin",
		"bot":                   map[string]interface{}{"username": "provenance-seed-bot", "name": "Provenance Seed Bot", "password": "ProvenancePass1!"},
		"default_shared_config": map[string]interface{}{"model": "seed/model"},
	})
	if err := applyBotBootstrapConfigFiles(DB, []string{seedPath}, false); err != nil {
		t.Fatalf("seeding the referenced bot failed: %v", err)
	}

	databaseResolver := newBotBootstrapResolver(DB, nil, nil)
	match, err = databaseResolver.resolveReference("provenance-seed-bot", nil)
	if err != nil || match == nil {
		t.Fatalf("expected the database bot to resolve: %v", err)
	}
	if !strings.HasPrefix(match.provenance, "db:bot_runtime_config:") ||
		!strings.Contains(match.provenance, "username=provenance-seed-bot") {
		t.Fatalf("unexpected database provenance: %q", match.provenance)
	}

	declarations, err := loadBotBootstrapDeclarationsFromContent([]byte(`[
		{"primary_owner":"admin","bot":{"username":"provenance-base-bot","name":"Provenance Base Bot","password":"x"},
		 "default_shared_config":{"model":"base/model"}},
		{"primary_owner":"admin","implement_from_bot":"provenance-base-bot","bot":{"username":"provenance-derived-bot","name":"Provenance Derived Bot","password":"x"},
		 "default_shared_config":{}}
	]`), "provenance.json")
	if err != nil {
		t.Fatalf("failed to decode the provenance declarations: %v", err)
	}
	batchResolver := newBotBootstrapResolver(nil, nil, declarations)
	match, err = batchResolver.resolveReference("provenance-base-bot", nil)
	if err != nil || match == nil {
		t.Fatalf("expected the declared bot to resolve: %v", err)
	}
	if match.provenance != "bootstrap:provenance.json[0]" {
		t.Fatalf("unexpected declaration provenance: %q", match.provenance)
	}
}

// TestBotBootstrapResolverAmbiguousReference pins that a reference matching more
// than one integration bot is a clear error, and that a multi-bot integration
// does not claim the integration-level slug.
func TestBotBootstrapResolverAmbiguousReference(t *testing.T) {
	duplicated := []InheritableBotConfig{
		{
			IntegrationName: "first_integration",
			Index:           0,
			Config: botBootstrapConfig{
				Bot:                 extiface.BotIdentityConfig{Username: "shared-bot", Name: "Shared Bot"},
				DefaultSharedConfig: map[string]interface{}{"model": "first/model"},
			},
		},
		{
			IntegrationName: "second_integration",
			Index:           0,
			Config: botBootstrapConfig{
				Bot:                 extiface.BotIdentityConfig{Username: "shared-bot", Name: "Shared Bot"},
				DefaultSharedConfig: map[string]interface{}{"model": "second/model"},
			},
		},
	}
	resolver := newBotBootstrapResolver(nil, duplicated, nil)
	if _, err := resolver.resolveReference("shared-bot", nil); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected an ambiguity error, got %v", err)
	}

	twoBots := []InheritableBotConfig{
		{
			IntegrationName: "kubernetes",
			Index:           0,
			Config: botBootstrapConfig{
				Bot:                 extiface.BotIdentityConfig{Username: "kubectl-bot", Name: "kubernetes_kubectl_bot"},
				DefaultSharedConfig: map[string]interface{}{"model": "kube/model"},
			},
		},
		{
			IntegrationName: "kubernetes",
			Index:           1,
			Config: botBootstrapConfig{
				Bot:                 extiface.BotIdentityConfig{Username: "helm-bot", Name: "kubernetes_helm_bot"},
				DefaultSharedConfig: map[string]interface{}{"model": "kube/model"},
			},
		},
	}
	multiResolver := newBotBootstrapResolver(nil, twoBots, nil)
	if _, err := multiResolver.resolveReference("kubernetes", nil); err == nil {
		t.Fatalf("a multi-bot integration must not claim its own slug")
	}
	match, err := multiResolver.resolveReference("kubernetes/helm-bot", nil)
	if err != nil || match == nil {
		t.Fatalf("a qualified slug must resolve even for a multi-bot integration: %v", err)
	}
	if match.provenance != "integration:kubernetes.bot_bootstrap_configs[1]" {
		t.Fatalf("unexpected qualified provenance: %q", match.provenance)
	}
}

// botSharedConfigByName loads and decodes the persisted default_shared_config of
// a bot runtime config.
func botSharedConfigByName(t *testing.T, DB *gorm.DB, name string) map[string]interface{} {
	t.Helper()
	var runtime database.BotRuntimeConfig
	if err := DB.Where("name = ?", name).First(&runtime).Error; err != nil {
		t.Fatalf("failed to load bot runtime config %q: %v", name, err)
	}
	shared := map[string]interface{}{}
	if err := json.Unmarshal(runtime.DefaultSharedConfig, &shared); err != nil {
		t.Fatalf("failed to decode default_shared_config of %q: %v", name, err)
	}
	return shared
}
