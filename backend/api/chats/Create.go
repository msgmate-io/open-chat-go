package chats

import (
	"backend/chatstate"
	"backend/database"
	"backend/interactionevents"
	"backend/server/util"
	"backend/sharecensor"
	"backend/workqueue"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	restapitoolintegration "git.msgmate.io/open-chat/open-chat-go-rest-api-tool-integration"
	toolinterface "git.msgmate.io/open-chat/open-chat-go-tool-interface/toolinterface"
	"gorm.io/gorm"

	"backend/agentdefaults"
	"backend/logging"
	"backend/toolbudget"
	"backend/toolinitsecret"
)

// applySharedConfigDefaults merges the compiled-in integrations' shared-config
// defaults and then the native coder's default-ON auto-consolidation block
// (ci#653), so a native `msgmate_coder` agent consolidates its own ready PRs
// unless the agent (or the deployment kill switch) switches it off. An explicit
// per-agent value always wins; a non-coder config is never touched.
//
// It also promotes an explicit `agent_dispatch.autonomous` request into the
// `coder_interaction: autonomous` contract (ci#506), so an interaction created
// for a headless dispatched agent never parks on a per-action confirmation, and
// records the per-chat tool-call budget snapshot (ci#709) in the config this
// chat is created with, so the budget a chat was started with survives a
// re-attach and a re-provision and stays inspectable as structured state
// instead of only appearing in an abort error.
func applySharedConfigDefaults(config map[string]interface{}) map[string]interface{} {
	// A stored `tools: []` means "not configured" (ci#617): drop the key so the
	// integration defaults fill the full coder tool set instead of being
	// suppressed by the empty list.
	withDefaults := extiface.ApplySharedConfigDefaults(agentdefaults.DropEmptyTools(config))
	// The coder integration owns the agent defaults (auto-consolidation ci#653,
	// dev-agent hive-mind ci#757, autonomous confirmation ci#506).
	withAgent, _ := agentdefaults.ApplyAgentDefaults(withDefaults)
	// A tool_init entry for a compiled-in integration tool implicitly enables
	// that tool on the bot-interaction path (ci#819). This direct chat-creation
	// path must apply the same rule, otherwise a bot configured with a
	// per-tool default such as tool_init.git_repo_index_read.repository_name
	// silently drops the tool from the model's tool list when the chat is
	// started from the composer instead of through /bots/{id}/interactions.
	withAgent = enableStaticToolsReferencedByToolInit(withAgent)
	// ci#709: record the per-chat tool-call budget snapshot so the budget a chat
	// was started with survives a re-attach and a re-provision and stays
	// inspectable as structured state.
	return toolbudget.WithToolCallBudgetSnapshot(withAgent, time.Now())
}

// enableStaticToolsReferencedByToolInit appends tools named by
// default_shared_config.tool_init keys to the configured tool list when they
// resolve to a compiled-in integration tool. Unknown keys are left alone here;
// bot validation still reports them on the interaction path. The input map is
// mutated in place and returned for convenience.
func enableStaticToolsReferencedByToolInit(config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return nil
	}
	knownExternal := map[string]struct{}{}
	for _, def := range toolinterface.List() {
		if name := strings.TrimSpace(def.Name); name != "" {
			knownExternal[name] = struct{}{}
		}
	}
	return enableToolsReferencedByToolInit(config, func(name string) bool {
		_, ok := knownExternal[name]
		return ok
	})
}

// enableToolsReferencedByToolInit is the resolver-parameterised helper shared
// by the chat-creation path and its unit tests.
func enableToolsReferencedByToolInit(config map[string]interface{}, available func(string) bool) map[string]interface{} {
	if config == nil || available == nil {
		return config
	}
	toolInit, ok := config["tool_init"].(map[string]interface{})
	if !ok || len(toolInit) == 0 {
		return config
	}
	configured := configuredToolNameSet(config["tools"])
	for key := range toolInit {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		actual := normalizeToolInitKey(trimmed)
		if actual == "" || configured[trimmed] || configured[actual] {
			continue
		}
		if !available(actual) {
			continue
		}
		config["tools"] = appendConfiguredTool(config["tools"], trimmed)
		configured[trimmed] = true
		configured[actual] = true
	}
	return config
}

func normalizeToolInitKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if strings.HasPrefix(trimmed, "interaction_start:") || strings.HasPrefix(trimmed, "interaction_complete:") {
		if parts := strings.SplitN(trimmed, ":", 2); len(parts) == 2 {
			return strings.TrimSpace(parts[1])
		}
	}
	return trimmed
}

