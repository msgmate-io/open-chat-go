package cmd

import (
	"backend/database"
	"backend/logging"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"gorm.io/gorm"
)

// ImplementFromBotKey is the bot-config key that declares bot inheritance: the
// declared bot is defined from an existing bot (an integration-provided
// bootstrap bot or a bot that already exists in the database) instead of
// repeating that bot's whole shared config.
//
//   - primary_owner: admin
//     implement_from_bot: coder
//     bot:
//     username: hard-integration-bot
//     name: Hard Integration Bot
//     password: HardIntegrationPass1!
//     default_shared_config:
//     model: deepseek/deepseek-v4.1-flash-1017
//
// The inherited shared config is deep-merged (maps merge key by key, the
// declared value replaces an inherited one, `null` removes an inherited key)
// and the declared identity/password always win.
const ImplementFromBotKey = "implement_from_bot"

// InheritableBotConfig is one integration-provided bootstrap bot a declared bot
// may inherit from. The bootstrap order already knows these (they come from
// integrations.BotBootstrapDeclarations); threading them through instead of
// re-reading integration state keeps the resolution testable and independent of
// the integration registry.
type InheritableBotConfig struct {
	IntegrationName string
	Index           int
	Config          extiface.BotBootstrapConfig
}

// botBootstrapDeclaration is one decoded bot config document of a bootstrap
// spec: the strict-decoded on-disk shape, the raw bytes (needed to fold the
// top-level `policy` block) and the optional inheritance reference.
//
// The reference is decoded from the raw bytes rather than from a struct field
// for the same reason decodeTopLevelPushPolicy is: botBootstrapConfigFile
// embeds the integration-interface type, and a promoted UnmarshalJSON (present
// or added later) would decode the whole document itself and silently drop a
// host-level key.
type botBootstrapDeclaration struct {
	Source           string
	Raw              []byte
	File             botBootstrapConfigFile
	ImplementFromBot string
}

// decodeBotBootstrapDeclaration strict-decodes one bot config document and
// extracts its implement_from_bot reference. Unknown keys still fail.
func decodeBotBootstrapDeclaration(raw []byte, source string) (botBootstrapDeclaration, error) {
	declaration := botBootstrapDeclaration{Source: source, Raw: append([]byte(nil), raw...)}
	file, err := decodeBotBootstrapConfigFile(raw, source)
	declaration.File = file
	if err != nil {
		return declaration, err
	}
	reference, err := decodeImplementFromBotRef(raw)
	if err != nil {
		return declaration, fmt.Errorf("invalid bot config JSON in %q: %w", source, err)
	}
	declaration.ImplementFromBot = reference
	return declaration, nil
}

// decodeImplementFromBotRef extracts the implement_from_bot reference from a raw
// bot config. It returns "" when the document declares none. A declared value
// must be a non-empty string naming a bot.
func decodeImplementFromBotRef(raw []byte) (string, error) {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", err
	}
	rawRef, exists := fields[ImplementFromBotKey]
	if !exists {
		return "", nil
	}
	trimmed := bytes.TrimSpace(rawRef)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var reference string
	if err := json.Unmarshal(trimmed, &reference); err != nil {
		return "", fmt.Errorf("%s must be a bot username, name or slug (a string): %w", ImplementFromBotKey, err)
	}
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return "", fmt.Errorf("%s must name a bot username, name or slug", ImplementFromBotKey)
	}
	return reference, nil
}

// loadBotBootstrapDeclarationsFromContent decodes one-or-many bot config
// documents without resolving inheritance or applying required-field
// validation: both need the database and happen when the bots are applied.
func loadBotBootstrapDeclarationsFromContent(content []byte, source string) ([]botBootstrapDeclaration, error) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 {
		return nil, nil
	}

	if trimmed[0] == '[' {
		items := []json.RawMessage{}
		decoder := json.NewDecoder(bytes.NewReader(trimmed))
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

		out := make([]botBootstrapDeclaration, 0, len(items))
		for idx, raw := range items {
			declaration, err := decodeBotBootstrapDeclaration(raw, fmt.Sprintf("%s[%d]", source, idx))
			if err != nil {
				return nil, err
			}
			out = append(out, declaration)
		}
		return out, nil
	}

	declaration, err := decodeBotBootstrapDeclaration(trimmed, source)
	if err != nil {
		return nil, err
	}
	return []botBootstrapDeclaration{declaration}, nil
}

