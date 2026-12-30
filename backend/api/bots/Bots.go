package bots

import (
	"context"

	"backend/agentdefaults"
	"backend/api/chats"
	"backend/api/msgmate"
	"backend/apierror"
	"backend/database"
	"backend/integrations"
	"backend/interactionevents"
	"backend/logging"
	"backend/server/util"
	"backend/toolinitsecret"
	"backend/workqueue"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"backend/toolbudget"
	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var errAmbiguousIdentifier = errors.New("ambiguous bot identifier")

// errBotUsername wraps a failure to derive the bot user's unique username
// (open-chat-go-ci#1158) so Create can report it as a distinct 500 instead of
// the generic failed_to_create_bot.
var errBotUsername = errors.New("bot username unresolved")

func applyIntegrationDefaultsForUser(DB *gorm.DB, user *database.User, config map[string]interface{}) (map[string]interface{}, error) {
	_ = DB
	_ = user
	// A stored `tools: []` means "not configured" (ci#617): drop the key so the
	// integration defaults fill the full coder tool set instead of being
	// suppressed by the empty list.
	withDefaults := extiface.ApplySharedConfigDefaults(agentdefaults.DropEmptyTools(config))
	// The coder integration owns the bot-level agent defaults (auto-consolidation
	// ci#653, the dev-agent hive-mind dispatch family ci#757, the
	// autonomous-confirmation contract ci#506). A build without the coder
	// integration (the public core-only profile) applies none of them.
	withAgent, _ := agentdefaults.ApplyAgentDefaults(withDefaults)
	return withAgent, nil
}

type BotDTO struct {
	UUID                string                 `json:"uuid"`
	OwnerUserUUID       string                 `json:"owner_user_uuid"`
	BotUserUUID         string                 `json:"bot_user_uuid"`
	BotUsername         string                 `json:"bot_username"`
	BotContactToken     string                 `json:"bot_contact_token"`
	Name                string                 `json:"name"`
	Description         string                 `json:"description"`
	DefaultSharedConfig map[string]interface{} `json:"default_shared_config"`
	IsPublic            bool                   `json:"is_public"`
	IsActive            bool                   `json:"is_active"`
	// IntegrationName is the compiled integration whose bot bootstrap config
	// declared this bot (empty for user-created bots).
	IntegrationName string `json:"integration_name,omitempty"`
}

type ListedBotsPage struct {
	Limit      int      `json:"limit"`
	Page       int      `json:"page"`
	TotalPages int      `json:"total_pages"`
	Rows       []BotDTO `json:"rows"`
}

type CreateBotRequest struct {
	Name string `json:"name"`
	// Username is the optional login handle of the bot user. When empty (the
	// dashboard never sends one) it is derived from Name so the bot user row
	// never persists an empty `users.username` (open-chat-go-ci#1158).
	Username            string                 `json:"username,omitempty"`
	Description         string                 `json:"description,omitempty"`
	DefaultSharedConfig map[string]interface{} `json:"default_shared_config"`
	Password            string                 `json:"password,omitempty"`
	IsPublic            bool                   `json:"is_public,omitempty"`
}

type CreateBotResponse struct {
	Bot               BotDTO  `json:"bot"`
	GeneratedPassword *string `json:"generated_password,omitempty"`
}

type UpdateBotRequest struct {
	Name                *string                `json:"name,omitempty"`
	Description         *string                `json:"description,omitempty"`
	DefaultSharedConfig map[string]interface{} `json:"default_shared_config,omitempty"`
	IsPublic            *bool                  `json:"is_public,omitempty"`
	IsActive            *bool                  `json:"is_active,omitempty"`
}

type BotInteractionAttachment struct {
	FileID      string `json:"file_id"`
	DisplayName string `json:"display_name,omitempty"`
}

type CreateBotInteractionRequest struct {
	Message         string                     `json:"message"`
	ToolInit        map[string]interface{}     `json:"tool_init,omitempty"`
	ConfigOverrides map[string]interface{}     `json:"config_overrides,omitempty"`
	AutoShare       bool                       `json:"auto_share,omitempty"`
	Attachments     []BotInteractionAttachment `json:"attachments,omitempty"`
	// Tags are category labels attached to the created interaction chat so
	// users can filter chats by interaction type.
	Tags []string `json:"tags,omitempty"`
	// RequireConfirmation gates the interaction behind an explicit user
	// confirmation widget before the bot reply is enqueued.
	RequireConfirmation bool `json:"require_confirmation,omitempty"`
}

type BotInteractionChatShare struct {
	ChatUUID      string `json:"chat_uuid"`
	ChatShareUUID string `json:"chat_share_uuid"`
}

type BotInteractionResponse struct {
	ChatUUID             string                   `json:"chat_uuid"`
	ChatShareUUID        string                   `json:"chat_share_uuid,omitempty"`
	ChatShare            *BotInteractionChatShare `json:"chat_share,omitempty"`
	SharedInteractionURL string                   `json:"shared_interaction_url,omitempty"`
	RequiresConfirmation bool                     `json:"requires_confirmation,omitempty"`
}

func requestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}

	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if commaIdx := strings.Index(host, ","); commaIdx >= 0 {
		host = strings.TrimSpace(host[:commaIdx])
	}
	if host == "" {
		return ""
	}

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}

	return scheme + "://" + host
}

func ensureOwnedChatShare(DB *gorm.DB, chatID uint, owningUserID uint) (database.SharedChatInstance, error) {
	var share database.SharedChatInstance
	err := DB.Where("chat_id = ? AND owning_user_id = ?", chatID, owningUserID).First(&share).Error
	if err == nil {
		return share, nil
	}
	if err != gorm.ErrRecordNotFound {
		return database.SharedChatInstance{}, err
	}

	share = database.SharedChatInstance{
		ChatId:        chatID,
		OwningUserId:  owningUserID,
		ChatShareUUID: uuid.NewString(),
	}
	if err := DB.Create(&share).Error; err != nil {
		return database.SharedChatInstance{}, err
	}

	return share, nil
}

func hasPermission(DB *gorm.DB, user *database.User, permission database.PermissionName) bool {
	if user.IsAdmin {
		return true
	}
	var userPermission database.Permission
	q := DB.First(&userPermission, "user_id = ? AND permission = ?", user.ID, permission)
	return q.Error == nil
}

func runtimeIDsOwnedByUserSubquery(DB *gorm.DB, userID uint) *gorm.DB {
	return DB.Model(&database.BotRuntimeOwner{}).
		Select("bot_runtime_config_id").
		Where("user_id = ?", userID)
}

