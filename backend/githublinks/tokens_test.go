package githublinks

import "testing"

// clearTokenEnv neutralises every credential and routing variable the package
// knows about so assertions do not depend on the ambient CI environment
// (ci#1207).
func clearTokenEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		EnvGitForgejoToken, EnvGitHubPostToken,
		"FORGEJO_TOKEN", "GITEA_TOKEN", "GITHUB_TOKEN", "GH_TOKEN",
		EnvGitProvider, EnvGitWebBase, EnvGitAPIBase, EnvGitHubAPIBase, EnvGitForgejoOwners,
	} {
		t.Setenv(key, "")
	}
}

// TestTokenForRepoPrefersForgejoTokenForSelfHostedForge pins the ci#1207 fix for
// the split-forge deployment: a ticket on the self-hosted forge must never be
// authenticated with the github.com PAT, because git.msgmate.io rejects it and
// sending it would leak a GitHub credential to another host.
func TestTokenForRepoPrefersForgejoTokenForSelfHostedForge(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(EnvGitForgejoToken, "forgejo-token")
	t.Setenv(EnvGitHubPostToken, "github-pat")

	for _, repo := range []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci",
		// The code of the same deployment lives under open-chat/*, which the
		// split-forge owner list routes to the Forgejo host as well.
		"open-chat/open-chat-go",
	} {
		token, env := TokenForRepo(repo)
		if token != "forgejo-token" || env != EnvGitForgejoToken {
			t.Fatalf("TokenForRepo(%q) = (%q, %q), want (%q, %q)", repo, token, env, "forgejo-token", EnvGitForgejoToken)
		}
	}
}

// TestTokenForRepoForgejoIgnoresGitHubFallback keeps the "not configured" path
// honest: an empty result must be reported instead of silently reusing the
// github.com PAT (ci#1207).
func TestTokenForRepoForgejoIgnoresGitHubFallback(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(EnvGitHubPostToken, "github-pat")
	t.Setenv("GITHUB_TOKEN", "github-token")

	repo := "https://git.msgmate.io/msgmate-io/open-chat-go-ci"
	if token, env := TokenForRepo(repo); token != "" || env != "" {
		t.Fatalf("TokenForRepo(%q) = (%q, %q), want empty", repo, token, env)
	}
	envs := TokenEnvForRepo(repo)
	if len(envs) == 0 || envs[0] != EnvGitForgejoToken {
		t.Fatalf("TokenEnvForRepo(%q) = %v, want %q first", repo, envs, EnvGitForgejoToken)
	}
	for _, env := range envs {
		if env == EnvGitHubPostToken || env == "GITHUB_TOKEN" || env == "GH_TOKEN" {
			t.Fatalf("forgejo candidates must not contain GitHub credentials: %v", envs)
		}
	}
}

// TestTokenForRepoKeepsGitHubBehaviour proves the change is backwards
// compatible for the github.com-hosted repositories (ci#1207).
func TestTokenForRepoKeepsGitHubBehaviour(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(EnvGitForgejoToken, "forgejo-token")
	t.Setenv(EnvGitHubPostToken, "github-pat")

	token, env := TokenForRepo("https://github.com/msgmate-io/open-chat-go-ci")
	if token != "github-pat" || env != EnvGitHubPostToken {
		t.Fatalf("TokenForRepo(github repo) = (%q, %q), want (%q, %q)", token, env, "github-pat", EnvGitHubPostToken)
	}
}

// TestTokenForRepoDefaultDeploymentStaysGitHub documents that an unconfigured
// deployment keeps the historical GitHub-only behaviour.
func TestTokenForRepoDefaultDeploymentStaysGitHub(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitForgejoToken, "forgejo-token")
	t.Setenv(EnvGitHubPostToken, "github-pat")

	if token, env := TokenForRepo("msgmate-io/open-chat-go-ci"); token != "github-pat" || env != EnvGitHubPostToken {
		t.Fatalf("default deployment = (%q, %q), want the GitHub token", token, env)
	}
}

// TestTokenEnvForRepoReturnsCopy guards the documented copy semantics.
func TestTokenEnvForRepoReturnsCopy(t *testing.T) {
	clearTokenEnv(t)
	envs := TokenEnvForRepo("open-chat/open-chat-go")
	if len(envs) == 0 {
		t.Fatal("TokenEnvForRepo returned no candidates")
	}
	envs[0] = "MUTATED"
	if again := TokenEnvForRepo("open-chat/open-chat-go"); again[0] == "MUTATED" {
		t.Fatal("TokenEnvForRepo returned the package default slice")
	}
}
