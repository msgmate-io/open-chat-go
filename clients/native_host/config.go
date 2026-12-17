package nativehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// The native host keeps one configuration file per installation. It is shared
// by every native shell (Android today, desktop next): the Go layer owns the
// server list, the per-server data directories and the lifecycle, while the
// platform shell only renders the webview and supplies native dialogs.
const (
	// LocalServerID is the always-present embedded runtime. It owns a local
	// SQLite database and is the server a fresh install starts on.
	LocalServerID = "local-server"
	// HostedServerID is the always-present proxied server that fronts the
	// hosted upstream. Its local instance serves the bundled frontend and
	// forwards /api and /ws upstream with a namespaced session cookie.
	HostedServerID = "msgmate-default"

	DefaultLocalServerURL    = "http://localhost:1984"
	DefaultUpstreamURL       = "https://msgmate.io"
	DefaultLocalServerLabel  = "Local"
	DefaultHostedServerLabel = "msgmate.io"

	// DefaultSessionCookieName is the cookie the embedded server uses for a
	// local (non-proxied) server session.
	DefaultSessionCookieName = "session_id"
)

// ServerConfig describes one entry in the server switcher. The JSON field
// names match the existing mobile bridge payload exactly so the web UI keeps
// working unchanged.
type ServerConfig struct {
	ID                     string            `json:"id"`
	Label                  string            `json:"label"`
	UpstreamURL            string            `json:"upstreamUrl"`
	RouteAPIWSToUpstream   bool              `json:"routeApiWsToUpstream"`
	RuntimeEnv             map[string]string `json:"runtimeEnv,omitempty"`
	OpencodeConfigPath     string            `json:"opencodeConfigPath,omitempty"`
	OpencodeConfigName     string            `json:"opencodeConfigName,omitempty"`
	OpencodeConfigUpdated  int64             `json:"opencodeConfigUpdatedAtUnix,omitempty"`
	IsAuthenticated        bool              `json:"isAuthenticated,omitempty"`
	SessionCookieNamespace string            `json:"sessionCookieNamespace,omitempty"`
}

// Config is the persisted server list. ActiveServerID always names an entry in
// Servers after normalization.
type Config struct {
	Servers        []ServerConfig `json:"servers"`
	ActiveServerID string         `json:"activeServerId"`
}

// Active returns the active server, falling back to the first entry.
func (c Config) Active() (ServerConfig, bool) {
	for _, server := range c.Servers {
		if server.ID == c.ActiveServerID {
			return server, true
		}
	}
	if len(c.Servers) > 0 {
		return c.Servers[0], true
	}
	return ServerConfig{}, false
}

// Find returns the server with the given id.
func (c Config) Find(id string) (ServerConfig, bool) {
	id = strings.TrimSpace(id)
	for _, server := range c.Servers {
		if server.ID == id {
			return server, true
		}
	}
	return ServerConfig{}, false
}

var serverIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// NormalizeUpstreamURL mirrors the mobile client: an empty value means the
// hosted default, a bare host gets http:// for loopback and https:// otherwise.
func NormalizeUpstreamURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultUpstreamURL
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	lower := strings.ToLower(trimmed)
	isLoopback := strings.HasPrefix(lower, "localhost") ||
		strings.HasPrefix(lower, "127.0.0.1") ||
		strings.HasPrefix(lower, "[::1]") ||
		lower == "::1"
	if isLoopback {
		return "http://" + trimmed
	}
	return "https://" + trimmed
}

// DefaultLabelForURL names a server after its URL unless it is the hosted one.
func DefaultLabelForURL(url string) string {
	if strings.EqualFold(strings.TrimSpace(url), DefaultUpstreamURL) {
		return DefaultHostedServerLabel
	}
	return strings.TrimSpace(url)
}