func isRuntimeOwnedByUser(DB *gorm.DB, runtime database.BotRuntimeConfig, userID uint) bool {
	if runtime.OwnerUserId == userID {
		return true
	}
	var count int64
	if err := DB.Model(&database.BotRuntimeOwner{}).
		Where("bot_runtime_config_id = ? AND user_id = ?", runtime.ID, userID).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

func decodeSharedConfig(raw []byte) map[string]interface{} {
	result := map[string]interface{}{}
	if len(raw) == 0 {
		return result
	}
	_ = json.Unmarshal(raw, &result)
	return result
}

// errWorkspaceSelectorModeConflict marks a per-interaction
// `coder_select_workspace` override whose `mode` contradicts the mode the bot
// itself pinned (ci#1192).
var errWorkspaceSelectorModeConflict = errors.New("coder_select_workspace: conflicting mode")

// errWorkspaceSelectorOverrideInvalid marks a per-interaction
// `coder_select_workspace` override that is not a JSON object, so it cannot be
// deep-merged (ci#1192).
var errWorkspaceSelectorOverrideInvalid = errors.New("coder_select_workspace: override must be an object")

func applyInteractionConfigOverrides(
	effectiveConfig map[string]interface{},
	configOverrides map[string]interface{},
	toolInit map[string]interface{},
) map[string]interface{} {
	config, err := applyInteractionConfigOverridesChecked(effectiveConfig, configOverrides, toolInit)
	if err != nil {
		// The pre-existing call sites cannot fail on the shapes they produce
		// (a scalar `mode` that contradicts the bot default, or a non-object
		// selector). Keeping the map-returning signature for them means a
		// conflicting mode is *not* applied instead of being silently
		// last-writer-wins; the interaction path uses the checked variant and
		// rejects the request outright.
		return effectiveConfig
	}
	return config
}

// applyInteractionConfigOverridesChecked is applyInteractionConfigOverrides with
// the ci#1192 merge contract surfaced as an error.
func applyInteractionConfigOverridesChecked(
	effectiveConfig map[string]interface{},
	configOverrides map[string]interface{},
	toolInit map[string]interface{},
) (map[string]interface{}, error) {
	if effectiveConfig == nil {
		effectiveConfig = map[string]interface{}{}
	}
	for key, value := range configOverrides {
		// tool_init has a dedicated request field. Ignoring it here avoids an
		// override bypass and lets an omitted field preserve the bot default.
		if key == "tool_init" {
			continue
		}
		effectiveConfig[key] = value
	}
	if toolInit != nil {
		// An explicit empty object clears the bot's default tool_init (the
		// documented way to start an interaction without any tool_init). A
		// non-empty object augments the bot default per tool key: a caller
		// (eg a git trigger forwarding its workspace binding) must not
		// accidentally drop a required tool_init the bot itself depends on.
		if len(toolInit) == 0 {
			effectiveConfig["tool_init"] = toolInit
			return effectiveConfig, nil
		}
		merged := map[string]interface{}{}
		// baseSelector is the bot's own default selector, captured BEFORE the
		// override keys are copied in: after the loop below merged[selector]
		// already holds the override, so merging from there would silently be
		// a no-op (ci#1192).
		var baseSelector interface{}
		if existing, ok := effectiveConfig["tool_init"].(map[string]interface{}); ok {
			for key, value := range existing {
				merged[key] = value
			}
			baseSelector = existing[agentdefaults.WorkspaceSelectorTool]
		}
		for key, value := range toolInit {
			merged[key] = value
		}
		// ci#1192: the nested `coder_select_workspace` selector is DEEP-merged
		// instead of replaced wholesale. A per-interaction override (eg a git
		// trigger forwarding the repository it was dispatched for) contributes
		// only the keys it names - `git_repo`, `workspace_name`, ... - while
		// the bot keeps its own `mode`/`interaction`/`auto_sandbox`. This is
		// the monorepo prerequisite for ci#1194.
		if selectorOverride, overridden := toolInit[agentdefaults.WorkspaceSelectorTool]; overridden {
			selector, err := mergeWorkspaceSelectorOverride(baseSelector, selectorOverride)
			if err != nil {
				return effectiveConfig, err
			}
			merged[agentdefaults.WorkspaceSelectorTool] = selector
		}
		effectiveConfig["tool_init"] = merged
	}
	return effectiveConfig, nil
}

// mergeWorkspaceSelectorOverride deep-merges a per-interaction
// `coder_select_workspace` selector into the bot default (ci#1192).
//
// The override contributes only the keys it names - a git trigger forwards the
// repository it was dispatched for (`git_repo` / `workspace_name`) - while the
// bot keeps its own `mode`/`interaction`/`auto_sandbox`. That is the monorepo
// prerequisite for ci#1194 (a plan bot keeps `mode: plan` and still runs in the
// dispatched repository).
//
// The merge fails closed instead of silently picking a winner:
//   - a scalar override keeps the documented "replace the whole selector"
//     behaviour, but a `mode` in it that contradicts the bot default is an
//     error, not last-writer-wins;
//   - a non-object override that is not a scalar is an error;
//   - a stale workspace identity of the bot default (`workspace`,
//     `workspace_uuid`, ...) is dropped when the override names a `git_repo`,
//     so the selector cannot hand the agent the pre-selected checkout
//     (ci#1048).
func mergeWorkspaceSelectorOverride(base interface{}, override interface{}) (interface{}, error) {
	overrideMap, ok := override.(map[string]interface{})
	if !ok {
		if override == nil || isScalarSelectorValue(override) {
			// A scalar selector value replaces the whole selector; a
			// contradicting mode is still refused.
			if mode, hasMode := scalarSelectorMode(base, override); hasMode {
				return nil, fmt.Errorf("%w: bot default and override disagree (%q)", errWorkspaceSelectorModeConflict, mode)
			}
			return override, nil
		}
		return nil, fmt.Errorf("%w: got %T", errWorkspaceSelectorOverrideInvalid, override)
	}

	merged := map[string]interface{}{}
	baseMap, baseIsMap := base.(map[string]interface{})
	if baseIsMap {
		for key, value := range baseMap {
			merged[key] = value
		}
	}
	if repo, ok := overrideMap[agentdefaults.WorkspaceRepoConfigKey]; ok && repo != nil && repo != "" {
		if _, overrideHasIdentity := overrideMap["workspace"]; !overrideHasIdentity {
			for _, key := range agentdefaults.WorkspaceIdentityConfigKeys {
				if _, overrideNames := overrideMap[key]; overrideNames {
					continue
				}
				delete(merged, key)
			}
		}
	}
	for key, value := range overrideMap {
		if key == "mode" {
			if baseMode, hasBase := merged["mode"]; hasBase {
				if !selectorValuesEqual(baseMode, value) {
					return nil, fmt.Errorf("%w: bot default %#v, override %#v", errWorkspaceSelectorModeConflict, baseMode, value)
				}
			}
		}
		merged[key] = value
	}
	return merged, nil
}

// isScalarSelectorValue reports whether a selector value is a JSON scalar, ie a
// shape that replaces the selector wholesale instead of merging into it.
func isScalarSelectorValue(value interface{}) bool {
	switch value.(type) {
	case string, bool, float64, float32, int, int64, json.Number:
		return true
	}
	return false
}

// scalarSelectorMode returns the `mode` carried by a scalar selector value (a
// plain string selector is the mode itself) and whether one was found.
func scalarSelectorMode(base interface{}, override interface{}) (interface{}, bool) {
	if s, ok := override.(string); ok && s != "" {
		if baseMap, ok := base.(map[string]interface{}); ok {
			if baseMode, has := baseMap["mode"]; has && !selectorValuesEqual(baseMode, s) {
				return s, true
			}
		}
	}
	return nil, false
}

// selectorValuesEqual compares two JSON-decoded selector values.
func selectorValuesEqual(a interface{}, b interface{}) bool {
	return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b)
}

var (
	botIntegrationNamesOnce sync.Once
	botIntegrationNames     map[string]string
)

// botIntegrationNameMap maps a bot's runtime name (and, as a fallback, its bot
// user's username) to the compiled integration that declared it. Integration
// bot bootstrap configs are static for the lifetime of the process, so the map
// is built once.
func botIntegrationNameMap() map[string]string {
	botIntegrationNamesOnce.Do(func() {
		botIntegrationNames = map[string]string{}
		for _, decl := range integrations.BotBootstrapDeclarations() {
			integrationName := strings.TrimSpace(decl.IntegrationName)
			if integrationName == "" {
				continue
			}
			if name := strings.ToLower(strings.TrimSpace(decl.Config.Bot.Name)); name != "" {
				if _, exists := botIntegrationNames[name]; !exists {
					botIntegrationNames[name] = integrationName
				}
			}
			if username := strings.ToLower(strings.TrimSpace(decl.Config.Bot.Username)); username != "" {
				key := "username:" + username
				if _, exists := botIntegrationNames[key]; !exists {
					botIntegrationNames[key] = integrationName
				}
			}
		}
	})
	return botIntegrationNames
}

func integrationNameForBot(runtime database.BotRuntimeConfig) string {
	names := botIntegrationNameMap()
	if name := strings.ToLower(strings.TrimSpace(runtime.Name)); name != "" {
		if integrationName, ok := names[name]; ok {
			return integrationName
		}
	}
	if username := strings.ToLower(strings.TrimSpace(runtime.BotUser.Username)); username != "" {
		if integrationName, ok := names["username:"+username]; ok {
			return integrationName
		}
	}
	return ""
}

func toDTO(runtime database.BotRuntimeConfig) BotDTO {
	return BotDTO{
		UUID:                runtime.UUID,
		OwnerUserUUID:       runtime.OwnerUser.UUID,
		BotUserUUID:         runtime.BotUser.UUID,
		BotUsername:         runtime.BotUser.Name,
		BotContactToken:     runtime.BotUser.ContactToken,
		Name:                runtime.Name,
		Description:         runtime.Description,
		DefaultSharedConfig: toolinitsecret.RedactConfig(decodeSharedConfig(runtime.DefaultSharedConfig)),
		IsPublic:            runtime.IsPublic,
		IsActive:            runtime.IsActive,
		IntegrationName:     integrationNameForBot(runtime),
	}
}

func getString(config map[string]interface{}, key string) (string, bool) {
	raw, ok := config[key]
	if !ok {
		return "", false
	}
	value, ok := raw.(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(value), true
}

func getNumber(config map[string]interface{}, key string) (float64, bool) {
	raw, ok := config[key]
	if !ok {
		return 0, false
	}
	value, ok := raw.(float64)
	if !ok {
		return 0, false
	}
	return value, true
}

func validateStringArray(config map[string]interface{}, key string) error {
	raw, exists := config[key]
	if !exists {
		return nil
	}
	items, ok := raw.([]interface{})
	if !ok {
		return fmt.Errorf("%s must be an array of strings", key)
	}
	for idx, item := range items {
		value, ok := item.(string)
		if !ok || strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s[%d] must be a non-empty string", key, idx)
		}
	}
	return nil
}