// loadBotBootstrapDeclarationsFromSpec decodes a bootstrap spec: a filesystem
// path, an inline JSON object or an inline JSON array of bot configs.
func loadBotBootstrapDeclarationsFromSpec(spec string) ([]botBootstrapDeclaration, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, nil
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
	return loadBotBootstrapDeclarationsFromContent(content, source)
}

// ValidateBotBootstrapConfigDocument checks the shape of a `bootstrap.bots`
// document (a bot object or an array of them) without touching the database.
//
// It is the config-load gate: a typo (an unknown key) or a malformed
// implement_from_bot reference fails the boot with the offending document named,
// for every command that loads the open-chat config - not only for `server`,
// which is the only command that later applies the bots. Inheritance itself is
// resolved at apply time, so a document that relies on implement_from_bot to
// provide default_shared_config is accepted here.
func ValidateBotBootstrapConfigDocument(raw []byte, source string) error {
	_, err := loadBotBootstrapDeclarationsFromContent(raw, source)
	return err
}

// applyBotBootstrapConfigFilesWithInheritance applies every bot declared by the
// given bootstrap specs, resolving implement_from_bot against the
// integration-provided bootstrap bots first and the existing database bots
// second.
//
// All specs of the call are decoded up front so a bot may inherit from a bot
// declared by another spec of the same pass, and inheritance never depends on
// the order the specs are applied in.
func applyBotBootstrapConfigFilesWithInheritance(DB *gorm.DB, paths []string, validateStrength bool, integrationBots []InheritableBotConfig) error {
	type loadedSpec struct {
		index        int
		spec         string
		declarations []int
	}

	loaded := make([]loadedSpec, 0, len(paths))
	all := make([]botBootstrapDeclaration, 0, len(paths))
	for i, spec := range paths {
		trimmed := strings.TrimSpace(spec)
		if trimmed == "" {
			continue
		}
		declarations, err := loadBotBootstrapDeclarationsFromSpec(trimmed)
		if err != nil {
			return fmt.Errorf("add-bot-from-config[%d]: %w", i, err)
		}
		if len(declarations) == 0 {
			continue
		}
		indices := make([]int, 0, len(declarations))
		for idx := range declarations {
			indices = append(indices, len(all)+idx)
		}
		loaded = append(loaded, loadedSpec{index: i, spec: trimmed, declarations: indices})
		all = append(all, declarations...)
	}
	if len(all) == 0 {
		return nil
	}

	resolver := newBotBootstrapResolver(DB, integrationBots, all)
	for _, item := range loaded {
		configs := make([]botBootstrapConfig, 0, len(item.declarations))
		for _, idx := range item.declarations {
			cfg, err := resolver.resolveAt(idx, nil)
			if err != nil {
				return err
			}
			configs = append(configs, cfg)
		}
		if err := applyBotBootstrapConfigs(DB, item.spec, configs, validateStrength, false); err != nil {
			return fmt.Errorf("add-bot-from-config[%d]: %w", item.index, err)
		}
	}
	return nil
}

// botReferenceMatch is one resolved implement_from_bot reference: the base
// config to inherit from and an operator-facing description of where it came
// from (never a secret).
type botReferenceMatch struct {
	config     botBootstrapConfig
	provenance string
}

// botBootstrapResolver resolves implement_from_bot references for one bootstrap
// pass.
type botBootstrapResolver struct {
	DB              *gorm.DB
	integrationBots []InheritableBotConfig
	declarations    []botBootstrapDeclaration

	integrationAliases map[string][]int
	declarationAliases map[string][]int
	resolved           map[int]botBootstrapConfig
}

func newBotBootstrapResolver(DB *gorm.DB, integrationBots []InheritableBotConfig, declarations []botBootstrapDeclaration) *botBootstrapResolver {
	resolver := &botBootstrapResolver{
		DB:                 DB,
		integrationBots:    integrationBots,
		declarations:       declarations,
		integrationAliases: map[string][]int{},
		declarationAliases: map[string][]int{},
		resolved:           map[int]botBootstrapConfig{},
	}
	for idx := range resolver.integrationBots {
		for _, alias := range integrationBotAliases(resolver.integrationBots, idx) {
			addBotReferenceAlias(resolver.integrationAliases, alias, idx)
		}
	}
	for idx, declaration := range resolver.declarations {
		for _, alias := range botReferenceAliases(declaration.File.Bot.Username, declaration.File.Bot.Name) {
			addBotReferenceAlias(resolver.declarationAliases, alias, idx)
		}
	}
	return resolver
}

