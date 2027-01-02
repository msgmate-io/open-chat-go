package msgmate

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"backend/database"
	"gorm.io/gorm"
)

// isPerUserMCPAuthConfig reports whether an MCP server config asks each
// Open-Chat user to authorize independently (config.auth.per_user=true).
func isPerUserMCPAuthConfig(config map[string]interface{}) bool {
	if config == nil {
		return false
	}
	if auth, ok := config["auth"].(map[string]interface{}); ok && auth != nil {
		for _, key := range []string{"per_user", "per_user_auth"} {
			if v, ok := auth[key].(bool); ok {
				return v
			}
		}
	}
	for _, key := range []string{"per_user_auth", "per_user"} {
		if v, ok := config[key].(bool); ok {
			return v
		}
	}
	return false
}

func uintFromAny(raw interface{}) uint {
	switch v := raw.(type) {
	case uint:
		return v
	case int:
		return uint(v)
	case int64:
		return uint(v)
	case float64:
		return uint(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return uint(n)
		}
	}
	return 0
}

type mcpAuthRequiredError struct {
	Server     string
	ConfigUUID string
	Message    string
}

func (e *mcpAuthRequiredError) Error() string {
	payload := map[string]interface{}{
		"type":        "mcp_user_auth_required",
		"status":      "auth_required",
		"server":      e.Server,
		"config_uuid": e.ConfigUUID,
		"message":     e.Message,
		"widget": map[string]interface{}{
			"type":  "mcp_user_auth",
			"title": "Connect Google Workspace",
			"servers": []map[string]interface{}{
				{"server": e.Server, "name": e.Server, "config_uuid": e.ConfigUUID},
			},
		},
	}
	encoded, _ := json.Marshal(payload)
	return "mcp_auth_required: " + string(encoded)
}

func newMCPAuthRequiredError(serverName, configUUID string) error {
	return &mcpAuthRequiredError{
		Server:     serverName,
		ConfigUUID: configUUID,
		Message:    fmt.Sprintf("Your Open-Chat account is not authorized for MCP server %q. Ask the user to click Connect in the authorization widget or call the mcp_authorize tool to start OAuth consent, then retry.", serverName),
	}
}

// mcpToolSenderUserID resolves the human user whose credentials should be used
// for per-user MCP calls. The primary source is the trusted _runtime.sender_uuid
// injected by the chat loop; fall back to the chat's non-automated participant
// for tool execution paths that only carry chat_uuid.
func mcpToolSenderUserID(db *gorm.DB, init map[string]interface{}) (uint, error) {
	if db == nil {
		return 0, fmt.Errorf("database unavailable")
	}
	runtime, _ := init["_runtime"].(map[string]interface{})
	senderUUID := ""
	if runtime != nil {
		senderUUID, _ = runtime["sender_uuid"].(string)
	}
	senderUUID = strings.TrimSpace(senderUUID)
	if senderUUID != "" {
		var user database.User
		if err := db.Where("uuid = ?", senderUUID).First(&user).Error; err != nil {
			return 0, err
		}
		return user.ID, nil
	}
	chatUUID := ""
	if runtime != nil {
		chatUUID, _ = runtime["chat_uuid"].(string)
	}
	chatUUID = strings.TrimSpace(chatUUID)
	if chatUUID == "" {
		return 0, fmt.Errorf("sender_uuid is missing from tool runtime")
	}
	var chat database.Chat
	if err := db.Preload("User1").Preload("User2").Where("uuid = ?", chatUUID).First(&chat).Error; err != nil {
		return 0, err
	}
	if !chat.User1.IsAutomated && chat.User1.ID != 0 {
		return chat.User1.ID, nil
	}
	if !chat.User2.IsAutomated && chat.User2.ID != 0 {
		return chat.User2.ID, nil
	}
	return 0, fmt.Errorf("no human user found for chat %s", chatUUID)
}

// resolvePerUserMCPAuth loads the sender's stored authorization for an MCP
// server config, refreshes an expired OAuth token when possible, and returns
// the auth map usable by mcpCall.
func resolvePerUserMCPAuth(configUUID string, ownerUserID uint, integrationName string, toolConfig map[string]interface{}, init map[string]interface{}) (map[string]interface{}, error) {
	db := database.GetGlobalDB()
	if db == nil {
		return nil, fmt.Errorf("database unavailable for per-user MCP authorization")
	}
	userID, err := mcpToolSenderUserID(db, init)
	if err != nil {
		return nil, newMCPAuthRequiredError(integrationName, configUUID)
	}
	var cfg database.MCPIntegrationConfig
	configUUID = strings.TrimSpace(configUUID)
	switch {
	case configUUID != "":
		err = db.Where("uuid = ?", configUUID).First(&cfg).Error
	case ownerUserID != 0:
		err = db.Where("owner_user_id = ? AND name = ?", ownerUserID, integrationName).First(&cfg).Error
	default:
		err = db.Where("name = ? AND enabled = ?", integrationName, true).Order("id asc").First(&cfg).Error
	}
	if err != nil {
		return nil, newMCPAuthRequiredError(integrationName, configUUID)
	}
	config := map[string]interface{}{}
	_ = json.Unmarshal(cfg.Config, &config)
	if len(config) == 0 {
		config = toolConfig
	}
	var userAuth database.MCPIntegrationUserAuth
	if err := db.Where("mcp_integration_config_id = ? AND user_id = ?", cfg.ID, userID).First(&userAuth).Error; err != nil {
		return nil, newMCPAuthRequiredError(cfg.Name, cfg.UUID)
	}
	auth := map[string]interface{}{}
	if len(userAuth.AuthData) > 0 {
		_ = json.Unmarshal(userAuth.AuthData, &auth)
	}
	if !oauthAuthDataHasCredentialsForTool(auth) {
		return nil, newMCPAuthRequiredError(cfg.Name, cfg.UUID)
	}
	auth = refreshPerUserMCPAuthIfNeeded(db, &cfg, &userAuth, config, auth)
	return auth, nil
}

