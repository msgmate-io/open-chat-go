package backend

import (
	"backend/cmd"
	"backend/integrationboot"
	"backend/integrations"
	"backend/logging"
	"backend/runtimecfg"
	"backend/secretstore"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	ufcli "github.com/urfave/cli/v3"

	extiface "git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"

	goyaml "go.yaml.in/yaml/v3"
	"golang.org/x/term"
)

type openChatConfigBootstrap struct {
	Spec        string
	OverrideEnv bool
}

type openChatConfig struct {
	Env          map[string]interface{}            `json:"env"`
	Integrations map[string]map[string]interface{} `json:"integrations"`
	Bootstrap    *openChatBootstrapConfig          `json:"bootstrap,omitempty"`
	// Providers registers custom model provider backends (ci#1208). Each entry
	// maps a provider name to its endpoint/key. A registration overrides a
	// built-in provider of the same name, so a deployment can also repoint e.g.
	// `openai` at a self-hosted gateway.
	Providers map[string]openChatProviderConfig `json:"providers,omitempty"`
	// Models carries first-class default model seed entries and the published
	// model allowlist (`models.extra` / `models.allowlist`). When present it
	// wins over the legacy EXTRA_MODELS_JSON / OPEN_CHAT_MODEL_ALLOWLIST
	// sources; see runtimecfg.ModelDefaults.
	Models *runtimecfg.ModelDefaults `json:"models,omitempty"`
	// Secrets holds sealed values referenced from env/integrations via a
	// `$tvault` marker (or a `tvault://<ref>` string). The block key is the
	// block ref.
	Secrets map[string]secretstore.Block `json:"secrets,omitempty"`
	// Anchors is consumed by authoring tools (YAML aliases); it is never
	// used by the runtime and is ignored here.
	Anchors map[string]interface{} `json:"anchors,omitempty"`
}

// openChatProviderConfig describes one custom provider registration in the
// `providers:` block of the open-chat config file:
//
//	providers:
//	  custom1:
//	    api_key: $anchors.custom1_key
//	    base_url: https://gateway.internal/v1
//	  openai:
//	    base_url: https://openai-gateway.internal/v1
//	    requires_host: true
//
// Every field is optional: an omitted `api_key_env`/`api_host_env` is derived
// from the provider name (`<NAME>_API_KEY` / `<NAME>_API_HOST`), exactly like a
// provider discovered from the environment.
type openChatProviderConfig struct {
	// APIKey is an explicitly configured key. Treat it as a credential and
	// prefer api_key_env / the environment.
	APIKey string `json:"api_key,omitempty"`
	// APIKeyEnv overrides the environment variable holding the key.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// BaseURL is the provider's default API base URL.
	BaseURL string `json:"base_url,omitempty"`
	// HostEnv / APIHostEnv name the environment variable that overrides the API
	// host. `api_host_env` is the canonical spelling, `host_env` an alias.
	APIHostEnv string `json:"api_host_env,omitempty"`
	HostEnv    string `json:"host_env,omitempty"`
	// RequiresHost marks providers without a usable default URL: an empty
	// endpoint becomes an error instead of falling back to localai.
	RequiresHost bool `json:"requires_host,omitempty"`
}

type openChatBootstrapConfig struct {
	Users            json.RawMessage                          `json:"users,omitempty"`
	Bots             json.RawMessage                          `json:"bots,omitempty"`
	SSH              *openChatSSHBootstrapConfig              `json:"ssh,omitempty"`
	Opencode         *openChatOpencodeBootstrapConfig         `json:"opencode,omitempty"`
	MsgmateSandboxes *openChatMsgmateSandboxesBootstrapConfig `json:"msgmate_sandboxes,omitempty"`
	Git              *openChatGitBootstrapConfig              `json:"git,omitempty"`
	MCP              *openChatMCPBootstrapConfig              `json:"mcp,omitempty"`
	// Extra carries integration-owned bootstrap sections (for example
	// bootstrap.code_factory) verbatim so each integration's Bootstrap hook can
	// decode them without the core schema knowing every integration.
	Extra map[string]map[string]interface{} `json:"-"`
}

// UnmarshalJSON keeps the core-owned sections typed and passes every other
// object-valued bootstrap section through in Extra.
func (b *openChatBootstrapConfig) UnmarshalJSON(raw []byte) error {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	var msgmateSandboxesSection *openChatMsgmateSandboxesBootstrapConfig
	var legacyDockerSandboxSection *openChatMsgmateSandboxesBootstrapConfig
	for key, value := range fields {
		trimmed := bytes.TrimSpace(value)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			continue
		}
		switch key {
		case "users":
			if err := json.Unmarshal(trimmed, &b.Users); err != nil {
				return fmt.Errorf("bootstrap.users: %w", err)
			}
		case "bots":
			if err := json.Unmarshal(trimmed, &b.Bots); err != nil {
				return fmt.Errorf("bootstrap.bots: %w", err)
			}
		case "ssh":
			var section openChatSSHBootstrapConfig
			if err := json.Unmarshal(trimmed, &section); err != nil {
				return fmt.Errorf("bootstrap.ssh: %w", err)
			}
			b.SSH = &section
		case "opencode":
			var section openChatOpencodeBootstrapConfig
			if err := json.Unmarshal(trimmed, &section); err != nil {
				return fmt.Errorf("bootstrap.opencode: %w", err)
			}
			b.Opencode = &section
		case "msgmate_sandboxes":
			var section openChatMsgmateSandboxesBootstrapConfig
			if err := json.Unmarshal(trimmed, &section); err != nil {
				return fmt.Errorf("bootstrap.msgmate_sandboxes: %w", err)
			}
			msgmateSandboxesSection = &section
		case "docker_sandbox":
			var section openChatMsgmateSandboxesBootstrapConfig
			if err := json.Unmarshal(trimmed, &section); err != nil {
				return fmt.Errorf("bootstrap.docker_sandbox: %w", err)
			}
			legacyDockerSandboxSection = &section
		case "git":
			var section openChatGitBootstrapConfig
			if err := json.Unmarshal(trimmed, &section); err != nil {
				return fmt.Errorf("bootstrap.git: %w", err)
			}
			b.Git = &section
		case "mcp":
			var section openChatMCPBootstrapConfig
			if err := json.Unmarshal(trimmed, &section); err != nil {
				return fmt.Errorf("bootstrap.mcp: %w", err)
			}
			b.MCP = &section
		default:
			var section map[string]interface{}
			if err := json.Unmarshal(trimmed, &section); err != nil || section == nil {
				return fmt.Errorf("bootstrap.%s: expected an object", key)
			}
			if b.Extra == nil {
				b.Extra = map[string]map[string]interface{}{}
			}
			b.Extra[key] = section
		}
	}
	if legacyDockerSandboxSection != nil {
		log.Printf("config: bootstrap.docker_sandbox is deprecated; use bootstrap.msgmate_sandboxes")
		if msgmateSandboxesSection == nil {
			msgmateSandboxesSection = legacyDockerSandboxSection
		} else {
			log.Printf("config: bootstrap.docker_sandbox ignored because bootstrap.msgmate_sandboxes is set")
		}
	}
	b.MsgmateSandboxes = msgmateSandboxesSection
	return nil
}

type openChatMsgmateSandboxesBootstrapConfig struct {
	Owner     openChatOwnerList `json:"owner,omitempty"`
	Owners    []string          `json:"owners,omitempty"`
	Sandboxes json.RawMessage   `json:"sandboxes,omitempty"`
}

type openChatMCPBootstrapConfig struct {
	Owner   openChatOwnerList `json:"owner,omitempty"`
	Owners  []string          `json:"owners,omitempty"`
	Servers json.RawMessage   `json:"servers,omitempty"`
}

type openChatGitBootstrapConfig struct {
	Owner           openChatOwnerList `json:"owner,omitempty"`
	Owners          []string          `json:"owners,omitempty"`
	Tokens          json.RawMessage   `json:"tokens,omitempty"`
	Repositories    json.RawMessage   `json:"repositories,omitempty"`
	Workspaces      json.RawMessage   `json:"workspaces,omitempty"`
	WorkspaceGrants json.RawMessage   `json:"workspace_grants,omitempty"`
	Triggers        json.RawMessage   `json:"triggers,omitempty"`
}

// openChatOwnerList accepts either a single owner string (`owner: admin`) or a
// list of owners (`owner: [admin]`) so the documented git bootstrap examples
// keep working.
type openChatOwnerList []string

func (o *openChatOwnerList) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if trimmed[0] == '[' {
		var list []string
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return err
		}
		*o = list
		return nil
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return err
	}
	*o = []string{single}
	return nil
}

type openChatOpencodeBootstrapConfig struct {
	Owner    string          `json:"owner,omitempty"`
	Owners   []string        `json:"owners,omitempty"`
	Projects json.RawMessage `json:"projects,omitempty"`
}

type openChatSSHBootstrapConfig struct {
	Owner        string          `json:"owner,omitempty"`
	Owners       []string        `json:"owners,omitempty"`
	Keys         json.RawMessage `json:"keys,omitempty"`
	Servers      json.RawMessage `json:"servers,omitempty"`
	KeyGrants    json.RawMessage `json:"key_grants,omitempty"`
	ServerGrants json.RawMessage `json:"server_grants,omitempty"`
}

