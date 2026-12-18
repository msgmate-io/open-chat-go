package nativehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Platform is the thin surface the host core needs from the operating system.
// Every method is optional: with a nil Platform the core still works and only
// loses native dialogs and notifications (useful in tests).
type Platform interface {
	// PickFile opens a native open-file dialog and returns the chosen path.
	PickFile(title string) (string, error)
	// SaveFile opens a native save dialog and returns the chosen path.
	SaveFile(title string, suggestedName string) (string, error)
	// Notify posts a native notification.
	Notify(title string, body string) error
}

// Options configures a Host.
type Options struct {
	// DataDir is the application data directory. Per-server databases live in
	// <DataDir>/servers and backups in <DataDir>/backups.
	DataDir string
	// Host and Port are the loopback address the embedded runtime binds.
	Host string
	Port int
	// Platform supplies native dialogs and notifications.
	Platform Platform
	// Credentials bootstrap the embedded runtime.
	RootCredentials string
	BotCredentials  string
}

// RuntimeError is the failure the runtime-error page renders. It mirrors the
// payload the mobile shell exposes today.
type RuntimeError struct {
	Source       string `json:"source"`
	Message      string `json:"message"`
	ServerID     string `json:"serverId"`
	ServerLabel  string `json:"serverLabel"`
	UpstreamURL  string `json:"upstreamUrl"`
	FailingURL   string `json:"failingUrl"`
	WebErrorCode int    `json:"webErrorCode,omitempty"`
	HappenedAtMs int64  `json:"happenedAtUnixMs"`
}

// LogResult is the per-server log payload returned to the UI.
type LogResult struct {
	OK     bool   `json:"ok"`
	Active bool   `json:"active"`
	Logs   string `json:"logs"`
}

// Host owns the server list, the active embedded runtime and the host control
// API. All exported methods are safe for concurrent use.
type Host struct {
	mu         sync.Mutex
	opts       Options
	store      *Store
	runtime    *Server
	config     Config
	logs       map[string]string
	runtimeErr *RuntimeError
	pending    *PendingSharedFiles
	token      string
	onError    func(*RuntimeError)
}

// NewHost creates a host rooted at opts.DataDir.
func NewHost(opts Options) (*Host, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("nativehost: DataDir is required")
	}
	if opts.Host == "" {
		opts.Host = "127.0.0.1"
	}
	if opts.Port == 0 {
		opts.Port = 1984
	}
	if opts.RootCredentials == "" {
		opts.RootCredentials = "admin:password"
	}
	if opts.BotCredentials == "" {
		opts.BotCredentials = "bot:password"
	}
	if err := os.MkdirAll(filepath.Join(opts.DataDir, "servers"), 0o700); err != nil {
		return nil, fmt.Errorf("nativehost: create data dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(opts.DataDir, "backups"), 0o700); err != nil {
		return nil, fmt.Errorf("nativehost: create backup dir: %w", err)
	}
	token, err := newHostToken()
	if err != nil {
		return nil, err
	}
	return &Host{
		opts:    opts,
		store:   NewStore(opts.DataDir),
		logs:    map[string]string{},
		pending: NewPendingSharedFiles(),
		token:   token,
	}, nil
}

// Token is the bearer token the embedded web UI presents on host API calls.
// The desktop shell passes it to the page once at startup; it is never written
// to disk.
func (h *Host) Token() string { return h.token }

// BaseURL is the loopback origin the native window loads.
func (h *Host) BaseURL() string {
	return fmt.Sprintf("http://%s:%d", h.opts.Host, h.opts.Port)
}

// DataDir is the application data directory.
func (h *Host) DataDir() string { return h.opts.DataDir }

// Pending returns the OS hand-off buffer (share sheet / open-with).
func (h *Host) Pending() *PendingSharedFiles { return h.pending }

// Start loads the persisted configuration and brings up the active runtime.
func (h *Host) Start() error {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg, err := h.store.Load()
	if err != nil {
		return err
	}
	h.config = cfg
	return h.startActiveLocked()
}

