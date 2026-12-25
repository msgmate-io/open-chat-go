package nativehost

import (
	"backend/api/msgmate"
	"backend/cmd"
	"backend/database"
	"backend/integrations"
	"backend/queue"
	"backend/runtimecfg"
	"backend/server"
	"backend/server/util"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"github.com/hibiken/asynqmon"
	"gorm.io/gorm"
)

const (
	defaultHost               = "127.0.0.1"
	defaultPort               = 1984
	defaultRootCredentials    = "admin:password"
	defaultBotCredentials     = "bot:password"
	defaultAsynqConcurrency   = 4
	defaultSQLiteRelativePath = "data.db"
	defaultMobileUpstreamURL  = "https://msgmate.io"
	redisModeEmbedded         = "embedded"
)

type mobileRedisRuntime struct {
	ConnOpt asynq.RedisConnOpt
	Address string
	Cleanup func()
}

type mobileOpenChatConfig struct {
	Env          map[string]interface{}            `json:"env"`
	Integrations map[string]map[string]interface{} `json:"integrations"`
	Bootstrap    *mobileOpenChatBootstrapConfig    `json:"bootstrap,omitempty"`
}

type mobileOpenChatBootstrapConfig struct {
	Bots     json.RawMessage                     `json:"bots,omitempty"`
	SSH      *mobileOpenChatSSHBootstrapCfg      `json:"ssh,omitempty"`
	Opencode *mobileOpenChatOpencodeBootstrapCfg `json:"opencode,omitempty"`
}

type mobileOpenChatSSHBootstrapCfg struct {
	Owner        string          `json:"owner,omitempty"`
	Owners       []string        `json:"owners,omitempty"`
	Keys         json.RawMessage `json:"keys,omitempty"`
	Servers      json.RawMessage `json:"servers,omitempty"`
	KeyGrants    json.RawMessage `json:"key_grants,omitempty"`
	ServerGrants json.RawMessage `json:"server_grants,omitempty"`
}

type mobileOpenChatOpencodeBootstrapCfg struct {
	Owner    string          `json:"owner,omitempty"`
	Owners   []string        `json:"owners,omitempty"`
	Projects json.RawMessage `json:"projects,omitempty"`
}

var mobileIntegrationsRegisterOnce sync.Once

type Server struct {
	mu sync.Mutex

	httpServer     *http.Server
	workerServer   *asynq.Server
	queueClient    *asynq.Client
	asynqUI        *asynqmon.HTTPHandler
	redisRuntime   *mobileRedisRuntime
	host           string
	port           int
	running        bool
	lastStartErr   string
	lastWorkerErr  string
	logLines       []string
	hostAPIHandler http.Handler
}

func NewServer() *Server {
	return &Server{logLines: make([]string, 0, 512)}
}

// SetHostAPIHandler installs the loopback control surface the native shells
// mount on the embedded server. It must be called before Start; the handler is
// served for /__openchat_host/ only and never reaches the upstream proxy.
func (s *Server) SetHostAPIHandler(handler http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostAPIHandler = handler
}

func (s *Server) Start(dbPath string, host string, port int) error {
	return s.startInternal(
		dbPath,
		host,
		port,
		defaultRootCredentials,
		defaultBotCredentials,
		defaultMobileUpstreamURL,
		true,
		nil,
	)
}

func (s *Server) StartWithCredentials(dbPath string, host string, port int, rootCredentials string, botCredentials string) error {
	return s.startInternal(
		dbPath,
		host,
		port,
		rootCredentials,
		botCredentials,
		defaultMobileUpstreamURL,
		true,
		nil,
	)
}

func (s *Server) StartWithRouting(
	dbPath string,
	host string,
	port int,
	rootCredentials string,
	botCredentials string,
	mobileUpstreamURL string,
	routeAPIWSUpstream bool,
) error {
	return s.startInternal(
		dbPath,
		host,
		port,
		rootCredentials,
		botCredentials,
		mobileUpstreamURL,
		routeAPIWSUpstream,
		nil,
	)
}

func (s *Server) StartWithRoutingAndRuntimeConfigJSON(
	dbPath string,
	host string,
	port int,
	rootCredentials string,
	botCredentials string,
	mobileUpstreamURL string,
	routeAPIWSUpstream bool,
	runtimeConfigJSON string,
) error {
	runtimeConfig, err := parseRuntimeConfigJSON(runtimeConfigJSON)
	if err != nil {
		s.appendLog("invalid runtime config JSON: %v", err)
		return err
	}

	return s.startInternal(
		dbPath,
		host,
		port,
		rootCredentials,
		botCredentials,
		mobileUpstreamURL,
		routeAPIWSUpstream,
		runtimeConfig,
	)
}

