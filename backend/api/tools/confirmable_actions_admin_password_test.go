package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"backend/api/msgmate"
	"backend/database"
	"backend/logging"
	"backend/server/util"

	"git.msgmate.io/open-chat/open-chat-go-tool-interface/toolinterface"
	"gorm.io/gorm"
)

var confirmableAdminPasswordTestToolCounter atomic.Int64

type confirmableToolRecorder struct {
	mu     sync.Mutex
	calls  int
	inputs []map[string]interface{}
	inits  []map[string]interface{}
}

func (r *confirmableToolRecorder) record(input interface{}, init map[string]interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	recordedInput := map[string]interface{}{}
	if typed, ok := input.(map[string]interface{}); ok {
		for key, value := range typed {
			recordedInput[key] = value
		}
	} else if encoded, err := json.Marshal(input); err == nil {
		_ = json.Unmarshal(encoded, &recordedInput)
	}
	recordedInit := map[string]interface{}{}
	for key, value := range init {
		recordedInit[key] = value
	}
	r.inputs = append(r.inputs, recordedInput)
	r.inits = append(r.inits, recordedInit)
}

func (r *confirmableToolRecorder) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *confirmableToolRecorder) lastInput() map[string]interface{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.inputs) == 0 {
		return nil
	}
	return r.inputs[len(r.inputs)-1]
}

func (r *confirmableToolRecorder) lastInitJSON(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.inits) == 0 {
		return ""
	}
	encoded, err := json.Marshal(r.inits[len(r.inits)-1])
	if err != nil {
		t.Fatalf("marshal recorded init: %v", err)
	}
	return string(encoded)
}

func registerConfirmableAdminPasswordTool(t *testing.T, policy *toolinterface.ConfirmationPolicy) (string, *confirmableToolRecorder) {
	t.Helper()
	recorder := &confirmableToolRecorder{}
	name := fmt.Sprintf("test_admin_pw_tool_%d", confirmableAdminPasswordTestToolCounter.Add(1))
	def := toolinterface.Definition{
		Name:                 name,
		Description:          "Test tool for admin-password confirmed execution",
		RequiresConfirmation: true,
		ConfirmationPolicy:   policy,
		InputType:            map[string]interface{}{},
		RequiredParams:       []string{"path"},
		Parameters: map[string]interface{}{
			"path": map[string]interface{}{"type": "string"},
		},
		Run: func(input interface{}, init map[string]interface{}) (string, error) {
			recorder.record(input, init)
			return `{"ok":true}`, nil
		},
	}
	if err := toolinterface.Register(def); err != nil {
		t.Fatalf("register test tool %q: %v", name, err)
	}
	msgmate.EnsureExternalToolsRegistered()
	return name, recorder
}

