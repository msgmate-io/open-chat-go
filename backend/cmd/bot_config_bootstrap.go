package cmd

import (
	"backend/database"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strings"

	extiface "github.com/msgmate-io/go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

type botIdentityConfig = extiface.BotIdentityConfig
type botBootstrapConfig = extiface.BotBootstrapConfig

// PolicySharedConfigKey is the default_shared_config key carrying the effective
// push policy of a bot (ci#1138).
const PolicySharedConfigKey = "policy"

// BotPushPolicy is the ci#1138 push policy of a bot. The merge/update-refs bots
// (`git_repo_merge_update_bot`, role `merge_update`, and
// `git_repo_migration_reconcile_bot`, role `migration_reconcile`) carry it so
// every dispatch inherits the same protected-branch list instead of relying on
// the prompt alone. GitHub rulesets on `main` remain the authoritative
// guarantee; this in-repo policy is defence in depth.
type BotPushPolicy struct {
	// ProtectedBranches are branch short names a push may never target.
	ProtectedBranches []string `json:"protected_branches,omitempty"`
	// PushDenylist are ref destinations (refs/heads/...) a push may never
	// target.
	PushDenylist []string `json:"push_denylist,omitempty"`
}

// botIdentityConfigFile is the on-disk shape of the `bot` block of a bot
// config: the shared integration-interface identity config plus the documented
// `bot.is_automated` key (ci#1246). A separate wrapper is required because
// botIdentityConfig aliases the integration-interface type, which cannot grow a
// backend-specific field.
//
// IsAutomated is a pointer so "key absent" and "explicitly false" stay apart:
// the documented examples set `is_automated: true` and a bot account is always
// automated, so an explicit false is rejected with an actionable error instead
// of being silently ignored.
type botIdentityConfigFile struct {
	botIdentityConfig
	IsAutomated *bool `json:"is_automated,omitempty"`
}

// botBootstrapConfigFile is the on-disk shape of a bot config: the shared
// integration-interface bootstrap config plus the optional ci#1138 `policy`
// block and the documented ci#1246 `bot.is_automated` key. A separate wrapper
// is required because botBootstrapConfig aliases the integration-interface
// type, which cannot grow a ci-specific field. The explicit `Bot` field shadows
// the promoted `bot` of the embedded config so the nested block is decoded
// strictly into botIdentityConfigFile.
type botBootstrapConfigFile struct {
	botBootstrapConfig
	Bot    botIdentityConfigFile `json:"bot"`
	Policy *BotPushPolicy        `json:"policy,omitempty"`
}

// validateBotIsAutomated enforces the documented meaning of `bot.is_automated`
// (ci#1246) on the value decoded from a bot config. Bots are automated accounts
// by construction, so `true` (and an omitted key) is accepted while an explicit
// `false` fails the boot with the offending config named.
func validateBotIsAutomated(isAutomated *bool, source string) error {
	if isAutomated == nil || *isAutomated {
		return nil
	}
	return fmt.Errorf("bot config %q: bot.is_automated must be true: a bot account is always automated", source)
}

// DefaultProtectedBranches is the protected list every bot inherits when it
// declares no policy of its own. Mirrors gittooling.ProtectedBranches().
func DefaultProtectedBranches() []string { return []string{"main", "master", "dev"} }

// DefaultPushDenylist is the ref-destination denylist every bot inherits.
func DefaultPushDenylist() []string {
	return []string{"refs/heads/main", "refs/heads/master", "refs/heads/dev"}
}

func normalizeBranchList(branches []string) []string {
	out := make([]string, 0, len(branches))
	seen := map[string]struct{}{}
	for _, branch := range branches {
		normalized := strings.TrimSpace(branch)
		normalized = strings.TrimPrefix(normalized, "refs/heads/")
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func normalizeRefDenylist(refs []string) []string {
	out := make([]string, 0, len(refs))
	seen := map[string]struct{}{}
	for _, ref := range refs {
		normalized := strings.TrimSpace(ref)
		normalized = strings.TrimPrefix(normalized, "refs/heads/")
		normalized = "refs/heads/" + normalized
		if normalized == "refs/heads/" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

// normalizeBotPushPolicy trims, de-duplicates and canonicalises a declared
// policy. A declared-but-empty list is an error: it would silently drop the
// protections instead of inheriting them.
func normalizeBotPushPolicy(policy BotPushPolicy) (BotPushPolicy, error) {
	normalized := BotPushPolicy{}
	if policy.ProtectedBranches != nil {
		normalized.ProtectedBranches = normalizeBranchList(policy.ProtectedBranches)
		if len(normalized.ProtectedBranches) == 0 {
			return normalized, fmt.Errorf("policy.protected_branches must name at least one branch: an empty list would drop the protected branches instead of inheriting them")
		}
	}
	if policy.PushDenylist != nil {
		normalized.PushDenylist = normalizeRefDenylist(policy.PushDenylist)
		if len(normalized.PushDenylist) == 0 {
			return normalized, fmt.Errorf("policy.push_denylist must name at least one ref: an empty list would drop the denylist instead of inheriting it")
		}
	}
	return normalized, nil
}

// declaredPushPolicy reads the policy a config declares, either as the
// top-level `policy` block or as default_shared_config.policy.
func declaredPushPolicy(cfg botBootstrapConfig) (BotPushPolicy, error) {
	raw, ok := cfg.DefaultSharedConfig[PolicySharedConfigKey]
	if !ok || raw == nil {
		return BotPushPolicy{}, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return BotPushPolicy{}, fmt.Errorf("invalid %s block: %w", PolicySharedConfigKey, err)
	}
	var policy BotPushPolicy
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil {
		return BotPushPolicy{}, fmt.Errorf("invalid %s block: %w", PolicySharedConfigKey, err)
	}
	return normalizeBotPushPolicy(policy)
}

// EffectivePushPolicy merges a declared policy over the defaults: a config can
// only add to the protected set, never remove from it.
func EffectivePushPolicy(declared BotPushPolicy) BotPushPolicy {
	effective := BotPushPolicy{
		ProtectedBranches: normalizeBranchList(DefaultProtectedBranches()),
		PushDenylist:      normalizeRefDenylist(DefaultPushDenylist()),
	}
	if len(declared.ProtectedBranches) > 0 {
		merged := append([]string{}, effective.ProtectedBranches...)
		merged = append(merged, declared.ProtectedBranches...)
		effective.ProtectedBranches = normalizeBranchList(merged)
	}
	if len(declared.PushDenylist) > 0 {
		merged := append([]string{}, effective.PushDenylist...)
		merged = append(merged, declared.PushDenylist...)
		effective.PushDenylist = normalizeRefDenylist(merged)
	}
	return effective
}

// validateIntegrationPushPolicy enforces that an integration-supplied config may
// only narrow what a bot may push (ci#1138).
//
// A declared policy is additive: "narrow" means the config may protect *more*
// than the defaults, never less. A config that declares nothing, or that lists
// only its own extra branches, therefore keeps every default and is accepted -
// that is the normal case. Rejection is reserved for an explicit attempt to
// replace the defaults with nothing (an empty protected_branches/push_denylist
// list), and for a policy block that would - through a future change to the
// merge rules - drop a default from the effective set.
func validateIntegrationPushPolicy(cfg botBootstrapConfig, source string) error {
	declared, err := declaredPushPolicy(cfg)
	if err != nil {
		return fmt.Errorf("bot config %q: %w; an integration config may only narrow what the bot may push", source, err)
	}
	// The declared lists are merged over the defaults, so the effective policy
	// must still contain every default protection. Checking the merged result
	// (instead of the raw declaration) keeps the integration guarantee
	// independent of how exactly the merge is implemented.
	effective := EffectivePushPolicy(declared)
	return assertPushPolicyKeepsDefaults(effective.ProtectedBranches, effective.PushDenylist, source)
}

// assertPushPolicyKeepsDefaults rejects a candidate policy set that no longer
// contains every default protection. It is the defence-in-depth guard behind
// validateIntegrationPushPolicy: declaring extra branches or extra denied refs
// is fine, dropping a default is a hard error. source names the config in the
// error so the rejected file is obvious in the bootstrap log.
func assertPushPolicyKeepsDefaults(protectedBranches, pushDenylist []string, source string) error {
	presentBranches := map[string]struct{}{}
	for _, branch := range normalizeBranchList(protectedBranches) {
		presentBranches[branch] = struct{}{}
	}
	for _, branch := range normalizeBranchList(DefaultProtectedBranches()) {
		if _, ok := presentBranches[branch]; !ok {
			return fmt.Errorf("bot config %q: policy.protected_branches dropped the default protection %q; an integration config may only narrow what the bot may push", source, branch)
		}
	}
	presentRefs := map[string]struct{}{}
	for _, ref := range normalizeRefDenylist(pushDenylist) {
		presentRefs[ref] = struct{}{}
	}
	for _, ref := range normalizeRefDenylist(DefaultPushDenylist()) {
		if _, ok := presentRefs[ref]; !ok {
			return fmt.Errorf("bot config %q: policy.push_denylist dropped the default denial of %q; an integration config may only narrow what the bot may push", source, ref)
		}
	}
	return nil
}

// withEffectivePushPolicy writes the effective policy (defaults merged with the
// declared one) into default_shared_config so every dispatch of the bot
// inherits the full protected set. A config that declares nothing keeps its
// shared config untouched: the process-wide defaults already apply there.
func withEffectivePushPolicy(cfg botBootstrapConfig, source string) (botBootstrapConfig, error) {
	raw, ok := cfg.DefaultSharedConfig[PolicySharedConfigKey]
	if !ok || raw == nil {
		return cfg, nil
	}
	declared, err := declaredPushPolicy(cfg)
	if err != nil {
		return cfg, fmt.Errorf("bot config %q: %w", source, err)
	}
	effective := EffectivePushPolicy(declared)
	cfg.DefaultSharedConfig[PolicySharedConfigKey] = map[string]interface{}{
		"protected_branches": effective.ProtectedBranches,
		"push_denylist":      effective.PushDenylist,
	}
	return cfg, nil
}

func normalizeOwnerUsernames(cfg botBootstrapConfig) []string {
	ordered := []string{}
	seen := map[string]struct{}{}
	appendOwner := func(username string) {
		trimmed := strings.TrimSpace(username)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		ordered = append(ordered, trimmed)
	}

	appendOwner(cfg.PrimaryOwner)
	for _, username := range cfg.AdditionalOwners {
		appendOwner(username)
	}

	return ordered
}

func validateBotBootstrapConfig(cfg botBootstrapConfig, source string) (botBootstrapConfig, error) {
	ownerUsernames := normalizeOwnerUsernames(cfg)
	if strings.TrimSpace(cfg.PrimaryOwner) == "" {
		return cfg, fmt.Errorf("bot config %q: primary_owner is required", source)
	}
	if len(ownerUsernames) == 0 {
		return cfg, fmt.Errorf("bot config %q: primary_owner/additional_owners must include at least one owner", source)
	}
	if strings.TrimSpace(cfg.Bot.Username) == "" {
		return cfg, fmt.Errorf("bot config %q: bot.username is required", source)
	}
	if strings.TrimSpace(cfg.Bot.Name) == "" {
		return cfg, fmt.Errorf("bot config %q: bot.name is required", source)
	}
	if email := strings.TrimSpace(strings.ToLower(cfg.Bot.Email)); email != "" {
		if _, err := mail.ParseAddress(email); err != nil {
			return cfg, fmt.Errorf("bot config %q: bot.email must be a valid email", source)
		}
		cfg.Bot.Email = email
	}
	if cfg.DefaultSharedConfig == nil {
		return cfg, fmt.Errorf("bot config %q: default_shared_config is required", source)
	}

	normalizedBackends := make([]string, 0, len(cfg.AllowedModelBackends))
	seenBackends := map[string]struct{}{}
	for _, backend := range cfg.AllowedModelBackends {
		normalized := strings.ToLower(strings.TrimSpace(backend))
		if normalized == "" {
			continue
		}
		if _, exists := seenBackends[normalized]; exists {
			continue
		}
		seenBackends[normalized] = struct{}{}
		normalizedBackends = append(normalizedBackends, normalized)
	}
	cfg.AllowedModelBackends = normalizedBackends
	if cfg.InheritDefaultBotModels && len(cfg.AllowedModelBackends) > 0 {
		return cfg, fmt.Errorf("bot config %q: inherit_default_bot_models and allowed_model_backends are mutually exclusive", source)
	}

	if _, err := declaredPushPolicy(cfg); err != nil {
		return cfg, fmt.Errorf("bot config %q: %w", source, err)
	}

	return cfg, nil
}

func modelBackendFromConfiguration(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	cfg := map[string]interface{}{}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ""
	}
	backend, _ := cfg["backend"].(string)
	return strings.ToLower(strings.TrimSpace(backend))
}

func syncBotDefaultModelAccessByBackend(tx *gorm.DB, botUsername string, allowedBackends []string) error {
	botUsername = strings.TrimSpace(botUsername)
	if botUsername == "" || len(allowedBackends) == 0 {
		return nil
	}
	allowed := map[string]struct{}{}
	for _, backend := range allowedBackends {
		normalized := strings.ToLower(strings.TrimSpace(backend))
		if normalized != "" {
			allowed[normalized] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil
	}

	rows := []database.ModelConfig{}
	if err := tx.Where("owner_user_id IS NULL AND is_default = ?", true).Find(&rows).Error; err != nil {
		return err
	}

	for _, row := range rows {
		backend := modelBackendFromConfiguration(row.Configuration)
		_, isAllowed := allowed[backend]
		isAssigned := row.AssignedToBot(botUsername)
		if isAllowed && !isAssigned {
			if _, err := database.AssignBotToModelConfig(tx, row.UUID, botUsername); err != nil {
				return err
			}
			continue
		}
		if !isAllowed && isAssigned {
			if _, err := database.UnassignBotFromModelConfig(tx, row.UUID, botUsername); err != nil {
				return err
			}
		}
	}

	return nil
}

// resolveBotAssignmentName resolves the model-assignment key for a bootstrap
// bot config. Model assignments are keyed by the bot user's `name` (matching
// CreateOrUpdateBotProfile), which is not necessarily cfg.Bot.Name (the bot
// display/runtime name). Prefer the resolved user; fall back to cfg.Bot.Name
// for installs where the user cannot be looked up yet.
func resolveBotAssignmentName(DB *gorm.DB, cfg botBootstrapConfig) (target string, legacy string) {
	legacy = strings.TrimSpace(cfg.Bot.Name)
	if botUser, err := findUserByUsername(DB, cfg.Bot.Username); err == nil {
		if name := strings.TrimSpace(botUser.Name); name != "" {
			return name, legacy
		}
	}
	if legacy != "" {
		return legacy, ""
	}
	return strings.TrimSpace(cfg.Bot.Username), legacy
}

// cleanupStaleBotAssignmentKey removes a previously used assignment key from
// all default model configs so old installs converge on the resolved key.
func cleanupStaleBotAssignmentKey(db *gorm.DB, staleKey string, currentKey string) error {
	staleKey = strings.TrimSpace(staleKey)
	currentKey = strings.TrimSpace(currentKey)
	if staleKey == "" || staleKey == currentKey {
		return nil
	}
	rows := []database.ModelConfig{}
	if err := db.Where("owner_user_id IS NULL AND is_default = ?", true).Find(&rows).Error; err != nil {
		return err
	}
	for idx := range rows {
		if !rows[idx].AssignedToBot(staleKey) {
			continue
		}
		if _, err := database.UnassignBotFromModelConfig(db, rows[idx].UUID, staleKey); err != nil {
			return err
		}
	}
	return nil
}

func syncBotsInheritingDefaultModelAccess(DB *gorm.DB, defaultBotUsername string, configs []botBootstrapConfig) error {
	for _, cfg := range configs {
		if !cfg.InheritDefaultBotModels {
			continue
		}
		targetBotUsername, legacyKey := resolveBotAssignmentName(DB, cfg)
		if err := cleanupStaleBotAssignmentKey(DB, legacyKey, targetBotUsername); err != nil {
			return fmt.Errorf("failed cleaning stale model assignments for bot %q: %w", targetBotUsername, err)
		}
		if _, err := database.SyncBotModelsFromBot(DB, defaultBotUsername, targetBotUsername); err != nil {
			return fmt.Errorf("failed syncing inherited model access for bot %q: %w", targetBotUsername, err)
		}
	}
	return nil
}

// decodeBotBootstrapConfigFile strict-decodes a bot config document into the
// on-disk shape: unknown fields are rejected, trailing JSON is rejected and the
// ci-specific keys (`bot.is_automated`, `policy`) are decoded alongside the
// embedded integration-interface bootstrap config.
func decodeBotBootstrapConfigFile(raw []byte, source string) (botBootstrapConfigFile, error) {
	var file botBootstrapConfigFile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return file, fmt.Errorf("invalid bot config JSON in %q: %w", source, err)
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return file, fmt.Errorf("invalid bot config JSON in %q: unexpected trailing JSON", source)
		}
		return file, fmt.Errorf("invalid bot config JSON in %q: %w", source, err)
	}
	return file, nil
}

func decodeBotBootstrapConfig(raw []byte, source string) (botBootstrapConfig, error) {
	file, err := decodeBotBootstrapConfigFile(raw, source)
	if err != nil {
		return file.botBootstrapConfig, err
	}
	cfg := file.botBootstrapConfig
	// botBootstrapConfigFile shadows the promoted `bot` field with
	// botIdentityConfigFile so the documented `bot.is_automated` key (ci#1246)
	// decodes under the strict decoder; fold the decoded block back onto the
	// integration-interface config before it is used.
	cfg.Bot = file.Bot.botIdentityConfig
	if err := validateBotIsAutomated(file.Bot.IsAutomated, source); err != nil {
		return cfg, err
	}

	// Read the ci#1138 top-level `policy` block from the raw bytes instead of
	// trusting file.Policy: botBootstrapConfigFile embeds botBootstrapConfig,
	// which aliases the integration-interface type. When that type (or the
	// alias) carries its own UnmarshalJSON, the promoted method decodes the
	// whole document and silently drops the ci-specific `policy` key, leaving
	// file.Policy nil and bypassing the "declare it once" guard below.
	declaredPolicy, err := decodeTopLevelPushPolicy(raw)
	if err != nil {
		return cfg, fmt.Errorf("invalid bot config JSON in %q: %w", source, err)
	}
	policy := file.Policy
	if declaredPolicy != nil {
		policy = declaredPolicy
	}
	if policy != nil {
		if _, exists := cfg.DefaultSharedConfig[PolicySharedConfigKey]; exists {
			return cfg, fmt.Errorf("bot config %q: declare the push policy either as the top-level %q block or as default_shared_config.%s, not both", source, PolicySharedConfigKey, PolicySharedConfigKey)
		}
		if cfg.DefaultSharedConfig == nil {
			cfg.DefaultSharedConfig = map[string]interface{}{}
		}
		cfg.DefaultSharedConfig[PolicySharedConfigKey] = map[string]interface{}{
			"protected_branches": policy.ProtectedBranches,
			"push_denylist":      policy.PushDenylist,
		}
	}
	return validateBotBootstrapConfig(cfg, source)
}

// decodeTopLevelPushPolicy extracts the ci#1138 top-level `policy` block from a
// raw bot config. It returns nil when the document declares no such block. The
// block itself is decoded strictly so a typo inside `policy` still fails.
func decodeTopLevelPushPolicy(raw []byte) (*BotPushPolicy, error) {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	rawPolicy, exists := fields[PolicySharedConfigKey]
	if !exists || len(bytes.TrimSpace(rawPolicy)) == 0 || bytes.Equal(bytes.TrimSpace(rawPolicy), []byte("null")) {
		return nil, nil
	}
	var policy BotPushPolicy
	decoder := json.NewDecoder(bytes.NewReader(rawPolicy))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil {
		return nil, fmt.Errorf("invalid %s block: %w", PolicySharedConfigKey, err)
	}
	return &policy, nil
}

func loadBotBootstrapConfigsFromSpec(spec string) ([]botBootstrapConfig, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return []botBootstrapConfig{}, nil
	}

	content := []byte(trimmed)
	source := "inline"
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		raw, err := os.ReadFile(trimmed)
		if err != nil {
			return nil, fmt.Errorf("failed reading bot config file %q: %w", trimmed, err)
		}
		content = raw
		source = trimmed
	}

	content = bytes.TrimSpace(content)
	if len(content) == 0 {
		return []botBootstrapConfig{}, nil
	}

	if content[0] == '[' {
		items := []json.RawMessage{}
		decoder := json.NewDecoder(bytes.NewReader(content))
		if err := decoder.Decode(&items); err != nil {
			return nil, fmt.Errorf("invalid bot config array JSON in %q: %w", source, err)
		}
		var trailing interface{}
		if err := decoder.Decode(&trailing); err != io.EOF {
			if err == nil {
				return nil, fmt.Errorf("invalid bot config array JSON in %q: unexpected trailing JSON", source)
			}
			return nil, fmt.Errorf("invalid bot config array JSON in %q: %w", source, err)
		}

		out := make([]botBootstrapConfig, 0, len(items))
		for idx, raw := range items {
			cfg, err := decodeBotBootstrapConfig(raw, fmt.Sprintf("%s[%d]", source, idx))
			if err != nil {
				return nil, err
			}
			out = append(out, cfg)
		}
		return out, nil
	}

	cfg, err := decodeBotBootstrapConfig(content, source)
	if err != nil {
		return nil, err
	}
	return []botBootstrapConfig{cfg}, nil
}

func findUserByUsername(DB *gorm.DB, username string) (*database.User, error) {
	normalized := strings.TrimSpace(username)
	if normalized == "" {
		return nil, fmt.Errorf("username is required")
	}

	var user database.User
	if err := DB.Where("username = ?", normalized).First(&user).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err := DB.Where("email = ? OR name = ?", normalized, normalized).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("user %q not found", normalized)
			}
			return nil, err
		}
	}
	if strings.TrimSpace(user.Username) == "" {
		if err := DB.Model(&user).Update("username", normalized).Error; err != nil {
			return nil, err
		}
		user.Username = normalized
	}
	return &user, nil
}