func validateSharedConfigStructure(config map[string]interface{}) error {
	if config == nil {
		return fmt.Errorf("default_shared_config is required")
	}

	model, ok := getString(config, "model")
	if !ok || model == "" {
		return fmt.Errorf("default_shared_config.model is required and must be a non-empty string")
	}

	backend, ok := getString(config, "backend")
	if !ok || backend == "" {
		return fmt.Errorf("default_shared_config.backend is required and must be a non-empty string")
	}

	for _, key := range []string{"endpoint", "system_prompt"} {
		if _, exists := config[key]; exists {
			if value, isString := config[key].(string); !isString || strings.TrimSpace(value) == "" {
				return fmt.Errorf("default_shared_config.%s must be a non-empty string when provided", key)
			}
		}
	}

	for _, key := range []string{"temperature", "top_p", "presence_penalty", "frequency_penalty"} {
		if value, exists := getNumber(config, key); exists {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("default_shared_config.%s must be a finite number", key)
			}
		} else if _, provided := config[key]; provided {
			return fmt.Errorf("default_shared_config.%s must be a number", key)
		}
	}

	for _, key := range []string{"max_tokens", "context", "tool_call_max_total", "tool_call_max_failed"} {
		if value, exists := getNumber(config, key); exists {
			if value < 1 || math.Trunc(value) != value {
				return fmt.Errorf("default_shared_config.%s must be a positive integer", key)
			}
		} else if _, provided := config[key]; provided {
			return fmt.Errorf("default_shared_config.%s must be a number", key)
		}
	}

	if raw, exists := config["reasoning"]; exists {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("default_shared_config.reasoning must be a boolean")
		}
	}

	if raw, exists := config["use_max_completion_tokens"]; exists {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("default_shared_config.use_max_completion_tokens must be a boolean")
		}
	}

	if raw, exists := config["track_usage"]; exists {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("default_shared_config.track_usage must be a boolean")
		}
	}

	if err := validateStringArray(config, "disabled_sampling_params"); err != nil {
		return err
	}
	if raw, exists := config["disabled_sampling_params"]; exists {
		supported := map[string]bool{
			"temperature":       true,
			"top_p":             true,
			"presence_penalty":  true,
			"frequency_penalty": true,
		}
		for idx, item := range raw.([]interface{}) {
			name := strings.ToLower(strings.TrimSpace(item.(string)))
			if !supported[name] {
				return fmt.Errorf("default_shared_config.disabled_sampling_params[%d] has unsupported parameter %q", idx, name)
			}
		}
	}

	if raw, exists := config["persist_tool_init"]; exists {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("default_shared_config.persist_tool_init must be a boolean")
		}
	}

	if raw, exists := config["tool_init"]; exists {
		if _, ok := raw.(map[string]interface{}); !ok {
			return fmt.Errorf("default_shared_config.tool_init must be an object")
		}
	}

	if err := validateStringArray(config, "tools"); err != nil {
		return err
	}
	if err := validateStringArray(config, "integrations"); err != nil {
		return err
	}

	return nil
}

func validateAndAttachDynamicToolsForUser(DB *gorm.DB, user *database.User, config map[string]interface{}) error {
	if user == nil {
		return fmt.Errorf("user is required")
	}

	resolver := func(toolName string) (msgmate.Tool, bool, error) {
		row, err := msgmate.ResolveUserDynamicRESTToolByName(DB, user.ID, toolName)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, false, nil
			}
			return nil, false, err
		}
		def, err := msgmate.BuildDynamicRESTToolDefinition(*row)
		if err != nil {
			return nil, false, err
		}
		return msgmate.NewToolFromDefinition(def), true, nil
	}

	// Client integrations register their own dynamic REST tools at runtime
	// and carry matching tool_init data when starting interactions, without
	// necessarily controlling the bot's configured tool list. Implicitly
	// enable any tool_init key that resolves to a known tool so these flows
	// do not break on config drift; keys that resolve to nothing still fail
	// validation below. Callers could override the tool list via
	// config_overrides anyway, so this grants no additional authority.
	if err := enableToolsReferencedByToolInit(config, resolver); err != nil {
		return err
	}

	toolsForValidation, err := filterOutMCPConfiguredTools(config["tools"])
	if err != nil {
		return err
	}
	if err := msgmate.ValidateToolsAndInitConfigWithResolver(toolsForValidation, config["tool_init"], resolver); err != nil {
		return fmt.Errorf("default_shared_config invalid tools/tool_init: %w", err)
	}

	toolNames, err := collectToolNames(config["tools"])
	if err != nil {
		return err
	}
	dynamicTools := map[string]interface{}{}
	for _, configuredName := range toolNames {
		actualName := msgmate.NormalizeConfiguredToolName(configuredName)
		if staticTool, found := msgmate.NewToolByName(actualName); found && staticTool != nil {
			continue
		}
		row, err := msgmate.ResolveUserDynamicRESTToolByName(DB, user.ID, actualName)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		dynamicTools[actualName] = msgmate.BuildDynamicRESTToolSnapshot(*row)
	}
	if len(dynamicTools) > 0 {
		config["dynamic_tools"] = dynamicTools
	} else {
		delete(config, "dynamic_tools")
	}
	return nil
}

// enableToolsReferencedByToolInit appends tools referenced by tool_init keys
// to the configured tool list when they resolve to a known static tool or one
// of the user's dynamic REST tools. This keeps runtime-registered integration
// tools usable even when the bot config does not list them explicitly.
func enableToolsReferencedByToolInit(config map[string]interface{}, resolver msgmate.ToolResolver) error {
	toolInitMap, ok := config["tool_init"].(map[string]interface{})
	if !ok || len(toolInitMap) == 0 {
		return nil
	}

	configuredNames, err := collectToolNames(config["tools"])
	if err != nil {
		return err
	}
	known := make(map[string]struct{}, len(configuredNames)*2)
	for _, name := range configuredNames {
		known[name] = struct{}{}
		known[msgmate.NormalizeConfiguredToolName(name)] = struct{}{}
	}

	additional := []string{}
	for key := range toolInitMap {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		actualName := msgmate.NormalizeConfiguredToolName(trimmed)
		if _, exists := known[trimmed]; exists {
			continue
		}
		if _, exists := known[actualName]; exists {
			continue
		}
		if staticTool, found := msgmate.NewToolByName(actualName); found && staticTool != nil {
			additional = append(additional, trimmed)
			continue
		}
		if resolver == nil {
			continue
		}
		_, found, resolveErr := resolver(actualName)
		if resolveErr != nil {
			return resolveErr
		}
		if found {
			additional = append(additional, trimmed)
		}
	}

	if len(additional) == 0 {
		return nil
	}
	merged, err := mergeToolNames(config["tools"], additional)
	if err != nil {
		return err
	}
	config["tools"] = merged
	return nil
}

func filterOutMCPConfiguredTools(toolsRaw interface{}) ([]string, error) {
	names, err := collectToolNames(toolsRaw)
	if err != nil {
		return nil, err
	}
	filtered := make([]string, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "mcp:") {
			continue
		}
		filtered = append(filtered, name)
	}
	return filtered, nil
}

func collectToolNames(toolsRaw interface{}) ([]string, error) {
	if toolsRaw == nil {
		return []string{}, nil
	}
	out := []string{}
	switch typed := toolsRaw.(type) {
	case []string:
		out = make([]string, 0, len(typed))
		for idx, name := range typed {
			if strings.TrimSpace(name) == "" {
				return nil, fmt.Errorf("tools[%d] must be a non-empty string", idx)
			}
			out = append(out, strings.TrimSpace(name))
		}
	case []interface{}:
		out = make([]string, 0, len(typed))
		for idx, raw := range typed {
			name, ok := raw.(string)
			if !ok || strings.TrimSpace(name) == "" {
				return nil, fmt.Errorf("tools[%d] must be a non-empty string", idx)
			}
			out = append(out, strings.TrimSpace(name))
		}
	default:
		return nil, fmt.Errorf("tools must be an array of strings")
	}
	return out, nil
}

func collectIntegrationNames(integrationsRaw interface{}) ([]string, error) {
	if integrationsRaw == nil {
		return []string{}, nil
	}
	out := []string{}
	switch typed := integrationsRaw.(type) {
	case []string:
		out = make([]string, 0, len(typed))
		for idx, name := range typed {
			trimmed := strings.ToLower(strings.TrimSpace(name))
			if trimmed == "" {
				return nil, fmt.Errorf("integrations[%d] must be a non-empty string", idx)
			}
			out = append(out, trimmed)
		}
	case []interface{}:
		out = make([]string, 0, len(typed))
		for idx, raw := range typed {
			name, ok := raw.(string)
			trimmed := strings.ToLower(strings.TrimSpace(name))
			if !ok || trimmed == "" {
				return nil, fmt.Errorf("integrations[%d] must be a non-empty string", idx)
			}
			out = append(out, trimmed)
		}
	default:
		return nil, fmt.Errorf("integrations must be an array of strings")
	}
	return out, nil
}

