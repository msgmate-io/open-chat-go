package githublinks

import "testing"

func TestForgeFromEnvDefaults(t *testing.T) {
	t.Setenv(EnvForgeProvider, "")
	t.Setenv(EnvForgeBaseURL, "")
	t.Setenv(EnvForgeAPIBase, "")
	t.Setenv(EnvGitHubAPIBase, "")

	got := ForgeFromEnv()
	if got.Provider != ForgeProviderGitHub {
		t.Fatalf("provider = %q, want github", got.Provider)
	}
	if got.WebBase != DefaultGitHubWebBase {
		t.Fatalf("web base = %q, want %q", got.WebBase, DefaultGitHubWebBase)
	}
	if got.APIBase != DefaultGitHubAPIBase {
		t.Fatalf("api base = %q, want %q", got.APIBase, DefaultGitHubAPIBase)
	}
	if got.IsForgejo() {
		t.Fatal("default forge must not be forgejo")
	}
}

func TestForgeFromEnvForgejoFromBaseURL(t *testing.T) {
	t.Setenv(EnvForgeProvider, "")
	t.Setenv(EnvForgeBaseURL, "https://git.msgmate.io/")
	t.Setenv(EnvForgeAPIBase, "")
	t.Setenv(EnvGitHubAPIBase, "")

	got := ForgeFromEnv()
	if got.Provider != ForgeProviderForgejo {
		t.Fatalf("provider = %q, want forgejo (inferred from the web base)", got.Provider)
	}
	if got.WebBase != DefaultForgejoBase {
		t.Fatalf("web base = %q, want %q", got.WebBase, DefaultForgejoBase)
	}
	if want := DefaultForgejoBase + "/api/v1"; got.APIBase != want {
		t.Fatalf("api base = %q, want %q", got.APIBase, want)
	}
}

func TestForgeFromEnvProviderWinsAndExplicitAPIBase(t *testing.T) {
	t.Setenv(EnvForgeProvider, "FORGEJO")
	t.Setenv(EnvForgeBaseURL, "https://git.msgmate.io")
	t.Setenv(EnvForgeAPIBase, "https://git.msgmate.io/api/v1/")
	t.Setenv(EnvGitHubAPIBase, "")

	got := ForgeFromEnv()
	if got.Provider != ForgeProviderForgejo {
		t.Fatalf("provider = %q, want forgejo", got.Provider)
	}
	if got.APIBase != DefaultForgejoBase+"/api/v1" {
		t.Fatalf("api base = %q, want the explicit override without trailing slash", got.APIBase)
	}
}

func TestForgeFromEnvLegacyGitHubOverride(t *testing.T) {
	t.Setenv(EnvForgeProvider, "github")
	t.Setenv(EnvForgeBaseURL, "")
	t.Setenv(EnvForgeAPIBase, "")
	t.Setenv(EnvGitHubAPIBase, "https://github.example.test/api/v3")

	got := ForgeFromEnv()
	if got.APIBase != "https://github.example.test/api/v3" {
		t.Fatalf("api base = %q, want the legacy override", got.APIBase)
	}
}

func TestNormalizeProvider(t *testing.T) {
	cases := map[string]string{
		"":              ForgeProviderGitHub,
		"github":        ForgeProviderGitHub,
		"GITHUB":        ForgeProviderGitHub,
		"forgejo":       ForgeProviderForgejo,
		" gitea ":       ForgeProviderForgejo,
		"Forgejo/Gitea": ForgeProviderForgejo,
		"unknown":       ForgeProviderGitHub,
	}
	for raw, want := range cases {
		if got := NormalizeProvider(raw); got != want {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestAuthorizationHeaderScheme(t *testing.T) {
	github := Forge{Provider: ForgeProviderGitHub}
	if got := github.AuthorizationHeader("secret-token"); got != "Bearer secret-token" {
		t.Fatalf("github header = %q", got)
	}
	forgejo := Forge{Provider: ForgeProviderForgejo}
	if got := forgejo.AuthorizationHeader("secret-token"); got != "token secret-token" {
		t.Fatalf("forgejo header = %q", got)
	}
	if got := forgejo.AuthorizationHeader("   "); got != "" {
		t.Fatalf("empty token header = %q, want empty", got)
	}
}

func TestForgejoEndpoints(t *testing.T) {
	forge := Forge{Provider: ForgeProviderForgejo, WebBase: DefaultForgejoBase, APIBase: DefaultForgejoBase + "/api/v1"}

	if got, want := forge.IssueCommentEndpoint("msgmate-io/open-chat-go-ci", 1207), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("issue comment endpoint = %q, want %q", got, want)
	}
	if got, want := forge.PullReviewEndpoint("msgmate-io/open-chat-go", 42), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42/reviews"; got != want {
		t.Fatalf("pull review endpoint = %q, want %q", got, want)
	}
	if got, want := forge.IssueCommentEndpoint("", 1), ""; got != want {
		t.Fatalf("empty repo must render no endpoint, got %q", got)
	}
	if got, want := forge.PullReviewEndpoint("a/b", 0), ""; got != want {
		t.Fatalf("invalid number must render no endpoint, got %q", got)
	}
}

func TestGitHubEndpoints(t *testing.T) {
	forge := Forge{Provider: ForgeProviderGitHub, WebBase: DefaultGitHubWebBase, APIBase: DefaultGitHubAPIBase}
	if got, want := forge.IssueCommentEndpoint("msgmate-io/open-chat-go-ci", 1207), "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("issue comment endpoint = %q, want %q", got, want)
	}
	if got, want := forge.PullReviewEndpoint("msgmate-io/open-chat-go", 42), "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/42/reviews"; got != want {
		t.Fatalf("pull review endpoint = %q, want %q", got, want)
	}
}