func createConfirmableAdminPasswordUsers(t *testing.T, DB *gorm.DB) (admin, regular, bot *database.User) {
	t.Helper()
	suffix := fmt.Sprintf("%d", confirmableAdminPasswordTestToolCounter.Add(1))
	err, admin := util.CreateUser(DB, "admin.pw."+suffix+"@example.com", "AdminPassw0rd!", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	err, regular = util.CreateUser(DB, "regular.pw."+suffix+"@example.com", "RegularPassw0rd!", false)
	if err != nil {
		t.Fatalf("create regular user: %v", err)
	}
	err, bot = util.CreateUser(DB, "bot.pw."+suffix+"@example.com", "BotPassw0rd!", false)
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	if err := DB.Model(bot).Update("is_automated", true).Error; err != nil {
		t.Fatalf("mark bot automated: %v", err)
	}
	bot.IsAutomated = true
	return admin, regular, bot
}

func createConfirmableAdminPasswordFixture(
	t *testing.T,
	DB *gorm.DB,
	owner, bot *database.User,
	toolName string,
	requiresAdminPasswordInPayload bool,
) (database.Chat, database.Message, string) {
	t.Helper()
	chat := database.Chat{
		User1Id:  owner.ID,
		User2Id:  bot.ID,
		ChatType: "interaction",
	}
	if err := DB.Create(&chat).Error; err != nil {
		t.Fatalf("create chat: %v", err)
	}
	actionID := "action-admin-pw"
	action := map[string]interface{}{
		"action_id":             actionID,
		"target_tool_name":      toolName,
		"status":                "pending",
		"requires_confirmation": true,
		"input":                 map[string]interface{}{"path": "server.yaml"},
	}
	if requiresAdminPasswordInPayload {
		action["requires_admin_password"] = true
		action["admin_password_prompt"] = "Confirm with your admin password"
	}
	metaBytes, err := json.Marshal(map[string]interface{}{
		"confirmable_actions": []interface{}{action},
	})
	if err != nil {
		t.Fatalf("marshal message metadata: %v", err)
	}
	text := "Confirm this action."
	message := database.Message{
		ChatId:     chat.ID,
		SenderId:   bot.ID,
		ReceiverId: owner.ID,
		DataType:   "text",
		Text:       &text,
		MetaData:   database.JSONRaw(metaBytes),
	}
	if err := DB.Create(&message).Error; err != nil {
		t.Fatalf("create message: %v", err)
	}
	return chat, message, actionID
}

func executeConfirmableActionBodyRequest(
	t *testing.T,
	DB *gorm.DB,
	user *database.User,
	chat database.Chat,
	message database.Message,
	actionID string,
	body map[string]interface{},
) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request body: %v", err)
	}
	h := &ToolsHandler{}
	return confirmableActionRequest(t, DB, user, http.MethodPost, map[string]string{
		"chat_uuid":    chat.UUID,
		"message_uuid": message.UUID,
		"action_id":    actionID,
	}, string(encoded), h.ExecuteConfirmableAction)
}

func reloadPersistedConfirmableAction(t *testing.T, DB *gorm.DB, messageID uint, actionID string) (map[string]interface{}, database.Message) {
	t.Helper()
	var message database.Message
	if err := DB.First(&message, messageID).Error; err != nil {
		t.Fatalf("reload message: %v", err)
	}
	meta := map[string]interface{}{}
	if err := json.Unmarshal(message.MetaData, &meta); err != nil {
		t.Fatalf("decode message metadata: %v", err)
	}
	actions, _ := meta["confirmable_actions"].([]interface{})
	for _, rawAction := range actions {
		action, _ := rawAction.(map[string]interface{})
		if id, _ := action["action_id"].(string); id == actionID {
			return action, message
		}
	}
	t.Fatalf("action %q not found in persisted metadata: %s", actionID, string(message.MetaData))
	return nil, message
}

func decodeConfirmableExecuteResponse(t *testing.T, rr *httptest.ResponseRecorder) (ConfirmableActionExecuteResponse, map[string]interface{}) {
	t.Helper()
	var response ConfirmableActionExecuteResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response (status %d body %q): %v", rr.Code, rr.Body.String(), err)
	}
	raw := map[string]interface{}{}
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw response: %v", err)
	}
	return response, raw
}

func assertNoSecretInPayload(t *testing.T, label string, value interface{}, secret string, forbiddenKey string) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("%s: marshal for secret check: %v", label, err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("%s leaked the admin password: %s", label, encoded)
	}
	var decoded interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("%s: unmarshal for key check: %v", label, err)
	}
	if containsJSONKey(decoded, forbiddenKey) {
		t.Fatalf("%s persisted/echoed forbidden key %q: %s", label, forbiddenKey, encoded)
	}
}

func containsJSONKey(value interface{}, key string) bool {
	switch typed := value.(type) {
	case map[string]interface{}:
		for k, v := range typed {
			if k == key || containsJSONKey(v, key) {
				return true
			}
		}
	case []interface{}:
		for _, item := range typed {
			if containsJSONKey(item, key) {
				return true
			}
		}
	}
	return false
}

func captureLoggingOutput(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	if err := logging.Configure(logging.Options{Level: "debug", Format: "text", Writer: &buf}); err != nil {
		t.Fatalf("configure test logger: %v", err)
	}
	t.Cleanup(func() {
		_ = logging.Configure(logging.Options{Level: "debug", Format: "text"})
	})
	return &buf
}