func mergeToolNames(existing interface{}, additional []string) ([]string, error) {
	merged, err := collectToolNames(existing)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	for _, name := range merged {
		seen[name] = struct{}{}
	}
	for _, name := range additional {
		if _, ok := seen[name]; ok {
			continue
		}
		merged = append(merged, name)
		seen[name] = struct{}{}
	}
	return merged, nil
}

func validateAndAttachMCPIntegrationsForUser(DB *gorm.DB, user *database.User, config map[string]interface{}) error {
	if user == nil {
		return fmt.Errorf("user is required")
	}
	if !integrations.Has("mcp") {
		if names, _ := collectIntegrationNames(config["integrations"]); len(names) > 0 {
			return fmt.Errorf("integration %q is not available in this build", "mcp")
		}
		return nil
	}
	integrationNames, err := collectIntegrationNames(config["integrations"])
	if err != nil {
		return err
	}
	mcpIntegrationNames := make([]string, 0, len(integrationNames))
	for _, name := range integrationNames {
		if name != "mcp" && integrations.Has(name) {
			continue
		}
		mcpIntegrationNames = append(mcpIntegrationNames, name)
	}

	integrationNames = mcpIntegrationNames
	if len(integrationNames) == 0 {
		delete(config, "mcp_tools")
		delete(config, "integrations")
		toolNames, err := collectToolNames(config["tools"])
		if err == nil {
			filtered := make([]string, 0, len(toolNames))
			for _, name := range toolNames {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "mcp:") {
					continue
				}
				filtered = append(filtered, name)
			}
			config["tools"] = filtered
		}
		return nil
	}
	rows := []database.MCPIntegrationConfig{}
	if err := DB.Where("owner_user_id = ? AND enabled = ? AND name IN ?", user.ID, true, integrationNames).Find(&rows).Error; err != nil {
		return err
	}
	found := map[string]struct{}{}
	for _, row := range rows {
		found[row.Name] = struct{}{}
	}
	for _, name := range integrationNames {
		if _, ok := found[name]; !ok {
			if name != "mcp" && integrations.Has(name) {
				continue
			}
			return fmt.Errorf("integration %q not found or not enabled", name)
		}
	}

	activeIntegrations := make([]string, 0, len(integrationNames))
	for _, name := range integrationNames {
		if _, ok := found[name]; ok {
			activeIntegrations = append(activeIntegrations, name)
		}
	}
	if len(activeIntegrations) == 0 {
		delete(config, "integrations")
	} else {
		config["integrations"] = activeIntegrations
	}

	mcpTools, mcpToolNames, err := msgmate.BuildMCPToolsSnapshotFromIntegrations(rows)
	if err != nil {
		return fmt.Errorf("failed to attach integrations: %w", err)
	}
	config["mcp_tools"] = mcpTools
	mergedTools, err := mergeToolNames(config["tools"], mcpToolNames)
	if err != nil {
		return err
	}
	config["tools"] = mergedTools
	return nil
}

func resolveByBotUsername(DB *gorm.DB, user *database.User, username string) (database.BotRuntimeConfig, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return database.BotRuntimeConfig{}, gorm.ErrRecordNotFound
	}

	baseQuery := DB.Model(&database.BotRuntimeConfig{}).
		Preload("BotUser").
		Preload("OwnerUser").
		Joins("JOIN users ON users.id = bot_runtime_configs.bot_user_id").
		Where("users.name = ? AND bot_runtime_configs.is_active = ?", username, true)

	ownedRuntimeIDs := runtimeIDsOwnedByUserSubquery(DB, user.ID)
	if !user.IsAdmin {
		baseQuery = baseQuery.Where("bot_runtime_configs.id IN (?)", ownedRuntimeIDs)
	}

	var matches []database.BotRuntimeConfig
	if err := baseQuery.Limit(2).Find(&matches).Error; err != nil {
		return database.BotRuntimeConfig{}, err
	}
	if len(matches) == 0 {
		return database.BotRuntimeConfig{}, gorm.ErrRecordNotFound
	}
	if len(matches) > 1 {
		return database.BotRuntimeConfig{}, errAmbiguousIdentifier
	}
	return matches[0], nil
}

func parsePagination(r *http.Request, defaultLimit int) (int, int) {
	page := 1
	limit := defaultLimit
	if pageParam := r.URL.Query().Get("page"); pageParam != "" {
		if parsedPage, err := strconv.Atoi(pageParam); err == nil && parsedPage > 0 {
			page = parsedPage
		}
	}
	if limitParam := r.URL.Query().Get("limit"); limitParam != "" {
		if parsedLimit, err := strconv.Atoi(limitParam); err == nil && parsedLimit > 0 {
			limit = parsedLimit
		}
	}
	return page, limit
}

func parseBoolQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// resolveActingUser maps a session principal to the user an owner-scoped bot
// call acts for. A human session acts for itself; an automated (bot) session
// acts for the owner of its bot runtime config, falling back to the bot itself
// when no owner is recorded.
//
// A bot session owns no `bot_runtime_owners` row itself — the fleet is owned by
// the runtime owner — so scoping a canonical bot route by the raw principal left
// an automated caller with an empty `bots/list` and a 404 on `bots/{identifier}`
// (ci#824). Every owner-scoped lookup on List/Get/CreateInteraction resolves the
// acting user first, exactly like the agent-dispatch surface already did. It is
// a no-op for humans, so no owner scope is widened, and permission checks that
// must stay on the raw principal keep using it.
func resolveActingUser(DB *gorm.DB, sessionUser *database.User) (*database.User, error) {
	if sessionUser == nil {
		return nil, errors.New("no authenticated user")
	}
	if !sessionUser.IsAutomated {
		return sessionUser, nil
	}
	var runtime database.BotRuntimeConfig
	err := DB.Preload("OwnerUser").Where("bot_user_id = ? AND is_active = ?", sessionUser.ID, true).First(&runtime).Error
	if err == nil && runtime.OwnerUser.ID != 0 {
		owner := runtime.OwnerUser
		return &owner, nil
	}
	return sessionUser, nil
}

func resolveReadableBot(DB *gorm.DB, user *database.User, identifier string) (database.BotRuntimeConfig, error) {
	if identifier == "" {
		return database.BotRuntimeConfig{}, gorm.ErrRecordNotFound
	}

	var runtime database.BotRuntimeConfig
	if err := DB.Preload("BotUser").Preload("OwnerUser").Where("uuid = ? AND is_active = ?", identifier, true).First(&runtime).Error; err == nil {
		owned := isRuntimeOwnedByUser(DB, runtime, user.ID)
		if !owned && !user.IsAdmin && !runtime.IsPublic {
			return database.BotRuntimeConfig{}, gorm.ErrRecordNotFound
		}
		return runtime, nil
	}

	query := DB.Preload("BotUser").Preload("OwnerUser").Where("name = ? AND is_active = ?", identifier, true)
	if !user.IsAdmin {
		query = query.Where("id IN (?)", runtimeIDsOwnedByUserSubquery(DB, user.ID))
	}
	var matches []database.BotRuntimeConfig
	if err := query.Limit(2).Find(&matches).Error; err != nil {
		return database.BotRuntimeConfig{}, err
	}
	if len(matches) > 1 {
		return database.BotRuntimeConfig{}, errAmbiguousIdentifier
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return resolveByBotUsername(DB, user, identifier)
}

func resolveOwnedBot(DB *gorm.DB, user *database.User, identifier string) (database.BotRuntimeConfig, error) {
	runtime, err := resolveReadableBot(DB, user, identifier)
	if err != nil {
		return database.BotRuntimeConfig{}, err
	}
	if !user.IsAdmin && !isRuntimeOwnedByUser(DB, runtime, user.ID) {
		return database.BotRuntimeConfig{}, gorm.ErrRecordNotFound
	}
	return runtime, nil
}

func ensureContactAndDirectChat(DB *gorm.DB, owner database.User, botUser database.User) error {
	contact := database.Contact{
		OwningUserId:  owner.ID,
		ContactUserId: botUser.ID,
		ContactToken:  botUser.ContactToken,
	}
	if err := DB.Where("owning_user_id = ? AND contact_user_id = ?", owner.ID, botUser.ID).FirstOrCreate(&contact).Error; err != nil {
		return err
	}

	var chat database.Chat
	err := DB.Where(
		"(user1_id = ? AND user2_id = ?) OR (user1_id = ? AND user2_id = ?)",
		owner.ID,
		botUser.ID,
		botUser.ID,
		owner.ID,
	).First(&chat).Error
	if err == nil {
		return nil
	}
	if err != gorm.ErrRecordNotFound {
		return err
	}

	if owner.ID < botUser.ID {
		chat = database.Chat{User1Id: owner.ID, User2Id: botUser.ID}
	} else {
		chat = database.Chat{User1Id: botUser.ID, User2Id: owner.ID}
	}
	return DB.Create(&chat).Error
}

func randomPassword() (string, error) {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = chars[int(buf[i])%len(chars)]
	}
	return string(buf), nil
}