func parseOpenChatConfigBootstrap(args []string) openChatConfigBootstrap {
	cfg := openChatConfigBootstrap{}

	for i := 1; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		switch {
		case arg == "--config":
			if i+1 < len(args) {
				cfg.Spec = strings.TrimSpace(args[i+1])
				i++
			}
		case strings.HasPrefix(arg, "--config="):
			cfg.Spec = strings.TrimSpace(strings.TrimPrefix(arg, "--config="))
		case arg == "--config-override-env":
			cfg.OverrideEnv = true
		case strings.HasPrefix(arg, "--config-override-env="):
			v := strings.TrimSpace(strings.TrimPrefix(arg, "--config-override-env="))
			cfg.OverrideEnv = !(v == "" || strings.EqualFold(v, "false") || v == "0" || strings.EqualFold(v, "no"))
		}
	}

	if strings.TrimSpace(cfg.Spec) == "" {
		cfg.Spec = strings.TrimSpace(os.Getenv("OPEN_CHAT_CONFIG"))
	}
	if !cfg.OverrideEnv {
		overrideEnv := strings.TrimSpace(os.Getenv("OPEN_CHAT_CONFIG_OVERRIDE_ENV"))
		if strings.EqualFold(overrideEnv, "true") || overrideEnv == "1" || strings.EqualFold(overrideEnv, "yes") {
			cfg.OverrideEnv = true
		}
	}

	if strings.TrimSpace(cfg.Spec) == "" {
		// The implicit local file is resolved by resolveOpenChatConfigDocument
		// *after* an integration ConfigSource has had its say (ci#1696): a
		// deployment that keeps its config in git must not be shadowed by a
		// stale open-chat.yaml left in the working directory.
	}

	return cfg
}

// localOpenChatConfigFile is the historical implicit config location: a
// well-known filename in the working directory. It is the lowest-precedence
// source, applied after an integration ConfigSource (ci#1696) has had its say.
func localOpenChatConfigFile() string {
	return firstExistingPath([]string{".open-chat.json", "open-chat.json", ".open-chat.yaml", "open-chat.yaml", ".open-chat.yml", "open-chat.yml"})
}

func firstExistingPath(paths []string) string {
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		if info, err := os.Stat(trimmed); err == nil && !info.IsDir() {
			return trimmed
		}
	}
	return ""
}

// resolveOpenChatConfigDocument picks the config document for this process.
//
// Precedence, most explicit first:
//
//  1. `--config` / `OPEN_CHAT_CONFIG` (a path or an inline document),
//  2. an integration ConfigSource registered through backend/integrationboot
//     (for example a version-controlled config repository, ci#1696),
//  3. the historical `./open-chat.yaml` family in the working directory.
//
// A registered but failing source aborts startup instead of silently booting
// from an empty config.
func resolveOpenChatConfigDocument(bootstrap openChatConfigBootstrap) ([]byte, string, error) {
	raw, source, err := resolveConfigSource(bootstrap.Spec)
	if err != nil || len(bytes.TrimSpace(raw)) > 0 {
		return raw, source, err
	}

	document, path, provenance, err := integrationboot.LoadIntegrationConfigSource(context.Background())
	if err != nil {
		return nil, "", err
	}
	if len(bytes.TrimSpace(document)) > 0 {
		if strings.TrimSpace(provenance) != "" {
			log.Printf("open-chat config loaded from integration config source: %s", provenance)
		}
		return document, path, nil
	}

	return resolveConfigSource(localOpenChatConfigFile())
}

func resolveConfigSource(raw string) ([]byte, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", nil
	}
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed), "inline --config JSON", nil
	}
	if strings.ContainsAny(trimmed, "\n\r") {
		// A file path can never span lines, so a spec containing line breaks
		// must be an inline config document (e.g. the whole YAML config passed
		// through the OPEN_CHAT_CONFIG env var).
		return []byte(trimmed), "inline --config YAML", nil
	}
	content, err := os.ReadFile(trimmed)
	if err != nil {
		// Extremely long single-line specs may be a single-line inline
		// document misused as a path; try parsing it as inline YAML/JSON
		// before failing on the unreadable path.
		if isPathTooLongError(err) {
			return []byte(trimmed), "inline --config YAML", nil
		}
		return nil, "", fmt.Errorf("failed reading config path %s: %s", describeConfigSpec(trimmed), configReadErrorReason(err))
	}
	return content, trimmed, nil
}

// configReadErrorReason renders a read failure without the path it was opened
// with: os.PathError.Error() includes the path, and for an inline config
// document misused as a path that path IS the document (ci#1259).
func configReadErrorReason(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		if pathErr.Err != nil {
			return pathErr.Err.Error()
		}
		return "unreadable path"
	}
	return err.Error()
}

// describeConfigSpec renders a config source for an error/log message without
// ever reproducing the document itself.
//
// A config document is passed either as a path or inline through
// OPEN_CHAT_CONFIG / --config, and it carries bootstrap passwords
// (`"password":"random"` for generated bot accounts). A single-line inline
// document used as a path therefore used to be echoed verbatim by the failing
// `failed reading config path %q` error, which `log.Fatal` printed as one huge
// container-log line (ci#1259). Paths stay readable; anything that looks like a
// document is reduced to its size.
func describeConfigSpec(spec string) string {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return "<empty>"
	}
	if len(trimmed) > 200 || strings.ContainsAny(trimmed, "\n\r\t {}") || strings.Contains(trimmed, ": ") {
		return fmt.Sprintf("inline config document (%d bytes)", len(trimmed))
	}
	return strconv.Quote(trimmed)
}

// configDocumentSummary describes what a config document declared without
// echoing any of its values (ci#1259): counts only.
func configDocumentSummary(cfg openChatConfig) string {
	userSpecs, botSpecs := 0, 0
	if cfg.Bootstrap != nil {
		if len(bytes.TrimSpace(cfg.Bootstrap.Users)) > 0 {
			userSpecs = 1
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.Bots)) > 0 {
			botSpecs = 1
		}
	}
	extraModels, allowlistModels := 0, 0
	if cfg.Models != nil {
		extraModels = len(cfg.Models.Extra)
		allowlistModels = len(cfg.Models.Allowlist)
	}
	return fmt.Sprintf("%d env var(s), %d integration block(s), %d bootstrap.users group(s), %d bootstrap.bots group(s), %d models.extra entry(ies), %d models.allowlist entry(ies)",
		len(cfg.Env), len(cfg.Integrations), userSpecs, botSpecs, extraModels, allowlistModels)
}

func isPathTooLongError(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == syscall.ENAMETOOLONG
	}
	if unwrapped, ok := err.(*os.PathError); ok {
		return unwrapped.Err == syscall.ENAMETOOLONG
	}
	return strings.Contains(err.Error(), "file name too long")
}

func loadOpenChatConfig(raw []byte, source string) (openChatConfig, error) {
	return loadOpenChatConfigWithBootPassword(raw, source, nil)
}

// loadOpenChatConfigWithBootPassword loads the config document, passing the
// lazy boot secret password resolver to registered integration config-file
// resolvers (e.g. tvault-encrypted "$file." links). bootPassword may be nil
// when the caller cannot supply a password; encrypted files then fail closed.
func loadOpenChatConfigWithBootPassword(raw []byte, source string, bootPassword func() (string, error)) (openChatConfig, error) {
	hasDefaults := len(extiface.DefaultConfigContributions()) > 0
	if len(bytes.TrimSpace(raw)) == 0 {
		if !hasDefaults {
			return openChatConfig{}, nil
		}
		defaults := extiface.ApplyDefaultConfig(nil)
		converted, err := json.Marshal(defaults)
		if err != nil {
			return openChatConfig{}, err
		}
		cfg, err := decodeOpenChatConfigJSON(converted, "integration defaults")
		if err != nil {
			return openChatConfig{}, fmt.Errorf("invalid integration default config: %w", err)
		}
		secretstore.SetConfigBlocks(cfg.Secrets)
		return cfg, nil
	}

	if !openChatConfigNeedsResolution(raw) {
		if !hasDefaults {
			if cfg, err := decodeOpenChatConfigJSON(raw, source); err == nil {
				secretstore.SetConfigBlocks(cfg.Secrets)
				return cfg, nil
			} else if !isOpenChatConfigSyntaxError(err) {
				return openChatConfig{}, err
			}
		} else if cfg, applied, err := decodeOpenChatConfigJSONWithDefaults(raw, source); err != nil {
			if !isOpenChatConfigSyntaxError(err) {
				return openChatConfig{}, err
			}
		} else {
			secretstore.SetConfigBlocks(cfg.Secrets)
			_ = applied
			return cfg, nil
		}
	}

	// Not JSON: treat the document as YAML (anchors/aliases and multi-line
	// strings included), convert it to the canonical JSON shape and apply the
	// same strict schema as before.
	intermediate := map[string]interface{}{}
	if err := goyaml.Unmarshal(raw, &intermediate); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): not valid JSON or YAML: %w", source, err)
	}
	if err := resolveOpenChatConfigIncludes(intermediate, source, openChatConfigBaseDir(source)); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	if err := resolveOpenChatConfigYamlRefs(intermediate); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	if err := resolveOpenChatConfigLinkedFilesWithPassword(intermediate, openChatConfigBaseDir(source), source, bootPassword); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	if hasDefaults {
		intermediate = extiface.ApplyDefaultConfig(intermediate)
	}
	converted, err := json.Marshal(intermediate)
	if err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	cfg, err := decodeOpenChatConfigJSON(converted, source)
	if err != nil {
		return openChatConfig{}, err
	}
	secretstore.SetConfigBlocks(cfg.Secrets)
	return cfg, nil
}