func TestExecuteConfirmableActionAdminPasswordRejectsNonAdmin(t *testing.T) {
	DB := setupToolsTestDB(t)
	admin, regular, bot := createConfirmableAdminPasswordUsers(t, DB)
	_ = admin
	toolName, recorder := registerConfirmableAdminPasswordTool(t, &toolinterface.ConfirmationPolicy{
		RequireAdminPassword: true,
		AdminPasswordPrompt:  "Confirm with your admin password",
	})
	chat, message, actionID := createConfirmableAdminPasswordFixture(t, DB, regular, bot, toolName, true)

	rr := executeConfirmableActionBodyRequest(t, DB, regular, chat, message, actionID, map[string]interface{}{
		"admin_password": "RegularPassw0rd!",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403: %s", rr.Code, rr.Body.String())
	}
	response, _ := decodeConfirmableExecuteResponse(t, rr)
	if response.Success || response.Status != confirmableAdminPasswordStatusForbidden {
		t.Fatalf("non-admin response = %+v", response)
	}
	if !strings.Contains(response.Error, "Admin privileges required") {
		t.Fatalf("non-admin error = %q, want clear admin message", response.Error)
	}
	if recorder.callCount() != 0 {
		t.Fatalf("tool ran %d time(s) for non-admin, want 0", recorder.callCount())
	}
	action, persisted := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "pending" {
		t.Fatalf("action status changed for non-admin: %v", action["status"])
	}
	assertNoSecretInPayload(t, "response", rr.Body.String(), "RegularPassw0rd!", "admin_password")
	assertNoSecretInPayload(t, "metadata", string(persisted.MetaData), "RegularPassw0rd!", "admin_password")
}

func TestExecuteConfirmableActionAdminPasswordMissingRejected(t *testing.T) {
	DB := setupToolsTestDB(t)
	admin, _, bot := createConfirmableAdminPasswordUsers(t, DB)
	toolName, recorder := registerConfirmableAdminPasswordTool(t, &toolinterface.ConfirmationPolicy{
		RequireAdminPassword: true,
		AdminPasswordPrompt:  "Confirm with your admin password",
	})
	chat, message, actionID := createConfirmableAdminPasswordFixture(t, DB, admin, bot, toolName, true)

	rr := executeConfirmableActionBodyRequest(t, DB, admin, chat, message, actionID, map[string]interface{}{})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("missing password status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	response, _ := decodeConfirmableExecuteResponse(t, rr)
	if response.Success || response.Status != confirmableAdminPasswordStatusRequired {
		t.Fatalf("missing password response = %+v", response)
	}
	if !strings.Contains(response.Error, "Admin password is required") {
		t.Fatalf("missing password error = %q", response.Error)
	}
	if recorder.callCount() != 0 {
		t.Fatalf("tool ran %d time(s) with missing password, want 0", recorder.callCount())
	}
	action, _ := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "pending" {
		t.Fatalf("action status changed on missing password: %v", action["status"])
	}
}

func TestExecuteConfirmableActionAdminPasswordWrongRejected(t *testing.T) {
	DB := setupToolsTestDB(t)
	admin, _, bot := createConfirmableAdminPasswordUsers(t, DB)
	logs := captureLoggingOutput(t)
	toolName, recorder := registerConfirmableAdminPasswordTool(t, &toolinterface.ConfirmationPolicy{
		RequireAdminPassword: true,
		AdminPasswordPrompt:  "Confirm with your admin password",
	})
	chat, message, actionID := createConfirmableAdminPasswordFixture(t, DB, admin, bot, toolName, true)
	wrongPassword := "WrongAdminPassw0rd!"

	var sessionsBefore int64
	if err := DB.Model(&database.Session{}).Where("user_id = ?", bot.ID).Count(&sessionsBefore).Error; err != nil {
		t.Fatalf("count sessions before: %v", err)
	}

	rr := executeConfirmableActionBodyRequest(t, DB, admin, chat, message, actionID, map[string]interface{}{
		"admin_password": wrongPassword,
	})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401: %s", rr.Code, rr.Body.String())
	}
	response, _ := decodeConfirmableExecuteResponse(t, rr)
	if response.Success || response.Status != confirmableAdminPasswordStatusIncorrect {
		t.Fatalf("wrong password response = %+v", response)
	}
	if strings.TrimSpace(response.Error) == "" || strings.Contains(response.Error, wrongPassword) {
		t.Fatalf("wrong password error is empty or leaked the password: %q", response.Error)
	}
	if recorder.callCount() != 0 {
		t.Fatalf("tool ran %d time(s) with wrong password, want 0", recorder.callCount())
	}
	action, persisted := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "pending" {
		t.Fatalf("action status changed on wrong password: %v", action["status"])
	}
	assertNoSecretInPayload(t, "response", rr.Body.String(), wrongPassword, "admin_password")
	assertNoSecretInPayload(t, "metadata", string(persisted.MetaData), wrongPassword, "admin_password")
	if persisted.ToolCalls != nil && len(*persisted.ToolCalls) > 0 {
		encoded, _ := json.Marshal(*persisted.ToolCalls)
		assertNoSecretInPayload(t, "tool_calls", string(encoded), wrongPassword, "admin_password")
	}
	var sessionsAfter int64
	if err := DB.Model(&database.Session{}).Where("user_id = ?", bot.ID).Count(&sessionsAfter).Error; err != nil {
		t.Fatalf("count sessions after: %v", err)
	}
	if sessionsAfter != sessionsBefore {
		t.Fatalf("wrong password created a bot session (before=%d after=%d)", sessionsBefore, sessionsAfter)
	}
	if strings.Contains(logs.String(), wrongPassword) {
		t.Fatalf("wrong admin password was written to the log")
	}
}

func TestExecuteConfirmableActionAdminPasswordCorrectExecutes(t *testing.T) {
	DB := setupToolsTestDB(t)
	admin, _, bot := createConfirmableAdminPasswordUsers(t, DB)
	logs := captureLoggingOutput(t)
	toolName, recorder := registerConfirmableAdminPasswordTool(t, &toolinterface.ConfirmationPolicy{
		RequireAdminPassword: true,
		AdminPasswordPrompt:  "Confirm with your admin password",
	})
	chat, message, actionID := createConfirmableAdminPasswordFixture(t, DB, admin, bot, toolName, true)
	adminPassword := "AdminPassw0rd!"

	rr := executeConfirmableActionBodyRequest(t, DB, admin, chat, message, actionID, map[string]interface{}{
		"input":          map[string]interface{}{"path": "server.yaml"},
		"admin_password": adminPassword,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("correct password status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	response, rawResponse := decodeConfirmableExecuteResponse(t, rr)
	if !response.Success || response.Status != "executed" {
		t.Fatalf("correct password response = %+v", response)
	}
	if recorder.callCount() != 1 {
		t.Fatalf("tool ran %d time(s), want exactly 1", recorder.callCount())
	}
	gotInput := recorder.lastInput()
	if gotInput["path"] != "server.yaml" {
		t.Fatalf("tool input = %v, want path server.yaml", gotInput)
	}
	if _, exists := gotInput["admin_password"]; exists {
		t.Fatalf("tool input contains admin_password: %v", gotInput)
	}
	assertNoSecretInPayload(t, "tool input", gotInput, adminPassword, "admin_password")
	assertNoSecretInPayload(t, "tool init", recorder.lastInitJSON(t), adminPassword, "admin_password")

	action, persisted := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "executed" {
		t.Fatalf("persisted action status = %v, want executed", action["status"])
	}
	if action["requires_admin_password"] != true {
		t.Fatalf("persisted action lost requires_admin_password: %v", action)
	}
	assertNoSecretInPayload(t, "response", rr.Body.String(), adminPassword, "admin_password")
	assertNoSecretInPayload(t, "raw response", rawResponse, adminPassword, "admin_password")
	assertNoSecretInPayload(t, "metadata", string(persisted.MetaData), adminPassword, "admin_password")
	if persisted.ToolCalls != nil && len(*persisted.ToolCalls) > 0 {
		encoded, _ := json.Marshal(*persisted.ToolCalls)
		assertNoSecretInPayload(t, "tool_calls", string(encoded), adminPassword, "admin_password")
	}
	if strings.Contains(logs.String(), adminPassword) {
		t.Fatalf("correct admin password was written to the log")
	}
}

func TestExecuteConfirmableActionNormalActionWithoutAdminPasswordUnchanged(t *testing.T) {
	DB := setupToolsTestDB(t)
	_, regular, bot := createConfirmableAdminPasswordUsers(t, DB)
	toolName, recorder := registerConfirmableAdminPasswordTool(t, nil)
	chat, message, actionID := createConfirmableAdminPasswordFixture(t, DB, regular, bot, toolName, false)

	rr := executeConfirmableActionBodyRequest(t, DB, regular, chat, message, actionID, map[string]interface{}{})
	if rr.Code != http.StatusOK {
		t.Fatalf("normal action status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	response, _ := decodeConfirmableExecuteResponse(t, rr)
	if !response.Success || response.Status != "executed" {
		t.Fatalf("normal action response = %+v", response)
	}
	if recorder.callCount() != 1 {
		t.Fatalf("normal tool ran %d time(s), want 1", recorder.callCount())
	}
	action, persisted := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "executed" {
		t.Fatalf("normal action status = %v, want executed", action["status"])
	}
	if _, exists := action["requires_admin_password"]; exists {
		t.Fatalf("normal action gained requires_admin_password: %v", action)
	}
	if strings.Contains(string(persisted.MetaData), "admin_password") {
		t.Fatalf("normal action metadata unexpectedly mentions admin_password: %s", string(persisted.MetaData))
	}
}

// A confirmable action payload (for example a create_confirmable_action_suggestion
// payload) that omits requires_admin_password must still be gated by the target
// tool's own ConfirmationPolicy. A wrong password keeps it pending; the correct
// admin password executes it and records the requirement in the payload.
func TestExecuteConfirmableActionAdminPasswordToolPolicyCannotBeBypassedByPayload(t *testing.T) {
	DB := setupToolsTestDB(t)
	admin, _, bot := createConfirmableAdminPasswordUsers(t, DB)
	toolName, recorder := registerConfirmableAdminPasswordTool(t, &toolinterface.ConfirmationPolicy{
		RequireAdminPassword: true,
		AdminPasswordPrompt:  "Confirm tool policy password",
	})
	chat, message, actionID := createConfirmableAdminPasswordFixture(t, DB, admin, bot, toolName, false)

	// Missing password is rejected even though the stored action omitted the flag.
	// Admin cannot access? admin has access via IsAdmin. Use admin acting.
	rr := executeConfirmableActionBodyRequest(t, DB, admin, chat, message, actionID, map[string]interface{}{})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("policy-gated missing password status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
	if recorder.callCount() != 0 {
		t.Fatalf("tool ran %d time(s) without password via policy fallback, want 0", recorder.callCount())
	}
	action, _ := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "pending" {
		t.Fatalf("action status changed on policy-gated missing password: %v", action["status"])
	}

	adminPassword := "AdminPassw0rd!"
	rr = executeConfirmableActionBodyRequest(t, DB, admin, chat, message, actionID, map[string]interface{}{
		"admin_password": adminPassword,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("policy-gated correct password status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	response, _ := decodeConfirmableExecuteResponse(t, rr)
	if !response.Success || response.Status != "executed" {
		t.Fatalf("policy-gated response = %+v", response)
	}
	if recorder.callCount() != 1 {
		t.Fatalf("policy-gated tool ran %d time(s), want 1", recorder.callCount())
	}
	action, persisted := reloadPersistedConfirmableAction(t, DB, message.ID, actionID)
	if action["status"] != "executed" {
		t.Fatalf("policy-gated action status = %v, want executed", action["status"])
	}
	if action["requires_admin_password"] != true {
		t.Fatalf("policy-gated action did not record requires_admin_password: %v", action)
	}
	if action["admin_password_prompt"] != "Confirm tool policy password" {
		t.Fatalf("policy-gated action prompt = %v", action["admin_password_prompt"])
	}
	assertNoSecretInPayload(t, "metadata", string(persisted.MetaData), adminPassword, "admin_password")
}
