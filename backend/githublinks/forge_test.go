package githublinks

import "testing"

// TestForgeHumanURL covers the API-URL -> web-URL conversion used when a ticket
// link is relayed back to a developer or posted into a chat.
func TestForgeHumanURL(t *testing.T) {
	cases := map[string]string{
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207": "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207":              "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://github.com/msgmate-io/open-chat-go/issues/12":                       "https://github.com/msgmate-io/open-chat-go/issues/12",
		"": "",
	}
	for in, want := range cases {
		if got := ForgeHumanURL(in); got != want {
			t.Fatalf("ForgeHumanURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestForgeIssueEndpoint covers both accepted input shapes and the rejections:
// a github.com URL must never be rewritten into the Gitea API shape, and neither
// a host root nor a non-issue path may produce an endpoint.
func TestForgeIssueEndpoint(t *testing.T) {
	const want = "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"
	for _, in := range []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207/",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
	} {
		got, ok := ForgeIssueEndpoint(in)
		if !ok || got != want {
			t.Fatalf("ForgeIssueEndpoint(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}

	for _, in := range []string{
		"",
		"https://github.com/msgmate-io/open-chat-go/issues/12",
		"https://api.github.com/repos/msgmate-io/open-chat-go/issues/12",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/not-a-number",
		"not a url",
	} {
		if got, ok := ForgeIssueEndpoint(in); ok {
			t.Fatalf("ForgeIssueEndpoint(%q) = %q, true; want false", in, got)
		}
	}
}

// TestForgeIssueCommentEndpoint pins the endpoint the development loop posts its
// status comment to, for web and API input alike (ci#1207).
func TestForgeIssueCommentEndpoint(t *testing.T) {
	const want = "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"
	for _, in := range []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1207",
	} {
		got, ok := ForgeIssueCommentEndpoint(in)
		if !ok || got != want {
			t.Fatalf("ForgeIssueCommentEndpoint(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}

	if _, ok := ForgeIssueCommentEndpoint("https://github.com/msgmate-io/open-chat-go/issues/12"); ok {
		t.Fatal("a github.com issue URL must not be rewritten into a forge comment endpoint")
	}
}

// TestForgeRepoAndNumber covers the slug/number split used for logging and for
// building API paths from an owner/repo plus a number.
func TestForgeRepoAndNumber(t *testing.T) {
	for _, in := range []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
	} {
		slug, number, ok := ForgeRepoAndNumber(in)
		if !ok || slug != "msgmate-io/open-chat-go-ci" || number != "1207" {
			t.Fatalf("ForgeRepoAndNumber(%q) = %q, %q, %v", in, slug, number, ok)
		}
	}
	if _, _, ok := ForgeRepoAndNumber("https://github.com/msgmate-io/open-chat-go/issues/12"); ok {
		t.Fatal("github.com must not be treated as a self-hosted forge")
	}
}

// TestIsForgeAPIURL keeps the two input shapes distinguishable.
func TestIsForgeAPIURL(t *testing.T) {
	if !IsForgeAPIURL("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1") {
		t.Fatal("expected the Gitea API path to be detected")
	}
	for _, in := range []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1",
		"https://api.github.com/repos/msgmate-io/open-chat-go/issues/1",
		"",
	} {
		if IsForgeAPIURL(in) {
			t.Fatalf("IsForgeAPIURL(%q) = true; want false", in)
		}
	}
}

// TestIsGitHubHost pins that public GitHub is never mistaken for a self-hosted
// forge, including with an explicit port.
func TestIsGitHubHost(t *testing.T) {
	for _, host := range []string{"github.com", "GitHub.com", "api.github.com", "github.com:443"} {
		if !IsGitHubHost(host) {
			t.Fatalf("IsGitHubHost(%q) = false; want true", host)
		}
	}
	for _, host := range []string{"git.msgmate.io", "gitlab.com", ""} {
		if IsGitHubHost(host) {
			t.Fatalf("IsGitHubHost(%q) = true; want false", host)
		}
	}
}

// TestForgePullReviewEndpoint covers the review-role delivery path (ci#1207):
// a pull request on the self-hosted forge must resolve to its own
// `/api/v1/repos/.../pulls/{n}/reviews` endpoint, from both the web and the API
// URL shape, and public GitHub must never be treated as a forge.
func TestForgePullReviewEndpoint(t *testing.T) {
	cases := map[string]string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1207":           "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1207/reviews",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1207/files":     "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1207/reviews",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/7": "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/7/reviews",
	}
	for in, want := range cases {
		got, ok := ForgePullReviewEndpoint(in)
		if !ok {
			t.Fatalf("ForgePullReviewEndpoint(%q) not ok", in)
		}
		if got != want {
			t.Fatalf("ForgePullReviewEndpoint(%q) = %q; want %q", in, got, want)
		}
	}
	for _, in := range []string{
		"https://github.com/msgmate-io/open-chat-go/pull/1207",
		"https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1207",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"",
	} {
		if got, ok := ForgePullReviewEndpoint(in); ok {
			t.Fatalf("ForgePullReviewEndpoint(%q) = %q, true; want false", in, got)
		}
	}
}