func (s *Server) RecentLogs(maxLines int) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.logLines) == 0 {
		return ""
	}
	if maxLines <= 0 || maxLines >= len(s.logLines) {
		return strings.Join(s.logLines, "\n")
	}
	start := len(s.logLines) - maxLines
	return strings.Join(s.logLines[start:], "\n")
}

func (s *Server) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.running {
		s.appendLogLocked("stop requested but server is already stopped")
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var stopErrs []string
	if s.httpServer != nil {
		if err := s.httpServer.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			stopErrs = append(stopErrs, err.Error())
		}
	}
	if s.workerServer != nil {
		s.workerServer.Shutdown()
	}
	if s.asynqUI != nil {
		s.asynqUI.Close()
	}
	if s.queueClient != nil {
		s.queueClient.Close()
	}
	if s.redisRuntime != nil && s.redisRuntime.Cleanup != nil {
		s.redisRuntime.Cleanup()
	}

	s.httpServer = nil
	s.workerServer = nil
	s.queueClient = nil
	s.asynqUI = nil
	s.redisRuntime = nil
	s.running = false
	s.appendLogLocked("server stopped")

	if len(stopErrs) > 0 {
		s.appendLogLocked("server stop completed with errors: %s", strings.Join(stopErrs, "; "))
		return fmt.Errorf("failed to stop cleanly: %s", strings.Join(stopErrs, "; "))
	}

	return nil
}

func (s *Server) BaseURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host == "" || s.port == 0 {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", s.host, s.port)
}

func (s *Server) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Server) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastStartErr
}

// defaultDeviceLoginRuntimeValues returns the native-host defaults for the
// user-authorized device login introduced in ci#1898. Device login is enabled
// and expanded on the login screen on every native shell (web/mobile/desktop),
// with the documented ten minute code lifetime.
func defaultDeviceLoginRuntimeValues() map[string]runtimecfg.Value {
	return map[string]runtimecfg.Value{
		"OCI_DEVICE_LOGIN_ENABLED":            {Value: "true", Sensitive: false},
		"OCI_DEVICE_LOGIN_VISIBLE_BY_DEFAULT": {Value: "true", Sensitive: false},
		"OCI_DEVICE_LOGIN_TTL_SECONDS":        {Value: "600", Sensitive: false},
	}
}

func (s *Server) LastWorkerError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastWorkerErr
}

