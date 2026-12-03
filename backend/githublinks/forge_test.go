package githublinks

import "testing"

func TestNormalizeRepo(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci"},
		{"  msgmate-io/open-chat-go-ci/  ", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci.git", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://api.github.com/repos/msgmate-io/open-chat-go", "msgmate-io/open-chat-go"},
		{"git@git.msgmate.io:msgmate-io/open-chat-go-ci.git", "msgmate-io/open-chat-go-ci"},
	}
	for _, tc := range cases {
		if got := NormalizeRepo(tc.in); got != tc.want {
			t.Fatalf("NormalizeRepo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsForgeRepo(t *testing.T) {
	for _, repo := range []string{
		"msgmate-io/open-chat-go-ci",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci",
		"MSGMATE-IO/Open-Chat-Go-CI",
	} {
		if !IsForgeRepo(repo) {
			t.Fatalf("IsForgeRepo(%q) = false, want true", repo)
		}
	}
	for _, repo := range []string{"", "msgmate-io/open-chat-go", "acme/widgets"} {
		if IsForgeRepo(repo) {
			t.Fatalf("IsForgeRepo(%q) = true, want false", repo)
		}
	}
}

func TestForgeReposEnvOverride(t *testing.T) {
	t.Setenv(ForgeReposEnv, "acme/widgets, msgmate-io/open-chat-go-ci")
	if !IsForgeRepo("acme/widgets") {
		t.Fatal("configured forge repo not honoured")
	}
	if !IsForgeRepo("msgmate-io/open-chat-go-ci") {
		t.Fatal("default forge repo dropped when the env lists another one")
	}
}

func TestForgeAPIBase(t *testing.T) {
	for _, in := range []string{
		"https://git.msgmate.io",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci",
		"git@git.msgmate.io:msgmate-io/open-chat-go-ci.git",
		"https://GIT.MSGMATE.IO/msgmate-io/open-chat-go-ci",
	} {
		if got := ForgeAPIBase(in); got != ForgejoAPIRoot {
			t.Fatalf("ForgeAPIBase(%q) = %q, want %q", in, got, ForgejoAPIRoot)
		}
	}
	for _, in := range []string{"", "https://github.com/msgmate-io/open-chat-go", "https://example.com/x"} {
		if got := ForgeAPIBase(in); got != "" {
			t.Fatalf("ForgeAPIBase(%q) = %q, want empty", in, got)
		}
	}
}

func TestAPIBaseFor(t *testing.T) {
	cases := []struct{ base, repo, want string }{
		{"", "msgmate-io/open-chat-go-ci", ForgejoAPIRoot},
		{"", "msgmate-io/open-chat-go", GitHubAPIBase},
		{"https://example.test/api/", "msgmate-io/open-chat-go-ci", "https://example.test/api"},
	}
	for _, tc := range cases {
		if got := APIBaseFor(tc.base, tc.repo); got != tc.want {
			t.Fatalf("APIBaseFor(%q, %q) = %q, want %q", tc.base, tc.repo, got, tc.want)
		}
	}
}

func TestAuthorizationHeader(t *testing.T) {
	if got := AuthorizationHeader("secret", ForgejoAPIRoot+"/repos/msgmate-io/open-chat-go-ci"); got != "token secret" {
		t.Fatalf("forge header = %q", got)
	}
	if got := AuthorizationHeader("secret", GitHubAPIBase+"/repos/acme/widgets"); got != "Bearer secret" {
		t.Fatalf("github header = %q", got)
	}
}

func TestTokenForEndpoint(t *testing.T) {
	t.Setenv(ForgeTokenEnv, "forge-token")
	t.Setenv(githubTokenEnv, "github-token")
	if got := TokenForEndpoint(githubTokenEnv, "msgmate-io/open-chat-go-ci"); got != "forge-token" {
		t.Fatalf("forge target used %q", got)
	}
	if got := TokenForEndpoint(githubTokenEnv, "acme/widgets"); got != "github-token" {
		t.Fatalf("github target used %q", got)
	}
	t.Setenv(ForgeTokenEnv, "")
	if got := TokenForEndpoint(githubTokenEnv, "msgmate-io/open-chat-go-ci"); got != "github-token" {
		t.Fatalf("forge target without forge token should fall back, got %q", got)
	}
}

func TestHumanURLForgejo(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://git.msgmate.io/api/v1/repos/",
			"https://git.msgmate.io/api/v1/repos/",
		},
	}
	for _, tc := range cases {
		if got := HumanURL(tc.in); got != tc.want {
			t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