// Stop shuts the active runtime down without changing the configuration.
func (h *Host) Stop() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopLocked()
}

// Config returns the current server list.
func (h *Host) Config() Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.config.ActiveServerID == "" {
		if cfg, err := h.store.Load(); err == nil {
			h.config = cfg
		}
	}
	return h.config
}

// ActiveServerID returns the active server id.
func (h *Host) ActiveServerID() string {
	return h.Config().ActiveServerID
}

// AddServer appends a server without activating it.
func (h *Host) AddServer(label string, rawURL string, routeProxy bool, runtimeEnv map[string]string) (ServerConfig, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg := h.configOrLoadLocked()
	normalized := NormalizeUpstreamURL(rawURL)
	if strings.TrimSpace(rawURL) == "" {
		return ServerConfig{}, errors.New("Server URL is required")
	}
	id := newServerID()
	server := ServerConfig{
		ID:                   id,
		Label:                strings.TrimSpace(label),
		UpstreamURL:          normalized,
		RouteAPIWSToUpstream: routeProxy,
		RuntimeEnv:           NormalizeRuntimeEnv(runtimeEnv),
	}
	if server.Label == "" {
		server.Label = DefaultLabelForURL(normalized)
	}
	cfg.Servers = append(cfg.Servers, server)
	cfg = EnsureDefaultServers(cfg)
	if err := h.store.Save(cfg); err != nil {
		return ServerConfig{}, err
	}
	h.config = cfg
	// Return the stored entry: EnsureDefaultServers may have reordered.
	if stored, ok := cfg.Find(id); ok {
		return stored, nil
	}
	return server, nil
}

// UpdateServer edits an existing server, restarting it when it is active.
func (h *Host) UpdateServer(id string, label string, rawURL string, routeProxy bool, runtimeEnv map[string]string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg := h.configOrLoadLocked()
	server, ok := cfg.Find(id)
	if !ok {
		return errors.New("Server not found")
	}
	server.Label = strings.TrimSpace(label)
	if server.Label == "" {
		server.Label = DefaultLabelForURL(NormalizeUpstreamURL(rawURL))
	}
	server.UpstreamURL = NormalizeUpstreamURL(rawURL)
	server.RouteAPIWSToUpstream = routeProxy
	server.RuntimeEnv = NormalizeRuntimeEnv(runtimeEnv)
	cfg = replaceServer(cfg, server)
	if err := h.store.Save(cfg); err != nil {
		return err
	}
	h.config = cfg
	if cfg.ActiveServerID == id {
		return h.startActiveLocked()
	}
	return nil
}

// RemoveServer deletes a user server. The two built-in servers are protected.
func (h *Host) RemoveServer(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if id == LocalServerID || id == HostedServerID {
		return errors.New("Built-in servers cannot be removed")
	}
	cfg := h.configOrLoadLocked()
	if _, ok := cfg.Find(id); !ok {
		return errors.New("Server not found")
	}
	next := make([]ServerConfig, 0, len(cfg.Servers)-1)
	for _, server := range cfg.Servers {
		if server.ID == id {
			continue
		}
		next = append(next, server)
	}
	cfg.Servers = next
	wasActive := cfg.ActiveServerID == id
	if wasActive {
		cfg.ActiveServerID = LocalServerID
	}
	cfg = EnsureDefaultServers(cfg)
	if err := h.store.Save(cfg); err != nil {
		return err
	}
	h.config = cfg
	_ = os.RemoveAll(h.serverDBPath(id))
	delete(h.logs, id)
	if wasActive {
		return h.startActiveLocked()
	}
	return nil
}

// SetActiveServer switches the active runtime and restarts it.
func (h *Host) SetActiveServer(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg := h.configOrLoadLocked()
	if _, ok := cfg.Find(id); !ok {
		return errors.New("Server not found")
	}
	cfg.ActiveServerID = id
	if err := h.store.Save(cfg); err != nil {
		return err
	}
	h.config = cfg
	return h.startActiveLocked()
}