// decodeOpenChatConfigJSONWithDefaults applies compiled-in integration default
// config contributions to a JSON config document before strict decoding.
func decodeOpenChatConfigJSONWithDefaults(raw []byte, source string) (openChatConfig, bool, error) {
	intermediate := map[string]interface{}{}
	if err := json.Unmarshal(raw, &intermediate); err != nil {
		return openChatConfig{}, false, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	intermediate = extiface.ApplyDefaultConfig(intermediate)
	converted, err := json.Marshal(intermediate)
	if err != nil {
		return openChatConfig{}, false, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	cfg, err := decodeOpenChatConfigJSON(converted, source)
	if err != nil {
		return openChatConfig{}, false, err
	}
	return cfg, true, nil
}

// openChatConfigNeedsResolution reports whether a config document carries any
// reference marker the strict JSON fast path cannot resolve. JSON is a subset
// of YAML and tooling (e.g. the CI config-delta publisher) emits minified JSON,
// so a document carrying "$include.", "$anchors.", "$file." or "$tvault"
// markers must take the resolution path: an include can replace a whole
// mapping/list where the marker is currently a string, which would fail strict
// decoding before the fast path could inspect the markers.
func openChatConfigNeedsResolution(raw []byte) bool {
	return bytes.Contains(raw, []byte(openChatYamlRefPrefix)) ||
		bytes.Contains(raw, []byte(openChatFileRefPrefix)) ||
		bytes.Contains(raw, []byte(openChatIncludeRefPrefix)) ||
		bytes.Contains(raw, []byte(tvaultRefKey)) ||
		bytes.Contains(raw, []byte(tvaultRefScheme))
}

// openChatYamlRefPrefix marks a YAML config value as a reference into the
// trailing `anchors` block: "$anchors.<name>". This keeps long artifacts
// (kubeconfigs, SSH private keys, ...) out of the functional part of the
// config — standard YAML aliases cannot be forward-referenced, so the loader
// resolves these markers itself after parsing.
const openChatYamlRefPrefix = "$anchors."

// resolveOpenChatConfigYamlRefs removes the trailing `anchors` block from the
// decoded document and substitutes every "$anchors.<name>" string value with
// the matching anchored value. Nested references inside the anchors block
// itself are resolved first (bounded passes).
func resolveOpenChatConfigYamlRefs(doc map[string]interface{}) error {
	anchorsRaw, ok := doc["anchors"]
	hasRefs, err := docHasRefMarker(doc)
	if err != nil {
		return err
	}
	if !ok || anchorsRaw == nil {
		if hasRefs {
			return fmt.Errorf("a $anchors. reference was used but no top-level `anchors` block exists")
		}
		return nil
	}
	if !hasRefs {
		// No "$anchors." markers anywhere: keep the top-level `anchors` block
		// intact (carried through for authoring tools, e.g. YAML-style alias
		// documents) and let the schema handle the rest.
		return nil
	}
	anchors, ok := anchorsRaw.(map[string]interface{})
	if !ok {
		return fmt.Errorf("top-level `anchors` must be a mapping of name -> value")
	}
	delete(doc, "anchors")

	resolve := func(value interface{}) (interface{}, bool, error) {
		str, isStr := value.(string)
		if !isStr || !strings.Contains(str, openChatYamlRefPrefix) {
			return nil, false, nil
		}
		// A value may contain one or more "$anchors.<name>" references, either
		// as the entire value (returned as-is, allowing non-string anchors) or
		// embedded inside a larger string (e.g. multi-line setup commands).
		out := str
		for {
			idx := strings.Index(out, openChatYamlRefPrefix)
			if idx < 0 {
				break
			}
			rest := out[idx+len(openChatYamlRefPrefix):]
			end := 0
			for end < len(rest) && isAnchorNameRune(rest[end]) {
				end++
			}
			name := rest[:end]
			resolved, ok := anchors[name]
			if !ok {
				return nil, false, fmt.Errorf("reference %q points to an unknown anchor (known: %v)", openChatYamlRefPrefix+name, anchorNames(anchors))
			}
			if idx == 0 && strings.TrimSpace(rest[end:]) == "" {
				return resolved, true, nil
			}
			resolvedStr, ok := resolved.(string)
			if !ok {
				return nil, false, fmt.Errorf("anchor %q must be a string to embed it in a larger value", name)
			}
			out = out[:idx] + resolvedStr + rest[end:]
		}
		return out, true, nil
	}

	// Anchors may reference other anchors; resolve with a bounded number of
	// passes so self/cyclic references fail instead of looping forever.
	lastErr := error(nil)
	for pass := 0; pass <= len(anchors); pass++ {
		changed := false
		for name, value := range anchors {
			resolved, isRef, err := resolve(value)
			if err != nil {
				lastErr = err
				continue
			}
			if isRef {
				anchors[name] = resolved
				changed = true
			}
		}
		if lastErr != nil {
			return lastErr
		}
		if !changed {
			break
		}
		if pass == len(anchors) {
			return fmt.Errorf("cyclic reference chain inside top-level `anchors`")
		}
	}

	if err := resolveRefsInValue(doc, resolve); err != nil {
		return err
	}
	// Multi-hop references could leave an intermediate ref in place if it was
	// substituted before its target anchor finished resolving; verify none are
	// left over at the end.
	found, err := docHasRefMarker(doc)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("a $anchors. reference was not resolved")
	}
	return nil
}

// docHasRefMarker reports whether any string value in the document carries an
// "$anchors." reference marker.
func docHasRefMarker(value interface{}) (bool, error) {
	switch typed := value.(type) {
	case map[string]interface{}:
		for _, item := range typed {
			found, err := docHasRefMarker(item)
			if err != nil || found {
				return found, err
			}
		}
	case []interface{}:
		for _, item := range typed {
			found, err := docHasRefMarker(item)
			if err != nil || found {
				return found, err
			}
		}
	case string:
		if strings.Contains(typed, openChatYamlRefPrefix) {
			return true, nil
		}
	}
	return false, nil
}

func resolveRefsInValue(value interface{}, resolve func(interface{}) (interface{}, bool, error)) error {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, item := range typed {
			if resolved, isRef, err := resolve(item); err != nil {
				return err
			} else if isRef {
				typed[key] = resolved
			} else if err := resolveRefsInValue(item, resolve); err != nil {
				return err
			}
		}
	case []interface{}:
		for idx, item := range typed {
			if resolved, isRef, err := resolve(item); err != nil {
				return err
			} else if isRef {
				typed[idx] = resolved
			} else if err := resolveRefsInValue(item, resolve); err != nil {
				return err
			}
		}
	}
	return nil
}

func anchorNames(anchors map[string]interface{}) []string {
	names := make([]string, 0, len(anchors))
	for name := range anchors {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// isAnchorNameRune reports whether r may appear in an anchor name.
func isAnchorNameRune(r byte) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case r == '_' || r == '-' || r == '.':
		return true
	default:
		return false
	}
}

// openChatIncludeRefPrefix marks a config value as a structured include of a
// YAML or JSON fragment: "$include.<path>". The path resolves relative to the
// config directory (the same baseDir "$file." links use) and the marker must be
// the entire value. The referenced file is parsed and its node (mapping, list
// or scalar) replaces the marker before the anchor/file resolution phases run,
// so nested "$include." markers expand recursively and any "$file.",
// "$tvault." or "$anchors." markers inside a fragment resolve in their normal
// later phase relative to the config root. Missing, invalid, escaping and
// cyclic includes fail the boot instead of passing a marker to the runtime.
const openChatIncludeRefPrefix = "$include."

const (
	maxOpenChatIncludeDepth     = 32
	maxOpenChatIncludeFileBytes = 8 << 20
)

// openChatIncludeResolver expands "$include.<path>" markers in a decoded config
// document. Paths are resolved against rootDir and cycle detection uses the
// canonical path (symlinks resolved) of each file in the active include chain.
type openChatIncludeResolver struct {
	rootDir   string
	rootCanon string
	active    map[string]int
	chain     []string
}