// Create bot
// @Summary      Create bot
// @Description  Create an owner-scoped automated bot user with default runtime config
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        request body bots.CreateBotRequest true "Bot creation request"
// @Success      200 {object} bots.CreateBotResponse
// @Failure      400 {string} string "Invalid request"
// @Failure      403 {string} string "Missing permission"
// @Failure      409 {string} string "Bot name already exists for owner"
// @Router       /api/v1/bots [post]
func (h *BotsHandler) Create(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}

	if !hasPermission(DB, user, database.PermissionCreateBots) {
		writeBotAPIError(w, http.StatusForbidden, "missing_permission", "Missing permission: create_bots")
		return
	}

	// Same acting-user resolution as the other write paths (ci#824 follow-up): a
	// bot session creates the bot for its runtime owner, not for itself. The
	// permission gate above stays on the raw session principal.
	actingUser, err := resolveActingUser(DB, user)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	var req CreateBotRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeBotAPIError(w, http.StatusBadRequest, "name_is_required", "name is required")
		return
	}
	// ci#1158: `users.username` is a unique column, so a bot user must never be
	// created with an empty handle - the second such bot tripped
	// "UNIQUE constraint failed: users.username". The handle comes from the
	// optional request field or, like the dashboard always does, from the bot
	// name; database.EnsureUniqueUsername adds a deterministic suffix when the
	// slug is already taken and never returns an empty value.
	usernameSource := req.Username
	if strings.TrimSpace(usernameSource) == "" {
		usernameSource = req.Name
	}
	if req.DefaultSharedConfig == nil {
		writeBotAPIError(w, http.StatusBadRequest, "default_shared_config_is_required", "default_shared_config is required")
		return
	}
	defaultsAppliedConfig, err := applyIntegrationDefaultsForUser(DB, actingUser, req.DefaultSharedConfig)
	if err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_apply_shared_config_defaults", "Failed to apply integration shared config defaults")
		return
	}
	req.DefaultSharedConfig = defaultsAppliedConfig
	if err := validateSharedConfigStructure(req.DefaultSharedConfig); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_shared_config", err.Error())
		return
	}
	if err := validateAndAttachDynamicToolsForUser(DB, actingUser, req.DefaultSharedConfig); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_dynamic_tools", err.Error())
		return
	}
	if err := validateAndAttachMCPIntegrationsForUser(DB, actingUser, req.DefaultSharedConfig); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_mcp_integrations", err.Error())
		return
	}

	password := req.Password
	var generatedPassword *string
	if strings.TrimSpace(password) == "" {
		generated, err := randomPassword()
		if err != nil {
			writeBotAPIError(w, http.StatusInternalServerError, "failed_to_generate_password", "Failed to generate password")
			return
		}
		password = generated
		generatedPassword = &generated
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_hash_password", "Failed to hash password")
		return
	}

	configJSON, err := json.Marshal(req.DefaultSharedConfig)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_shared_config", "default_shared_config must be a valid JSON object")
		return
	}

	var runtime database.BotRuntimeConfig
	err = DB.Transaction(func(tx *gorm.DB) error {
		// Resolve the handle inside the transaction so the uniqueness check and
		// the insert see the same snapshot (ci#1158).
		botUsername, usernameErr := database.EnsureUniqueUsername(tx, usernameSource)
		if usernameErr != nil {
			return fmt.Errorf("%w: %v", errBotUsername, usernameErr)
		}
		botUser := database.User{
			Name:         req.Name,
			Username:     botUsername,
			Email:        fmt.Sprintf("bot-%s@bot.local", uuid.NewString()),
			PasswordHash: string(hashedPassword),
			ContactToken: uuid.NewString(),
			IsAutomated:  true,
		}
		if err := tx.Create(&botUser).Error; err != nil {
			return err
		}

		isPublic := false
		// The public-visibility privilege stays on the raw session principal
		// (least privilege); only ownership follows the acting user.
		if user.IsAdmin {
			isPublic = req.IsPublic
		}

		runtime = database.BotRuntimeConfig{
			BotUserId:           botUser.ID,
			OwnerUserId:         actingUser.ID,
			Name:                req.Name,
			Description:         req.Description,
			DefaultSharedConfig: database.JSONRaw(configJSON),
			IsPublic:            isPublic,
			IsActive:            true,
		}
		if err := tx.Create(&runtime).Error; err != nil {
			return err
		}
		if err := database.EnsureBotRuntimeOwner(tx, runtime.ID, actingUser.ID); err != nil {
			return err
		}

		if err := ensureContactAndDirectChat(tx, *actingUser, botUser); err != nil {
			return err
		}

		if err := msgmate.CreateOrUpdateBotProfile(tx, botUser); err != nil {
			return err
		}

		return tx.Preload("BotUser").Preload("OwnerUser").First(&runtime, runtime.ID).Error
	})
	if err != nil {
		errText := strings.ToLower(err.Error())
		if errors.Is(err, errBotUsername) {
			writeBotAPIError(w, http.StatusInternalServerError, "failed_to_generate_username", "Failed to generate bot username")
			return
		}
		// A username unique-index violation means another request took the
		// derived handle between the check and the insert (ci#1158); report it
		// as a retryable conflict instead of the opaque generic 500.
		if strings.Contains(errText, "users.username") {
			writeBotAPIError(w, http.StatusConflict, "bot_username_taken", "bot username already taken, please retry")
			return
		}
		if strings.Contains(errText, "idx_bot_owner_name") || strings.Contains(errText, "duplicate") {
			writeBotAPIError(w, http.StatusConflict, "bot_name_already_exists", "bot name already exists for owner")
			return
		}
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_create_bot", "Failed to create bot")
		return
	}

	var responsePassword *string
	if user.IsAdmin {
		responsePassword = generatedPassword
	}

	_ = apierror.WriteJSON(w, http.StatusOK, CreateBotResponse{Bot: toDTO(runtime), GeneratedPassword: responsePassword})
}

// List bots
// @Summary      List bots
// @Description  List owner bots, optionally including public bots from other owners
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        page query int false "Page number" default(1)
// @Param        limit query int false "Page size" default(40)
// @Param        include_public query bool false "Include public bots"
// @Success      200 {object} bots.ListedBotsPage
// @Router       /api/v1/bots/list [get]
func (h *BotsHandler) List(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}

	actingUser, actingErr := resolveActingUser(DB, user)
	if actingErr != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	page, limit := parsePagination(r, 40)
	includePublic := parseBoolQuery(r.URL.Query().Get("include_public"))

	// ci#824: an automated (bot) session owns no runtime itself, so the list is
	// scoped to the acting user (the runtime owner) instead of the raw principal.
	ownedIDs := runtimeIDsOwnedByUserSubquery(DB, actingUser.ID)
	query := DB.Model(&database.BotRuntimeConfig{}).
		Where("is_active = ? AND id IN (?)", true, ownedIDs)
	if includePublic {
		query = query.Or("is_active = ? AND is_public = ? AND id NOT IN (?)", true, true, ownedIDs)
	}

	var totalRows int64
	if err := query.Count(&totalRows).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_count_bots", "Failed to count bots")
		return
	}

	totalPages := 0
	if limit > 0 {
		totalPages = int((totalRows + int64(limit) - 1) / int64(limit))
	}

	var rows []database.BotRuntimeConfig
	if err := query.Preload("BotUser").
		Preload("OwnerUser").
		Offset((page - 1) * limit).
		Limit(limit).
		Order("id desc").
		Find(&rows).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_list_bots", "Failed to list bots")
		return
	}

	items := make([]BotDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, toDTO(row))
	}

	_ = apierror.WriteJSON(w, http.StatusOK, ListedBotsPage{Limit: limit, Page: page, TotalPages: totalPages, Rows: items})
}

// Get bot
// @Summary      Get bot
// @Description  Get a bot by UUID or owner-scoped name
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        identifier path string true "Bot UUID or owner-scoped name"
// @Success      200 {object} bots.BotDTO
// @Failure      404 {string} string "Bot not found"
// @Router       /api/v1/bots/{identifier} [get]
func (h *BotsHandler) Get(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}

	identifier := strings.TrimSpace(r.PathValue("identifier"))
	// ci#824: resolve the acting user first, so an automated (bot) session reads
	// the runtime owned by its owner instead of 404ing on the raw principal.
	actingUser, actingErr := resolveActingUser(DB, user)
	if actingErr != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}
	runtime, err := resolveReadableBot(DB, actingUser, identifier)
	if err != nil {
		if errors.Is(err, errAmbiguousIdentifier) {
			writeBotAPIError(w, http.StatusConflict, "ambiguous_bot_identifier", "ambiguous bot identifier")
			return
		}
		writeBotAPIError(w, http.StatusNotFound, "bot_not_found", "Bot not found")
		return
	}

	_ = apierror.WriteJSON(w, http.StatusOK, toDTO(runtime))
}