// RestartServer restarts a server, activating it first when it is not active.
func (h *Host) RestartServer(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg := h.configOrLoadLocked()
	if _, ok := cfg.Find(id); !ok {
		return errors.New("Server not found")
	}
	if cfg.ActiveServerID != id {
		cfg.ActiveServerID = id
		if err := h.store.Save(cfg); err != nil {
			return err
		}
		h.config = cfg
	}
	return h.startActiveLocked()
}

// SetRuntimeEnv replaces a server's runtime environment.
func (h *Host) SetRuntimeEnv(id string, env map[string]string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg := h.configOrLoadLocked()
	server, ok := cfg.Find(id)
	if !ok {
		return errors.New("Server not found")
	}
	server.RuntimeEnv = NormalizeRuntimeEnv(env)
	cfg = replaceServer(cfg, server)
	if err := h.store.Save(cfg); err != nil {
		return err
	}
	h.config = cfg
	if cfg.ActiveServerID == id {
		return h.startActiveLocked()
	}
	return nil
}

// SetOpencodeConfig attaches an opencode/open-chat config file to a server.
func (h *Host) SetOpencodeConfig(id string, path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	path = strings.TrimSpace(path)
	if path != "" {
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("config file not found: %w", err)
		}
		if info.IsDir() {
			return errors.New("config path is a directory")
		}
	}
	cfg := h.configOrLoadLocked()
	server, ok := cfg.Find(id)
	if !ok {
		return errors.New("Server not found")
	}
	server.OpencodeConfigPath = path
	if path == "" {
		server.OpencodeConfigName = ""
		server.OpencodeConfigUpdated = 0
	} else {
		server.OpencodeConfigName = filepath.Base(path)
		server.OpencodeConfigUpdated = time.Now().Unix()
	}
	cfg = replaceServer(cfg, server)
	if err := h.store.Save(cfg); err != nil {
		return err
	}
	h.config = cfg
	if cfg.ActiveServerID == id {
		return h.startActiveLocked()
	}
	return nil
}

// ClearOpencodeConfig detaches the config file.
func (h *Host) ClearOpencodeConfig(id string) error {
	return h.SetOpencodeConfig(id, "")
}

// PickOpencodeConfig asks the platform for a file and attaches it.
func (h *Host) PickOpencodeConfig(id string) (string, error) {
	if h.opts.Platform == nil {
		return "", errors.New("native file picker is not available")
	}
	path, err := h.opts.Platform.PickFile("Select an open-chat config")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", errors.New("no file selected")
	}
	return path, h.SetOpencodeConfig(id, path)
}

// ReadOpencodeConfig returns the attached config file, truncated to maxChars.
func (h *Host) ReadOpencodeConfig(id string, maxChars int) (name string, content string, truncated bool, err error) {
	cfg := h.Config()
	server, ok := cfg.Find(id)
	if !ok {
		return "", "", false, errors.New("Server not found")
	}
	if strings.TrimSpace(server.OpencodeConfigPath) == "" {
		return "", "", false, errors.New("no config file selected")
	}
	raw, err := os.ReadFile(server.OpencodeConfigPath)
	if err != nil {
		return "", "", false, err
	}
	name = server.OpencodeConfigName
	if name == "" {
		name = filepath.Base(server.OpencodeConfigPath)
	}
	text := string(raw)
	if maxChars > 0 && len(text) > maxChars {
		text = text[:maxChars]
		truncated = true
	}
	return name, text, truncated, nil
}