// resolveOpenChatConfigIncludes expands every "$include.<path>" marker in doc
// in place. source is the root config document's source path/label and is used
// only to seed cycle detection when it refers to a real file (so a fragment
// cannot include the root document back).
func resolveOpenChatConfigIncludes(doc map[string]interface{}, source, baseDir string) error {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = "."
	}
	absRoot, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return fmt.Errorf("could not resolve config directory for $include links: %w", err)
	}
	canonRoot := absRoot
	if evaluated, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		canonRoot = evaluated
	}
	resolver := &openChatIncludeResolver{
		rootDir:   absRoot,
		rootCanon: canonRoot,
		active:    map[string]int{},
	}
	if rootCanon, ok := resolver.canonicalConfigPath(source); ok {
		resolver.pushActive(rootCanon, filepath.Base(strings.TrimSpace(source)))
		defer resolver.popActive(rootCanon)
	}
	expanded, err := resolver.expandValue(doc)
	if err != nil {
		return err
	}
	expandedMap, ok := expanded.(map[string]interface{})
	if !ok {
		return fmt.Errorf("config document root must be a mapping after $include resolution")
	}
	for key := range doc {
		delete(doc, key)
	}
	for key, value := range expandedMap {
		doc[key] = value
	}
	return nil
}

// canonicalConfigPath returns the canonical path of a real config source file,
// or ok=false for inline config documents/labels.
func (r *openChatIncludeResolver) canonicalConfigPath(source string) (string, bool) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" || strings.HasPrefix(trimmed, "inline") || strings.ContainsAny(trimmed, "\n\r") {
		return "", false
	}
	candidate := trimmed
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(r.rootDir, candidate)
	}
	canonical, err := filepath.EvalSymlinks(filepath.Clean(candidate))
	if err != nil {
		return "", false
	}
	inside, err := filepath.Rel(r.rootCanon, canonical)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", false
	}
	return canonical, true
}

func (r *openChatIncludeResolver) pushActive(canonical, display string) {
	r.active[canonical] = len(r.chain)
	r.chain = append(r.chain, display)
}

func (r *openChatIncludeResolver) popActive(canonical string) {
	delete(r.active, canonical)
	if len(r.chain) > 0 {
		r.chain = r.chain[:len(r.chain)-1]
	}
}

func (r *openChatIncludeResolver) displayPath(relPath, canonical string) string {
	trimmed := strings.TrimSpace(relPath)
	if trimmed != "" {
		return filepath.ToSlash(trimmed)
	}
	if rel, err := filepath.Rel(r.rootDir, canonical); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(canonical)
}

// expandValue walks a decoded node and replaces every "$include.<path>" value
// with the parsed (and recursively expanded) node of the referenced fragment.
func (r *openChatIncludeResolver) expandValue(value interface{}) (interface{}, error) {
	switch typed := value.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			expanded, err := r.expandValue(item)
			if err != nil {
				return nil, err
			}
			out[key] = expanded
		}
		return out, nil
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			keyStr, ok := key.(string)
			if !ok {
				return nil, fmt.Errorf("$include fragment contains a non-string mapping key %v", key)
			}
			expanded, err := r.expandValue(item)
			if err != nil {
				return nil, err
			}
			out[keyStr] = expanded
		}
		return out, nil
	case []interface{}:
		out := make([]interface{}, len(typed))
		for idx, item := range typed {
			expanded, err := r.expandValue(item)
			if err != nil {
				return nil, err
			}
			out[idx] = expanded
		}
		return out, nil
	case string:
		if !strings.Contains(typed, openChatIncludeRefPrefix) {
			return typed, nil
		}
		if !strings.HasPrefix(typed, openChatIncludeRefPrefix) {
			return nil, fmt.Errorf("%s links must be the entire config value (found one inside %q)", openChatIncludeRefPrefix, typed)
		}
		return r.resolveIncludeMarker(typed)
	default:
		return value, nil
	}
}

func (r *openChatIncludeResolver) resolveIncludeMarker(marker string) (interface{}, error) {
	relPath := strings.TrimSpace(strings.TrimPrefix(marker, openChatIncludeRefPrefix))
	if relPath == "" {
		return nil, fmt.Errorf("%s link is missing a file path", openChatIncludeRefPrefix)
	}
	if strings.ContainsRune(relPath, '\x00') {
		return nil, fmt.Errorf("%s link path contains a NUL byte", openChatIncludeRefPrefix)
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") {
		return nil, fmt.Errorf("%s%s must be a path relative to the config directory", openChatIncludeRefPrefix, relPath)
	}
	full := filepath.Join(r.rootDir, filepath.FromSlash(relPath))
	if inside, err := filepath.Rel(r.rootDir, full); err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s%s points outside the config directory", openChatIncludeRefPrefix, relPath)
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, fmt.Errorf("%s%s could not be read: %w", openChatIncludeRefPrefix, relPath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s%s is a directory, not a YAML or JSON file", openChatIncludeRefPrefix, relPath)
	}
	if info.Size() > maxOpenChatIncludeFileBytes {
		return nil, fmt.Errorf("%s%s is too large (%d bytes, limit %d)", openChatIncludeRefPrefix, relPath, info.Size(), maxOpenChatIncludeFileBytes)
	}
	canonical, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, fmt.Errorf("%s%s could not be resolved: %w", openChatIncludeRefPrefix, relPath, err)
	}
	if inside, err := filepath.Rel(r.rootCanon, canonical); err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s%s points outside the config directory", openChatIncludeRefPrefix, relPath)
	}
	display := r.displayPath(relPath, canonical)
	if existingIdx, exists := r.active[canonical]; exists {
		chain := append(append([]string(nil), r.chain[existingIdx:]...), display)
		return nil, fmt.Errorf("cyclic $include reference: %s", strings.Join(chain, " -> "))
	}
	if len(r.chain) >= maxOpenChatIncludeDepth {
		return nil, fmt.Errorf("%s%s exceeds the maximum include depth of %d", openChatIncludeRefPrefix, relPath, maxOpenChatIncludeDepth)
	}
	content, err := os.ReadFile(full)
	if err != nil {
		return nil, fmt.Errorf("%s%s could not be read: %w", openChatIncludeRefPrefix, relPath, err)
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, fmt.Errorf("%s%s is not a YAML or JSON text file", openChatIncludeRefPrefix, relPath)
	}
	var parsed interface{}
	if err := goyaml.Unmarshal(content, &parsed); err != nil {
		return nil, fmt.Errorf("%s%s is not valid YAML or JSON: %w", openChatIncludeRefPrefix, relPath, err)
	}
	r.pushActive(canonical, display)
	defer r.popActive(canonical)
	expanded, err := r.expandValue(parsed)
	if err != nil {
		return nil, fmt.Errorf("%s%s: %w", openChatIncludeRefPrefix, relPath, err)
	}
	return expanded, nil
}

// openChatFileRefPrefix marks a config value as a link to a text file whose
// content is read from disk: "$file.<path>". The path is resolved relative to
// the directory holding the config file (the working directory for an inline
// config document), so authors keep long, human-edited artifacts (markdown
// prompts, kubeconfigs, SSH keys) as real files next to their config instead of
// inlining them. The marker must be the entire value; a link that is missing,
// unreadable, binary or pointing outside the config directory fails the boot
// instead of reaching the runtime as a literal marker.
const openChatFileRefPrefix = "$file."

// resolveOpenChatConfigLinkedFiles substitutes every "$file.<path>" value in the
// decoded document with the content of the referenced text file. baseDir is the
// directory the relative paths resolve against.
func resolveOpenChatConfigLinkedFiles(doc map[string]interface{}, baseDir string) error {
	return resolveOpenChatConfigLinkedFilesWithPassword(doc, baseDir, "", nil)
}

// resolveOpenChatConfigLinkedFilesWithPassword is resolveOpenChatConfigLinkedFiles
// with registered integration file resolvers (for encrypted envelopes) and the
// lazy boot password resolver they may use. Plaintext files resolve exactly as
// before; a resolver error aborts startup (fail closed).
func resolveOpenChatConfigLinkedFilesWithPassword(doc map[string]interface{}, baseDir, configSource string, bootPassword func() (string, error)) error {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = "."
	}
	resolve := func(value interface{}) (interface{}, bool, error) {
		str, isStr := value.(string)
		if !isStr {
			return nil, false, nil
		}
		idx := strings.Index(str, openChatFileRefPrefix)
		if idx < 0 {
			return nil, false, nil
		}
		if idx != 0 {
			return nil, false, fmt.Errorf("%s links must be the entire config value (found one inside %q)", openChatFileRefPrefix, str)
		}
		relPath := strings.TrimSpace(strings.TrimPrefix(str, openChatFileRefPrefix))
		content, err := readOpenChatLinkedFileBytes(relPath, baseDir)
		if err != nil {
			return nil, false, err
		}
		for _, resolver := range integrationboot.ConfigFileResolvers() {
			if !resolver.Enabled() {
				continue
			}
			plaintext, handled, err := resolver.ResolveFile(context.Background(), integrationboot.ConfigFileRequest{
				Path:         relPath,
				BaseDir:      baseDir,
				ConfigSource: configSource,
				Raw:          content,
				BootPassword: bootPassword,
			})
			if err != nil {
				return nil, false, fmt.Errorf("%s%s: %w", openChatFileRefPrefix, relPath, err)
			}
			if handled {
				if plaintext == nil {
					plaintext = []byte{}
				}
				return string(plaintext), true, nil
			}
		}
		return string(content), true, nil
	}
	return resolveRefsInValue(doc, resolve)
}