// resolveAt resolves one declaration into the final bot config: the declared
// document, overlaid on the config it inherits from (when it declares
// implement_from_bot), validated against the same rules as a hand-written bot.
// stack is the chain of declarations currently being resolved, which turns a
// reference cycle into an error instead of a hang.
func (r *botBootstrapResolver) resolveAt(idx int, stack []int) (botBootstrapConfig, error) {
	for pos, seen := range stack {
		if seen != idx {
			continue
		}
		chain := append(append([]int{}, stack[pos:]...), idx)
		return botBootstrapConfig{}, fmt.Errorf("bot config %q: %s cycle detected: %s",
			r.declarations[idx].Source, ImplementFromBotKey, r.describeChain(chain))
	}
	if resolved, ok := r.resolved[idx]; ok {
		return resolved, nil
	}

	declaration := r.declarations[idx]
	declared, err := foldBotBootstrapConfigFile(declaration.Raw, declaration.File, declaration.Source)
	if err != nil {
		return botBootstrapConfig{}, err
	}

	nextStack := append(append([]int{}, stack...), idx)
	if reference := declaration.ImplementFromBot; reference != "" {
		match, err := r.resolveReference(reference, nextStack)
		if err != nil {
			return botBootstrapConfig{}, fmt.Errorf("bot config %q: %w", declaration.Source, err)
		}
		// Operators need to see what a bot was built from; the provenance is a
		// source descriptor only, never inherited config values or secrets.
		logging.Infof("bot config %q: %s=%s -> %s", declaration.Source, ImplementFromBotKey, reference, match.provenance)
		declared, err = mergeInheritedBotConfig(match.config, declared)
		if err != nil {
			return botBootstrapConfig{}, fmt.Errorf("bot config %q: %w", declaration.Source, err)
		}
	}

	validated, err := validateBotBootstrapConfig(declared, declaration.Source)
	if err != nil {
		return botBootstrapConfig{}, err
	}
	r.resolved[idx] = validated
	return validated, nil
}

// resolveReference resolves one implement_from_bot reference in the documented
// order: an integration-provided bootstrap bot, then a bot that already exists
// in the database, then a bot declared by the same bootstrap pass (which is how
// a chain - and therefore a cycle - can exist at all).
func (r *botBootstrapResolver) resolveReference(reference string, stack []int) (*botReferenceMatch, error) {
	match, err := r.matchIntegrationBot(reference)
	if err != nil {
		return nil, err
	}
	if match != nil {
		return match, nil
	}

	match, err = r.matchDatabaseBot(reference)
	if err != nil {
		return nil, err
	}
	if match != nil {
		return match, nil
	}

	indices := lookupBotReferenceAlias(r.declarationAliases, reference)
	switch len(indices) {
	case 0:
		return nil, fmt.Errorf("%s %q could not be resolved: no integration-provided bootstrap bot or existing bot has that username, name or slug", ImplementFromBotKey, reference)
	case 1:
		idx := indices[0]
		cfg, err := r.resolveAt(idx, stack)
		if err != nil {
			return nil, err
		}
		return &botReferenceMatch{
			config:     cfg,
			provenance: fmt.Sprintf("bootstrap:%s", r.declarations[idx].Source),
		}, nil
	default:
		return nil, ambiguousBotReferenceError(reference, r.describeDeclarations(indices))
	}
}

// matchIntegrationBot resolves a reference against the compiled integrations'
// bootstrap bots.
func (r *botBootstrapResolver) matchIntegrationBot(reference string) (*botReferenceMatch, error) {
	indices := lookupBotReferenceAlias(r.integrationAliases, reference)
	switch len(indices) {
	case 0:
		return nil, nil
	case 1:
		bot := r.integrationBots[indices[0]]
		return &botReferenceMatch{
			config:     cloneInheritableBotConfig(bot.Config),
			provenance: fmt.Sprintf("integration:%s.bot_bootstrap_configs[%d]", bot.IntegrationName, bot.Index),
		}, nil
	default:
		sources := make([]string, 0, len(indices))
		for _, idx := range indices {
			bot := r.integrationBots[idx]
			sources = append(sources, fmt.Sprintf("integration:%s.bot_bootstrap_configs[%d] (username=%q)",
				bot.IntegrationName, bot.Index, bot.Config.Bot.Username))
		}
		return nil, ambiguousBotReferenceError(reference, sources)
	}
}

