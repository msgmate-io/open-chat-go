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

// TestAuthSchemeForRepoMatchesForge pins the ci#1207 authentication contract:
// GitHub takes `Bearer`, Gitea/Forgejo takes `token`. A hardcoded `Bearer` makes
// every write-back to a git.msgmate.io ticket 401 while the development loop
// still believes it reported its result.
func TestAuthSchemeForRepoMatchesForge(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
	// The split-forge deployment lists its ticket owners so a bare
	// "owner/repo" reference (no URL) still resolves to the Forgejo host.
	t.Setenv(EnvGitForgejoOwners, "msgmate-io,open-chat")

	cases := []struct {
		repo   string
		scheme string
	}{
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci", "token"},
		{"msgmate-io/open-chat-go-ci", "token"},
		{"open-chat/open-chat-go", "token"},
		{"https://github.com/msgmate-io/open-chat-go", "Bearer"},
		// A bare owner/repo whose owner is not in the Forgejo owner list is a
		// github.com repository even in the split deployment.
		{"someotherorg/other-repo", "Bearer"},
	}
	for _, tc := range cases {
		if got := AuthSchemeForRepo(tc.repo); got != tc.scheme {
			t.Fatalf("AuthSchemeForRepo(%q) = %q, want %q", tc.repo, got, tc.scheme)
		}
	}
}

// TestAuthorizationHeaderPerEndpoint documents the endpoint-based resolution the
// post actions use: the same token is rendered with the scheme of the host the
// request actually goes to.
func TestAuthorizationHeaderPerEndpoint(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")

	if got := AuthorizationHeader("https://git.msgmate.io/msgmate-io/open-chat-go-ci", "pat"); got != "token pat" {
		t.Fatalf("forgejo AuthorizationHeader = %q, want %q", got, "token pat")
	}
	if got := AuthorizationHeader("https://github.com/msgmate-io/open-chat-go", "pat"); got != "Bearer pat" {
		t.Fatalf("github AuthorizationHeader = %q, want %q", got, "Bearer pat")
	}
	if got := AuthorizationHeader("https://github.com/msgmate-io/open-chat-go", "  "); got != "" {
		t.Fatalf("empty token must not render a header, got %q", got)
	}

	if got := AuthSchemeForEndpoint("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1/comments"); got != "token" {
		t.Fatalf("AuthSchemeForEndpoint(forgejo) = %q, want %q", got, "token")
	}
	if got := AuthSchemeForEndpoint("https://api.github.com/repos/msgmate-io/open-chat-go/issues/1/comments"); got != "Bearer" {
		t.Fatalf("AuthSchemeForEndpoint(github) = %q, want %q", got, "Bearer")
	}
}

// TestAcceptHeaderFollowsForge pins the second half of the ci#1207 header
// contract: GitHub wants its vendor media type, Forgejo answers plain JSON.
func TestAcceptHeaderFollowsForge(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")

	if got := AcceptHeaderForEndpoint("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1"); got != "application/json" {
		t.Fatalf("forgejo Accept = %q, want application/json", got)
	}
	if got := AcceptHeaderForEndpoint("https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1"); got != "application/vnd.github+json" {
		t.Fatalf("github Accept = %q, want application/vnd.github+json", got)
	}
	// No endpoint keeps the deployment-wide provider, which is the Forgejo host.
	if got := AcceptHeaderForEndpoint(""); got != "application/json" {
		t.Fatalf("default Accept = %q, want application/json", got)
	}
}

// TestAuthorizationHeaderForEndpoint guards the empty-token path the PR client
// relies on: no credential means no Authorization header at all.
func TestAuthorizationHeaderForEndpoint(t *testing.T) {
	clearTokenEnv(t)
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")

	if got := AuthorizationHeaderForEndpoint("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1", " pat "); got != "token pat" {
		t.Fatalf("forgejo endpoint header = %q, want %q", got, "token pat")
	}
	if got := AuthorizationHeaderForEndpoint("https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1", "pat"); got != "Bearer pat" {
		t.Fatalf("github endpoint header = %q, want %q", got, "Bearer pat")
	}
	if got := AuthorizationHeaderForEndpoint("https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1", ""); got != "" {
		t.Fatalf("empty token must not render a header, got %q", got)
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