// readOpenChatLinkedFile reads the text file referenced by a "$file." link.
func readOpenChatLinkedFile(relPath, baseDir string) (string, error) {
	content, err := readOpenChatLinkedFileBytes(relPath, baseDir)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

// readOpenChatLinkedFileBytes reads the text file referenced by a "$file." link,
// enforcing that it stays inside baseDir and really is a text file.
func readOpenChatLinkedFileBytes(relPath, baseDir string) ([]byte, error) {
	if relPath == "" {
		return nil, fmt.Errorf("%s link is missing a file path", openChatFileRefPrefix)
	}
	if filepath.IsAbs(relPath) {
		return nil, fmt.Errorf("%s%s must be a path relative to the config directory", openChatFileRefPrefix, relPath)
	}
	root := filepath.Clean(baseDir)
	full := filepath.Join(root, filepath.FromSlash(relPath))
	inside, err := filepath.Rel(root, full)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s%s points outside the config directory", openChatFileRefPrefix, relPath)
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, fmt.Errorf("%s%s could not be read: %w", openChatFileRefPrefix, relPath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s%s is a directory, not a text file", openChatFileRefPrefix, relPath)
	}
	content, err := os.ReadFile(full)
	if err != nil {
		return nil, fmt.Errorf("%s%s could not be read: %w", openChatFileRefPrefix, relPath, err)
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, fmt.Errorf("%s%s is not a text file", openChatFileRefPrefix, relPath)
	}
	return content, nil
}

// openChatConfigBaseDir returns the directory "$file." links resolve against:
// the directory of the config file, or the working directory for inline config
// documents (which have no file to be relative to).
func openChatConfigBaseDir(source string) string {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" || strings.HasPrefix(trimmed, "inline") {
		return "."
	}
	return filepath.Dir(trimmed)
}

func decodeOpenChatConfigJSON(raw []byte, source string) (openChatConfig, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	cfg := openChatConfig{}
	if err := decoder.Decode(&cfg); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}

	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): unexpected trailing JSON", source)
		}
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}

	// bootstrap.bots is carried verbatim to the bot-config bootstrap, which
	// strict-decodes (and later resolves) it once the database is up. Checking
	// its shape here as well means a typo - an unknown bot key or a malformed
	// implement_from_bot reference - fails every command that loads the config,
	// not only `server`, which is the one that applies the bots.
	if err := validateOpenChatBootstrapBots(cfg.Bootstrap); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}
	if err := validateOpenChatModelsConfig(cfg.Models); err != nil {
		return openChatConfig{}, fmt.Errorf("invalid open-chat config (%s): %w", source, err)
	}

	return cfg, nil
}

// validateOpenChatModelsConfig validates and normalizes the `models:` section
// (unknown entry fields are already rejected by the strict JSON decoder).
func validateOpenChatModelsConfig(models *runtimecfg.ModelDefaults) error {
	if models == nil {
		return nil
	}
	return models.Normalize()
}

// validateOpenChatBootstrapBots strict-checks the shape of the bootstrap.bots
// section without resolving inheritance (that needs the database).
func validateOpenChatBootstrapBots(bootstrap *openChatBootstrapConfig) error {
	if bootstrap == nil {
		return nil
	}
	raw := bytes.TrimSpace(bootstrap.Bots)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	return cmd.ValidateBotBootstrapConfigDocument(raw, "bootstrap.bots")
}

// isOpenChatConfigSyntaxError reports whether a decode error is a pure
// document-syntax problem (justifying the YAML fallback) rather than a real
// schema violation that must fail hard.
func isOpenChatConfigSyntaxError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, marker := range []string{
		"invalid character",
		"unexpected end of JSON input",
		"unterminated",
		"looking for beginning of value",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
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
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(key)), "OCI_") {
		return strings.ToUpper(strings.TrimSpace(key))
	}
	integrationPart := normalizeTokenForEnv(integrationName)
	keyPart := normalizeTokenForEnv(key)
	if integrationPart == "" || keyPart == "" {
		return ""
	}
	return "OCI_" + integrationPart + "_" + keyPart
}

func flattenConfigEnv(cfg openChatConfig, secretValues map[string]string) (map[string]string, error) {
	integrations.EnsureLoaded()

	updates := map[string]string{}
	for key, value := range cfg.Env {
		normalized := strings.TrimSpace(key)
		if normalized == "" {
			continue
		}
		resolved, err := resolveEnvSecretValue(value, secretValues)
		if err != nil {
			return nil, fmt.Errorf("config env.%s: %w", key, err)
		}
		updates[normalized] = resolved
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
			// A config written for a newer build must not take an older one
			// down: an integration section this binary has no compiled support
			// for is skipped with a warning and the integration keeps its
			// built-in defaults. (ci.msgmate.io crash-looped on exactly this
			// when the server config was moved to the canonical
			// `msgmate_sandboxes` key ahead of the image that declares it.)
			log.Printf("config: integrations.%s is not compiled into this build (no declared runtime env vars); ignoring its settings", integrationNameRaw)
			continue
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
				// Same rule as an unknown integration: skip the single key and
				// keep booting, so a config written for a newer image cannot
				// fatal-loop the deployment.
				log.Printf("config: integrations.%s.%s does not map to a declared runtime env var in this build; ignoring it", integrationNameRaw, key)
				continue
			}
			resolved, err := resolveIntegrationSecretValueFor(integrationName, trimmedKey, value, cfg.Secrets, secretValues)
			if err != nil {
				return nil, fmt.Errorf("config integrations.%s.%s: %w", integrationNameRaw, key, err)
			}
			updates[envKey] = resolved
		}
	}

	return updates, nil
}

// stringifyConfigValue renders a config value for an env var. Scalar values are
// rendered like before; objects/arrays are JSON-encoded so integrations can
// declare list/structured runtime env vars (eg bootstrap specs) via their
// open-chat.json integrations section.
func stringifyConfigValue(value interface{}) string {
	switch value.(type) {
	case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, nil:
		return fmt.Sprintf("%v", value)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Sprintf("%v", value)
		}
		return string(encoded)
	}
}

// tvaultRefKey is the single-key marker object that references a sealed block
// from a config value, e.g. `OPENAI_API_KEY: { "$tvault": "<ref>" }`.
const tvaultRefKey = "$tvault"

// tvaultRefScheme is the string fallback form, e.g. `tvault://<ref>`.
const tvaultRefScheme = "tvault://"

// extractSecretRef reports whether a config value is a `$tvault` reference and
// returns the referenced block ref.
func extractSecretRef(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case map[string]interface{}:
		if len(typed) != 1 {
			return "", false
		}
		ref, ok := typed[tvaultRefKey]
		if !ok {
			return "", false
		}
		text, ok := ref.(string)
		if !ok {
			return "", false
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return "", false
		}
		return text, true
	case string:
		if strings.HasPrefix(typed, tvaultRefScheme) {
			ref := strings.TrimSpace(strings.TrimPrefix(typed, tvaultRefScheme))
			if ref != "" {
				return ref, true
			}
		}
	}
	return "", false
}

func lookupSecretValue(ref string, secretValues map[string]string) (string, error) {
	plaintext, ok := secretValues[ref]
	if !ok {
		return "", fmt.Errorf("$tvault reference %q has no matching entry under `secrets`", ref)
	}
	return plaintext, nil
}

// resolveEnvSecretValue substitutes a `$tvault` reference for env values,
// preserving the historical fmt rendering for non-reference values.
func resolveEnvSecretValue(value interface{}, secretValues map[string]string) (string, error) {
	if ref, ok := extractSecretRef(value); ok {
		return lookupSecretValue(ref, secretValues)
	}
	resolved, changed, err := replaceSecretRefsInValue(value, func(ref string) (string, error) {
		return lookupSecretValue(ref, secretValues)
	})
	if err != nil {
		return "", err
	}
	if changed {
		return stringifyConfigValue(resolved), nil
	}
	return fmt.Sprintf("%v", value), nil
}

// resolveIntegrationSecretValue substitutes a `$tvault` reference for
// integration values, preserving the historical JSON rendering otherwise.
func resolveIntegrationSecretValue(value interface{}, secretValues map[string]string) (string, error) {
	if ref, ok := extractSecretRef(value); ok {
		return lookupSecretValue(ref, secretValues)
	}
	return stringifyConfigValue(value), nil
}

// resolveIntegrationSecretValueFor resolves one integration config value with
// the encrypted-block declaration policy: an integration that declared support
// for a config key receives a stable `tvault://<ref>` reference for on-demand
// resolution instead of an eagerly decrypted value. The block must still exist
// in the config document's `secrets` map so dangling references fail at boot.
func resolveIntegrationSecretValueFor(integrationName, key string, value interface{}, blocks map[string]secretstore.Block, secretValues map[string]string) (string, error) {
	if ref, ok := extractSecretRef(value); ok {
		if integrationboot.IntegrationSupportsEncryptedConfigKey(integrationName, key) {
			if len(blocks) > 0 {
				if _, exists := blocks[ref]; !exists {
					return "", fmt.Errorf("$tvault reference %q has no matching entry under `secrets`", ref)
				}
			}
			return secretstore.BlockRefString(ref), nil
		}
		return lookupSecretValue(ref, secretValues)
	}
	// Structured integration values (for example bootstrap cluster lists) can
	// contain nested $tvault markers; resolve them recursively before the
	// value is rendered as JSON.
	resolved, changed, err := replaceSecretRefsInValue(value, func(ref string) (string, error) {
		return lookupSecretValue(ref, secretValues)
	})
	if err != nil {
		return "", err
	}
	if changed {
		return stringifyConfigValue(resolved), nil
	}
	return stringifyConfigValue(value), nil
}