// matchDatabaseBot resolves a reference against the bots that already exist in
// the database: an exact username/email/name match uses the same lookup the
// rest of the bootstrap uses, and the slug forms are matched across every bot
// runtime config.
func (r *botBootstrapResolver) matchDatabaseBot(reference string) (*botReferenceMatch, error) {
	if r.DB == nil {
		return nil, nil
	}

	// findUserByUsername (username, then email or user name) is the identity
	// lookup the rest of the bootstrap uses, so an existing bot is found exactly
	// the way every other bootstrap path finds a user.
	normalized := normalizeBotReference(reference)
	slug := slugifyBotReference(reference)
	rows := []database.BotRuntimeConfig{}
	if err := r.DB.Preload("BotUser").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed loading existing bots for %s=%q: %w", ImplementFromBotKey, reference, err)
	}

	matches := make([]*botReferenceMatch, 0, 1)
	for idx := range rows {
		row := &rows[idx]
		if row.BotUser.ID == 0 {
			continue
		}
		aliases := botReferenceAliases(row.BotUser.Username, row.BotUser.Name, row.Name)
		if !botReferenceAliasMatches(aliases, normalized, slug) {
			continue
		}
		match, err := r.databaseBotMatch(row)
		if err != nil {
			return nil, err
		}
		matches = append(matches, match)
	}

	if len(matches) > 1 {
		sources := make([]string, 0, len(matches))
		for _, match := range matches {
			sources = append(sources, match.provenance)
		}
		return nil, ambiguousBotReferenceError(reference, sources)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}

	// Nothing matched by identity or slug. If the reference nevertheless names an
	// existing user, say so instead of the generic "not found": a plain user
	// (or an owner) is not a bot and can never be inherited from.
	if user, err := findUserByUsername(r.DB, reference); err == nil {
		return nil, fmt.Errorf("%s %q resolves to user %q, which has no bot runtime config to inherit from",
			ImplementFromBotKey, reference, user.Username)
	}
	return nil, nil
}

func (r *botBootstrapResolver) databaseBotMatch(row *database.BotRuntimeConfig) (*botReferenceMatch, error) {
	shared := map[string]interface{}{}
	if len(row.DefaultSharedConfig) > 0 {
		if err := json.Unmarshal(row.DefaultSharedConfig, &shared); err != nil {
			return nil, fmt.Errorf("existing bot %q has an undecodable default_shared_config: %w", row.Name, err)
		}
	}
	if shared == nil {
		shared = map[string]interface{}{}
	}
	isPublic := row.IsPublic
	isActive := row.IsActive
	return &botReferenceMatch{
		config: botBootstrapConfig{
			Bot: extiface.BotIdentityConfig{
				Username:    row.BotUser.Username,
				Name:        row.BotUser.Name,
				Email:       row.BotUser.Email,
				Description: row.Description,
				IsPublic:    &isPublic,
				IsActive:    &isActive,
			},
			DefaultSharedConfig: shared,
		},
		provenance: fmt.Sprintf("db:bot_runtime_config:%s (username=%s)", row.UUID, row.BotUser.Username),
	}, nil
}

// describeChain renders a resolution chain for a cycle error.
func (r *botBootstrapResolver) describeChain(chain []int) string {
	parts := make([]string, 0, len(chain))
	for _, idx := range chain {
		declaration := r.declarations[idx]
		parts = append(parts, fmt.Sprintf("%s (username=%q)", declaration.Source, declaration.File.Bot.Username))
	}
	return strings.Join(parts, " -> ")
}

func (r *botBootstrapResolver) describeDeclarations(indices []int) []string {
	sources := make([]string, 0, len(indices))
	for _, idx := range indices {
		declaration := r.declarations[idx]
		sources = append(sources, fmt.Sprintf("bootstrap:%s (username=%q)", declaration.Source, declaration.File.Bot.Username))
	}
	return sources
}

func ambiguousBotReferenceError(reference string, sources []string) error {
	return fmt.Errorf("%s %q is ambiguous: it matches %s; use the bot's username",
		ImplementFromBotKey, reference, strings.Join(sources, ", "))
}