func resolveBotUserForConfig(DB *gorm.DB, sourcePath string, cfg botBootstrapConfig, validateStrength bool, suppressGeneratedPasswordLog bool) (*database.User, error) {
	username := strings.TrimSpace(cfg.Bot.Username)
	botEmail := strings.TrimSpace(strings.ToLower(cfg.Bot.Email))
	password := strings.TrimSpace(cfg.Bot.Password)

	if password == "" {
		user, err := findUserByUsername(DB, username)
		if err != nil {
			return nil, fmt.Errorf("bot config %q: bot.password omitted, so bot user must already exist: %w", sourcePath, err)
		}
		if !user.IsAutomated {
			user.IsAutomated = true
			if saveErr := DB.Save(user).Error; saveErr != nil {
				return nil, saveErr
			}
		}
		if botEmail != "" && !strings.EqualFold(strings.TrimSpace(user.Email), botEmail) {
			var existing database.User
			if err := DB.Where("email = ? AND id <> ?", botEmail, user.ID).First(&existing).Error; err == nil {
				return nil, fmt.Errorf("bot config %q: bot.email already in use", sourcePath)
			} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
			if saveErr := DB.Model(user).Update("email", botEmail).Error; saveErr != nil {
				return nil, saveErr
			}
			user.Email = botEmail
		}
		return user, nil
	}

	botCredentials := fmt.Sprintf("%s:%s", username, password)
	botUser, err := ensureBootstrapUser(DB, bootstrapUserSpec{
		Label:                        fmt.Sprintf("add-bot-from-config[%s]", sourcePath),
		Credentials:                  botCredentials,
		IsAdmin:                      false,
		IsAutomated:                  true,
		ValidateStrength:             validateStrength,
		SuppressGeneratedPasswordLog: suppressGeneratedPasswordLog,
	})
	if err != nil {
		return nil, err
	}
	if botEmail != "" && !strings.EqualFold(strings.TrimSpace(botUser.Email), botEmail) {
		var existing database.User
		if err := DB.Where("email = ? AND id <> ?", botEmail, botUser.ID).First(&existing).Error; err == nil {
			return nil, fmt.Errorf("bot config %q: bot.email already in use", sourcePath)
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if saveErr := DB.Model(botUser).Update("email", botEmail).Error; saveErr != nil {
			return nil, saveErr
		}
		botUser.Email = botEmail
	}
	return botUser, nil
}

func ensureOwnerConnectedToBot(DB *gorm.DB, owner database.User, bot database.User) error {
	contact := database.Contact{
		OwningUserId:  owner.ID,
		ContactUserId: bot.ID,
		ContactToken:  bot.ContactToken,
	}
	if err := DB.Where("owning_user_id = ? AND contact_user_id = ?", owner.ID, bot.ID).FirstOrCreate(&contact).Error; err != nil {
		return err
	}
	return nil
}

func applyBotBootstrapConfig(DB *gorm.DB, sourcePath string, cfg botBootstrapConfig, validateStrength bool, suppressGeneratedPasswordLog bool) error {
	ownerUsernames := normalizeOwnerUsernames(cfg)
	ownersByUsername := map[string]*database.User{}
	for _, ownerUsername := range ownerUsernames {
		owner, err := findUserByUsername(DB, ownerUsername)
		if err != nil {
			return fmt.Errorf("bot config %q: owner user must already exist: %w", sourcePath, err)
		}
		ownersByUsername[ownerUsername] = owner
	}

	primaryOwnerUsername := strings.TrimSpace(cfg.PrimaryOwner)
	owner := ownersByUsername[primaryOwnerUsername]

	botUser, err := resolveBotUserForConfig(DB, sourcePath, cfg, validateStrength, suppressGeneratedPasswordLog)
	if err != nil {
		return err
	}

	configData, err := json.Marshal(cfg.DefaultSharedConfig)
	if err != nil {
		return fmt.Errorf("bot config %q: failed to marshal default_shared_config: %w", sourcePath, err)
	}

	isPublic := false
	if cfg.Bot.IsPublic != nil {
		isPublic = *cfg.Bot.IsPublic
	}
	isActive := true
	if cfg.Bot.IsActive != nil {
		isActive = *cfg.Bot.IsActive
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		var runtime database.BotRuntimeConfig
		err := tx.Where("owner_user_id = ? AND name = ?", owner.ID, cfg.Bot.Name).First(&runtime).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// A bot user can have only one runtime config (unique bot_user_id).
			// If the config renames the bot or changes its primary owner, the
			// owner/name lookup misses the existing row; resolve it by bot user
			// instead of inserting a duplicate and failing startup (observed when
			// applying a config delta to an existing native lead bot).
			err = tx.Where("bot_user_id = ?", botUser.ID).First(&runtime).Error
		}
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			runtime = database.BotRuntimeConfig{
				BotUserId:           botUser.ID,
				OwnerUserId:         owner.ID,
				Name:                cfg.Bot.Name,
				Description:         cfg.Bot.Description,
				DefaultSharedConfig: database.JSONRaw(configData),
				IsPublic:            isPublic,
				IsActive:            isActive,
			}
			if err := tx.Create(&runtime).Error; err != nil {
				return err
			}
		} else if cfg.OverwriteIfExists {
			previousOwnerID := runtime.OwnerUserId
			updates := map[string]interface{}{
				"bot_user_id":           botUser.ID,
				"owner_user_id":         owner.ID,
				"description":           cfg.Bot.Description,
				"default_shared_config": database.JSONRaw(configData),
				"is_public":             isPublic,
				"is_active":             isActive,
			}
			if err := tx.Model(&runtime).Updates(updates).Error; err != nil {
				return err
			}
			// The config's primary_owner is authoritative. When it moves, drop the
			// old primary owner's grant unless it is still explicitly configured
			// as an additional owner; otherwise the stale owner keeps access and
			// callers can never fully transfer a bot through config alone.
			if previousOwnerID != 0 && previousOwnerID != owner.ID {
				stillConfigured := false
				for _, configuredOwner := range ownersByUsername {
					if configuredOwner != nil && configuredOwner.ID == previousOwnerID {
						stillConfigured = true
						break
					}
				}
				if !stillConfigured {
					if err := tx.Where("bot_runtime_config_id = ? AND user_id = ?", runtime.ID, previousOwnerID).Delete(&database.BotRuntimeOwner{}).Error; err != nil {
						return err
					}
				}
			}
		}

		for _, ownerUsername := range ownerUsernames {
			configuredOwner := ownersByUsername[ownerUsername]
			if configuredOwner == nil {
				continue
			}
			if err := database.EnsureBotRuntimeOwner(tx, runtime.ID, configuredOwner.ID); err != nil {
				return err
			}
			if err := ensureOwnerConnectedToBot(tx, *configuredOwner, *botUser); err != nil {
				return err
			}
		}

		if len(cfg.AllowedModelBackends) > 0 {
			assignmentName := strings.TrimSpace(botUser.Name)
			if assignmentName == "" {
				assignmentName = strings.TrimSpace(botUser.Username)
			}
			if err := syncBotDefaultModelAccessByBackend(tx, assignmentName, cfg.AllowedModelBackends); err != nil {
				return err
			}
		}

		return nil
	})
}