// Update bot
// @Summary      Update bot
// @Description  Update owner bot metadata and runtime defaults
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        identifier path string true "Bot UUID or owner-scoped name"
// @Param        request body bots.UpdateBotRequest true "Bot patch request"
// @Success      200 {object} bots.BotDTO
// @Failure      404 {string} string "Bot not found"
// @Router       /api/v1/bots/{identifier} [patch]
func (h *BotsHandler) Update(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}

	// Write paths resolve the acting user too (ci#824 follow-up): an automated
	// (bot) session owns no bot_runtime_owners row itself — its fleet belongs to
	// the runtime owner — so scoping by the raw principal 404s on a bot that
	// genuinely exists. For a human session resolveActingUser is a no-op.
	actingUser, err := resolveActingUser(DB, user)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	identifier := strings.TrimSpace(r.PathValue("identifier"))
	runtime, err := resolveOwnedBot(DB, actingUser, identifier)
	if err != nil {
		if errors.Is(err, errAmbiguousIdentifier) {
			writeBotAPIError(w, http.StatusConflict, "ambiguous_bot_identifier", "ambiguous bot identifier")
			return
		}
		writeBotAPIError(w, http.StatusNotFound, "bot_not_found", "Bot not found")
		return
	}

	var req UpdateBotRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	if req.DefaultSharedConfig != nil {
		req.DefaultSharedConfig, _ = toolinitsecret.PreserveRedactedValues(
			req.DefaultSharedConfig,
			decodeSharedConfig(runtime.DefaultSharedConfig),
		).(map[string]interface{})
		defaultsAppliedConfig, defaultsErr := applyIntegrationDefaultsForUser(DB, actingUser, req.DefaultSharedConfig)
		if defaultsErr != nil {
			writeBotAPIError(w, http.StatusInternalServerError, "failed_to_apply_shared_config_defaults", "Failed to apply integration shared config defaults")
			return
		}
		req.DefaultSharedConfig = defaultsAppliedConfig
		if err := validateSharedConfigStructure(req.DefaultSharedConfig); err != nil {
			writeBotAPIError(w, http.StatusBadRequest, "invalid_shared_config", err.Error())
			return
		}
		if err := validateAndAttachDynamicToolsForUser(DB, actingUser, req.DefaultSharedConfig); err != nil {
			writeBotAPIError(w, http.StatusBadRequest, "invalid_dynamic_tools", err.Error())
			return
		}
		if err := validateAndAttachMCPIntegrationsForUser(DB, actingUser, req.DefaultSharedConfig); err != nil {
			writeBotAPIError(w, http.StatusBadRequest, "invalid_mcp_integrations", err.Error())
			return
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		updates := map[string]interface{}{}
		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" {
				return fmt.Errorf("name cannot be empty")
			}
			updates["name"] = name
			if err := tx.Model(&database.User{}).Where("id = ?", runtime.BotUserId).Update("name", name).Error; err != nil {
				return err
			}
		}
		if req.Description != nil {
			updates["description"] = *req.Description
		}
		if req.DefaultSharedConfig != nil {
			configJSON, err := json.Marshal(req.DefaultSharedConfig)
			if err != nil {
				return err
			}
			updates["default_shared_config"] = configJSON
		}
		if req.IsPublic != nil {
			updates["is_public"] = *req.IsPublic
		}
		if req.IsActive != nil {
			updates["is_active"] = *req.IsActive
		}
		if len(updates) > 0 {
			if err := tx.Model(&runtime).Updates(updates).Error; err != nil {
				return err
			}
		}
		return tx.Preload("BotUser").Preload("OwnerUser").First(&runtime, runtime.ID).Error
	})
	if err != nil {
		errText := strings.ToLower(err.Error())
		if strings.Contains(errText, "name cannot be empty") {
			writeBotAPIError(w, http.StatusBadRequest, "name_cannot_be_empty", err.Error())
			return
		}
		if strings.Contains(errText, "idx_bot_owner_name") || strings.Contains(errText, "duplicate") {
			writeBotAPIError(w, http.StatusConflict, "bot_name_already_exists", "bot name already exists for owner")
			return
		}
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_update_bot", "Failed to update bot")
		return
	}

	_ = apierror.WriteJSON(w, http.StatusOK, toDTO(runtime))
}

// Save bot config
// @Summary      Save bot config
// @Description  Replace bot default_shared_config after strict structure validation
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        identifier path string true "Bot UUID, owner-scoped name, or bot username"
// @Param        request body map[string]interface{} true "Full default_shared_config JSON"
// @Success      200 {object} bots.BotDTO
// @Failure      400 {string} string "Invalid config"
// @Failure      404 {string} string "Bot not found"
// @Router       /api/v1/bots/{identifier}/config [put]
func (h *BotsHandler) SaveConfig(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}

	// Same acting-user resolution as Update (ci#824 follow-up).
	actingUser, err := resolveActingUser(DB, user)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	identifier := strings.TrimSpace(r.PathValue("identifier"))
	runtime, err := resolveOwnedBot(DB, actingUser, identifier)
	if err != nil {
		if errors.Is(err, errAmbiguousIdentifier) {
			writeBotAPIError(w, http.StatusConflict, "ambiguous_bot_identifier", "ambiguous bot identifier")
			return
		}
		writeBotAPIError(w, http.StatusNotFound, "bot_not_found", "Bot not found")
		return
	}

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	config := map[string]interface{}{}
	if err := decoder.Decode(&config); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	config, _ = toolinitsecret.PreserveRedactedValues(config, decodeSharedConfig(runtime.DefaultSharedConfig)).(map[string]interface{})
	defaultsAppliedConfig, defaultsErr := applyIntegrationDefaultsForUser(DB, actingUser, config)
	if defaultsErr != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_apply_shared_config_defaults", "Failed to apply integration shared config defaults")
		return
	}
	config = defaultsAppliedConfig
	if err := validateSharedConfigStructure(config); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_shared_config", err.Error())
		return
	}
	if err := validateAndAttachDynamicToolsForUser(DB, actingUser, config); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_dynamic_tools", err.Error())
		return
	}
	if err := validateAndAttachMCPIntegrationsForUser(DB, actingUser, config); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_mcp_integrations", err.Error())
		return
	}

	configJSON, err := json.Marshal(config)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "failed_to_encode_config", "Failed to encode config")
		return
	}

	if err := DB.Model(&runtime).Update("default_shared_config", database.JSONRaw(configJSON)).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_save_bot_config", "Failed to save bot config")
		return
	}
	if err := DB.Preload("BotUser").Preload("OwnerUser").First(&runtime, runtime.ID).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_load_bot", "Failed to load bot")
		return
	}

	_ = apierror.WriteJSON(w, http.StatusOK, toDTO(runtime))
}

// Delete bot
// @Summary      Delete bot
// @Description  Soft-disable a bot
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        identifier path string true "Bot UUID or owner-scoped name"
// @Success      200 {object} bots.BotDTO
// @Failure      404 {string} string "Bot not found"
// @Router       /api/v1/bots/{identifier} [delete]
func (h *BotsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "database_unavailable", "Unable to get database or user")
		return
	}

	// Same acting-user resolution as Update/SaveConfig (ci#824 follow-up).
	actingUser, err := resolveActingUser(DB, user)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "acting_user_unresolved", "Unable to resolve acting user")
		return
	}

	identifier := strings.TrimSpace(r.PathValue("identifier"))
	runtime, err := resolveOwnedBot(DB, actingUser, identifier)
	if err != nil {
		if errors.Is(err, errAmbiguousIdentifier) {
			writeBotAPIError(w, http.StatusConflict, "ambiguous_bot_identifier", "ambiguous bot identifier")
			return
		}
		writeBotAPIError(w, http.StatusNotFound, "bot_not_found", "Bot not found")
		return
	}

	if err := DB.Model(&runtime).Update("is_active", false).Error; err != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_delete_bot", "Failed to delete bot")
		return
	}
	runtime.IsActive = false

	_ = apierror.WriteJSON(w, http.StatusOK, toDTO(runtime))
}

