package runtimecfg

import "sync"

type Value struct {
	Value     string `json:"value"`
	Sensitive bool   `json:"sensitive"`
}

var (
	mu                sync.RWMutex
	values            = map[string]Value{}
	version           uint64
	customProviders   []CustomProvider
	configSource      string
	openChatBootstrap OpenChatBootstrap
)

// Version returns a monotonic counter that is bumped on every runtime value
// mutation. Consumers that cache derived state from the value set (eg the
// provider registry discovering providers named by `<NAME>_API_KEY`) compare it
// to cheaply detect that they have to recompute.
func Version() uint64 {
	mu.RLock()
	defer mu.RUnlock()
	return version
}

type OpenChatBootstrap struct {
	UserSpecs                     []string
	BotSpecs                      []string
	SSHDefaultOwners              []string
	SSHKeySpecs                   []string
	SSHServerSpecs                []string
	SSHKeyGrantSpecs              []string
	SSHServerGrantSpecs           []string
	OpencodeDefaultOwners         []string
	OpencodeProjectSpecs          []string
	MsgmateSandboxesDefaultOwners []string
	MsgmateSandboxesSpecs         []string
	GitDefaultOwners              []string
	GitTokenSpecs                 []string
	GitRepositorySpecs            []string
	GitWorkspaceSpecs             []string
	GitWorkspaceGrantSpecs        []string
	GitTriggerSpecs               []string
	MCPDefaultOwners              []string
	MCPServerSpecs                []string
	// IntegrationBootstrap holds raw `bootstrap.<integration>` sections that
	// are not core-owned typed specs (e.g. bootstrap.code_factory). Passing
	// them through lets integrations own their bootstrap decoding.
	IntegrationBootstrap map[string]map[string]interface{}
	// IntegrationConfig mirrors the raw `integrations.<name>` sections for
	// integration bootstrap hooks that read their own configuration.
	IntegrationConfig map[string]map[string]interface{}
}

func cloneSectionMap(in map[string]map[string]interface{}) map[string]map[string]interface{} {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]map[string]interface{}, len(in))
	for name, section := range in {
		if section == nil {
			continue
		}
		copied := make(map[string]interface{}, len(section))
		for key, value := range section {
			copied[key] = value
		}
		out[name] = copied
	}
	return out
}

func SetAll(next map[string]Value) {
	mu.Lock()
	defer mu.Unlock()
	values = make(map[string]Value, len(next))
	for key, value := range next {
		values[key] = value
	}
	version++
}

