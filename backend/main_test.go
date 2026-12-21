package backend

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToOpenChatBootstrapRuntimeIncludesUserSpecs(t *testing.T) {
	cfg := openChatConfig{
		Bootstrap: &openChatBootstrapConfig{
			Users: json.RawMessage(`[{"username":"bootstrap_admin","password":"StrongPass1!","is_admin":true}]`),
		},
	}

	out := toOpenChatBootstrapRuntime(cfg)

	if len(out.UserSpecs) != 1 {
		t.Fatalf("expected 1 user spec, got %d", len(out.UserSpecs))
	}
	if out.UserSpecs[0] != `[{"username":"bootstrap_admin","password":"StrongPass1!","is_admin":true}]` {
		t.Fatalf("unexpected UserSpecs: %+v", out.UserSpecs)
	}
}

func TestToOpenChatBootstrapRuntimeIncludesSSHGrantSpecs(t *testing.T) {
	cfg := openChatConfig{
		Bootstrap: &openChatBootstrapConfig{
			Bots: json.RawMessage(`[{"primary_owner":"admin"}]`),
			SSH: &openChatSSHBootstrapConfig{
				Owner:        "admin",
				Keys:         json.RawMessage(`[{"name":"deploy"}]`),
				Servers:      json.RawMessage(`[{"name":"prod"}]`),
				KeyGrants:    json.RawMessage(`[{"ssh_key_name":"deploy","grantee":"bot"}]`),
				ServerGrants: json.RawMessage(`[{"ssh_server_name":"prod","grantee":"bot@example.com"}]`),
			},
		},
	}

	out := toOpenChatBootstrapRuntime(cfg)

	if len(out.SSHDefaultOwners) != 1 || out.SSHDefaultOwners[0] != "admin" {
		t.Fatalf("unexpected SSHDefaultOwners: %+v", out.SSHDefaultOwners)
	}
	if len(out.SSHKeySpecs) != 1 || out.SSHKeySpecs[0] != `[{"name":"deploy"}]` {
		t.Fatalf("unexpected SSHKeySpecs: %+v", out.SSHKeySpecs)
	}
	if len(out.SSHServerSpecs) != 1 || out.SSHServerSpecs[0] != `[{"name":"prod"}]` {
		t.Fatalf("unexpected SSHServerSpecs: %+v", out.SSHServerSpecs)
	}
	if len(out.SSHKeyGrantSpecs) != 1 || out.SSHKeyGrantSpecs[0] != `[{"ssh_key_name":"deploy","grantee":"bot"}]` {
		t.Fatalf("unexpected SSHKeyGrantSpecs: %+v", out.SSHKeyGrantSpecs)
	}
	if len(out.SSHServerGrantSpecs) != 1 || out.SSHServerGrantSpecs[0] != `[{"ssh_server_name":"prod","grantee":"bot@example.com"}]` {
		t.Fatalf("unexpected SSHServerGrantSpecs: %+v", out.SSHServerGrantSpecs)
	}
}

func TestToOpenChatBootstrapRuntimeIncludesGitSpecs(t *testing.T) {
	cfg := openChatConfig{
		Bootstrap: &openChatBootstrapConfig{
			Git: &openChatGitBootstrapConfig{
				Owner:           openChatOwnerList{"admin"},
				Tokens:          json.RawMessage(`[{"name":"github-main","provider":"github","token":"ghp_x","account_username":"cur1ousdude"}]`),
				Repositories:    json.RawMessage(`[{"name":"my-app","remote_url":"https://github.com/org/my-app.git","auth_mode":"token","token_name":"github-main"}]`),
				Workspaces:      json.RawMessage(`[{"name":"my-app-dev","repository_name":"my-app","ssh_server_name":"devhost","project_path":"/srv/git/my-app","git_user_name":"cur1ousdude"}]`),
				WorkspaceGrants: json.RawMessage(`[{"workspace_name":"my-app-dev","grantee":"bot"}]`),
			},
		},
	}

	out := toOpenChatBootstrapRuntime(cfg)

	if len(out.GitDefaultOwners) != 1 || out.GitDefaultOwners[0] != "admin" {
		t.Fatalf("unexpected GitDefaultOwners: %+v", out.GitDefaultOwners)
	}
	if len(out.GitTokenSpecs) != 1 || out.GitTokenSpecs[0] != `[{"name":"github-main","provider":"github","token":"ghp_x","account_username":"cur1ousdude"}]` {
		t.Fatalf("unexpected GitTokenSpecs: %+v", out.GitTokenSpecs)
	}
	if len(out.GitRepositorySpecs) != 1 || out.GitRepositorySpecs[0] != `[{"name":"my-app","remote_url":"https://github.com/org/my-app.git","auth_mode":"token","token_name":"github-main"}]` {
		t.Fatalf("unexpected GitRepositorySpecs: %+v", out.GitRepositorySpecs)
	}
	if len(out.GitWorkspaceSpecs) != 1 || out.GitWorkspaceSpecs[0] != `[{"name":"my-app-dev","repository_name":"my-app","ssh_server_name":"devhost","project_path":"/srv/git/my-app","git_user_name":"cur1ousdude"}]` {
		t.Fatalf("unexpected GitWorkspaceSpecs: %+v", out.GitWorkspaceSpecs)
	}
	if len(out.GitWorkspaceGrantSpecs) != 1 || out.GitWorkspaceGrantSpecs[0] != `[{"workspace_name":"my-app-dev","grantee":"bot"}]` {
		t.Fatalf("unexpected GitWorkspaceGrantSpecs: %+v", out.GitWorkspaceGrantSpecs)
	}
}