// resolveConfigSecretValues decrypts the config document's `secrets:` blocks
// using the boot password. It returns nil when the document has no blocks.
func resolveConfigSecretValues(cfg openChatConfig, args []string) (map[string]string, error) {
	return resolveConfigSecretValuesWithPassword(cfg, func() (string, error) {
		return resolveBootSecretPassword(args)
	})
}

func resolveConfigSecretValuesWithPassword(cfg openChatConfig, bootPassword func() (string, error)) (map[string]string, error) {
	if len(cfg.Secrets) == 0 {
		secretstore.SetBootDecryptedConfigValues(nil)
		return nil, nil
	}
	refs, refSources := collectNeededConfigSecretRefsWithSources(cfg)

	provider := secretstore.Active()
	needBootAuth := len(refs) > 0
	if !needBootAuth {
		for _, block := range cfg.Secrets {
			if strings.TrimSpace(block.KeyRef) == "" {
				needBootAuth = true
				break
			}
		}
	}
	password := ""
	if provider != nil && secretstore.ProviderRequiresPassword(provider) && needBootAuth {
		if bootPassword == nil {
			return nil, errors.New("config defines secret blocks but no boot password resolver is available")
		}
		resolved, err := bootPassword()
		if err != nil {
			return nil, err
		}
		password = resolved
	}
	values, err := secretstore.ResolveBlockRefs(context.Background(), cfg.Secrets, password, refs)
	if err != nil {
		return nil, err
	}
	bootValues := make(map[string]secretstore.BootConfigValue, len(values))
	for ref, plaintext := range values {
		bootValues[ref] = secretstore.BootConfigValue{Value: plaintext, Source: refSources[ref]}
	}
	secretstore.SetBootDecryptedConfigValues(bootValues)
	return values, nil
}

// collectNeededConfigSecretRefs returns the block refs that must be decrypted
// at boot: env values and bootstrap values always (startup-required), and
// integration config values unless the integration declared encrypted-block
// support for that key (those receive a deferred tvault:// ref). Unreferenced
// blocks in `secrets:` are never included, so dynamic blocks stay sealed.
func collectNeededConfigSecretRefs(cfg openChatConfig) []string {
	refs, _ := collectNeededConfigSecretRefsWithSources(cfg)
	return refs
}

// collectNeededConfigSecretRefsWithSources is collectNeededConfigSecretRefs
// plus the startup source that referenced each block, so the tvault overview
// can label a plaintext-at-boot value (env/bootstrap/integration).
func collectNeededConfigSecretRefsWithSources(cfg openChatConfig) ([]string, map[string]string) {
	needed := map[string]string{}
	add := func(ref, source string) {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			return
		}
		if existing, ok := needed[trimmed]; !ok || existing == "" || existing == "integration" || (source == "env" && existing != "env") {
			needed[trimmed] = source
		}
	}
	addValue := func(value interface{}, source string) {
		collectSecretRefsFromValue(value, func(ref string) { add(ref, source) })
	}
	for _, value := range cfg.Env {
		addValue(value, "env")
	}
	for integrationName, values := range cfg.Integrations {
		for key, value := range values {
			if integrationboot.IntegrationSupportsEncryptedConfigKey(integrationName, key) {
				if _, direct := extractSecretRef(value); direct {
					continue
				}
			}
			addValue(value, "integration")
		}
	}
	if cfg.Bootstrap != nil {
		collectSecretRefsFromBootstrap(cfg.Bootstrap, func(ref string) { add(ref, "bootstrap") })
	}
	if cfg.Models != nil {
		for _, entry := range cfg.Models.Extra {
			addValue(entry.Configuration, "models")
		}
	}
	refs := make([]string, 0, len(needed))
	for ref := range needed {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	sources := make(map[string]string, len(needed))
	for ref, source := range needed {
		sources[ref] = source
	}
	return refs, sources
}

func collectSecretRefsFromBootstrap(bootstrap *openChatBootstrapConfig, add func(string)) {
	if bootstrap == nil {
		return
	}
	for _, raw := range []json.RawMessage{
		bootstrap.Users,
		bootstrap.Bots,
	} {
		collectSecretRefsFromRawJSON(raw, add)
	}
	if bootstrap.SSH != nil {
		for _, raw := range []json.RawMessage{
			bootstrap.SSH.Keys,
			bootstrap.SSH.Servers,
			bootstrap.SSH.KeyGrants,
			bootstrap.SSH.ServerGrants,
		} {
			collectSecretRefsFromRawJSON(raw, add)
		}
	}
	if bootstrap.Opencode != nil {
		collectSecretRefsFromRawJSON(bootstrap.Opencode.Projects, add)
	}
	if bootstrap.MsgmateSandboxes != nil {
		collectSecretRefsFromRawJSON(bootstrap.MsgmateSandboxes.Sandboxes, add)
	}
	if bootstrap.Git != nil {
		for _, raw := range []json.RawMessage{
			bootstrap.Git.Tokens,
			bootstrap.Git.Repositories,
			bootstrap.Git.Workspaces,
			bootstrap.Git.WorkspaceGrants,
			bootstrap.Git.Triggers,
		} {
			collectSecretRefsFromRawJSON(raw, add)
		}
	}
	if bootstrap.MCP != nil {
		collectSecretRefsFromRawJSON(bootstrap.MCP.Servers, add)
	}
	for _, section := range bootstrap.Extra {
		collectSecretRefsFromValue(section, add)
	}
}

func collectSecretRefsFromRawJSON(raw json.RawMessage, add func(string)) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var value interface{}
	if err := json.Unmarshal(raw, &value); err != nil {
		return
	}
	collectSecretRefsFromValue(value, add)
}

func collectSecretRefsFromValue(value interface{}, add func(string)) {
	switch typed := value.(type) {
	case map[string]interface{}:
		if ref, ok := extractSecretRef(typed); ok {
			add(ref)
			return
		}
		for _, child := range typed {
			collectSecretRefsFromValue(child, add)
		}
	case []interface{}:
		for _, child := range typed {
			collectSecretRefsFromValue(child, add)
		}
	case string:
		if ref, ok := extractSecretRef(typed); ok {
			add(ref)
		}
	}
}

// resolveModelDefaultsSecretRefs replaces `$tvault` markers inside model
// configuration mappings with decrypted values before the defaults reach the
// startup model seed.
func resolveModelDefaultsSecretRefs(models *runtimecfg.ModelDefaults, secretValues map[string]string) error {
	if models == nil {
		return nil
	}
	resolve := func(ref string) (string, error) {
		return lookupSecretValue(ref, secretValues)
	}
	for idx := range models.Extra {
		configuration := models.Extra[idx].Configuration
		if len(configuration) == 0 {
			continue
		}
		replaced, changed, err := replaceSecretRefsInValue(configuration, resolve)
		if err != nil {
			return fmt.Errorf("models.extra[%d]: %w", idx, err)
		}
		if changed {
			if resolvedMap, ok := replaced.(map[string]interface{}); ok {
				models.Extra[idx].Configuration = resolvedMap
			}
		}
	}
	return nil
}

// resolveBootstrapSecretRefs replaces `$tvault` markers inside bootstrap
// sections (SSH keys, kubernetes/git/etc. bootstrap specs) with decrypted
// values before the sections are handed to integration bootstrap hooks.
func resolveBootstrapSecretRefs(bootstrap *openChatBootstrapConfig, secretValues map[string]string) error {
	if bootstrap == nil {
		return nil
	}
	resolve := func(ref string) (string, error) {
		return lookupSecretValue(ref, secretValues)
	}
	resolveRaw := func(raw *json.RawMessage) error {
		if raw == nil || len(bytes.TrimSpace(*raw)) == 0 {
			return nil
		}
		var value interface{}
		if err := json.Unmarshal(*raw, &value); err != nil {
			return err
		}
		replaced, changed, err := replaceSecretRefsInValue(value, resolve)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		encoded, err := json.Marshal(replaced)
		if err != nil {
			return err
		}
		*raw = encoded
		return nil
	}
	for _, raw := range []*json.RawMessage{
		&bootstrap.Users,
		&bootstrap.Bots,
	} {
		if err := resolveRaw(raw); err != nil {
			return err
		}
	}
	if bootstrap.SSH != nil {
		for _, raw := range []*json.RawMessage{
			&bootstrap.SSH.Keys,
			&bootstrap.SSH.Servers,
			&bootstrap.SSH.KeyGrants,
			&bootstrap.SSH.ServerGrants,
		} {
			if err := resolveRaw(raw); err != nil {
				return err
			}
		}
	}
	if bootstrap.Opencode != nil {
		if err := resolveRaw(&bootstrap.Opencode.Projects); err != nil {
			return err
		}
	}
	if bootstrap.MsgmateSandboxes != nil {
		if err := resolveRaw(&bootstrap.MsgmateSandboxes.Sandboxes); err != nil {
			return err
		}
	}
	if bootstrap.Git != nil {
		for _, raw := range []*json.RawMessage{
			&bootstrap.Git.Tokens,
			&bootstrap.Git.Repositories,
			&bootstrap.Git.Workspaces,
			&bootstrap.Git.WorkspaceGrants,
			&bootstrap.Git.Triggers,
		} {
			if err := resolveRaw(raw); err != nil {
				return err
			}
		}
	}
	if bootstrap.MCP != nil {
		if err := resolveRaw(&bootstrap.MCP.Servers); err != nil {
			return err
		}
	}
	for name, section := range bootstrap.Extra {
		replaced, _, err := replaceSecretRefsInValue(section, resolve)
		if err != nil {
			return err
		}
		if asMap, ok := replaced.(map[string]interface{}); ok {
			bootstrap.Extra[name] = asMap
		}
	}
	return nil
}