func GetAll() map[string]Value {
	mu.RLock()
	defer mu.RUnlock()
	out := make(map[string]Value, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

// SetValue updates or inserts a single runtime value under lock. It lets the
// admin settings API mutate live values without replacing the whole map.
func SetValue(key string, value Value) {
	mu.Lock()
	defer mu.Unlock()
	if values == nil {
		values = map[string]Value{}
	}
	values[key] = value
	version++
}

// DeleteValue removes a runtime value. Missing keys are ignored.
func DeleteValue(key string) {
	mu.Lock()
	defer mu.Unlock()
	delete(values, key)
	version++
}

// CustomProvider is a model provider backend registered explicitly through the
// `providers:` block of the open-chat config file (ci#1208). It is stored in the
// runtime configuration so the provider registry (backend/providerregistry) can
// merge it without the config loader importing the registry.
type CustomProvider struct {
	// Name is the provider backend identifier used in model configurations.
	Name string
	// APIKey is an explicitly configured key. It is never logged.
	APIKey string
	// APIKeyEnv overrides the derived `<NAME>_API_KEY` variable.
	APIKeyEnv string
	// HostEnv overrides the derived `<NAME>_API_HOST` variable.
	HostEnv string
	// BaseURL is the provider's default API base URL.
	BaseURL string
	// RequiresHost marks providers without a usable default URL.
	RequiresHost bool
}

// SetCustomProviders replaces the explicitly configured custom providers.
func SetCustomProviders(next []CustomProvider) {
	mu.Lock()
	defer mu.Unlock()
	customProviders = append([]CustomProvider(nil), next...)
	version++
}

// GetCustomProviders returns a copy of the explicitly configured custom
// providers.
func GetCustomProviders() []CustomProvider {
	mu.RLock()
	defer mu.RUnlock()
	return append([]CustomProvider(nil), customProviders...)
}

// SetConfigSource records the on-disk path the server was configured from. An
// empty value (or an inline config label) means the configuration cannot be
// persisted back to a file.
func SetConfigSource(path string) {
	mu.Lock()
	defer mu.Unlock()
	configSource = path
}

// GetConfigSource returns the recorded on-disk config path, if any.
func GetConfigSource() string {
	mu.RLock()
	defer mu.RUnlock()
	return configSource
}

func SetOpenChatBootstrap(next OpenChatBootstrap) {
	mu.Lock()
	defer mu.Unlock()
	openChatBootstrap = OpenChatBootstrap{
		UserSpecs:                     append([]string(nil), next.UserSpecs...),
		BotSpecs:                      append([]string(nil), next.BotSpecs...),
		SSHDefaultOwners:              append([]string(nil), next.SSHDefaultOwners...),
		SSHKeySpecs:                   append([]string(nil), next.SSHKeySpecs...),
		SSHServerSpecs:                append([]string(nil), next.SSHServerSpecs...),
		SSHKeyGrantSpecs:              append([]string(nil), next.SSHKeyGrantSpecs...),
		SSHServerGrantSpecs:           append([]string(nil), next.SSHServerGrantSpecs...),
		OpencodeDefaultOwners:         append([]string(nil), next.OpencodeDefaultOwners...),
		OpencodeProjectSpecs:          append([]string(nil), next.OpencodeProjectSpecs...),
		MsgmateSandboxesDefaultOwners: append([]string(nil), next.MsgmateSandboxesDefaultOwners...),
		MsgmateSandboxesSpecs:         append([]string(nil), next.MsgmateSandboxesSpecs...),
		GitDefaultOwners:              append([]string(nil), next.GitDefaultOwners...),
		GitTokenSpecs:                 append([]string(nil), next.GitTokenSpecs...),
		GitRepositorySpecs:            append([]string(nil), next.GitRepositorySpecs...),
		GitWorkspaceSpecs:             append([]string(nil), next.GitWorkspaceSpecs...),
		GitWorkspaceGrantSpecs:        append([]string(nil), next.GitWorkspaceGrantSpecs...),
		GitTriggerSpecs:               append([]string(nil), next.GitTriggerSpecs...),
		MCPDefaultOwners:              append([]string(nil), next.MCPDefaultOwners...),
		MCPServerSpecs:                append([]string(nil), next.MCPServerSpecs...),
		IntegrationBootstrap:          cloneSectionMap(next.IntegrationBootstrap),
		IntegrationConfig:             cloneSectionMap(next.IntegrationConfig),
	}
}

func GetOpenChatBootstrap() OpenChatBootstrap {
	mu.RLock()
	defer mu.RUnlock()
	return OpenChatBootstrap{
		UserSpecs:                     append([]string(nil), openChatBootstrap.UserSpecs...),
		BotSpecs:                      append([]string(nil), openChatBootstrap.BotSpecs...),
		SSHDefaultOwners:              append([]string(nil), openChatBootstrap.SSHDefaultOwners...),
		SSHKeySpecs:                   append([]string(nil), openChatBootstrap.SSHKeySpecs...),
		SSHServerSpecs:                append([]string(nil), openChatBootstrap.SSHServerSpecs...),
		SSHKeyGrantSpecs:              append([]string(nil), openChatBootstrap.SSHKeyGrantSpecs...),
		SSHServerGrantSpecs:           append([]string(nil), openChatBootstrap.SSHServerGrantSpecs...),
		OpencodeDefaultOwners:         append([]string(nil), openChatBootstrap.OpencodeDefaultOwners...),
		OpencodeProjectSpecs:          append([]string(nil), openChatBootstrap.OpencodeProjectSpecs...),
		MsgmateSandboxesDefaultOwners: append([]string(nil), openChatBootstrap.MsgmateSandboxesDefaultOwners...),
		MsgmateSandboxesSpecs:         append([]string(nil), openChatBootstrap.MsgmateSandboxesSpecs...),
		GitDefaultOwners:              append([]string(nil), openChatBootstrap.GitDefaultOwners...),
		GitTokenSpecs:                 append([]string(nil), openChatBootstrap.GitTokenSpecs...),
		GitRepositorySpecs:            append([]string(nil), openChatBootstrap.GitRepositorySpecs...),
		GitWorkspaceSpecs:             append([]string(nil), openChatBootstrap.GitWorkspaceSpecs...),
		GitWorkspaceGrantSpecs:        append([]string(nil), openChatBootstrap.GitWorkspaceGrantSpecs...),
		GitTriggerSpecs:               append([]string(nil), openChatBootstrap.GitTriggerSpecs...),
		MCPDefaultOwners:              append([]string(nil), openChatBootstrap.MCPDefaultOwners...),
		MCPServerSpecs:                append([]string(nil), openChatBootstrap.MCPServerSpecs...),
		IntegrationBootstrap:          cloneSectionMap(openChatBootstrap.IntegrationBootstrap),
		IntegrationConfig:             cloneSectionMap(openChatBootstrap.IntegrationConfig),
	}
}
