package gitforge

import (
	"strings"
	"testing"
)

func clearForgeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		EnvForgejoBaseURL,
		EnvForgejoAPIBase,
		EnvGitHubAPIBase,
		EnvForgejoOwners,
	} {
		t.Setenv(key, "")
	}
}

// TestResolveRoutesTheForgejoTrackerByURL is the ci#1207 regression: the ticket
// of the loop lives on git.msgmate.io and must resolve to Forgejo no matter what
// the owner defaults say.
func TestResolveRoutesTheForgejoTrackerByURL(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(EnvForgejoOwners, "open-chat,msgmate-io")
	cases := []struct {
		name string
		repo string
		want string
	}{
		{"bare slug by configured owner", "msgmate-io/open-chat-go-ci", ProviderForgejo},
		{"web url", "https://git.msgmate.io/msgmate-io/open-chat-go-ci", ProviderForgejo},
		{"web issue url", "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", ProviderForgejo},
		{"rest issue url", "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", ProviderForgejo},
		{"github slug", "urfave/cli", ProviderGitHub},
		{"github url", "https://github.com/msgmate-io/open-chat-go", ProviderGitHub},
		{"github rest url", "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1", ProviderGitHub},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(tc.repo, 1207, "")
			if got.Provider != tc.want {
				t.Fatalf("Resolve(%q).Provider = %q, want %q", tc.repo, got.Provider, tc.want)
			}
		})
	}
}

func TestResolveExtractsSlugAndNumberTargets(t *testing.T) {
	clearForgeEnv(t)
	ref := Resolve("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", 1207, "")
	if ref.Slug() != "msgmate-io/open-chat-go-ci" {
		t.Fatalf("Slug = %q", ref.Slug())
	}
	if got, want := ref.IssueURL(), "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("IssueURL = %q, want %q", got, want)
	}
	if got, want := ref.IssueAPIEndpoint(), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("IssueAPIEndpoint = %q, want %q", got, want)
	}
	if got, want := ref.IssueCommentEndpoint(), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("IssueCommentEndpoint = %q, want %q", got, want)
	}
}

func TestResolveHonoursHostHint(t *testing.T) {
	clearForgeEnv(t)
	ref := Resolve("someone/unlisted", 12, "git.msgmate.io")
	if ref.Provider != ProviderForgejo {
		t.Fatalf("host hint did not route to forgejo: %q", ref.Provider)
	}
	if got, want := ref.IssueURL(), "https://git.msgmate.io/someone/unlisted/issues/12"; got != want {
		t.Fatalf("IssueURL = %q, want %q", got, want)
	}
}

func TestForgejoOwnersIsConfigurable(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(EnvForgejoOwners, "acme, example")
	if got := Resolve("acme/widget", 1, "").Provider; got != ProviderForgejo {
		t.Fatalf("configured owner resolved to %q", got)
	}
	if got := Resolve("msgmate-io/open-chat-go-ci", 1, "").Provider; got != ProviderGitHub {
		t.Fatalf("owner outside the configured list resolved to %q", got)
	}
}

func TestBaseOverridesAreHonoured(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(EnvForgejoAPIBase, "http://127.0.0.1:3001/api/v1/")
	t.Setenv(EnvForgejoBaseURL, "http://127.0.0.1:3001/")
	t.Setenv(EnvGitHubAPIBase, "http://127.0.0.1:3002/")
	t.Setenv(EnvForgejoOwners, "open-chat")

	forgejo := Resolve("open-chat/open-chat-go-ci", 1207, "")
	if got, want := forgejo.IssueCommentEndpoint(), "http://127.0.0.1:3001/api/v1/repos/open-chat/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("forgejo comment endpoint = %q, want %q", got, want)
	}
	if got, want := forgejo.IssueURL(), "http://127.0.0.1:3001/open-chat/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("forgejo issue url = %q, want %q", got, want)
	}
	// The GitHub base override must not leak into the Forgejo routing decision
	// nor into the Forgejo endpoints.
	githubRef := Resolve("msgmate-io/open-chat-go", 5, "")
	if githubRef.Provider != ProviderGitHub {
		t.Fatalf("github ref resolved to %q", githubRef.Provider)
	}
	if got, want := githubRef.IssueAPIEndpoint(), "http://127.0.0.1:3002/repos/msgmate-io/open-chat-go/issues/5"; got != want {
		t.Fatalf("github issue endpoint = %q, want %q", got, want)
	}
}

func TestAuthorisationHeadersDifferPerForge(t *testing.T) {
	clearForgeEnv(t)
	if got := Forgejo().AuthScheme; got != "token" {
		t.Fatalf("forgejo auth scheme = %q, want token", got)
	}
	if got := Forgejo().Accept; got != "application/json" {
		t.Fatalf("forgejo accept = %q", got)
	}
	if got := GitHub().AuthScheme; got != "Bearer" {
		t.Fatalf("github auth scheme = %q, want Bearer", got)
	}
	if got := GitHub().Accept; got != "application/vnd.github+json" {
		t.Fatalf("github accept = %q", got)
	}
}

// TestTokenEnvVarsNeverCrossForge pins that a Forgejo reference is never handed
// a github.com credential: the split-forge deployment would otherwise send the
// GitHub PAT to git.msgmate.io.
func TestTokenEnvVarsNeverCrossForge(t *testing.T) {
	clearForgeEnv(t)
	forgejo := TokenEnvVars(ProviderForgejo)
	if len(forgejo) != 1 || forgejo[0] != EnvForgejoToken {
		t.Fatalf("forgejo token vars = %v", forgejo)
	}
	github := TokenEnvVars(ProviderGitHub)
	if len(github) != 2 || github[0] != EnvGitHubToken || github[1] != EnvGitHubPostToken {
		t.Fatalf("github token vars = %v", github)
	}
	for _, name := range append(append([]string{}, forgejo...), github...) {
		if strings.Contains(strings.ToLower(name), "pat") || strings.Contains(name, "=") {
			t.Fatalf("token variable %q looks like a value, not a name", name)
		}
	}
}

func TestForFallsBackToGitHub(t *testing.T) {
	clearForgeEnv(t)
	if got := For("FORGEJO").Provider; got != ProviderForgejo {
		t.Fatalf("For(FORGEJO) = %q", got)
	}
	if got := For("").Provider; got != ProviderGitHub {
		t.Fatalf("For(\"\") = %q", got)
	}
	if got := For("gitlab").Provider; got != ProviderGitHub {
		t.Fatalf("For(gitlab) = %q", got)
	}
}