func applyBotBootstrapConfigs(DB *gorm.DB, sourcePrefix string, configs []botBootstrapConfig, validateStrength bool, suppressGeneratedPasswordLog bool) error {
	for cfgIdx, cfg := range configs {
		sourcePath := sourcePrefix
		if len(configs) > 1 {
			sourcePath = fmt.Sprintf("%s[%d]", sourcePrefix, cfgIdx)
		}
		validated, err := validateBotBootstrapConfig(cfg, sourcePath)
		if err != nil {
			return err
		}
		validated, err = withEffectivePushPolicy(validated, sourcePath)
		if err != nil {
			return err
		}
		if suppressGeneratedPasswordLog {
			password := strings.TrimSpace(validated.Bot.Password)
			if password != "" && password != "random" {
				return fmt.Errorf("bot config %q: integration declared bot.password must be empty or random", sourcePath)
			}
			validated.OverwriteIfExists = false
		}
		if err := applyBotBootstrapConfig(DB, sourcePath, validated, validateStrength, suppressGeneratedPasswordLog); err != nil {
			return err
		}
	}
	return nil
}

func applyBotBootstrapConfigFiles(DB *gorm.DB, paths []string, validateStrength bool) error {
	for i, spec := range paths {
		trimmed := strings.TrimSpace(spec)
		if trimmed == "" {
			continue
		}
		configs, err := loadBotBootstrapConfigsFromSpec(trimmed)
		if err != nil {
			return fmt.Errorf("add-bot-from-config[%d]: %w", i, err)
		}
		if err := applyBotBootstrapConfigs(DB, trimmed, configs, validateStrength, false); err != nil {
			return fmt.Errorf("add-bot-from-config[%d]: %w", i, err)
		}
	}
	return nil
}

func applyIntegrationBotBootstrapConfigs(DB *gorm.DB, sourcePrefix string, configs []botBootstrapConfig, validateStrength bool) error {
	// ci#1138: an integration-supplied config may only narrow what its bots may
	// push. Reject the whole batch before any bot is written so a single widened
	// config cannot half-apply.
	for cfgIdx, cfg := range configs {
		sourcePath := sourcePrefix
		if len(configs) > 1 {
			sourcePath = fmt.Sprintf("%s[%d]", sourcePrefix, cfgIdx)
		}
		if err := validateIntegrationPushPolicy(cfg, sourcePath); err != nil {
			return err
		}
	}
	return applyBotBootstrapConfigs(DB, sourcePrefix, configs, validateStrength, true)
}