// Create bot interaction
// @Summary      Create bot interaction
// @Description  Create an interaction chat for the specified bot using default config + overrides
// @Tags         bots
// @Accept       json
// @Produce      json
// @Security     SessionAuth
// @Param        identifier path string true "Bot UUID or owner-scoped name"
// @Param        request body bots.CreateBotInteractionRequest true "Interaction request"
// @Success      200 {object} bots.BotInteractionResponse
// @Failure      404 {string} string "Bot not found"
// @Router       /api/v1/bots/{identifier}/interactions [post]
func (h *BotsHandler) CreateInteraction(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "unable_to_get_database_or_user", "Unable to get database or user")
		return
	}
	queueClient, clientErr := util.GetAsynqClient(r)
	queueInspector, inspectorErr := util.GetAsynqInspector(r)
	if clientErr != nil || inspectorErr != nil {
		writeBotAPIError(w, http.StatusInternalServerError, "unable_to_access_async_queue", "Unable to access async queue")
		return
	}

	identifier := strings.TrimSpace(r.PathValue("identifier"))
	// ci#824: an automated (bot) session resolves the bot through its owner and
	// the interaction is created for that acting user.
	actingUser, actingErr := resolveActingUser(DB, user)
	if actingErr != nil {
		writeBotAPIError(w, http.StatusBadRequest, "unable_to_resolve_acting_user", "Unable to resolve acting user")
		return
	}
	runtime, err := resolveReadableBot(DB, actingUser, identifier)
	if err != nil {
		if errors.Is(err, errAmbiguousIdentifier) {
			writeBotAPIError(w, http.StatusConflict, "ambiguous_bot_identifier", "ambiguous bot identifier")
			return
		}
		writeBotAPIError(w, http.StatusNotFound, "bot_not_found", "Bot not found")
		return
	}

	var req CreateBotInteractionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBotAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON")
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		writeBotAPIError(w, http.StatusBadRequest, "message_is_required", "message is required")
		return
	}

	response, err := createBotInteraction(DB, queueClient, queueInspector, actingUser, runtime, req, requestBaseURL(r))
	if err != nil {
		writeCreateInteractionError(w, err)
		return
	}

	_ = apierror.WriteJSON(w, http.StatusOK, response)
}

// errInteractionMessageRequired is returned by createBotInteraction when the
// interaction carries no first message. Callers map it to HTTP 400.
var errInteractionMessageRequired = errors.New("message is required")

// createBotInteraction is the reusable core of POST /bots/{identifier}/interactions.
// It builds the effective shared config, creates the interaction chat with its
// first message (owner-scoped via actingUser), optionally gates it behind a
// confirmation widget and enqueues the bot reply. It is shared by the
// user-facing handler and the trusted agent-dispatch surface so both create
// interactions through one code path.
func createBotInteraction(
	DB *gorm.DB,
	queueClient *asynq.Client,
	queueInspector *asynq.Inspector,
	actingUser *database.User,
	runtime database.BotRuntimeConfig,
	req CreateBotInteractionRequest,
	baseURL string,
) (BotInteractionResponse, error) {
	if actingUser == nil {
		return BotInteractionResponse{}, errors.New("acting user is required")
	}
	if strings.TrimSpace(req.Message) == "" {
		return BotInteractionResponse{}, errInteractionMessageRequired
	}

	effectiveConfig := decodeSharedConfig(runtime.DefaultSharedConfig)
	effectiveConfig, overridesErr := applyInteractionConfigOverridesChecked(effectiveConfig, req.ConfigOverrides, req.ToolInit)
	if overridesErr != nil {
		// ci#1192: a per-interaction `coder_select_workspace` override that
		// contradicts the bot's own selector mode (or is not an object) is
		// refused instead of silently winning.
		return BotInteractionResponse{}, fmt.Errorf("invalid interaction config override: %w", overridesErr)
	}
	// A bot may default every interaction to require explicit user confirmation
	// via default_shared_config.require_confirmation (eg CI/coding bots that must
	// never start work without an approval). An explicit request field asking for
	// confirmation always wins; the config key is consumed here so it is not
	// forwarded to the chat backend as shared config.
	requireConfirmation := req.RequireConfirmation || consumeRequireConfirmationDefault(effectiveConfig)
	// The management-scope declaration is a bot-only key consumed here too so it
	// is never forwarded to the chat backend as shared config (ci#540 follow-up).
	consumeAgentScopeTagsDefault(effectiveConfig)
	withDefaultsConfig, defaultsErr := applyIntegrationDefaultsForUser(DB, actingUser, effectiveConfig)
	if defaultsErr != nil {
		return BotInteractionResponse{}, fmt.Errorf("failed to apply integration shared config defaults: %w", defaultsErr)
	}
	effectiveConfig = withDefaultsConfig
	// ci#819 part B: a tool whose init-requiring handshake has not been stored
	// (tool_init.<tool>) cannot run, and the *agent* used to spend its first turn
	// calling the initialiser itself (eg coder_select_workspace before the first
	// coder_bash). The chat-start hook seeds tool_init for every configured
	// init-requiring tool that has a derivable default (the dispatch `repo:` /
	// `branch:` tags, else an explicit config repo) so the tool is usable from the
	// first call. A selection the caller pinned already wins, anything not
	// resolvable is left to the agent, and a non-coder config is untouched.
	//
	// It runs *before* the tools/tool_init validation below, which rejects a
	// config that omits the init payload of a RequiresInit tool: seeding first is
	// what makes such a dispatch valid at all.
	if toolNames, err := collectToolNames(effectiveConfig["tools"]); err == nil {
		effectiveConfig, _ = agentdefaults.ApplyAgentInteractionDefaults(effectiveConfig, toolNames, req.Tags, req.ToolInit, req.ConfigOverrides)
	}
	// ci#1049: bind the server-owned tool-init pins from the dispatch trigger
	// (`repo:`/`issue:` tags, else the post-action repo/number) and grant the
	// pinned write tool only when such a pin exists. The reserved section is
	// stamped after every caller-influenced config step, so no dispatch can
	// choose (or suppress) the target of a granted write tool; without a
	// trigger-derived target nothing is pinned and the tool is not granted.
	effectiveConfig = applyInteractionToolInitPins(effectiveConfig, req.Tags)
	// ci#1189 step 2: merge the role catalog (msgmate.RoleToolGrants) into the
	// tool selection, so a role bot never runs without the read, result and
	// handoff tools its role requires. The role is read from the *stored* bot
	// config only - a per-interaction config override must never be able to
	// grant a role (and with it GitHub write / dispatch capability) to a bot
	// that was not configured with it. A bot without a role is unchanged.
	effectiveConfig = applyRoleToolGrants(effectiveConfig, botRoleFromConfig(decodeSharedConfig(runtime.DefaultSharedConfig)))
	if err := validateAndAttachDynamicToolsForUser(DB, actingUser, effectiveConfig); err != nil {
		return BotInteractionResponse{}, &interactionConfigError{message: configValidationMessage(toolInitStagePrefix, err)}
	}
	if err := validateAndAttachMCPIntegrationsForUser(DB, actingUser, effectiveConfig); err != nil {
		return BotInteractionResponse{}, &interactionConfigError{message: configValidationMessage(integrationsStagePrefix, err)}
	}
	// ci#709: the *chat* records the tool-call budget it was created with, so
	// the budget survives a re-attach / re-provision and is reported as
	// structured state. The bot's default shared config stays the live source,
	// so a later cap raise still reaches this interaction.
	effectiveConfig = toolbudget.WithToolCallBudgetSnapshot(effectiveConfig, time.Now())
	configJSON, err := json.Marshal(effectiveConfig)
	if err != nil {
		return BotInteractionResponse{}, &interactionConfigError{message: "failed to process config"}
	}

	// ci#1760 ordering: when the config declares an interaction_start pipeline,
	// the first human message is held hidden until the startup rows exist so the
	// startup tool calls/results are the first messages of the interaction. The
	// confirmation gate defers the whole reply and keeps its existing flow.
	deferForInteractionStart := !requireConfirmation && chats.ShouldDeferMessageForInteractionStart(DB, 0, effectiveConfig, actingUser.IsAutomated, true)

	// ci#650: a native coder interaction additionally carries a per-bot and a
	// per-repo tag (mirroring the opencode integration's single tag), so coder
	// chats can be grouped per bot/repo and filtered by `tags=repo:<owner/name>`.
	// Non-coder bots keep exactly the tags their caller asked for.
	// ci#650: the coder integration adds a per-bot and a per-repo tag so coder
	// interactions can be grouped/filtered; a non-coder bot keeps exactly the
	// tags its caller asked for.
	interactionTags := req.Tags
	if t, ok := agentdefaults.ApplyAgentInteractionTags(effectiveConfig, botDisplayName(runtime), req.Tags); ok {
		interactionTags = t
	}
	tags := database.NormalizeChatTags(interactionTags)
	var chat database.Chat
	var message database.Message
	var share database.SharedChatInstance
	err = DB.Transaction(func(tx *gorm.DB) error {
		if actingUser.ID < runtime.BotUserId {
			chat = database.Chat{User1Id: actingUser.ID, User2Id: runtime.BotUserId, ChatType: "interaction", Tags: tags}
		} else {
			chat = database.Chat{User1Id: runtime.BotUserId, User2Id: actingUser.ID, ChatType: "interaction", Tags: tags}
		}
		if err := tx.Create(&chat).Error; err != nil {
			return err
		}

		sharedConfig := database.SharedChatConfig{ChatId: chat.ID, ConfigData: configJSON}
		if err := tx.Create(&sharedConfig).Error; err != nil {
			return err
		}
		if err := tx.Model(&chat).Update("shared_config_id", sharedConfig.ID).Error; err != nil {
			return err
		}

		message = database.Message{
			ChatId:     chat.ID,
			SenderId:   actingUser.ID,
			ReceiverId: runtime.BotUserId,
			Text:       &req.Message,
		}
		if len(req.Attachments) > 0 {
			chatAttachments := make([]chats.FileAttachment, len(req.Attachments))
			for i, attachment := range req.Attachments {
				chatAttachments[i] = chats.FileAttachment{
					FileID:      attachment.FileID,
					DisplayName: attachment.DisplayName,
				}
			}
			enriched, attachErr := chats.EnrichAndShareAttachments(tx, actingUser.ID, runtime.BotUserId, chatAttachments)
			if attachErr != nil {
				return attachErr
			}
			metaBytes, marshalErr := json.Marshal(map[string]interface{}{"attachments": enriched})
			if marshalErr != nil {
				return marshalErr
			}
			message.MetaData = database.JSONRaw(metaBytes)
		}
		if deferForInteractionStart {
			if markErr := chats.MarkMessageInteractionStartPending(&message); markErr != nil {
				return markErr
			}
		}
		if err := tx.Create(&message).Error; err != nil {
			return err
		}
		if deferForInteractionStart {
			// Hold the user message hidden until interaction_start completes; the
			// worker promotes it with a timestamp after the startup rows.
			if err := tx.Delete(&message).Error; err != nil {
				return err
			}
		} else {
			latestMessageID := message.ID
			if requireConfirmation {
				confirmation, confirmErr := chats.BuildInteractionConfirmationMessage(
					tx,
					chat,
					runtime.BotUserId,
					actingUser.ID,
					runtime.UUID,
					message,
					"Start coding interaction?",
					"The bot interaction was created and is waiting for your confirmation. Approve to start it, or reject to cancel.",
				)
				if confirmErr != nil {
					return confirmErr
				}
				latestMessageID = confirmation.ID
			}
			if err := tx.Model(&chat).Update("latest_message_id", latestMessageID).Error; err != nil {
				return err
			}
		}

		if req.AutoShare {
			createdShare, shareErr := ensureOwnedChatShare(tx, chat.ID, actingUser.ID)
			if shareErr != nil {
				return shareErr
			}
			share = createdShare
		}
		return nil
	})
	if err != nil {
		return BotInteractionResponse{}, err
	}

	if !requireConfirmation {
		payload := workqueue.BotReplyPayload{
			ChatUUID:    chat.UUID,
			MessageUUID: message.UUID,
			BotUserID:   runtime.BotUserId,
		}
		var enqueueErr error
		if deferForInteractionStart {
			_, enqueueErr = workqueue.EnqueueBotReplyForPendingStartup(queueClient, queueInspector, payload)
		} else {
			_, enqueueErr = workqueue.EnqueueBotReply(queueClient, queueInspector, payload)
		}
		if enqueueErr != nil {
			return BotInteractionResponse{}, fmt.Errorf("failed to enqueue bot reply: %w", enqueueErr)
		}
	}

	// Let integrations react as soon as the interaction exists (chat labelling
	// starts immediately instead of waiting for the periodic scan). The chat is
	// re-read with its participants so the event carries the human/agent split.
	var eventChat database.Chat
	if DB.Preload("User1").Preload("User2").First(&eventChat, chat.ID).Error == nil {
		interactionevents.EmitChatInteractionStarted(context.Background(), DB, eventChat)
	}
	response := BotInteractionResponse{ChatUUID: chat.UUID, RequiresConfirmation: requireConfirmation}
	if req.AutoShare {
		response.ChatShareUUID = share.ChatShareUUID
		response.ChatShare = &BotInteractionChatShare{
			ChatUUID:      chat.UUID,
			ChatShareUUID: share.ChatShareUUID,
		}
		if baseURL != "" {
			response.SharedInteractionURL = baseURL + "/interaction/" + share.ChatShareUUID
		}
	}
	return response, nil
}