func replaceSecretRefsInValue(value interface{}, resolve func(string) (string, error)) (interface{}, bool, error) {
	switch typed := value.(type) {
	case map[string]interface{}:
		if ref, ok := extractSecretRef(typed); ok {
			plaintext, err := resolve(ref)
			if err != nil {
				return nil, false, err
			}
			return plaintext, true, nil
		}
		changed := false
		out := make(map[string]interface{}, len(typed))
		for key, child := range typed {
			replaced, childChanged, err := replaceSecretRefsInValue(child, resolve)
			if err != nil {
				return nil, false, err
			}
			out[key] = replaced
			changed = changed || childChanged
		}
		return out, changed, nil
	case []interface{}:
		changed := false
		out := make([]interface{}, len(typed))
		for idx, child := range typed {
			replaced, childChanged, err := replaceSecretRefsInValue(child, resolve)
			if err != nil {
				return nil, false, err
			}
			out[idx] = replaced
			changed = changed || childChanged
		}
		return out, changed, nil
	case string:
		if ref, ok := extractSecretRef(typed); ok {
			plaintext, err := resolve(ref)
			if err != nil {
				return nil, false, err
			}
			return plaintext, true, nil
		}
		return typed, false, nil
	default:
		return value, false, nil
	}
}

// resolveBootSecretPassword resolves the password used to unseal config blocks.
// Source order: --secret-password flag, OPEN_CHAT_SECRET_PASSWORD,
// --secret-password-file / OPEN_CHAT_SECRET_PASSWORD_FILE, then an interactive
// no-echo TTY prompt. It fails closed when a password is required but stdin is
// not a terminal.
func resolveBootSecretPassword(args []string) (string, error) {
	var flagPassword, flagPasswordFile string
	for i := 1; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		switch {
		case arg == "--secret-password":
			if i+1 < len(args) {
				flagPassword = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "--secret-password="):
			flagPassword = strings.TrimPrefix(arg, "--secret-password=")
		case arg == "--secret-password-file":
			if i+1 < len(args) {
				flagPasswordFile = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "--secret-password-file="):
			flagPasswordFile = strings.TrimPrefix(arg, "--secret-password-file=")
		}
	}

	if password := strings.TrimSpace(flagPassword); password != "" {
		return password, nil
	}
	if password := strings.TrimSpace(os.Getenv("OPEN_CHAT_SECRET_PASSWORD")); password != "" {
		return password, nil
	}

	passwordFile := strings.TrimSpace(flagPasswordFile)
	if passwordFile == "" {
		passwordFile = strings.TrimSpace(os.Getenv("OPEN_CHAT_SECRET_PASSWORD_FILE"))
	}
	if passwordFile != "" {
		raw, err := os.ReadFile(passwordFile)
		if err != nil {
			// Do not include the file path in the error: it is derived from a
			// secret-named input and the returned error is logged, which trips
			// CodeQL's go/clear-text-logging. The wrapped error keeps the cause.
			return "", fmt.Errorf("failed reading secret password file: %w", err)
		}
		password := strings.TrimRight(string(raw), "\r\n")
		if strings.TrimSpace(password) == "" {
			return "", errors.New("secret password file is empty")
		}
		return password, nil
	}

	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Secret password: ")
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("failed reading secret password: %w", err)
		}
		password := strings.TrimRight(string(raw), "\r\n")
		if strings.TrimSpace(password) == "" {
			return "", errors.New("no secret password was entered")
		}
		return password, nil
	}

	return "", errors.New("config requires a boot secret password (secret blocks or encrypted files) but none was provided; set --secret-password, OPEN_CHAT_SECRET_PASSWORD or OPEN_CHAT_SECRET_PASSWORD_FILE")
}

func normalizeOwners(raw []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(raw))
	for _, owner := range raw {
		trimmed := strings.TrimSpace(owner)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func toOpenChatBootstrapRuntime(cfg openChatConfig) runtimecfg.OpenChatBootstrap {
	out := runtimecfg.OpenChatBootstrap{}
	if cfg.Bootstrap == nil {
		return out
	}

	if len(bytes.TrimSpace(cfg.Bootstrap.Users)) > 0 {
		out.UserSpecs = append(out.UserSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Users)))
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

	if cfg.Bootstrap.MsgmateSandboxes != nil {
		owners := append([]string{}, cfg.Bootstrap.MsgmateSandboxes.Owners...)
		owners = append(owners, cfg.Bootstrap.MsgmateSandboxes.Owner...)
		out.MsgmateSandboxesDefaultOwners = normalizeOwners(owners)

		if len(bytes.TrimSpace(cfg.Bootstrap.MsgmateSandboxes.Sandboxes)) > 0 {
			out.MsgmateSandboxesSpecs = append(out.MsgmateSandboxesSpecs, string(bytes.TrimSpace(cfg.Bootstrap.MsgmateSandboxes.Sandboxes)))
		}
	}

	if cfg.Bootstrap.Git != nil {
		owners := append([]string{}, cfg.Bootstrap.Git.Owners...)
		owners = append(owners, cfg.Bootstrap.Git.Owner...)
		out.GitDefaultOwners = normalizeOwners(owners)
		if len(bytes.TrimSpace(cfg.Bootstrap.Git.Tokens)) > 0 {
			out.GitTokenSpecs = append(out.GitTokenSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Git.Tokens)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.Git.Repositories)) > 0 {
			out.GitRepositorySpecs = append(out.GitRepositorySpecs, string(bytes.TrimSpace(cfg.Bootstrap.Git.Repositories)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.Git.Workspaces)) > 0 {
			out.GitWorkspaceSpecs = append(out.GitWorkspaceSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Git.Workspaces)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.Git.WorkspaceGrants)) > 0 {
			out.GitWorkspaceGrantSpecs = append(out.GitWorkspaceGrantSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Git.WorkspaceGrants)))
		}
		if len(bytes.TrimSpace(cfg.Bootstrap.Git.Triggers)) > 0 {
			out.GitTriggerSpecs = append(out.GitTriggerSpecs, string(bytes.TrimSpace(cfg.Bootstrap.Git.Triggers)))
		}
	}

	if cfg.Bootstrap.MCP != nil {
		owners := append([]string{}, cfg.Bootstrap.MCP.Owners...)
		owners = append(owners, cfg.Bootstrap.MCP.Owner...)
		out.MCPDefaultOwners = normalizeOwners(owners)

		if len(bytes.TrimSpace(cfg.Bootstrap.MCP.Servers)) > 0 {
			out.MCPServerSpecs = append(out.MCPServerSpecs, string(bytes.TrimSpace(cfg.Bootstrap.MCP.Servers)))
		}
	}
	if len(cfg.Bootstrap.Extra) > 0 {
		out.IntegrationBootstrap = make(map[string]map[string]interface{}, len(cfg.Bootstrap.Extra))
		for name, section := range cfg.Bootstrap.Extra {
			out.IntegrationBootstrap[name] = section
		}
	}
	if len(cfg.Integrations) > 0 {
		out.IntegrationConfig = make(map[string]map[string]interface{}, len(cfg.Integrations))
		for name, section := range cfg.Integrations {
			out.IntegrationConfig[name] = section
		}
	}

	return out
}

func applyEnvUpdates(updates map[string]string, overrideEnv bool) error {
	for key, value := range updates {
		normalized := strings.TrimSpace(key)
		if normalized == "" {
			continue
		}
		if !overrideEnv {
			if _, exists := os.LookupEnv(normalized); exists {
				continue
			}
		}
		if err := os.Setenv(normalized, value); err != nil {
			return fmt.Errorf("failed setting env %q from config: %w", normalized, err)
		}
	}
	return nil
}

