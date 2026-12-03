package forgehost

import "testing"

func TestDefaultFollowsConfiguration(t *testing.T) {
	cases := []struct{ provider, api, web, wantProvider, wantAPI, wantWeb string }{
		{"", "", "", ProviderGitHub, "https://api.github.com", "https://github.com"},
		{"forgejo", "", "", ProviderForgejo, "https://git.msgmate.io/api/v1", "https://git.msgmate.io"},
		{"forgejo", "https://git.msgmate.io/api/v1", "https://git.msgmate.io", ProviderForgejo, "https://git.msgmate.io/api/v1", "https://git.msgmate.io"},
		{"", "https://git.msgmate.io/api/v1", "", ProviderForgejo, "https://git.msgmate.io/api/v1", "https://git.msgmate.io"},
		{"gitea", "", "https://git.example.test", ProviderGitea, "https://git.example.test/api/v1", "https://git.example.test"},
		{"github", "", "", ProviderGitHub, "https://api.github.com", "https://github.com"},
	}
	for _, c := range cases {
		t.Setenv(EnvProvider, c.provider)
		t.Setenv(EnvAPIBase, c.api)
		t.Setenv(EnvWebBase, c.web)
		forge := Default()
		if forge.Name() != c.wantProvider || forge.APIBase != c.wantAPI || forge.WebBase != c.wantWeb {
			t.Fatalf("Default() with %+v = %+v", c, forge)
		}
	}
}

func TestHeadersDifferPerForge(t *testing.T) {
	gh := Forge{Provider: ProviderGitHub, APIBase: "https://api.github.com", WebBase: "https://github.com"}
	fj := Forge{Provider: ProviderForgejo, APIBase: "https://git.msgmate.io/api/v1", WebBase: "https://git.msgmate.io"}
	if got := gh.AuthHeader("t"); got != "Bearer t" {
		t.Fatalf("github auth = %q", got)
	}
	if got := fj.AuthHeader("t"); got != "token t" {
		t.Fatalf("forgejo auth = %q", got)
	}
	if gh.AuthHeader("") != "" || fj.AcceptHeader() != "application/json" || gh.AcceptHeader() != "application/vnd.github+json" {
		t.Fatal("unexpected header defaults")
	}
}

func TestHumanURL(t *testing.T) {
	cases := map[string]string{
		"https://api.github.com/repos/o/r/issues/7":           "https://github.com/o/r/issues/7",
		"https://git.msgmate.io/api/v1/repos/o/r/issues/1207": "https://git.msgmate.io/o/r/issues/1207",
		"https://git.msgmate.io/api/v1/repos/o/r/pulls/12":    "https://git.msgmate.io/o/r/pulls/12",
		"https://github.com/o/r/issues/7":                     "https://github.com/o/r/issues/7",
		"https://example.test/not-a-forge":                    "https://example.test/not-a-forge",
		"":                                                    "",
	}
	for in, want := range cases {
		if got := HumanURL(in); got != want {
			t.Fatalf("HumanURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIssueAndPullAPIURL(t *testing.T) {
	t.Setenv(EnvProvider, "")
	t.Setenv(EnvAPIBase, "")
	t.Setenv(EnvWebBase, "")
	if got, ok := IssueAPIURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"); !ok || got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207" {
		t.Fatalf("issue = %q %v", got, ok)
	}
	if got, ok := PullAPIURL("https://api.github.com/repos/o/r/pulls/3"); !ok || got != "https://api.github.com/repos/o/r/pulls/3" {
		t.Fatalf("pull = %q %v", got, ok)
	}
	if got, ok := PullAPIURL("https://github.com/o/r/pull/3"); !ok || got != "https://api.github.com/repos/o/r/pulls/3" {
		t.Fatalf("pull web = %q %v", got, ok)
	}
	if _, ok := IssueAPIURL("https://example.test/x"); ok {
		t.Fatal("non-forge URL must not resolve")
	}
}

func TestEndpointsAndRepoFromURL(t *testing.T) {
	fj := Forge{Provider: ProviderForgejo, APIBase: "https://git.msgmate.io/api/v1"}
	if got := fj.IssueCommentsEndpoint("o/r", 1207); got != "https://git.msgmate.io/api/v1/repos/o/r/issues/1207/comments" {
		t.Fatalf("comments = %q", got)
	}
	if got := fj.ReviewsEndpoint("o/r", 5); got != "https://git.msgmate.io/api/v1/repos/o/r/pulls/5/reviews" {
		t.Fatalf("reviews = %q", got)
	}
	if got := RepoFromURL("https://git.msgmate.io/api/v1/repos/o/r/issues/1"); got != "o/r" {
		t.Fatalf("repo = %q", got)
	}
	if got := RepoFromURL("https://github.com/o/r/pull/1"); got != "o/r" {
		t.Fatalf("repo web = %q", got)
	}
}

func TestHostOnlyForSelfHostedForge(t *testing.T) {
	t.Setenv(EnvProvider, ProviderForgejo)
	t.Setenv(EnvAPIBase, "https://git.msgmate.io/api/v1")
	if got := Host(); got != "git.msgmate.io" {
		t.Fatalf("host = %q", got)
	}
	t.Setenv(EnvProvider, "")
	t.Setenv(EnvAPIBase, "")
	t.Setenv(EnvWebBase, "")
	if got := Host(); got != "" {
		t.Fatalf("github host = %q", got)
	}
}
