package nativehost

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureDefaultServersAddsBuiltins(t *testing.T) {
	cfg := EnsureDefaultServers(Config{})
	if len(cfg.Servers) != 2 {
		t.Fatalf("expected 2 built-in servers, got %d", len(cfg.Servers))
	}
	if cfg.ActiveServerID != LocalServerID {
		t.Fatalf("expected local server active, got %q", cfg.ActiveServerID)
	}
	if cfg.Servers[0].ID != LocalServerID || cfg.Servers[1].ID != HostedServerID {
		t.Fatalf("unexpected server order: %#v", cfg.Servers)
	}
	if cfg.Servers[0].UpstreamURL != DefaultLocalServerURL {
		t.Fatalf("unexpected local url %q", cfg.Servers[0].UpstreamURL)
	}
	if !cfg.Servers[1].RouteAPIWSToUpstream {
		t.Fatal("hosted server must proxy /api and /ws")
	}
}

// Bundled native/desktop clients serve the same frontend and rely on the
// account-management integration's defaults: device login is enabled and its
// login tile is expanded unless the user/deployment explicitly configures it.
// The built-in server entries must therefore not inject a disabling override.
func TestDefaultServersDoNotDisableDeviceLogin(t *testing.T) {
	cfg := EnsureDefaultServers(Config{})
	for _, server := range cfg.Servers {
		for _, key := range []string{"OCI_DEVICE_LOGIN_ENABLED", "OCI_DEVICE_LOGIN_VISIBLE_BY_DEFAULT"} {
			if _, exists := server.RuntimeEnv[key]; exists {
				t.Fatalf("default server %q unexpectedly overrides %s", server.ID, key)
			}
		}
	}
}

func TestEnsureDefaultServersPreservesCustomEntries(t *testing.T) {
	cfg := EnsureDefaultServers(Config{
		Servers: []ServerConfig{
			{ID: "custom-1", Label: "Work", UpstreamURL: "https://work.example", RouteAPIWSToUpstream: true},
		},
		ActiveServerID: "custom-1",
	})
	if len(cfg.Servers) != 3 {
		t.Fatalf("expected 3 servers, got %d", len(cfg.Servers))
	}
	if cfg.ActiveServerID != "custom-1" {
		t.Fatalf("active id not preserved: %q", cfg.ActiveServerID)
	}
	if got, _ := cfg.Find("custom-1"); got.Label != "Work" {
		t.Fatalf("custom entry lost: %#v", got)
	}
}