// toRuntimeCustomProviders converts the `providers:` block of the open-chat
// config into the runtime representation the provider registry consumes
// (ci#1208). Entries keep their declared name (normalized by the registry) and
// inherit the environment-derived variable names when they do not name one
// explicitly.
func toRuntimeCustomProviders(in map[string]openChatProviderConfig) []runtimecfg.CustomProvider {
	if len(in) == 0 {
		return nil
	}
	names := make([]string, 0, len(in))
	for name := range in {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]runtimecfg.CustomProvider, 0, len(names))
	for _, name := range names {
		entry := in[name]
		hostEnv := strings.TrimSpace(entry.APIHostEnv)
		if hostEnv == "" {
			hostEnv = strings.TrimSpace(entry.HostEnv)
		}
		out = append(out, runtimecfg.CustomProvider{
			Name:         name,
			APIKey:       strings.TrimSpace(entry.APIKey),
			APIKeyEnv:    strings.TrimSpace(entry.APIKeyEnv),
			HostEnv:      hostEnv,
			BaseURL:      strings.TrimSpace(entry.BaseURL),
			RequiresHost: entry.RequiresHost,
		})
	}
	return out
}

func applyOpenChatConfigBootstrap(args []string) error {
	bootstrap := parseOpenChatConfigBootstrap(args)
	raw, source, err := resolveOpenChatConfigDocument(bootstrap)
	if err != nil {
		return err
	}
	// Even without an explicit config document, integration ExtendDefaultConfig
	// contributions still apply (for example bootstrap.cross_context sources
	// registered by compiled integrations).

	// The boot password may be needed both by an encrypted "$file." resolver
	// and by the document's `secrets:` blocks. Resolve it at most once (and
	// lazily, so plaintext configs never prompt).
	passwordResolved := false
	passwordValue := ""
	var passwordErr error
	bootPassword := func() (string, error) {
		if !passwordResolved {
			passwordValue, passwordErr = resolveBootSecretPassword(args)
			passwordResolved = true
		}
		return passwordValue, passwordErr
	}

	cfg, err := loadOpenChatConfigWithBootPassword(raw, source, bootPassword)
	if err != nil {
		return err
	}
	secretValues, err := resolveConfigSecretValuesWithPassword(cfg, bootPassword)
	if err != nil {
		return err
	}
	if err := resolveBootstrapSecretRefs(cfg.Bootstrap, secretValues); err != nil {
		return err
	}
	if err := resolveModelDefaultsSecretRefs(cfg.Models, secretValues); err != nil {
		return err
	}
	updates, err := flattenConfigEnv(cfg, secretValues)
	if err != nil {
		return err
	}
	if err := applyEnvUpdates(updates, bootstrap.OverrideEnv); err != nil {
		return err
	}
	// Register the custom providers declared in the config file before anything
	// reads a model configuration (ci#1208). The provider registry merges them
	// ahead of the built-ins.
	runtimecfg.SetCustomProviders(toRuntimeCustomProviders(cfg.Providers))
	// Publish the first-class `models:` section for the startup model seed.
	// An absent section leaves ModelDefaults zero-valued, preserving the legacy
	// EXTRA_MODELS_JSON / OPEN_CHAT_MODEL_ALLOWLIST sources.
	modelDefaults := runtimecfg.ModelDefaults{}
	if cfg.Models != nil {
		modelDefaults = *cfg.Models
	}
	runtimecfg.SetModelDefaults(modelDefaults)
	// Record the on-disk source so the admin settings API can persist changes
	// back to it. Inline config documents are not persistable.
	if trimmedSource := strings.TrimSpace(source); trimmedSource != "" && !strings.HasPrefix(trimmedSource, "inline") {
		runtimecfg.SetConfigSource(trimmedSource)
	}
	runtimecfg.SetOpenChatBootstrap(toOpenChatBootstrapRuntime(cfg))
	// ci#1259: report what the document declared without echoing it. The
	// document carries bootstrap passwords, so only its source descriptor and
	// counts may reach the log.
	logging.Infof("Applied open-chat config from %s: %s", source, configDocumentSummary(cfg))

	return nil
}

//	@title							Open Chat API
//	@version						1.0
//	@description					API for Open Chat application
//
//	@tag.name						chats
//	@tag.description				Chats hold a collection of messages and files or meta-data, they are central to how open-chat works and are used to hold information for interactions and integratins
//
// 	@tag.name						messages
//	@tag.description				Messages are the atomic data point of open-chat, they may hold any sort of supported information, they may also reference information in external locations. Messages are collected in a chat. Messages can have only one creator/sender but are received by all chat members.
//
//	@tag.name						users
//	@tag.description				Everything user management related, users are also used to abstract access permissions. Chats have users as participants, only users share each others contact may create a shared chat.
//
//	@tag.name					bots
//	@tag.description				Owner-scoped automated bot management and interaction creation.
//
//	@securityDefinitions.apikey	SessionAuth
//	@in								cookie
//	@name							session_id
//	@description					Session cookie obtained from login endpoint

func Main() {
	if len(os.Args) == 1 {
		os.Args = append(os.Args, "--help")
	}

	if err := applyOpenChatConfigBootstrap(os.Args); err != nil {
		log.Fatal(err)
	}

	// Install the leveled logger before any command starts so LOG_LEVEL /
	// LOG_FORMAT apply to startup logs as well.
	if err := logging.ConfigureFromEnv(); err != nil {
		log.Printf("Warning: %v (falling back to LOG_LEVEL=info)", err)
		_ = logging.Configure(logging.Options{Level: "info"})
	}

	rootCmd := &ufcli.Command{
		Name:                          "open-chat",
		Usage:                         "Open Chat command line interface",
		Version:                       cmd.BuildVersion(),
		CustomRootCommandHelpTemplate: cmd.RootHelpTemplate(),
		Flags: []ufcli.Flag{
			&ufcli.StringFlag{
				Name:    "config",
				Usage:   "Inline open-chat JSON config object or filesystem path to open-chat config JSON",
				Sources: ufcli.EnvVars("OPEN_CHAT_CONFIG"),
			},
			&ufcli.BoolFlag{
				Name:    "config-override-env",
				Usage:   "Allow open-chat config values to overwrite already-set environment variables",
				Value:   false,
				Sources: ufcli.EnvVars("OPEN_CHAT_CONFIG_OVERRIDE_ENV"),
			},
			// Registered so the password advertised by resolveBootSecretPassword
			// is a real flag rather than one urfave/cli rejects as undefined. The
			// value is read from the raw args before command parsing; the flag
			// only needs to exist here.
			&ufcli.StringFlag{
				Name:    "secret-password",
				Usage:   "password used to unseal config `secrets:` blocks at boot",
				Sources: ufcli.EnvVars("OPEN_CHAT_SECRET_PASSWORD"),
			},
			&ufcli.StringFlag{
				Name:    "secret-password-file",
				Usage:   "path to a file containing the boot secret password",
				Sources: ufcli.EnvVars("OPEN_CHAT_SECRET_PASSWORD_FILE"),
			},
		},
		Commands: integrationCLICommands(
			cmd.RunCli(),
			cmd.ConfigCli(),
			cmd.ServerCli(),
			cmd.WorkerCli(),
			cmd.InstallCli(),
			cmd.UninstallCli(),
			cmd.StatusCli(),
			cmd.SecretCli(),
			cmd.ServiceRunCli(),
		),
	}

	ufcli.VersionPrinter = cmd.PrintVersion

	if err := rootCmd.Run(context.Background(), os.Args); err != nil {
		log.Fatal(err)
	}
}

// integrationCLICommands appends the top-level subcommands contributed by
// compiled-in integrations (e.g. `client` from go_client, `tui` from tui) to
// the built-in commands. Integrations own their command implementations; the
// core only wires whichever ones the build profile includes.
func integrationCLICommands(builtin ...*ufcli.Command) []*ufcli.Command {
	commands := append([]*ufcli.Command(nil), builtin...)
	// Built-in commands always win over an integration command with the same
	// name, so an integration can never shadow `run`, `server`, etc.
	index := make(map[string]int, len(commands))
	for i, command := range commands {
		if command != nil {
			index[strings.TrimSpace(command.Name)] = i
		}
	}
	// Integrations contribute in name order. When two integrations claim the
	// same command (e.g. community_coder and msgmate_coder both expose `code`),
	// msgmate_coder deliberately takes precedence: it is the full coder
	// integration and its `code` command sets up the local-folder sandbox.
	integrationIndex := map[string]int{}
	for _, ref := range extiface.CLICommands() {
		scoped := ref.Command
		command := scoped.Command()
		if command == nil {
			continue
		}
		name := strings.TrimSpace(command.Name)
		if name == "" {
			command.Name = scoped.Name
			name = strings.TrimSpace(scoped.Name)
		}
		if _, isBuiltin := index[name]; isBuiltin {
			continue
		}
		if existing, exists := integrationIndex[name]; exists {
			if !integrationCommandWins(ref.IntegrationName) {
				continue
			}
			commands[existing] = command
			continue
		}
		integrationIndex[name] = len(commands)
		commands = append(commands, command)
	}
	return commands
}

// integrationCommandWins reports whether a duplicated integration CLI command
// should be replaced by the given integration's implementation. msgmate_coder
// is the full coding integration, so it outranks the public community coder
// whenever both are compiled in.
func integrationCommandWins(integrationName string) bool {
	return strings.EqualFold(strings.TrimSpace(integrationName), "msgmate_coder")
}
