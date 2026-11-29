package trackerhost

import (
	"net/http"
	"testing"
)

// TestAPIBaseEnvPrecedence pins that the ci#1207 tracker env wins and the
// pre-existing GitHub-only override keeps working, so an existing deployment is
// not affected by the new variable.
func TestAPIBaseEnvPrecedence(t *testing.T) {
	t.Setenv(EnvAPIBase, "")
	t.Setenv(EnvLegacyAPIBase, "")
	if got := APIBase(); got != "https://api.github.com" {
		t.Fatalf("default APIBase() = %q, want the GitHub API host", got)
	}

	t.Setenv(EnvLegacyAPIBase, "https://legacy.example/api/v1")
	if got := APIBase(); got != "https://legacy.example/api/v1" {
		t.Fatalf("legacy override ignored: %q", got)
	}

	t.Setenv(EnvAPIBase, "https://git.msgmate.io/api/v1")
	if got := APIBase(); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("tracker override should win: %q", got)
	}
}

// TestIssueCommentsEndpointFromURL covers both forge URL shapes the loop sees:
// API form and the human web form a ticket URL copy-pasted from the browser has.
func TestIssueCommentsEndpointFromURL(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		base   string
		expect string
	}{
		{
			name:   "github api url",
			raw:    "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207",
			expect: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207/comments",
		},
		{
			name:   "github web url",
			raw:    "https://github.com/msgmate-io/open-chat-go/issues/1207",
			expect: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207/comments",
		},
		{
			name:   "forgejo web url",
			raw:    "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			base:   "https://git.msgmate.io",
			expect: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
		},
		{
			name:   "forgejo api url",
			raw:    "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			base:   "https://git.msgmate.io/api/v1",
			expect: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
		},
		{
			name: "unparseable url",
			raw:  "https://git.msgmate.io/msgmate-io/open-chat-go-ci",
			base: "https://git.msgmate.io",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IssueCommentsEndpointFromURL(tc.raw, tc.base); got != tc.expect {
				t.Fatalf("IssueCommentsEndpointFromURL(%q) = %q, want %q", tc.raw, got, tc.expect)
			}
		})
	}
}

// TestPullReviewsEndpointFromURL mirrors the issue case for pull requests.
func TestPullReviewsEndpointFromURL(t *testing.T) {
	if got, want := PullReviewsEndpointFromURL("https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42", "https://git.msgmate.io"),
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42/reviews"; got != want {
		t.Fatalf("reviews endpoint = %q, want %q", got, want)
	}
	if got, want := PullReviewsEndpointFromURL("https://github.com/msgmate-io/open-chat-go/pull/42", ""),
		"https://api.github.com/repos/msgmate-io/open-chat-go/pulls/42/reviews"; got != want {
		t.Fatalf("reviews endpoint = %q, want %q", got, want)
	}
}

// TestNormalizeAPIBase keeps the web base usable by appending the REST prefix
// only for Forgejo, and leaves the GitHub base untouched.
func TestNormalizeAPIBase(t *testing.T) {
	t.Setenv(EnvAPIBase, "")
	t.Setenv(EnvLegacyAPIBase, "")
	if got := NormalizeAPIBase("https://git.msgmate.io"); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("forgejo web base = %q", got)
	}
	if got := NormalizeAPIBase("https://git.msgmate.io/api/v1"); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("forgejo api base = %q", got)
	}
	if got := NormalizeAPIBase("https://api.github.com"); got != "https://api.github.com" {
		t.Fatalf("github base = %q", got)
	}
	if got := NormalizeAPIBase(""); got != "https://api.github.com" {
		t.Fatalf("empty base should fall back to the default: %q", got)
	}
}

// TestSetAuthScheme makes sure the Forgejo token header differs from GitHub's, so
// the write-back is authenticated against git.msgmate.io too.
func TestSetAuthScheme(t *testing.T) {
	forgejo := &http.Request{Header: http.Header{}}
	SetAuth(forgejo, "token-value")
	if got := forgejo.Header.Get("Authorization"); got == "" {
		t.Fatal("forgejo request without Authorization header")
	}
	if AuthScheme("https://git.msgmate.io/api/v1") == "Bearer" {
		t.Fatal("forgejo must not use the GitHub Bearer scheme")
	}
}