// EnsureDefaultServers guarantees the two built-in servers exist and that the
// active id resolves. It preserves any user configuration attached to them.
func EnsureDefaultServers(cfg Config) Config {
	servers := make([]ServerConfig, 0, len(cfg.Servers)+2)
	var local ServerConfig
	var hosted ServerConfig
	custom := make([]ServerConfig, 0, len(cfg.Servers))

	for _, server := range cfg.Servers {
		switch server.ID {
		case LocalServerID:
			local = server
		case HostedServerID:
			hosted = server
		default:
			custom = append(custom, server)
		}
	}

	local.ID = LocalServerID
	local.Label = DefaultLocalServerLabel
	local.UpstreamURL = DefaultLocalServerURL
	local.RouteAPIWSToUpstream = false
	if local.RuntimeEnv == nil {
		local.RuntimeEnv = map[string]string{}
	}

	// A configured proxy entry pointing at the hosted upstream keeps its
	// runtime env and opencode selection, exactly like the mobile host.
	for _, server := range custom {
		if server.RouteAPIWSToUpstream && strings.EqualFold(server.UpstreamURL, DefaultUpstreamURL) {
			hosted = server
			break
		}
	}
	hosted.ID = HostedServerID
	hosted.Label = DefaultHostedServerLabel
	hosted.UpstreamURL = DefaultUpstreamURL
	hosted.RouteAPIWSToUpstream = true
	if hosted.RuntimeEnv == nil {
		hosted.RuntimeEnv = map[string]string{}
	}

	servers = append(servers, local, hosted)
	seen := map[string]struct{}{LocalServerID: {}, HostedServerID: {}}
	for _, server := range custom {
		server.ID = strings.TrimSpace(server.ID)
		if server.ID == "" || !serverIDPattern.MatchString(server.ID) {
			continue
		}
		if _, ok := seen[server.ID]; ok {
			continue
		}
		if server.UpstreamURL == "" {
			continue
		}
		server.UpstreamURL = NormalizeUpstreamURL(server.UpstreamURL)
		if server.Label == "" {
			server.Label = DefaultLabelForURL(server.UpstreamURL)
		}
		if server.RuntimeEnv == nil {
			server.RuntimeEnv = map[string]string{}
		}
		seen[server.ID] = struct{}{}
		servers = append(servers, server)
	}

	activeID := strings.TrimSpace(cfg.ActiveServerID)
	if activeID == "" {
		activeID = LocalServerID
	}
	found := false
	for _, server := range servers {
		if server.ID == activeID {
			found = true
			break
		}
	}
	if !found {
		activeID = LocalServerID
	}

	return Config{Servers: servers, ActiveServerID: activeID}
}

// MigrateLegacyConfig builds a config from the single-server settings the
// pre-multi-server clients persisted (upstream url + route proxy flag).
func MigrateLegacyConfig(upstreamURL string, routeProxy bool) Config {
	normalized := NormalizeUpstreamURL(upstreamURL)
	active := LocalServerID
	if routeProxy {
		active = HostedServerID
	}
	return EnsureDefaultServers(Config{
		Servers: []ServerConfig{
			{
				ID:                   HostedServerID,
				Label:                DefaultHostedServerLabel,
				UpstreamURL:          normalized,
				RouteAPIWSToUpstream: true,
			},
		},
		ActiveServerID: active,
	})
}

// NormalizeRuntimeEnv uppercases keys, trims values and drops empty keys. The
// web UI sends keys that may still carry mixed case.
func NormalizeRuntimeEnv(env map[string]string) map[string]string {
	result := make(map[string]string, len(env))
	for key, value := range env {
		normalized := strings.ToUpper(strings.TrimSpace(key))
		if normalized == "" {
			continue
		}
		result[normalized] = strings.TrimSpace(value)
	}
	return result
}

// SortedEnvKeys returns the keys in stable order so log output and JSON are
// deterministic.
func SortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Store persists a Config as JSON with an atomic replace, so a crash during a
// write never leaves a truncated server list behind.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore creates a store at <dir>/servers.json.
func NewStore(dir string) *Store {
	return &Store{path: filepath.Join(dir, "servers.json")}
}

// Path returns the config file location (useful for backups and diagnostics).
func (s *Store) Path() string { return s.path }

// Load reads the config, returning defaults when the file is missing. A
// corrupt file returns an error instead of silently discarding the server list.
func (s *Store) Load() (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return EnsureDefaultServers(Config{}), nil
		}
		return Config{}, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return EnsureDefaultServers(Config{}), nil
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", s.path, err)
	}
	return EnsureDefaultServers(cfg), nil
}

// Save writes the config atomically.
func (s *Store) Save(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg = EnsureDefaultServers(cfg)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".servers-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}

// SafeServerID maps a config id to a filesystem-safe name.
func SafeServerID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || !serverIDPattern.MatchString(id) {
		return "server"
	}
	return id
}