func TestRepoFromURL(t *testing.T) {
	forge := Forge{Provider: ForgeProviderForgejo, WebBase: DefaultForgejoBase, APIBase: DefaultForgejoBase + "/api/v1"}
	github := Forge{Provider: ForgeProviderGitHub, WebBase: DefaultGitHubWebBase, APIBase: DefaultGitHubAPIBase}

	cases := []struct {
		forge Forge
		in    string
		want  string
	}{
		{forge, "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{forge, "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/12", "msgmate-io/open-chat-go-ci"},
		{forge, "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{forge, "https://git.msgmate.io/msgmate-io/open-chat-go.git", "msgmate-io/open-chat-go"},
		{forge, "https://git.msgmate.io/msgmate-io", ""},
		{forge, "", ""},
		{forge, "not a url", ""},
		{github, "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{forge, "https://git.msgmate.io/", ""},
	}
	for _, tc := range cases {
		if got := tc.forge.RepoFromURL(tc.in); got != tc.want {
			t.Errorf("RepoFromURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIssueCommentEndpointFor(t *testing.T) {
	forge := Forge{Provider: ForgeProviderForgejo, WebBase: DefaultForgejoBase, APIBase: DefaultForgejoBase + "/api/v1"}
	github := Forge{Provider: ForgeProviderGitHub, WebBase: DefaultGitHubWebBase, APIBase: DefaultGitHubAPIBase}

	cases := []struct {
		forge Forge
		in    string
		want  string
	}{
		{
			forge,
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
		},
		{
			forge,
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
		},
		{
			github,
			"https://github.com/msgmate-io/open-chat-go-ci/issues/1207",
			"https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
		},
		// A forgejo issue URL must never be answered with a github endpoint.
		{github, "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", ""},
		// A pull request URL has no issue comment endpoint.
		{forge, "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/12", ""},
		{forge, "", ""},
	}
	for _, tc := range cases {
		if got := tc.forge.IssueCommentEndpointFor(tc.in); got != tc.want {
			t.Errorf("IssueCommentEndpointFor(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPullReviewEndpointFor(t *testing.T) {
	forge := Forge{Provider: ForgeProviderForgejo, WebBase: DefaultForgejoBase, APIBase: DefaultForgejoBase + "/api/v1"}
	github := Forge{Provider: ForgeProviderGitHub, WebBase: DefaultGitHubWebBase, APIBase: DefaultGitHubAPIBase}

	cases := []struct {
		forge Forge
		in    string
		want  string
	}{
		{
			forge,
			"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42",
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42/reviews",
		},
		{
			github,
			"https://github.com/msgmate-io/open-chat-go/pull/42",
			"",
		},
		{github, "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/42", "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/42/reviews"},
		{forge, "https://git.msgmate.io/msgmate-io/open-chat-go/issues/42", ""},
	}
	for _, tc := range cases {
		if got := tc.forge.PullReviewEndpointFor(tc.in); got != tc.want {
			t.Errorf("PullReviewEndpointFor(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAPIURLForRejectsForeignForge(t *testing.T) {
	forge := Forge{Provider: ForgeProviderForgejo, WebBase: DefaultForgejoBase, APIBase: DefaultForgejoBase + "/api/v1"}
	if got := forge.APIURLFor("https://github.com/msgmate-io/open-chat-go-ci/issues/1"); got != "" {
		t.Fatalf("APIURLFor(foreign forge) = %q, want empty", got)
	}
	if got := forge.APIURLFor("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1"); got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1" {
		t.Fatalf("APIURLFor web form = %q", got)
	}
	if got := forge.APIURLFor("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1"); got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1" {
		t.Fatalf("APIURLFor api form = %q", got)
	}
}

func TestHostsURL(t *testing.T) {
	forge := Forge{Provider: ForgeProviderForgejo, WebBase: DefaultForgejoBase, APIBase: DefaultForgejoBase + "/api/v1"}
	if !forge.HostsURL("git.msgmate.io") {
		t.Fatal("forge must host its own web host")
	}
	if !forge.HostsURL("GIT.MSGMATE.IO") {
		t.Fatal("host matching must be case-insensitive")
	}
	if forge.HostsURL("github.com") {
		t.Fatal("forge must not claim a foreign host")
	}
	if forge.HostsURL("") {
		t.Fatal("empty host must not match")
	}
}