func (s *Server) startInternal(
	dbPath string,
	host string,
	port int,
	rootCredentials string,
	botCredentials string,
	mobileUpstreamURL string,
	routeAPIWSUpstream bool,
	runtimeOverrides map[string]string,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		s.appendLogLocked("start requested but server is already running")
		return errors.New("server already running")
	}

	host = strings.TrimSpace(host)
	if host == "" {
		host = defaultHost
	}

	if port == 0 {
		port = defaultPort
	}
	if port < 1 || port > 65535 {
		s.appendLogLocked("invalid port: %d", port)
		return fmt.Errorf("invalid port %d", port)
	}

	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		dbPath = defaultSQLiteRelativePath
	}

	mobileUpstreamURL = strings.TrimSpace(mobileUpstreamURL)
	if mobileUpstreamURL == "" {
		mobileUpstreamURL = defaultMobileUpstreamURL
	}

	resolvedRuntimeOverrides := runtimeOverrides
	openChatBootstrap := runtimecfg.OpenChatBootstrap{}
	openChatConfigSource := ""
	if len(runtimeOverrides) > 0 {
		var deriveErr error
		resolvedRuntimeOverrides, openChatBootstrap, openChatConfigSource, deriveErr = deriveRuntimeOverridesAndBootstrap(runtimeOverrides)
		if deriveErr != nil {
			s.lastStartErr = deriveErr.Error()
			s.appendLogLocked("failed to resolve open-chat config bootstrap: %v", deriveErr)
			return deriveErr
		}
	}

	redisRuntime, err := resolveMobileRedisRuntime()
	if err != nil {
		s.lastStartErr = err.Error()
		s.appendLogLocked("failed to resolve redis runtime: %v", err)
		return err
	}

	queueClient := asynq.NewClient(redisRuntime.ConnOpt)
	queueInspector := asynq.NewInspector(redisRuntime.ConnOpt)
	asynqUIHandler := asynqmon.New(asynqmon.Options{
		RootPath:     "/admin/asynq/ui",
		RedisConnOpt: redisRuntime.ConnOpt,
		ReadOnly:     false,
	})

	mobileIntegrationsRegisterOnce.Do(func() {
		integrations.EnsureLoaded()
		database.RegisterExternalModels(integrations.AdditionalModels()...)
		for _, migration := range integrations.AdditionalMigrations() {
			database.RegisterExternalMigrations(database.FunctionMigration{
				Name: migration.Name,
				Run:  migration.Run,
			})
		}
	})

	DB := database.SetupDatabase(database.DBConfig{
		Backend:  "sqlite",
		FilePath: dbPath,
		Debug:    false,
		ResetDB:  false,
	})

	if err := database.SeedModelConfigs(DB); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}

	adminUser, botUser, err := ensureBootstrapUsers(DB, rootCredentials, botCredentials)
	if err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}

	if err := cmd.ApplyBotBootstrapConfigFiles(DB, openChatBootstrap.BotSpecs, false); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}
	integrationBotDecls := integrations.BotBootstrapDeclarations()
	integrationBotConfigs := make([]extiface.BotBootstrapConfig, 0, len(integrationBotDecls))
	for _, decl := range integrationBotDecls {
		integrationBotConfigs = append(integrationBotConfigs, decl.Config)
		sourcePrefix := fmt.Sprintf("integration:%s.bot_bootstrap_configs[%d]", decl.IntegrationName, decl.Index)
		if err := cmd.ApplyIntegrationBotBootstrapConfigs(DB, sourcePrefix, []extiface.BotBootstrapConfig{decl.Config}, false); err != nil {
			cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
			s.lastStartErr = err.Error()
			return err
		}
	}

	if err := cmd.ApplySSHBootstrapSourcesWithGrants(
		DB,
		adminUser.Username,
		openChatBootstrap.SSHDefaultOwners,
		openChatBootstrap.SSHKeySpecs,
		openChatBootstrap.SSHServerSpecs,
		openChatBootstrap.SSHKeyGrantSpecs,
		openChatBootstrap.SSHServerGrantSpecs,
	); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}

	if err := cmd.ApplyOpencodeBootstrapSources(
		DB,
		adminUser.Username,
		openChatBootstrap.OpencodeDefaultOwners,
		openChatBootstrap.OpencodeProjectSpecs,
	); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}

	runtimeValues := map[string]runtimecfg.Value{
		"DB_BACKEND":              {Value: "sqlite", Sensitive: false},
		"DB_PATH":                 {Value: dbPath, Sensitive: false},
		"HOST":                    {Value: host, Sensitive: false},
		"PORT":                    {Value: fmt.Sprintf("%d", port), Sensitive: false},
		"FRONTEND_PROXY":          {Value: "", Sensitive: false},
		"REDIS_MODE":              {Value: redisModeEmbedded, Sensitive: false},
		"REDIS_URL":               {Value: redisRuntime.Address, Sensitive: true},
		"START_WORKER":            {Value: "true", Sensitive: false},
		"ASYNQ_CONCURRENCY":       {Value: fmt.Sprintf("%d", defaultAsynqConcurrency), Sensitive: false},
		"ROOT_CREDENTIALS":        {Value: rootCredentials, Sensitive: true},
		"DEFAULT_BOT_CREDENTIALS": {Value: botCredentials, Sensitive: true},
		"MOBILE_UPSTREAM_URL":     {Value: mobileUpstreamURL, Sensitive: false},
		"MOBILE_ROUTE_API_WS_TO_UPSTREAM": {
			Value:     fmt.Sprintf("%t", routeAPIWSUpstream),
			Sensitive: false,
		},
		"MOBILE_SESSION_NAMESPACE":        {Value: "", Sensitive: false},
		"MOBILE_API_CACHE_ENABLED":        {Value: "true", Sensitive: false},
		"MOBILE_API_CACHE_TTL_SECONDS":    {Value: "600", Sensitive: false},
		"MOBILE_API_CACHE_MAX_BODY_BYTES": {Value: "524288", Sensitive: false},
		"MOBILE_API_CACHE_MAX_ROWS":       {Value: "1000", Sensitive: false},
		"SIGNUP_REQUIRES_ADMIN_APPROVAL":  {Value: "false", Sensitive: false},
	}
	for key, value := range defaultDeviceLoginRuntimeValues() {
		runtimeValues[key] = value
	}
	for _, decl := range integrations.RuntimeEnvDeclarations() {
		if _, exists := runtimeValues[decl.Key]; exists {
			continue
		}
		runtimeValues[decl.Key] = runtimecfg.Value{
			Value:     os.Getenv(decl.Key),
			Sensitive: decl.Sensitive,
		}
	}
	sessionNamespace := strings.TrimSpace(resolvedRuntimeOverrides["MOBILE_SESSION_NAMESPACE"])
	if sessionNamespace != "" {
		runtimeValues["MOBILE_SESSION_NAMESPACE"] = runtimecfg.Value{Value: sessionNamespace, Sensitive: false}
	}
	appliedOverrideKeys, blockedOverrideKeys := classifyRuntimeOverrides(resolvedRuntimeOverrides)
	applyRuntimeOverrides(runtimeValues, resolvedRuntimeOverrides)
	if err := syncProcessEnvFromRuntimeValues(runtimeValues); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}
	runtimecfg.SetAll(runtimeValues)

	providerSyncResult, err := database.SyncDefaultBotModelsByProviderKeys(DB, botUser.Name)
	if err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}
	log.Printf(
		"Synced default bot provider-key model access bot=%s assigned=%d unassigned=%d skipped_unmanaged=%d skipped_invalid=%d",
		botUser.Name,
		providerSyncResult.Assigned,
		providerSyncResult.Unassigned,
		providerSyncResult.SkippedUnmanaged,
		providerSyncResult.SkippedInvalid,
	)
	if err := cmd.SyncBotsInheritingDefaultModelAccess(DB, botUser.Name, integrationBotConfigs); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}
	s.appendLogLocked(
		"provider-key model sync assigned=%d unassigned=%d skipped_unmanaged=%d skipped_invalid=%d",
		providerSyncResult.Assigned,
		providerSyncResult.Unassigned,
		providerSyncResult.SkippedUnmanaged,
		providerSyncResult.SkippedInvalid,
	)

	if err := msgmate.SyncAutomatedBotProfiles(DB); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}
	if err := server.SetupBaseConnections(DB, adminUser.ID, botUser.ID); err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		return err
	}
	runtimecfg.SetOpenChatBootstrap(openChatBootstrap)

	s.appendLogLocked(
		"starting server host=%s port=%d route_api_ws=%t upstream=%s runtime_overrides_applied=%d runtime_overrides_blocked=%d",
		host,
		port,
		routeAPIWSUpstream,
		mobileUpstreamURL,
		len(appliedOverrideKeys),
		len(blockedOverrideKeys),
	)
	if len(appliedOverrideKeys) > 0 {
		s.appendLogLocked("runtime override keys: %s", strings.Join(appliedOverrideKeys, ", "))
	}
	if len(blockedOverrideKeys) > 0 {
		s.appendLogLocked("blocked runtime override keys: %s", strings.Join(blockedOverrideKeys, ", "))
	}
	if openChatConfigSource != "" {
		s.appendLogLocked(
			"open-chat config applied source=%s bot_specs=%d ssh_key_specs=%d ssh_server_specs=%d ssh_key_grant_specs=%d ssh_server_grant_specs=%d",
			openChatConfigSource,
			len(openChatBootstrap.BotSpecs),
			len(openChatBootstrap.SSHKeySpecs),
			len(openChatBootstrap.SSHServerSpecs),
			len(openChatBootstrap.SSHKeyGrantSpecs),
			len(openChatBootstrap.SSHServerGrantSpecs),
		)
	}

	httpServer, wsHandler, _, err := server.BackendServer(
		DB,
		queueClient,
		queueInspector,
		asynqUIHandler,
		host,
		uint16(port),
		false,
		"",
		normalizeSessionCookieDomain(host),
		false,
	)
	if err != nil {
		cleanupMobileRuntime(redisRuntime, queueClient, asynqUIHandler)
		s.lastStartErr = err.Error()
		s.appendLogLocked("failed to initialize backend server: %v", err)
		return err
	}
	if s.hostAPIHandler != nil {
		backendHandler := httpServer.Handler
		hostAPIHandler := s.hostAPIHandler
		httpServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, HostAPIPath) || r.URL.Path == "/__openchat_host" {
				hostAPIHandler.ServeHTTP(w, r)
				return
			}
			backendHandler.ServeHTTP(w, r)
		})
	}

	workerServer := asynq.NewServer(
		redisRuntime.ConnOpt,
		asynq.Config{
			Concurrency: defaultAsynqConcurrency,
			Queues: map[string]int{
				queue.QueueDefault: 1,
			},
		},
	)

	processor := &queue.Processor{
		DB:          DB,
		BackendHost: fmt.Sprintf("http://%s:%d", host, port),
		WSHandler:   wsHandler,
	}

	go func() {
		if runErr := workerServer.Run(processor.NewServeMux()); runErr != nil {
			s.mu.Lock()
			s.lastWorkerErr = runErr.Error()
			s.appendLogLocked("worker stopped with error: %v", runErr)
			s.mu.Unlock()
		}
	}()

	go func() {
		if serveErr := httpServer.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			s.mu.Lock()
			s.lastStartErr = serveErr.Error()
			s.running = false
			s.appendLogLocked("http server stopped with error: %v", serveErr)
			s.mu.Unlock()
		}
	}()

	s.httpServer = httpServer
	s.workerServer = workerServer
	s.queueClient = queueClient
	s.asynqUI = asynqUIHandler
	s.redisRuntime = redisRuntime
	s.host = host
	s.port = port
	s.running = true
	s.lastStartErr = ""
	s.appendLogLocked("server started at http://%s:%d", host, port)

	return nil
}