func TestNormalizeUpstreamURL(t *testing.T) {
	cases := map[string]string{
		"":                      DefaultUpstreamURL,
		"example.com":           "https://example.com",
		"localhost:1984":        "http://localhost:1984",
		"127.0.0.1:9000":        "http://127.0.0.1:9000",
		"https://msgmate.io":    "https://msgmate.io",
		"http://localhost:1984": "http://localhost:1984",
	}
	for input, want := range cases {
		if got := NormalizeUpstreamURL(input); got != want {
			t.Errorf("NormalizeUpstreamURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	cfg := EnsureDefaultServers(Config{})
	cfg.Servers = append(cfg.Servers, ServerConfig{
		ID:                   "srv-test",
		Label:                "Test",
		UpstreamURL:          "https://test.example",
		RouteAPIWSToUpstream: true,
		RuntimeEnv:           map[string]string{"FOO": "bar"},
	})
	cfg.ActiveServerID = "srv-test"
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	server, ok := loaded.Find("srv-test")
	if !ok {
		t.Fatal("custom server missing after round trip")
	}
	if server.RuntimeEnv["FOO"] != "bar" {
		t.Fatalf("runtime env lost: %#v", server.RuntimeEnv)
	}
	if loaded.ActiveServerID != "srv-test" {
		t.Fatalf("active id lost: %q", loaded.ActiveServerID)
	}
}

func TestParseImportedConfigKeys(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"upstreamUrl", `{"upstreamUrl":"https://a.example"}`},
		{"hostUrl", `{"hostUrl":"https://a.example"}`},
		{"host", `{"host":"a.example"}`},
		{"baseUrl", `{"baseUrl":"https://a.example"}`},
		{"HOST", `{"HOST":"a.example"}`},
		{"env", `{"env":{"OPEN_CHAT_HOST":"a.example"}}`},
		{"runtimeEnv", `{"runtimeEnv":{"HOST":"a.example"}}`},
	}
	for _, tc := range cases {
		result := ParseImportedConfig(tc.raw)
		if result.ParseError != "" {
			t.Errorf("%s: unexpected parse error %q", tc.name, result.ParseError)
			continue
		}
		if !strings.Contains(result.HostURL, "a.example") {
			t.Errorf("%s: host url = %q", tc.name, result.HostURL)
		}
	}
}

func TestParseImportedConfigCanonicalizesLoopback(t *testing.T) {
	result := ParseImportedConfig(`{"host":"127.0.0.1","PORT":"1984"}`)
	if result.HostURL != DefaultLocalServerURL {
		t.Fatalf("host url = %q, want %q", result.HostURL, DefaultLocalServerURL)
	}
}

func TestParseImportedConfigRejectsMissingHost(t *testing.T) {
	result := ParseImportedConfig(`{"foo":"bar"}`)
	if result.ParseError == "" {
		t.Fatal("expected a parse error")
	}
}

func TestParseImportedConfigCapturesRuntimeEnv(t *testing.T) {
	result := ParseImportedConfig(`{"host":"https://a.example","env":{"FOO":"bar","baz":1}}`)
	if result.HostURL != "https://a.example" {
		t.Fatalf("host url = %q", result.HostURL)
	}
	if result.RuntimeEnv["FOO"] != "bar" {
		t.Fatalf("FOO = %q", result.RuntimeEnv["FOO"])
	}
	if result.RuntimeEnv["BAZ"] != "1" {
		t.Fatalf("BAZ = %q", result.RuntimeEnv["BAZ"])
	}
}

func TestHostCRUDWithoutStarting(t *testing.T) {
	host, err := NewHost(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new host: %v", err)
	}
	// Load defaults without starting the heavy runtime.
	cfg, err := host.store.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	host.config = cfg

	added, err := host.AddServer("Work", "work.example", true, map[string]string{"foo": "bar"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if added.UpstreamURL != "https://work.example" {
		t.Fatalf("upstream = %q", added.UpstreamURL)
	}
	if added.RuntimeEnv["FOO"] != "bar" {
		t.Fatalf("runtime env not normalized: %#v", added.RuntimeEnv)
	}

	if err := host.UpdateServer(added.ID, "Work 2", "https://work2.example", true, nil); err != nil {
		t.Fatalf("update: %v", err)
	}
	cfg = host.Config()
	updated, ok := cfg.Find(added.ID)
	if !ok || updated.Label != "Work 2" {
		t.Fatalf("update not applied: %#v", updated)
	}

	if err := host.RemoveServer(added.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	cfg = host.Config()
	if _, ok := cfg.Find(added.ID); ok {
		t.Fatal("server still present after remove")
	}
}

func TestHostRejectsRemovingBuiltins(t *testing.T) {
	host, err := NewHost(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new host: %v", err)
	}
	cfg, _ := host.store.Load()
	host.config = cfg
	if err := host.RemoveServer(LocalServerID); err == nil {
		t.Fatal("expected an error removing the local server")
	}
}

func TestHostAPIAuthAndConfig(t *testing.T) {
	host, err := NewHost(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new host: %v", err)
	}
	cfg, _ := host.store.Load()
	host.config = cfg

	handler := host.hostAPIHandler()

	// Without a token the surface is closed.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, HostAPIPath+"/config", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, HostAPIPath+"/config", nil)
	req.Header.Set("X-OpenChat-Host-Token", host.Token())
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got Config
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Servers) != 2 {
		t.Fatalf("config servers = %d", len(got.Servers))
	}
}

func TestHostAPIAddServer(t *testing.T) {
	host, err := NewHost(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new host: %v", err)
	}
	cfg, _ := host.store.Load()
	host.config = cfg
	handler := host.hostAPIHandler()

	body := `{"url":"https://work.example","label":"Work","routeApiWsToUpstream":true,"runtimeEnv":{"foo":"bar"}}`
	req := httptest.NewRequest(http.MethodPost, HostAPIPath+"/servers", strings.NewReader(body))
	req.Header.Set("X-OpenChat-Host-Token", host.Token())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !host.Config().HasServer("Work") {
		t.Fatal("server not persisted")
	}
}

func TestWriteServerBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "servers", "local.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("sqlite-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backup.zip")
	server := ServerConfig{ID: LocalServerID, Label: "Local"}
	if err := writeServerBackup(dbPath, server, dest); err != nil {
		t.Fatalf("backup: %v", err)
	}
	info, err := os.Stat(dest)
	if err != nil || info.Size() == 0 {
		t.Fatalf("backup missing or empty: %v", err)
	}
}

// HasServer is a tiny test helper.
func (c Config) HasServer(label string) bool {
	for _, server := range c.Servers {
		if server.Label == label {
			return true
		}
	}
	return false
}