func configuredToolNameSet(toolsRaw interface{}) map[string]bool {
	out := map[string]bool{}
	switch typed := toolsRaw.(type) {
	case []string:
		for _, name := range typed {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				out[trimmed] = true
			}
		}
	case []interface{}:
		for _, raw := range typed {
			if name, ok := raw.(string); ok {
				if trimmed := strings.TrimSpace(name); trimmed != "" {
					out[trimmed] = true
				}
			}
		}
	}
	return out
}

func appendConfiguredTool(toolsRaw interface{}, name string) interface{} {
	switch typed := toolsRaw.(type) {
	case nil:
		return []interface{}{name}
	case []string:
		return append(append([]string(nil), typed...), name)
	case []interface{}:
		return append(append([]interface{}(nil), typed...), name)
	default:
		return toolsRaw
	}
}

// TODO: should also supply user Id
type CreateChat struct {
	ContactToken string                 `json:"contact_token"`
	FirstMessage string                 `json:"first_message"`
	Attachments  []FileAttachment       `json:"attachments,omitempty"`
	SharedConfig map[string]interface{} `json:"shared_config,omitempty"`
	ChatType     string                 `json:"chat_type,omitempty"`
	AutoShare    bool                   `json:"auto_share,omitempty"`
	Tags         []string               `json:"tags,omitempty"`
}