func oauthAuthDataHasCredentialsForTool(authData map[string]interface{}) bool {
	for _, key := range []string{"access_token", "bearer_token", "refresh_token"} {
		if token, _ := authData[key].(string); strings.TrimSpace(token) != "" {
			return true
		}
	}
	return false
}

func mcpOAuthTokenExpiry(authData map[string]interface{}) time.Time {
	expiresIn := 0
	switch v := authData["expires_in"].(type) {
	case float64:
		expiresIn = int(v)
	case int:
		expiresIn = v
	case int64:
		expiresIn = int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			expiresIn = int(n)
		}
	}
	if expiresIn <= 0 {
		return time.Time{}
	}
	obtained := int64(0)
	switch v := authData["obtained_at_unix"].(type) {
	case float64:
		obtained = int64(v)
	case int:
		obtained = int64(v)
	case int64:
		obtained = v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			obtained = n
		}
	}
	if obtained == 0 {
		return time.Time{}
	}
	return time.Unix(obtained, 0).Add(time.Duration(expiresIn) * time.Second)
}

func mcpOAuthNeedsRefresh(authData map[string]interface{}) bool {
	if refreshToken, _ := authData["refresh_token"].(string); strings.TrimSpace(refreshToken) == "" {
		return false
	}
	expiry := mcpOAuthTokenExpiry(authData)
	if expiry.IsZero() {
		return false
	}
	return time.Now().Add(60 * time.Second).After(expiry)
}

func refreshPerUserMCPAuthIfNeeded(db *gorm.DB, cfg *database.MCPIntegrationConfig, userAuth *database.MCPIntegrationUserAuth, config map[string]interface{}, authData map[string]interface{}) map[string]interface{} {
	if db == nil || cfg == nil || userAuth == nil || !mcpOAuthNeedsRefresh(authData) {
		return authData
	}
	authCfg, _ := config["auth"].(map[string]interface{})
	tokenURL := ""
	if v, ok := authCfg["token_url"].(string); ok {
		tokenURL = strings.TrimSpace(v)
	}
	if tokenURL == "" {
		tokenURL, _ = authData["token_url"].(string)
		tokenURL = strings.TrimSpace(tokenURL)
	}
	clientID := ""
	if v, ok := authCfg["client_id"].(string); ok {
		clientID = strings.TrimSpace(v)
	}
	if clientID == "" {
		clientID, _ = authData["client_id"].(string)
		clientID = strings.TrimSpace(clientID)
	}
	clientSecret := ""
	if v, ok := authCfg["client_secret"].(string); ok {
		clientSecret = strings.TrimSpace(v)
	}
	if clientSecret == "" {
		clientSecret, _ = authData["client_secret"].(string)
		clientSecret = strings.TrimSpace(clientSecret)
	}
	refreshToken, _ := authData["refresh_token"].(string)
	refreshToken = strings.TrimSpace(refreshToken)
	if tokenURL == "" || clientID == "" || refreshToken == "" {
		return authData
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", clientID)
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	if resource, _ := authData["resource"].(string); strings.TrimSpace(resource) != "" {
		form.Set("resource", strings.TrimSpace(resource))
	}
	req, err := http.NewRequest(http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return authData
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return authData
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode > 299 {
		return authData
	}
	result := map[string]interface{}{}
	if err := json.Unmarshal(body, &result); err != nil {
		return authData
	}
	if _, ok := result["refresh_token"]; !ok {
		result["refresh_token"] = refreshToken
	}
	if _, ok := result["client_id"]; !ok {
		result["client_id"] = clientID
	}
	if _, ok := result["client_secret"]; !ok && clientSecret != "" {
		result["client_secret"] = clientSecret
	}
	if _, ok := result["token_url"]; !ok {
		result["token_url"] = tokenURL
	}
	if resource, _ := authData["resource"].(string); strings.TrimSpace(resource) != "" {
		if _, ok := result["resource"]; !ok {
			result["resource"] = strings.TrimSpace(resource)
		}
	}
	result["obtained_at_unix"] = time.Now().Unix()
	encoded, err := json.Marshal(result)
	if err != nil {
		return authData
	}
	if err := db.Model(userAuth).Update("auth_data", json.RawMessage(encoded)).Error; err != nil {
		return authData
	}
	userAuth.AuthData = encoded
	return result
}
