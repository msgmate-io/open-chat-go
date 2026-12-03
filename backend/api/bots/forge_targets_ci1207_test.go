package bots

// ci#1207: the authoritative repositories of the automatic development loop live
// on the Forgejo instance at git.msgmate.io; github.com only carries a mirror.
// These guards pin the endpoint derivation of the post-interaction executor so a
// plan comment or review on git.msgmate.io is addressed to the forge REST API
// (`/api/v1/repos/...`) instead of `api.github.com`. Pure string math, no network.

import "testing"

// clearForgeEnv pins the empty override state so an operator environment
// (OPEN_CHAT_FORGE_API_BASE / OPEN_CHAT_GITHUB_API_BASE) cannot skew the cases.
func clearForgeEnv(t *testing.T) {
	t.Helper()
	t.Setenv(forgeAPIBaseEnv, "")
	t.Setenv(planImplementationGitHubAPIBaseEnv, "")
}

func TestCI1207APIBaseFromURL(t *testing.T) {
	clearForgeEnv(t)
	cases := map[string]string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207": forgeAPIBase(),
		"https://git.msgmate.io/api/v1/repos/o/r/issues/7":              forgeAPIBase(),
		"https://github.com/msgmate-io/open-chat-go-ci/issues/1207":     githubAPIBase,
		"https://api.github.com/repos/o/r/issues/7":                     githubAPIBase,
		"https://example.invalid/o/r/issues/7":                          "",
		"":                                                              "",
	}
	for target, want := range cases {
		if got := apiBaseFromURL(target); got != want {
			t.Fatalf("apiBaseFromURL(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestCI1207IssueCommentsEndpointIsForgeAware(t *testing.T) {
	clearForgeEnv(t)
	cases := []struct {
		issue, base, want string
	}{
		// A browser URL on the forge is rebased onto the forge REST API.
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", forgejoAPIBase,
			forgejoAPIBase + "/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"},
		// An already-collected forge API URL is used as-is.
		{"https://git.msgmate.io/api/v1/repos/o/r/issues/7", forgejoAPIBase,
			"https://git.msgmate.io/api/v1/repos/o/r/issues/7/comments"},
		// A github issue keeps the github API host.
		{"https://github.com/o/r/issues/7", githubAPIBase,
			githubAPIBase + "/repos/o/r/issues/7/comments"},
		// A pinned base (local test server) wins over the host of the URL.
		{"https://git.msgmate.io/o/r/issues/7", "http://127.0.0.1:9999",
			"http://127.0.0.1:9999/repos/o/r/issues/7/comments"},
	}
	for _, tc := range cases {
		if got := issueCommentsEndpoint(tc.issue, tc.base); got != tc.want {
			t.Fatalf("issueCommentsEndpoint(%q, %q) = %q, want %q", tc.issue, tc.base, got, tc.want)
		}
	}
}

func TestCI1207APIBaseForTargetPrecedence(t *testing.T) {
	clearForgeEnv(t)
	forgeIssue := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	if got := apiBaseForTarget("", "", forgeIssue); got != forgejoAPIBase {
		t.Fatalf("forge target base = %q, want %q", got, forgejoAPIBase)
	}
	if got := apiBaseForTarget("http://127.0.0.1:9", "", forgeIssue); got != "http://127.0.0.1:9" {
		t.Fatalf("explicit base must win, got %q", got)
	}
	if got := apiBaseForTarget("", "", "https://example.invalid/o/r/issues/1"); got != githubAPIBase {
		t.Fatalf("unknown host must fall back to github, got %q", got)
	}
}

func TestCI1207APIAcceptHeaderIsHostAware(t *testing.T) {
	clearForgeEnv(t)
	if got := apiAcceptHeader(githubAPIBase + "/repos/o/r/issues/7"); got != "application/vnd.github+json" {
		t.Fatalf("github accept header = %q", got)
	}
	if got := apiAcceptHeader(forgejoAPIBase + "/repos/o/r/issues/7"); got != "application/json" {
		t.Fatalf("forge accept header = %q", got)
	}
}

func TestCI1207IsAPIURL(t *testing.T) {
	clearForgeEnv(t)
	if !isAPIURL(forgejoAPIBase + "/repos/o/r/pulls/12") {
		t.Fatal("forge API pull URL must be recognised as an API URL")
	}
	if isAPIURL("https://git.msgmate.io/o/r/pulls/12") {
		t.Fatal("forge web pull URL is not an API URL")
	}
}