// mergeInheritedBotConfig applies a declared bot config on top of the config it
// inherits from.
//
// The inherited shared config is deep-merged (see mergeSharedConfig). Identity
// and credential fields, ownership and overwrite behaviour always come from the
// declaring config: an inherited password in particular must never reach the new
// bot. Descriptive metadata (description, is_public, is_active) and the model
// access fields are inherited only where the declaring config leaves them unset.
func mergeInheritedBotConfig(base botBootstrapConfig, declared botBootstrapConfig) (botBootstrapConfig, error) {
	merged := base

	merged.Bot.Username = declared.Bot.Username
	merged.Bot.Name = declared.Bot.Name
	merged.Bot.Email = declared.Bot.Email
	merged.Bot.Password = declared.Bot.Password
	if description := strings.TrimSpace(declared.Bot.Description); description != "" {
		merged.Bot.Description = declared.Bot.Description
	}
	if declared.Bot.IsPublic != nil {
		merged.Bot.IsPublic = declared.Bot.IsPublic
	}
	if declared.Bot.IsActive != nil {
		merged.Bot.IsActive = declared.Bot.IsActive
	}

	// Ownership and write behaviour belong to the declaring config.
	merged.PrimaryOwner = declared.PrimaryOwner
	merged.AdditionalOwners = declared.AdditionalOwners
	merged.OverwriteIfExists = declared.OverwriteIfExists

	if len(declared.AllowedModelBackends) > 0 {
		merged.AllowedModelBackends = append([]string(nil), declared.AllowedModelBackends...)
	} else {
		merged.AllowedModelBackends = append([]string(nil), base.AllowedModelBackends...)
	}
	merged.InheritDefaultBotModels = declared.InheritDefaultBotModels || base.InheritDefaultBotModels

	merged.DefaultSharedConfig = mergeSharedConfig(base.DefaultSharedConfig, declared.DefaultSharedConfig)
	return merged, nil
}

// mergeSharedConfig deep-merges an override shared config onto an inherited one:
//
//   - a key the override declares replaces the inherited value (a declared
//     `tools:` list wins instead of being concatenated);
//   - nested objects merge key by key;
//   - a `null` override removes the inherited key.
//
// The inputs are never mutated: both the inherited config and its nested values
// are cloned, so resolving many bots from the same integration-provided config
// cannot leak one bot's overrides into another.
func mergeSharedConfig(base map[string]interface{}, override map[string]interface{}) map[string]interface{} {
	if base == nil && override == nil {
		return nil
	}
	merged := map[string]interface{}{}
	if base != nil {
		cloned, ok := cloneSharedConfigValue(base).(map[string]interface{})
		if ok && cloned != nil {
			merged = cloned
		}
	}
	for key, value := range override {
		if value == nil {
			delete(merged, key)
			continue
		}
		overrideMap, overrideIsMap := value.(map[string]interface{})
		if !overrideIsMap {
			merged[key] = cloneSharedConfigValue(value)
			continue
		}
		baseMap, baseIsMap := merged[key].(map[string]interface{})
		if !baseIsMap {
			baseMap = nil
		}
		merged[key] = mergeSharedConfig(baseMap, overrideMap)
	}
	return merged
}

// cloneSharedConfigValue deep-copies the value shapes a shared config can carry:
// JSON-decoded documents (map[string]interface{}, []interface{}, scalars) and
// the Go values integration configs declare ([]string and friends).
func cloneSharedConfigValue(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		cloned := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			cloned[key] = cloneSharedConfigValue(item)
		}
		return cloned
	case []interface{}:
		cloned := make([]interface{}, len(typed))
		for idx, item := range typed {
			cloned[idx] = cloneSharedConfigValue(item)
		}
		return cloned
	case []string:
		return append([]string(nil), typed...)
	case []map[string]interface{}:
		cloned := make([]map[string]interface{}, len(typed))
		for idx, item := range typed {
			nested, ok := cloneSharedConfigValue(item).(map[string]interface{})
			if !ok {
				continue
			}
			cloned[idx] = nested
		}
		return cloned
	default:
		return value
	}
}

// cloneInheritableBotConfig copies an integration-provided config so resolving a
// bot that inherits from it can never mutate the integration's declaration.
func cloneInheritableBotConfig(input botBootstrapConfig) botBootstrapConfig {
	cloned := input
	cloned.AdditionalOwners = append([]string(nil), input.AdditionalOwners...)
	cloned.AllowedModelBackends = append([]string(nil), input.AllowedModelBackends...)
	if input.DefaultSharedConfig != nil {
		if shared, ok := cloneSharedConfigValue(input.DefaultSharedConfig).(map[string]interface{}); ok {
			cloned.DefaultSharedConfig = shared
		}
	}
	return cloned
}