// interactionConfigError marks a client-supplied config/tool_init problem so the
// HTTP layer can answer 400 instead of 500.
type interactionConfigError struct{ message string }

func (e *interactionConfigError) Error() string { return e.message }

// Stage labels for the client-supplied config rejections a create-interaction
// request can hit. They name the part of the config that failed, so the caller
// does not have to guess from a bare validator message.
const (
	toolInitStagePrefix     = "invalid tools/tool_init"
	integrationsStagePrefix = "invalid integrations"
	// infraStageDetail is the client-facing label for a backend-internal failure
	// (database, async queue, dispatch backend, ...). It is attached as a detail
	// string rather than as a raw error message, so the response points at the
	// failing stage without leaking internal detail.
	infraStageDetail = "backend interaction service unavailable (check logs for <correlation>; retry)"
)

// innerStageMarkers are the stage labels a validator may already carry itself.
// validateAndAttachDynamicToolsForUser wraps its failure as
// "default_shared_config invalid tools/tool_init: <detail>", and the
// create-interaction envelope wrapped that once more, so the canary read
//
//	invalid tools/tool_init: default_shared_config invalid tools/tool_init: missing tool_init for required tool "coder_select_workspace"
//
// — the same failure named twice, truncated in CI logs. Each marker is paired
// with the message to report instead: the inner wrap's field context
// ("default_shared_config ...") is kept, the envelope's own label is applied
// exactly once (open-chat-go-ci#865).
var innerStageMarkers = []struct {
	marker   string
	reshaped string
}{
	{"default_shared_config " + toolInitStagePrefix, toolInitStagePrefix + " in default_shared_config"},
}

// configValidationMessage builds the client-facing message for a rejected
// config stage, collapsing a stage label the validator already applied instead
// of prefixing it a second time. An error that already leads with the stage
// label is passed through untouched, so the helper is idempotent.
func configValidationMessage(stagePrefix string, err error) string {
	if err == nil {
		return stagePrefix
	}
	detail := err.Error()
	for _, inner := range innerStageMarkers {
		idx := strings.Index(detail, inner.marker)
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(detail[idx+len(inner.marker):], ":"))
		detail = inner.reshaped
		if rest != "" {
			detail += ": " + rest
		}
	}
	if strings.HasPrefix(detail, stagePrefix) {
		return detail
	}
	return stagePrefix + ": " + detail
}

// writeCreateInteractionError maps a createBotInteraction error to the same HTTP
// responses the original CreateInteraction handler produced.
func writeCreateInteractionError(w http.ResponseWriter, err error) {
	var configErr *interactionConfigError
	switch {
	case errors.Is(err, errInteractionMessageRequired):
		writeBotAPIError(w, http.StatusBadRequest, "message_is_required", "message is required")
	case errors.As(err, &configErr):
		writeBotAPIError(w, http.StatusBadRequest, "invalid_interaction_config", configErr.message)
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeBotAPIError(w, http.StatusBadRequest, "invalid_file_attachment", "Invalid file attachment")
	case errors.Is(err, chats.ErrAttachmentNotOwned):
		writeBotAPIError(w, http.StatusForbidden, "access_denied_to_file_attachment", "Access denied to file attachment")
	default:
		// ci#865: the generic 500 body carries no detail, so the Live Runtime
		// Canary only reported "create-interaction failed after retries" with an
		// empty body. Log the underlying error server-side so the next canary
		// run names the actual cause; the client body names the failing stage
		// (backend service) and asks for a retry instead of echoing the detail.
		logging.Errorf("create interaction failed: %v", err)
		writeBotAPIError(w, http.StatusInternalServerError, "failed_to_create_interaction", infraStageDetail)
	}
}

// requireConfirmationConfigKey is the default_shared_config key that makes a bot
// gate every interaction behind an explicit user confirmation.
const requireConfirmationConfigKey = "require_confirmation"

// consumeRequireConfirmationDefault reads (and removes) the
// default_shared_config.require_confirmation flag. The key is removed so it is
// never forwarded to the chat backend as shared config. Accepts a JSON boolean
// or a string parseable as one (bootstrap YAML configs are sometimes quoted).
func consumeRequireConfirmationDefault(config map[string]interface{}) bool {
	if config == nil {
		return false
	}
	raw, ok := config[requireConfirmationConfigKey]
	if !ok {
		return false
	}
	delete(config, requireConfirmationConfigKey)
	switch value := raw.(type) {
	case bool:
		return value
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(value))
		return err == nil && parsed
	default:
		return false
	}
}

// consumeAgentScopeTagsDefault removes the default_shared_config.agent_scope_tags
// key so a bot's management-scope declaration is never forwarded to the chat
// backend as shared config. The key only governs the trusted /api/v1/agents
// management gate (ci#540 follow-up).
func consumeAgentScopeTagsDefault(config map[string]interface{}) {
	if config == nil {
		return
	}
	delete(config, agentScopeTagsConfigKey)
}