func ensureBootstrapUsers(DB *gorm.DB, rootCredentials string, botCredentials string) (*database.User, *database.User, error) {
	rootUser, rootPassword, err := parseCredentials(rootCredentials, "root credentials")
	if err != nil {
		return nil, nil, err
	}
	botUser, botPassword, err := parseCredentials(botCredentials, "bot credentials")
	if err != nil {
		return nil, nil, err
	}

	createErr, admin := util.CreateRootUser(DB, rootUser, rootPassword)
	if createErr != nil {
		return nil, nil, createErr
	}

	createErr, bot := util.CreateUser(DB, botUser, botPassword, false)
	if createErr != nil {
		return nil, nil, createErr
	}
	if bot != nil && !bot.IsAutomated {
		bot.IsAutomated = true
		if err := DB.Save(bot).Error; err != nil {
			return nil, nil, err
		}
	}

	return admin, bot, nil
}

func cleanupMobileRuntime(redisRuntime *mobileRedisRuntime, queueClient *asynq.Client, asynqUIHandler *asynqmon.HTTPHandler) {
	if asynqUIHandler != nil {
		asynqUIHandler.Close()
	}
	if queueClient != nil {
		queueClient.Close()
	}
	if redisRuntime != nil && redisRuntime.Cleanup != nil {
		redisRuntime.Cleanup()
	}
}