// integrationBotAliases returns the references an integration-provided bot
// answers to: its username and name (and their slugs), the integration-qualified
// slugs (`msgmate-coder/msgmate-coder-bot`), and - for an integration that ships
// exactly one bootstrap bot - the integration's own slug (`msgmate-coder`) and
// its short form (`coder`). The short form is how a deployment can say
// `implement_from_bot: coder` instead of the bot's full username.
func integrationBotAliases(bots []InheritableBotConfig, idx int) []string {
	bot := bots[idx]
	aliases := botReferenceAliases(bot.Config.Bot.Username, bot.Config.Bot.Name)

	qualified := make([]string, 0, len(aliases)*4)
	for _, integrationSlug := range integrationReferenceSlugs(bot.IntegrationName) {
		for _, alias := range aliases {
			qualified = append(qualified, integrationSlug+"/"+alias, integrationSlug+":"+alias)
		}
	}

	botsInIntegration := 0
	for _, candidate := range bots {
		if strings.EqualFold(strings.TrimSpace(candidate.IntegrationName), strings.TrimSpace(bot.IntegrationName)) {
			botsInIntegration++
		}
	}
	if botsInIntegration == 1 {
		// An unambiguous integration-level reference: the integration ships one
		// bootstrap bot, so its own slug can only mean that bot.
		qualified = append(qualified, integrationReferenceSlugs(bot.IntegrationName)...)
	}

	return botReferenceAliases(append(aliases, qualified...)...)
}

// integrationReferenceSlugs returns the stable slugs an integration answers to:
// its slugified name, the same without a trailing "-integration", and its last
// dash-separated segment when that segment is distinctive enough.
func integrationReferenceSlugs(integrationName string) []string {
	base := slugifyBotReference(integrationName)
	if base == "" {
		return nil
	}
	slugs := []string{base}
	trimmed := strings.TrimSuffix(base, "-integration")
	if trimmed != base && trimmed != "" {
		slugs = append(slugs, trimmed)
	}
	if idx := strings.LastIndex(trimmed, "-"); idx >= 0 {
		if last := trimmed[idx+1:]; len(last) >= 4 && last != base {
			slugs = append(slugs, last)
		}
	}
	return botReferenceAliases(slugs...)
}

// normalizeBotReference lowercases and trims a reference for matching.
func normalizeBotReference(reference string) string {
	return strings.ToLower(strings.TrimSpace(reference))
}

// slugifyBotReference collapses a reference into a stable, punctuation-
// insensitive slug: any run of characters that is not a letter or digit becomes
// a single dash. `msgmate_coder_bot`, `msgmate-coder-bot` and `Msgmate Coder Bot`
// therefore all match the same bot.
func slugifyBotReference(reference string) string {
	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(reference)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			builder.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && builder.Len() > 0 {
			builder.WriteRune('-')
			lastDash = true
		}
	}
	return strings.Trim(builder.String(), "-")
}

// botReferenceAliases returns the normalized and slugged forms of the given
// values, de-duplicated and without empties.
func botReferenceAliases(values ...string) []string {
	aliases := make([]string, 0, len(values)*2)
	seen := map[string]struct{}{}
	appendAlias := func(alias string) {
		if alias == "" {
			return
		}
		if _, exists := seen[alias]; exists {
			return
		}
		seen[alias] = struct{}{}
		aliases = append(aliases, alias)
	}
	for _, value := range values {
		appendAlias(normalizeBotReference(value))
		appendAlias(slugifyBotReference(value))
	}
	return aliases
}

func addBotReferenceAlias(index map[string][]int, alias string, idx int) {
	if alias == "" {
		return
	}
	for _, existing := range index[alias] {
		if existing == idx {
			return
		}
	}
	index[alias] = append(index[alias], idx)
}

// lookupBotReferenceAlias returns the indices a reference matches, trying both
// its normalized and its slugged form against the alias index.
func lookupBotReferenceAlias(index map[string][]int, reference string) []int {
	matches := make([]int, 0, 1)
	seen := map[int]struct{}{}
	for _, alias := range []string{normalizeBotReference(reference), slugifyBotReference(reference)} {
		for _, idx := range index[alias] {
			if _, exists := seen[idx]; exists {
				continue
			}
			seen[idx] = struct{}{}
			matches = append(matches, idx)
		}
	}
	return matches
}

// botReferenceAliasMatches reports whether an already-normalized reference (or
// its slug) is one of the aliases of a bot.
func botReferenceAliasMatches(aliases []string, normalized string, slug string) bool {
	for _, alias := range aliases {
		if alias == normalized || (slug != "" && alias == slug) {
			return true
		}
	}
	return false
}