func mergeJSONMaps(base map[string]interface{}, overrides map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overrides {
		if baseMap, ok := out[k].(map[string]interface{}); ok {
			if overrideMap, ok := v.(map[string]interface{}); ok {
				out[k] = mergeJSONMaps(baseMap, overrideMap)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func applyModelConfigBindingForUser(DB *gorm.DB, ownerUserID uint, config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return nil
	}
	if configuredBackend, _ := config["backend"].(string); strings.EqualFold(strings.TrimSpace(configuredBackend), "testbackend") {
		return config
	}
	// External chat backends (eg opencode, selected via the chat_backend key)
	// own model routing themselves; the model key is passed through to them and
	// must not be rewritten from the default LLM model configs.
	if chatBackend, _ := config[chatstate.ChatBackendKey].(string); strings.TrimSpace(chatBackend) != "" {
		return config
	}
	if endpoint, _ := config["endpoint"].(string); strings.Contains(strings.ToLower(strings.TrimSpace(endpoint)), "testbackend.local") {
		return config
	}
	modelID, _ := config["model"].(string)
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return config
	}

	var modelCfg database.ModelConfig
	err := DB.Where("owner_user_id = ? AND model_id = ?", ownerUserID, modelID).Order("id desc").First(&modelCfg).Error
	if err != nil {
		err = DB.Where("owner_user_id IS NULL AND model_id = ?", modelID).Order("id desc").First(&modelCfg).Error
		if err != nil {
			return config
		}
	}

	cfgData := map[string]interface{}{}
	if len(modelCfg.Configuration) == 0 {
		return config
	}
	if err := json.Unmarshal(modelCfg.Configuration, &cfgData); err != nil {
		return config
	}
	if backend, ok := cfgData["backend"].(string); ok && backend != "" {
		config["backend"] = backend
	}
	if endpoint, ok := cfgData["endpoint"].(string); ok && endpoint != "" {
		config["endpoint"] = endpoint
	}
	return config
}

func resolveSharedConfigForChat(DB *gorm.DB, botUser database.User, requestSharedConfig map[string]interface{}) (map[string]interface{}, error) {
	if !botUser.IsAutomated {
		if requestSharedConfig == nil {
			return nil, nil
		}
		withDefaults := applySharedConfigDefaults(requestSharedConfig)
		if err := attachDynamicToolSnapshots(withDefaults, dynamicRESTToolResolver(DB, botUser.ID)); err != nil {
			return nil, err
		}
		return withDefaults, nil
	}
	var runtime database.BotRuntimeConfig
	if err := DB.Where("bot_user_id = ? AND is_active = ?", botUser.ID, true).Order("id desc").First(&runtime).Error; err != nil {
		if requestSharedConfig == nil {
			return nil, nil
		}
		withDefaults := applySharedConfigDefaults(requestSharedConfig)
		return withDefaults, nil
	}
	runtimeConfig := map[string]interface{}{}
	if len(runtime.DefaultSharedConfig) > 0 {
		_ = json.Unmarshal(runtime.DefaultSharedConfig, &runtimeConfig)
	}
	var resolved map[string]interface{}
	if requestSharedConfig == nil {
		if len(runtimeConfig) == 0 {
			return nil, nil
		}
		resolved = runtimeConfig
	} else if len(runtimeConfig) == 0 {
		resolved = applyModelConfigBindingForUser(DB, runtime.OwnerUserId, requestSharedConfig)
	} else {
		merged := mergeJSONMaps(runtimeConfig, requestSharedConfig)
		// The API redacts secret tool_init values before the UI sees them; if a
		// client sends the redacted placeholder back untouched, keep the stored
		// secret from the bot runtime config instead of overwriting it.
		if preserved, ok := toolinitsecret.PreserveRedactedValues(merged, runtimeConfig).(map[string]interface{}); ok {
			merged = preserved
		}
		resolved = applyModelConfigBindingForUser(DB, runtime.OwnerUserId, merged)
	}
	withDefaults := applySharedConfigDefaults(resolved)
	// A chat started directly (the UI composer or a recorder) never passes
	// through the bot-interaction path that attaches `dynamic_tools`. Without
	// the snapshot of each configured REST tool the model receives only a name
	// in `tools` and no function definition, so it cannot call the tool at all.
	// Attach the owner's registered dynamic tools here as well; unknown names
	// (static tools, MCP tools) are simply left alone.
	if err := attachDynamicToolSnapshots(withDefaults, dynamicRESTToolResolver(DB, runtime.OwnerUserId)); err != nil {
		return nil, err
	}
	return withDefaults, nil
}

// dynamicToolResolver resolves one configured tool name to the provider-facing
// snapshot of a user's dynamic REST tool. found=false means the name is not a
// dynamic REST tool (it may be static or MCP-configured).
type dynamicToolResolver func(name string) (snapshot map[string]interface{}, found bool, err error)

// attachDynamicToolSnapshots fills `dynamic_tools` for every name in `tools`
// that resolves to a registered dynamic REST tool. Explicit snapshots already
// present in the config always win.
func attachDynamicToolSnapshots(config map[string]interface{}, resolve dynamicToolResolver) error {
	if config == nil || resolve == nil {
		return nil
	}
	names, ok := configuredToolNames(config["tools"])
	if !ok || len(names) == 0 {
		return nil
	}
	snapshots, _ := config["dynamic_tools"].(map[string]interface{})
	if snapshots == nil {
		snapshots = map[string]interface{}{}
	}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, exists := snapshots[name]; exists {
			continue
		}
		snapshot, found, err := resolve(name)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		snapshots[name] = snapshot
	}
	if len(snapshots) > 0 {
		config["dynamic_tools"] = snapshots
	}
	return nil
}

func configuredToolNames(value interface{}) ([]string, bool) {
	switch typed := value.(type) {
	case []string:
		return typed, true
	case []interface{}:
		names := make([]string, 0, len(typed))
		for _, entry := range typed {
			if name, ok := entry.(string); ok {
				names = append(names, name)
			}
		}
		return names, true
	default:
		return nil, false
	}
}

func dynamicRESTToolResolver(DB *gorm.DB, ownerUserID uint) dynamicToolResolver {
	return func(name string) (map[string]interface{}, bool, error) {
		row, err := restapitoolintegration.ResolveUserDynamicRESTToolByName(DB, ownerUserID, name)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) || dynamicToolTableMissing(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		return restapitoolintegration.BuildDynamicRESTToolSnapshot(*row), true, nil
	}
}

// dynamicToolTableMissing reports the integration table not being migrated in
// this deployment (or this package's SQLite test schema). No dynamic REST tool
// can exist without the table, so the name is simply not a dynamic tool.
func dynamicToolTableMissing(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	if !strings.Contains(message, "dynamic_rest_tools") {
		return false
	}
	return strings.Contains(message, "no such table") ||
		strings.Contains(message, "does not exist") ||
		strings.Contains(message, "undefined table")
}

// Create a chat
//
//	@Summary      Create a chat
//	@Description  Create a new chat with another user, optionally including a first message and attachments
//	@Tags         chats
//	@Accept       json
//	@Produce      json
//	@Security     SessionAuth
//	@Param        request body CreateChat true "Chat creation request"
//	@Success      200  {object}  ListedChat	"Chat created successfully"
//	@Failure      400  {string}  string	"Invalid request - bad JSON, missing contact token, or invalid contact token" Example("Invalid contact token")
//	@Failure      500  {string}  string	"Internal server error - failed to marshal attachment metadata" Example("Failed to marshal attachment metadata")
//	@Router       /api/v1/chats/create [post]
func (h *ChatsHandler) Create(w http.ResponseWriter, r *http.Request) {
	logging.Debugf("=== ChatsHandler.Create START ===")

	DB, user, err := util.GetDBAndUser(r)

	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	ch, err := util.GetWebsocket(r)
	if err != nil {
		http.Error(w, "Unable to get websocket", http.StatusBadRequest)
		return
	}

	var data CreateChat
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	logging.Debugf("Received CreateChat data:")
	logging.Debugf("  ContactToken: %s", data.ContactToken)
	logging.Debugf("  FirstMessage: %s", data.FirstMessage)
	logging.Debugf("  Attachments: %+v", data.Attachments)
	logging.Debugf("  ChatType: %s", data.ChatType)
	logging.Debugf("  AutoShare: %v", data.AutoShare)
	logging.Debugf("  SharedConfig keys: %d", len(data.SharedConfig))

	// Security check: Only allow known public chat types for non-admin users.
	// Admins may use custom chat types.
	if !user.IsAdmin {
		if data.ChatType != "" && data.ChatType != "conversation" && data.ChatType != "interaction" {
			data.ChatType = "conversation"
		}
	}

	// If no chat type is specified, use the default
	if data.ChatType == "" {
		data.ChatType = "conversation"
	}

	var otherUser database.User
	if err := DB.First(&otherUser, "contact_token = ?", data.ContactToken).Error; err != nil {
		http.Error(w, "Invalid contact token", http.StatusBadRequest)
		return
	}

	// TODO check for blocked users
	// Small optimization, try to always ensure User1Id < User2Id
	tags := database.NormalizeChatTags(data.Tags)
	var chat database.Chat
	if user.ID < otherUser.ID {
		chat = database.Chat{
			User1Id:  user.ID,
			User2Id:  otherUser.ID,
			ChatType: data.ChatType,
			Tags:     tags,
		}
	} else {
		chat = database.Chat{
			User1Id:  otherUser.ID,
			User2Id:  user.ID,
			ChatType: data.ChatType,
			Tags:     tags,
		}
	}

	DB.Create(&chat)
	DB.Preload("User1").Preload("User2").Preload("LatestMessage").First(&chat, chat.ID)

	// Resolve the shared config before the first message is persisted so the
	// interaction_start pipeline declaration is known when deciding whether the
	// message must be held pending until the startup rows exist.
	resolvedSharedConfig, resolveSharedErr := resolveSharedConfigForChat(DB, otherUser, data.SharedConfig)
	if resolveSharedErr != nil {
		http.Error(w, "Failed to resolve shared_config", http.StatusInternalServerError)
		return
	}
	// ci#756: the chat-create path must apply the same native-coder dev setup as
	// the bot-dispatch path. Without this, a chat started directly against a repo
	// reached the first LLM turn with no submodules and no build tooling. The
	// repository comes from the interaction's repo:<...> tag (or the selected
	// workspace's git_repo); an explicit coder_sandbox_setup_commands script wins.
	if resolvedSharedConfig != nil {
		// ci#756: apply the coder integration's chat-create dev set-up (a
		// non-coder config is returned unchanged by the integration).
		var toolInit map[string]interface{}
		if data.SharedConfig != nil {
			toolInit, _ = data.SharedConfig["tool_init"].(map[string]interface{})
		}
		resolvedSharedConfig, _ = agentdefaults.ApplyAgentChatSetup(resolvedSharedConfig, data.Tags, toolInit)
	}
	if resolvedSharedConfig != nil {
		configData, err := json.Marshal(resolvedSharedConfig)
		if err != nil {
			http.Error(w, "Invalid shared_config JSON", http.StatusBadRequest)
			return
		}
		sharedConfig := database.SharedChatConfig{
			ChatId:     chat.ID,
			ConfigData: configData,
		}
		DB.Create(&sharedConfig)
		chat.SharedConfigId = &sharedConfig.ID
		chat.SharedConfig = &sharedConfig
		DB.Save(&chat)
	}

	deferForInteractionStart := ShouldDeferMessageForInteractionStart(DB, chat.ID, resolvedSharedConfig, user.IsAutomated, otherUser.IsAutomated)

	var createdMessage *database.Message

	if data.FirstMessage != "" || len(data.Attachments) > 0 {
		// Prepare metadata for attachments if any
		var metaData []byte
		if len(data.Attachments) > 0 {
			logging.Debugf("Processing %d attachments for first message", len(data.Attachments))
			// Validate ownership, share with the receiver and enrich with the
			// uploaded file's mime type / name / size so the bot reply pipeline
			// can process (eg vision) attachments.
			enriched, attachErr := EnrichAndShareAttachments(DB, user.ID, otherUser.ID, data.Attachments)
			if attachErr != nil {
				if errors.Is(attachErr, ErrAttachmentNotOwned) {
					http.Error(w, "Access denied to file attachment", http.StatusForbidden)
				} else {
					http.Error(w, "Invalid file attachment", http.StatusBadRequest)
				}
				return
			}

			metaDataMap := map[string]interface{}{
				"attachments": enriched,
			}

			metaData, err = json.Marshal(metaDataMap)
			if err != nil {
				logging.Errorf("Failed to marshal attachment metadata: %v", err)
				http.Error(w, "Failed to marshal attachment metadata", http.StatusInternalServerError)
				return
			}
			logging.Infof("Created metadata for attachments: %s", string(metaData))
		}

		message := database.Message{
			ChatId:     chat.ID,
			SenderId:   user.ID,
			ReceiverId: otherUser.ID,
			Text:       &data.FirstMessage,
			MetaData:   database.JSONRaw(metaData),
		}
		if deferForInteractionStart {
			if err := MarkMessageInteractionStartPending(&message); err != nil {
				http.Error(w, "Failed to prepare message metadata", http.StatusInternalServerError)
				return
			}
		}
		DB.Create(&message)
		if deferForInteractionStart {
			// Hide the message from the transcript until interaction_start has
			// completed; the worker un-deletes it after the startup rows.
			if err := DB.Delete(&message).Error; err != nil {
				http.Error(w, "Failed to hold message pending startup", http.StatusInternalServerError)
				return
			}
		} else {
			chat.LatestMessageId = &message.ID
			DB.Save(&chat)
		}
		createdMessage = &message
	}

	if data.FirstMessage != "" || len(data.Attachments) > 0 {
		if otherUser.IsAutomated && createdMessage != nil {
			queueClient, clientErr := util.GetAsynqClient(r)
			queueInspector, inspectorErr := util.GetAsynqInspector(r)
			if clientErr != nil || inspectorErr != nil {
				logging.Errorf("Failed to access async queue for initial bot reply: clientErr=%v inspectorErr=%v", clientErr, inspectorErr)
			} else {
				payload := workqueue.BotReplyPayload{
					ChatUUID:    chat.UUID,
					MessageUUID: createdMessage.UUID,
					BotUserID:   otherUser.ID,
				}
				var enqueueErr error
				if deferForInteractionStart {
					_, enqueueErr = workqueue.EnqueueBotReplyForPendingStartup(queueClient, queueInspector, payload)
				} else {
					_, enqueueErr = workqueue.EnqueueBotReply(queueClient, queueInspector, payload)
				}
				if enqueueErr != nil {
					logging.Errorf("Failed to enqueue initial bot reply for chat %s: %v", chat.UUID, enqueueErr)
				}
			}
		} else {
			// Prepare attachments for websocket message
			var wsAttachments *[]FileAttachment
			if len(data.Attachments) > 0 {
				wsAttachments = &data.Attachments
				logging.Debugf("Sending websocket message with %d attachments", len(data.Attachments))
			}

			SendWebsocketMessage(ch, otherUser.UUID, chat.UUID, *user, SendMessage{
				Text:        data.FirstMessage,
				Attachments: wsAttachments,
			})
		}
	}

	DB.Preload("User1").Preload("User2").Preload("LatestMessage").First(&chat, chat.ID)
	// A chat that involves an automated participant is an interaction: let
	// integrations react the moment it starts (e.g. chat labelling) instead of
	// waiting for a periodic scan. Emission is asynchronous and never blocks.
	interactionevents.EmitChatInteractionStarted(r.Context(), DB, chat)
	listedChat := convertChatToListedChat(user, chat)
	if data.AutoShare {
		// Auto-share always starts censored: the safe content mode is the
		// default and can only be widened explicitly through the share API.
		share, shareErr := ensureOwnedChatShare(DB, chat, user.ID, "public", nil, sharecensor.ContentModeCensored)
		if shareErr != nil {
			http.Error(w, "Failed to auto-share chat", http.StatusInternalServerError)
			return
		}
		listedChat.ChatShareUUID = share.ChatShareUUID
		baseURL := requestBaseURL(r)
		if baseURL != "" {
			listedChat.SharedChatURL = baseURL + "/interaction/" + share.ChatShareUUID
		}
	}

	logging.Debugf("=== ChatsHandler.Create END ===")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(listedChat)

}