func resolveMobileRedisRuntime() (*mobileRedisRuntime, error) {
	redisServer, err := miniredis.Run()
	if err != nil {
		return nil, fmt.Errorf("failed to start embedded redis: %w", err)
	}

	address := redisServer.Addr()
	return &mobileRedisRuntime{
		ConnOpt: asynq.RedisClientOpt{Addr: address},
		Address: address,
		Cleanup: redisServer.Close,
	}, nil
}

func parseCredentials(raw string, label string) (string, string, error) {
	parts := strings.SplitN(raw, ":", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", fmt.Errorf("%s must be in format username:password", label)
	}
	return parts[0], parts[1], nil
}

func normalizeSessionCookieDomain(host string) string {
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]")
	if host == "" {
		return ""
	}
	if host == "0.0.0.0" || host == "::" || host == "localhost" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ""
	}
	return host
}

func resolveOpenChatConfigSpec(overrides map[string]string) string {
	if len(overrides) == 0 {
		return ""
	}
	candidates := []string{"OPEN_CHAT_CONFIG", "OPENCODE_CONFIG_PATH", "OPENCODE_CONFIG", "OPENCODE_CONFIG_FILE"}
	for _, key := range candidates {
		value := strings.TrimSpace(overrides[key])
		if value != "" {
			return value
		}
	}
	return ""
}

func resolveOpenChatConfigSource(raw string) ([]byte, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", nil
	}
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed), "inline runtime config", nil
	}
	content, err := os.ReadFile(trimmed)
	if err != nil {
		return nil, "", fmt.Errorf("failed reading open-chat config path %q: %w", trimmed, err)
	}
	return content, trimmed, nil
}

