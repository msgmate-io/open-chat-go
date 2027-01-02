package msgmate

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"backend/database"

	"gorm.io/gorm"
)

func setupMCPUserAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := database.SetupTestDatabase(t, database.DBConfig{
		Backend:  "sqlite",
		FilePath: filepath.Join(t.TempDir(), "mcp_user_auth.db"),
		Debug:    false,
		ResetDB:  true,
	})
	if err := db.AutoMigrate(&database.MCPIntegrationConfig{}, &database.MCPIntegrationUserAuth{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previous := database.GetGlobalDB()
	database.SetGlobalDB(db)
	t.Cleanup(func() { database.SetGlobalDB(previous) })
	return db
}

func TestPerUserMCPToolUsesSenderTokenAndRequiresOwnAuth(t *testing.T) {
	db := setupMCPUserAuthTestDB(t)
	user := database.User{Name: "Alice", Username: "alice", Email: "alice@example.com"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	other := database.User{Name: "Bob", Username: "bob", Email: "bob@example.com"}
	if err := db.Create(&other).Error; err != nil {
		t.Fatalf("create other user: %v", err)
	}

	var mu sync.Mutex
	seenAuth := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      "open-chat",
				"result": map[string]interface{}{
					"content": []interface{}{map[string]interface{}{"type": "text", "text": "sheet-data"}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": "open-chat", "result": map[string]interface{}{}})
		}
	}))
	defer server.Close()

	config := map[string]interface{}{
		"transport": "http_streamable",
		"url":       server.URL,
		"auth":      map[string]interface{}{"mode": "oauth2", "per_user": true},
	}
	configJSON, _ := json.Marshal(config)
	cfgRow := database.MCPIntegrationConfig{
		OwnerUserId: 1,
		Name:        "google-sheets",
		Config:      configJSON,
		AuthData:    json.RawMessage(`{"access_token":"owner-token"}`),
		AuthSession: json.RawMessage("{}"),
		Enabled:     true,
	}
	if err := db.Create(&cfgRow).Error; err != nil {
		t.Fatalf("create cfg: %v", err)
	}
	userAuth := database.MCPIntegrationUserAuth{
		MCPIntegrationConfigId: cfgRow.ID,
		UserId:                 user.ID,
		AuthData:               json.RawMessage(`{"access_token":"alice-token"}`),
		AuthSession:            json.RawMessage("{}"),
	}
	if err := db.Create(&userAuth).Error; err != nil {
		t.Fatalf("create user auth: %v", err)
	}

	const namespaced = "mcp:google-sheets:get_values"
	snapshot := map[string]interface{}{
		namespaced: map[string]interface{}{
			"name":                 namespaced,
			"integration_name":     "google-sheets",
			"remote_tool_name":     "get_values",
			"description":          "Read values",
			"input_schema":         map[string]interface{}{"type": "object"},
			"config":               config,
			"auth_data":            map[string]interface{}{},
			"config_uuid":          cfgRow.UUID,
			"config_owner_user_id": cfgRow.OwnerUserId,
			"per_user_auth":        true,
		},
	}
	tool, found, err := NewMCPToolFromSnapshot(namespaced, snapshot)
	if err != nil || !found || tool == nil {
		t.Fatalf("NewMCPToolFromSnapshot: found=%v err=%v", found, err)
	}
	tool.SetInitData(map[string]interface{}{
		"_runtime": map[string]interface{}{"sender_uuid": user.UUID},
	})
	out, err := tool.RunTool(map[string]interface{}{"spreadsheet_id": "s1"})
	if err != nil {
		t.Fatalf("per-user tool call: %v", err)
	}
	if out != "sheet-data" {
		t.Fatalf("output = %q", out)
	}
	mu.Lock()
	gotAuth := append([]string(nil), seenAuth...)
	mu.Unlock()
	foundAlice := false
	for _, header := range gotAuth {
		if header == "Bearer alice-token" {
			foundAlice = true
		}
		if header == "Bearer owner-token" {
			t.Fatalf("per-user tool leaked owner token: %v", gotAuth)
		}
	}
	if !foundAlice {
		t.Fatalf("expected sender token on MCP request, saw %v", gotAuth)
	}

	// Bob has no per-user token; the tool must fail with the structured widget
	// payload rather than falling back to the owner's/admin token.
	tool.SetInitData(map[string]interface{}{
		"_runtime": map[string]interface{}{"sender_uuid": other.UUID},
	})
	_, err = tool.RunTool(map[string]interface{}{"spreadsheet_id": "s1"})
	if err == nil {
		t.Fatal("expected auth-required error for unauthenticated user")
	}
	errText := err.Error()
	if !strings.Contains(errText, "mcp_auth_required") || !strings.Contains(errText, "mcp_user_auth_required") || !strings.Contains(errText, cfgRow.UUID) {
		t.Fatalf("error lacks structured auth-required payload: %s", errText)
	}
	if strings.Contains(errText, "owner-token") || strings.Contains(errText, "alice-token") {
		t.Fatalf("error leaked a token: %s", errText)
	}
}

func TestBuildMCPToolsSnapshotOmitsOwnerAuthForPerUserConfig(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      "open-chat",
				"result": map[string]interface{}{
					"tools": []interface{}{map[string]interface{}{"name": "list_recent_files", "description": "List", "inputSchema": map[string]interface{}{"type": "object"}}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": "open-chat", "result": map[string]interface{}{}})
		}
	}))
	defer server.Close()

	config := map[string]interface{}{
		"transport": "http_streamable",
		"url":       server.URL,
		"auth":      map[string]interface{}{"mode": "oauth2", "per_user": true},
	}
	configJSON, _ := json.Marshal(config)
	row := database.MCPIntegrationConfig{
		Model:       database.Model{UUID: "cfg-uuid-1"},
		OwnerUserId: 7,
		Name:        "google-drive",
		Config:      configJSON,
		AuthData:    json.RawMessage(`{"access_token":"admin-token"}`),
		Enabled:     true,
	}
	snapshot, names, err := BuildMCPToolsSnapshotFromIntegrations([]database.MCPIntegrationConfig{row})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(names) != 1 || names[0] != "mcp:google-drive:list_recent_files" {
		t.Fatalf("unexpected names: %v", names)
	}
	def, _ := snapshot[names[0]].(map[string]interface{})
	if def == nil {
		t.Fatalf("missing def: %#v", snapshot)
	}
	if def["per_user_auth"] != true || def["config_uuid"] != "cfg-uuid-1" || def["config_owner_user_id"] != uint(7) {
		if !uintEqual(def["config_owner_user_id"], 7) {
			t.Fatalf("unexpected per-user metadata: %#v", def)
		}
	}
	auth, _ := def["auth_data"].(map[string]interface{})
	if len(auth) != 0 {
		t.Fatalf("per-user snapshot leaked auth_data: %#v", auth)
	}
}

func uintEqual(raw interface{}, want uint) bool {
	switch v := raw.(type) {
	case uint:
		return v == want
	case int:
		return uint(v) == want
	case int64:
		return uint(v) == want
	case float64:
		return uint(v) == want
	}
	return false
}