// Logs returns the stored log tail for a server plus the live runtime tail
// when that server is active.
func (h *Host) Logs(id string, maxLines int) LogResult {
	h.mu.Lock()
	defer h.mu.Unlock()

	if maxLines <= 0 {
		maxLines = 300
	}
	lines := splitLogLines(h.logs[id])
	if id == h.config.ActiveServerID && h.runtime != nil {
		lines = append(lines, splitLogLines(h.runtime.RecentLogs(maxLines))...)
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return LogResult{
		OK:     true,
		Active: id == h.config.ActiveServerID,
		Logs:   strings.Join(lines, "\n"),
	}
}

// BackupServer writes a zip of the server database and its config entry. When
// a platform is available the user chooses the destination; otherwise the zip
// lands in <DataDir>/backups and its path is returned.
func (h *Host) BackupServer(id string) (string, error) {
	// Stop first so the SQLite WAL is checkpointed into the database file.
	h.mu.Lock()
	wasActive := h.config.ActiveServerID == id
	if wasActive {
		if err := h.stopLocked(); err != nil {
			h.mu.Unlock()
			return "", err
		}
	}
	h.mu.Unlock()

	path, err := h.writeBackup(id)
	if err != nil {
		if wasActive {
			h.mu.Lock()
			_ = h.startActiveLocked()
			h.mu.Unlock()
		}
		return "", err
	}
	if wasActive {
		h.mu.Lock()
		err = h.startActiveLocked()
		h.mu.Unlock()
		if err != nil {
			return path, err
		}
	}
	return path, nil
}

// ResetServer deletes a server's local database, restarting it when active.
func (h *Host) ResetServer(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	cfg := h.configOrLoadLocked()
	if _, ok := cfg.Find(id); !ok {
		return errors.New("Server not found")
	}
	wasActive := cfg.ActiveServerID == id
	if wasActive {
		if err := h.stopLocked(); err != nil {
			return err
		}
	}
	base := h.serverDBPath(id)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(base + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	delete(h.logs, id)
	if wasActive {
		return h.startActiveLocked()
	}
	return nil
}

// RuntimeError returns the last start/proxy failure, or nil.
func (h *Host) RuntimeError() *RuntimeError {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.runtimeErr == nil {
		return nil
	}
	copy := *h.runtimeErr
	return &copy
}

// SetRuntimeErrorHandler installs a callback for failures reported by async
// host-API operations. The shell uses it to surface a native dialog when a
// restart fails after the HTTP response has already been sent.
func (h *Host) SetRuntimeErrorHandler(fn func(*RuntimeError)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onError = fn
}

// RecordRuntimeError stores an asynchronous failure and notifies the shell.
// The callback runs without the host lock: it may open a native dialog.
func (h *Host) RecordRuntimeError(serverID string, source string, err error) {
	if err == nil {
		return
	}
	h.mu.Lock()
	server, _ := h.config.Find(serverID)
	if server.ID == "" {
		server.ID = serverID
	}
	state := &RuntimeError{
		Source:       source,
		Message:      err.Error(),
		ServerID:     server.ID,
		ServerLabel:  server.Label,
		UpstreamURL:  server.UpstreamURL,
		HappenedAtMs: time.Now().UnixMilli(),
	}
	h.runtimeErr = state
	handler := h.onError
	h.mu.Unlock()
	if handler != nil {
		handler(state)
	}
}

// ClearRuntimeError forgets the last failure.
func (h *Host) ClearRuntimeError() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runtimeErr = nil
}

// RetryActiveServer clears the failure and re-attempts the active runtime.
func (h *Host) RetryActiveServer() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runtimeErr = nil
	return h.startActiveLocked()
}