func decodeOpenChatConfig(raw []byte, source string) (mobileOpenChatConfig, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return mobileOpenChatConfig{}, nil
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	cfg := mobileOpenChatConfig{}
	if err := decoder.Decode(&cfg); err != nil {
		return mobileOpenChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}

	var trailing interface{}
	if err := decoder.Decode(&trailing); err != nil {
		if errors.Is(err, io.EOF) {
			return cfg, nil
		}
		return mobileOpenChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	return mobileOpenChatConfig{}, fmt.Errorf("invalid open-chat config (%s): unexpected trailing JSON", source)
}

func normalizeTokenForEnv(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	upper := strings.ToUpper(trimmed)
	b := strings.Builder{}
	lastUnderscore := false
	for _, r := range upper {
		isAlpha := r >= 'A' && r <= 'Z'
		isDigit := r >= '0' && r <= '9'
		if isAlpha || isDigit {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteRune('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func deriveIntegrationEnvKey(integrationName, key string) string {
	integrationPart := normalizeTokenForEnv(integrationName)
	keyPart := normalizeTokenForEnv(key)
	if integrationPart == "" || keyPart == "" {
		return ""
	}
	return "OCI_" + integrationPart + "_" + keyPart
}

func flattenOpenChatConfigEnv(cfg mobileOpenChatConfig) (map[string]string, error) {
	updates := map[string]string{}
	for key, value := range cfg.Env {
		normalized := strings.TrimSpace(key)
		if normalized == "" {
			continue
		}
		updates[normalized] = fmt.Sprintf("%v", value)
	}

	runtimeEnvByIntegration := map[string]map[string]struct{}{}
	for _, decl := range integrations.RuntimeEnvDeclarations() {
		integrationName := strings.ToLower(strings.TrimSpace(decl.IntegrationName))
		if _, ok := runtimeEnvByIntegration[integrationName]; !ok {
			runtimeEnvByIntegration[integrationName] = map[string]struct{}{}
		}
		runtimeEnvByIntegration[integrationName][strings.ToUpper(strings.TrimSpace(decl.Key))] = struct{}{}
	}

	aliasByIntegration := map[string]map[string]string{}
	for _, decl := range integrations.RuntimeConfigAliasDeclarations() {
		integrationName := strings.ToLower(strings.TrimSpace(decl.IntegrationName))
		if _, ok := aliasByIntegration[integrationName]; !ok {
			aliasByIntegration[integrationName] = map[string]string{}
		}
		aliasByIntegration[integrationName][strings.ToLower(strings.TrimSpace(decl.JSONKey))] = strings.ToUpper(strings.TrimSpace(decl.EnvKey))
	}

	integrationNames := make([]string, 0, len(cfg.Integrations))
	for name := range cfg.Integrations {
		integrationNames = append(integrationNames, name)
	}
	sort.Strings(integrationNames)
	for _, integrationNameRaw := range integrationNames {
		values := cfg.Integrations[integrationNameRaw]
		rawName := strings.ToLower(strings.TrimSpace(integrationNameRaw))
		if rawName == "" {
			continue
		}
		integrationName, legacyAlias := integrations.ResolveIntegrationNameAlias(rawName)
		if legacyAlias {
			log.Printf("config: integrations.%s is deprecated; use integrations.%s", integrationNameRaw, integrationName)
		}
		declaredEnv, ok := runtimeEnvByIntegration[integrationName]
		if !ok {
			return nil, fmt.Errorf("config integrations.%s: integration has no declared runtime env vars or is unknown", integrationNameRaw)
		}

		aliases := aliasByIntegration[integrationName]
		for key, value := range values {
			trimmedKey := strings.TrimSpace(key)
			if trimmedKey == "" {
				continue
			}

			directEnvKey := strings.ToUpper(trimmedKey)
			envKey := ""
			if _, exists := declaredEnv[directEnvKey]; exists {
				envKey = directEnvKey
			} else if alias, exists := aliases[strings.ToLower(trimmedKey)]; exists {
				envKey = alias
			} else {
				derived := deriveIntegrationEnvKey(integrationName, trimmedKey)
				if _, exists := declaredEnv[derived]; exists {
					envKey = derived
				}
			}

			if envKey == "" {
				return nil, fmt.Errorf("config integrations.%s.%s does not map to a declared runtime env var", integrationNameRaw, key)
			}
			updates[envKey] = fmt.Sprintf("%v", value)
		}
	}

	return updates, nil
}

func normalizeOwners(raw []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(raw))
	for _, owner := range raw {
		trimmed := strings.TrimSpace(owner)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func openChatBootstrapFromConfig(cfg mobileOpenChatConfig) runtimecfg.OpenChatBootstrap {
	out := runtimecfg.OpenChatBootstrap{}
	if cfg.Bootstrap == nil {
		return out
	}

	if len(bytes.TrimSpace(cfg.Bootstrap.Bots)) > 0 {
		out.BotSpecs = append(out.BotSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Bots)))
	}

	if cfg.Bootstrap.SSH != nil {
		owners := append([]string{}, cfg.Bootstrap.SSH.Owners...)
		if strings.TrimSpace(cfg.Bootstrap.SSH.Owner) != "" {
			owners = append(owners, cfg.Bootstrap.SSH.Owner)
		}
		out.SSHDefaultOwners = normalizeOwners(owners)
		if len(bytes.TrimSpace(cfg.Bootstrap.SSH.Keys)) > 0 {
			out.SSHKeySpecs = append(out.SSHKeySpecs, string(bytes.TrimSpace(cfg.Bootstrap.SSH.Keys)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.SSH.Servers)) > 0 {
			out.SSHServerSpecs = append(out.SSHServerSpecs, string(bytes.TrimSpace(cfg.Bootstrap.SSH.Servers)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.SSH.KeyGrants)) > 0 {
			out.SSHKeyGrantSpecs = append(out.SSHKeyGrantSpecs, string(bytes.TrimSpace(cfg.Bootstrap.SSH.KeyGrants)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.SSH.ServerGrants)) > 0 {
			out.SSHServerGrantSpecs = append(out.SSHServerGrantSpecs, string(bytes.TrimSpace(cfg.Bootstrap.SSH.ServerGrants)))
		}
	}

	if cfg.Bootstrap.Opencode != nil {
		owners := append([]string{}, cfg.Bootstrap.Opencode.Owners...)
		if strings.TrimSpace(cfg.Bootstrap.Opencode.Owner) != "" {
			owners = append(owners, cfg.Bootstrap.Opencode.Owner)
		}
		out.OpencodeDefaultOwners = normalizeOwners(owners)
		if len(bytes.TrimSpace(cfg.Bootstrap.Opencode.Projects)) > 0 {
			out.OpencodeProjectSpecs = append(out.OpencodeProjectSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Opencode.Projects)))
		}
	}

	return out
}

func mergeRuntimeOverrides(base map[string]string, additions map[string]string) map[string]string {
	if len(base) == 0 && len(additions) == 0 {
		return nil
	}
	merged := make(map[string]string, len(base)+len(additions))
	for key, value := range additions {
		merged[strings.ToUpper(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	for key, value := range base {
		merged[strings.ToUpper(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	return merged
}

func deriveRuntimeOverridesAndBootstrap(runtimeOverrides map[string]string) (map[string]string, runtimecfg.OpenChatBootstrap, string, error) {
	openChatSpec := resolveOpenChatConfigSpec(runtimeOverrides)
	if strings.TrimSpace(openChatSpec) == "" {
		return runtimeOverrides, runtimecfg.OpenChatBootstrap{}, "", nil
	}

	rawConfig, source, err := resolveOpenChatConfigSource(openChatSpec)
	if err != nil {
		return nil, runtimecfg.OpenChatBootstrap{}, "", err
	}
	cfg, err := decodeOpenChatConfig(rawConfig, source)
	if err != nil {
		return nil, runtimecfg.OpenChatBootstrap{}, source, err
	}
	flattenedEnv, err := flattenOpenChatConfigEnv(cfg)
	if err != nil {
		return nil, runtimecfg.OpenChatBootstrap{}, source, err
	}

	merged := mergeRuntimeOverrides(runtimeOverrides, flattenedEnv)
	bootstrap := openChatBootstrapFromConfig(cfg)
	return merged, bootstrap, source, nil
}

func parseRuntimeConfigJSON(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	parsed := map[string]string{}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, fmt.Errorf("invalid runtime config JSON: %w", err)
	}

	normalized := make(map[string]string, len(parsed))
	for key, value := range parsed {
		normalizedKey := strings.ToUpper(strings.TrimSpace(key))
		if normalizedKey == "" {
			continue
		}
		normalized[normalizedKey] = strings.TrimSpace(value)
	}

	return normalized, nil
}

func applyRuntimeOverrides(values map[string]runtimecfg.Value, overrides map[string]string) {
	if len(overrides) == 0 {
		return
	}

	protectedKeys := map[string]struct{}{
		"DB_BACKEND":                      {},
		"DB_PATH":                         {},
		"HOST":                            {},
		"PORT":                            {},
		"FRONTEND_PROXY":                  {},
		"REDIS_MODE":                      {},
		"REDIS_URL":                       {},
		"START_WORKER":                    {},
		"ASYNQ_CONCURRENCY":               {},
		"ROOT_CREDENTIALS":                {},
		"DEFAULT_BOT_CREDENTIALS":         {},
		"MOBILE_UPSTREAM_URL":             {},
		"MOBILE_ROUTE_API_WS_TO_UPSTREAM": {},
		"MOBILE_SESSION_NAMESPACE":        {},
		"MOBILE_API_CACHE_ENABLED":        {},
		"MOBILE_API_CACHE_TTL_SECONDS":    {},
		"MOBILE_API_CACHE_MAX_BODY_BYTES": {},
		"MOBILE_API_CACHE_MAX_ROWS":       {},
		"SIGNUP_REQUIRES_ADMIN_APPROVAL":  {},
	}

	for key, value := range overrides {
		if _, blocked := protectedKeys[key]; blocked {
			continue
		}
		values[key] = runtimecfg.Value{
			Value:     value,
			Sensitive: runtimeValueLooksSensitive(key),
		}
	}
}

func syncProcessEnvFromRuntimeValues(values map[string]runtimecfg.Value) error {
	for key, value := range values {
		normalized := strings.TrimSpace(key)
		if normalized == "" {
			continue
		}
		if err := os.Setenv(normalized, value.Value); err != nil {
			return fmt.Errorf("failed setting runtime env %q: %w", normalized, err)
		}
	}
	return nil
}

func runtimeValueLooksSensitive(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}

	sensitiveTokens := []string{"PASSWORD", "SECRET", "TOKEN", "API_KEY", "PRIVATE", "CREDENTIAL"}
	for _, token := range sensitiveTokens {
		if strings.Contains(upper, token) {
			return true
		}
	}

	return false
}

func (s *Server) appendLog(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLogLocked(format, args...)
}

func (s *Server) appendLogLocked(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
	s.logLines = append(s.logLines, line)
	const maxLines = 1000
	if len(s.logLines) > maxLines {
		s.logLines = s.logLines[len(s.logLines)-maxLines:]
	}
}

// protectedRuntimeKeys lists the runtime env keys a sandbox operator may not
// override through the integration settings UI.
func protectedRuntimeKeys() map[string]struct{} {
	return map[string]struct{}{
		"DB_BACKEND":                      {},
		"DB_PATH":                         {},
		"HOST":                            {},
		"PORT":                            {},
		"FRONTEND_PROXY":                  {},
		"REDIS_MODE":                      {},
		"REDIS_URL":                       {},
		"START_WORKER":                    {},
		"ASYNQ_CONCURRENCY":               {},
		"ROOT_CREDENTIALS":                {},
		"DEFAULT_BOT_CREDENTIALS":         {},
		"MOBILE_UPSTREAM_URL":             {},
		"MOBILE_ROUTE_API_WS_TO_UPSTREAM": {},
		"MOBILE_SESSION_NAMESPACE":        {},
		"MOBILE_API_CACHE_ENABLED":        {},
		"MOBILE_API_CACHE_TTL_SECONDS":    {},
		"MOBILE_API_CACHE_MAX_BODY_BYTES": {},
		"MOBILE_API_CACHE_MAX_ROWS":       {},
		"SIGNUP_REQUIRES_ADMIN_APPROVAL":  {},
	}
}

func classifyRuntimeOverrides(overrides map[string]string) ([]string, []string) {
	if len(overrides) == 0 {
		return nil, nil
	}

	protectedKeys := protectedRuntimeKeys()

	applied := make([]string, 0, len(overrides))
	blocked := make([]string, 0)
	for key := range overrides {
		if _, isProtected := protectedKeys[key]; isProtected {
			blocked = append(blocked, key)
			continue
		}
		applied = append(applied, key)
	}

	sort.Strings(applied)
	sort.Strings(blocked)
	return applied, blocked
}