func TestToRuntimeCustomProvidersDerivesEnvNames(t *testing.T) {
	out := toRuntimeCustomProviders(map[string]openChatProviderConfig{
		"custom-2": {BaseURL: "https://custom2.internal/v1", RequiresHost: true},
		"custom1":  {APIHostEnv: "CUSTOM1_ENDPOINT", APIKeyEnv: "CUSTOM1_SECRET"},
		"openai":   {HostEnv: "OPENAI_GATEWAY_URL"},
	})

	if len(out) != 3 {
		t.Fatalf("expected 3 registrations, got %d (%+v)", len(out), out)
	}
	if out[0].Name != "custom-2" || out[0].BaseURL != "https://custom2.internal/v1" || !out[0].RequiresHost {
		t.Fatalf("unexpected custom-2 registration: %+v", out[0])
	}
	if out[0].APIKeyEnv != "" || out[0].HostEnv != "" {
		t.Fatalf("expected derived env names to be left to the registry: %+v", out[0])
	}
	if out[1].Name != "custom1" || out[1].HostEnv != "CUSTOM1_ENDPOINT" || out[1].APIKeyEnv != "CUSTOM1_SECRET" {
		t.Fatalf("unexpected custom1 registration: %+v", out[1])
	}
	if out[2].Name != "openai" || out[2].HostEnv != "OPENAI_GATEWAY_URL" {
		t.Fatalf("expected the host_env alias to be honoured: %+v", out[2])
	}
}

func TestLoadOpenChatConfigParsesProvidersBlock(t *testing.T) {
	raw := []byte(`{
  "providers": {
    "custom1": {"api_key": "inline-key", "base_url": "https://custom1.internal/v1"},
    "custom2": {"api_key_env": "CUSTOM2_KEY", "api_host_env": "CUSTOM2_ENDPOINT", "requires_host": true}
  }
}`)

	cfg, err := loadOpenChatConfig(raw, "test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := toRuntimeCustomProviders(cfg.Providers)
	if len(out) != 2 {
		t.Fatalf("expected 2 providers, got %d", len(out))
	}
	if out[0].Name != "custom1" || out[0].APIKey != "inline-key" || out[0].BaseURL != "https://custom1.internal/v1" {
		t.Fatalf("unexpected custom1 registration: %+v", out[0])
	}
	if out[1].APIKeyEnv != "CUSTOM2_KEY" || out[1].HostEnv != "CUSTOM2_ENDPOINT" || !out[1].RequiresHost {
		t.Fatalf("unexpected custom2 registration: %+v", out[1])
	}
}

func TestLoadOpenChatConfigProvidersFromYAML(t *testing.T) {
	raw := []byte("providers:\n  custom1:\n    base_url: https://custom1.internal/v1\n")

	cfg, err := loadOpenChatConfig(raw, "test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := toRuntimeCustomProviders(cfg.Providers)
	if len(out) != 1 || out[0].Name != "custom1" || out[0].BaseURL != "https://custom1.internal/v1" {
		t.Fatalf("unexpected providers parsed from YAML: %+v", out)
	}
}

func TestIntegrationCommandPrecedence(t *testing.T) {
	if !integrationCommandWins("msgmate_coder") {
		t.Fatal("msgmate_coder must win a duplicated integration command")
	}
	if integrationCommandWins("community_coder") {
		t.Fatal("community_coder must not replace an existing command")
	}
}

// TestLoadOpenChatConfigAcceptsImplementFromBotBots pins the documented
// bootstrap.bots inheritance syntax on the YAML path, including a bot that
// relies on implement_from_bot to supply its default_shared_config (the shape
// gate must not require that key).
func TestLoadOpenChatConfigAcceptsImplementFromBotBots(t *testing.T) {
	raw := []byte(`bootstrap:
  bots:
    - primary_owner: admin
      implement_from_bot: coder
      bot:
        username: hard-integration-bot
        name: Hard Integration Bot
        password: HardIntegrationPass1!
      default_shared_config:
        model: deepseek/deepseek-v4.1-flash-1017
    - primary_owner: admin
      implement_from_bot: msgmate-coder-bot
      bot:
        username: inherited-only-bot
        name: Inherited Only Bot
        password: InheritedOnlyPass1!
`)

	cfg, err := loadOpenChatConfig(raw, "test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Bootstrap == nil || len(cfg.Bootstrap.Bots) == 0 {
		t.Fatalf("expected bootstrap.bots to be carried through, got %+v", cfg.Bootstrap)
	}
	out := toOpenChatBootstrapRuntime(cfg)
	if len(out.BotSpecs) != 1 || !strings.Contains(out.BotSpecs[0], "implement_from_bot") {
		t.Fatalf("expected the bot specs to carry implement_from_bot, got %+v", out.BotSpecs)
	}
}

// TestLoadOpenChatConfigRejectsUnknownBootstrapBotKey keeps the strict decoding
// of bootstrap.bots at config-load time: an unknown key fails every command, not
// only the server that later applies the bots.
func TestLoadOpenChatConfigRejectsUnknownBootstrapBotKey(t *testing.T) {
	raw := []byte(`bootstrap:
  bots:
    - primary_owner: admin
      implement_from_bot: coder
      not_a_real_key: 1
      bot:
        username: typo-bot
        name: Typo Bot
        password: TypoPass1!
`)

	_, err := loadOpenChatConfig(raw, "test")
	if err == nil {
		t.Fatalf("expected an unknown bootstrap.bots key to be rejected")
	}
	if !strings.Contains(err.Error(), "not_a_real_key") {
		t.Fatalf("expected the error to name the unknown key, got %v", err)
	}
}