// startActiveLocked stops the current runtime and starts the active server.
// Callers must hold h.mu.
func (h *Host) startActiveLocked() error {
	cfg := h.config
	if cfg.ActiveServerID == "" {
		loaded, err := h.store.Load()
		if err != nil {
			return err
		}
		cfg = loaded
		h.config = cfg
	}
	server, ok := cfg.Active()
	if !ok {
		return errors.New("no server configured")
	}

	if err := h.stopLocked(); err != nil {
		return err
	}

	effectiveUpstream := DefaultUpstreamURL
	if server.RouteAPIWSToUpstream {
		effectiveUpstream = server.UpstreamURL
	}
	env := NormalizeRuntimeEnv(server.RuntimeEnv)
	env["MOBILE_SESSION_NAMESPACE"] = server.ID
	if path := strings.TrimSpace(server.OpencodeConfigPath); path != "" {
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			h.appendLogLocked(server.ID, "OpenCode config file missing: "+path)
		} else {
			for _, key := range []string{"OPENCODE_CONFIG_PATH", "OPENCODE_CONFIG", "OPENCODE_CONFIG_FILE", "OPEN_CHAT_CONFIG"} {
				env[key] = path
			}
			h.appendLogLocked(server.ID, "OpenCode config loaded from "+path)
		}
	}
	runtimeJSON, err := json.Marshal(env)
	if err != nil {
		return err
	}

	runtime := NewServer()
	runtime.SetHostAPIHandler(h.hostAPIHandler())
	h.appendLogLocked(server.ID, fmt.Sprintf("Starting backend for %s (%s)", server.Label, server.UpstreamURL))
	err = runtime.StartWithRoutingAndRuntimeConfigJSON(
		h.serverDBPath(server.ID),
		h.opts.Host,
		h.opts.Port,
		h.opts.RootCredentials,
		h.opts.BotCredentials,
		effectiveUpstream,
		server.RouteAPIWSToUpstream,
		string(runtimeJSON),
	)
	if err != nil {
		h.appendLogLocked(server.ID, "Failed to start backend: "+err.Error())
		h.runtime = nil
		h.runtimeErr = &RuntimeError{
			Source:       "startup",
			Message:      err.Error(),
			ServerID:     server.ID,
			ServerLabel:  server.Label,
			UpstreamURL:  server.UpstreamURL,
			HappenedAtMs: time.Now().UnixMilli(),
		}
		return err
	}
	h.runtime = runtime
	h.runtimeErr = nil
	h.appendLogBlockLocked(server.ID, runtime.RecentLogs(300))
	return nil
}

// stopLocked stops the current runtime and snapshots its logs. Callers must
// hold h.mu.
func (h *Host) stopLocked() error {
	if h.runtime == nil {
		return nil
	}
	id := h.config.ActiveServerID
	h.appendLogBlockLocked(id, h.runtime.RecentLogs(300))
	err := h.runtime.Stop()
	h.runtime = nil
	return err
}

func (h *Host) appendLogLocked(serverID string, line string) {
	if strings.TrimSpace(serverID) == "" {
		return
	}
	existing := splitLogLines(h.logs[serverID])
	existing = append(existing, line)
	if len(existing) > 500 {
		existing = existing[len(existing)-500:]
	}
	h.logs[serverID] = strings.Join(existing, "\n")
}

func (h *Host) appendLogBlockLocked(serverID string, block string) {
	for _, line := range splitLogLines(block) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		h.appendLogLocked(serverID, line)
	}
}

func splitLogLines(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

func (h *Host) configOrLoadLocked() Config {
	if len(h.config.Servers) > 0 {
		return h.config
	}
	cfg, err := h.store.Load()
	if err != nil {
		return EnsureDefaultServers(Config{})
	}
	h.config = cfg
	return cfg
}

func (h *Host) serverDBPath(serverID string) string {
	return filepath.Join(h.opts.DataDir, "servers", SafeServerID(serverID)+".db")
}

func replaceServer(cfg Config, server ServerConfig) Config {
	for index := range cfg.Servers {
		if cfg.Servers[index].ID == server.ID {
			cfg.Servers[index] = server
			return cfg
		}
	}
	cfg.Servers = append(cfg.Servers, server)
	return cfg
}

func (h *Host) writeBackup(id string) (string, error) {
	cfg := h.Config()
	server, ok := cfg.Find(id)
	if !ok {
		return "", errors.New("Server not found")
	}
	suggested := fmt.Sprintf("open-chat-%s-%s.zip", SafeServerID(id), time.Now().UTC().Format("20060102-150405"))
	dest := filepath.Join(h.opts.DataDir, "backups", suggested)
	if h.opts.Platform != nil {
		chosen, err := h.opts.Platform.SaveFile("Save server backup", suggested)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(chosen) != "" {
			dest = chosen
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return "", err
	}
	if err := writeServerBackup(h.serverDBPath(id), server, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// ServerLogIDs lists the servers we hold log snapshots for, sorted.
func (h *Host) ServerLogIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.logs))
	for id := range h.logs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
