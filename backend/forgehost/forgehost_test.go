package forgehost

import (
	"strings"
	"testing"
)

// TestForURLResolvesBothForges pins the provider detection that lets the
// post-interaction actions talk to the CI forge (git.msgmate.io) as well as to
// GitHub (ci#1207).
func TestForURLResolvesBothForges(t *testing.T) {
	gh, ok := ForURL("https://github.com/msgmate-io/open-chat-go/pull/5")
	if !ok {
		t.Fatalf("github pull url should resolve")
	}
	if gh.IsForgejo() {
		t.Fatalf("github url must not resolve to forgejo")
	}
	if got, want := gh.ReviewsURL("msgmate-io/open-chat-go", 5), "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/5/reviews"; got != want {
		t.Fatalf("github reviews url = %q, want %q", got, want)
	}

	fj, ok := ForURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1207")
	if !ok {
		t.Fatalf("forgejo pull url should resolve")
	}
	if !fj.IsForgejo() {
		t.Fatalf("git.msgmate.io url must resolve to forgejo")
	}
	reviews := fj.ReviewsURL("msgmate-io/open-chat-go-ci", 1207)
	if want := "/repos/msgmate-io/open-chat-go-ci/pulls/1207/reviews"; !strings.HasSuffix(reviews, want) {
		t.Fatalf("forgejo reviews url = %q, want suffix %q", reviews, want)
	}
	if !strings.Contains(reviews, "/api/v1/") {
		t.Fatalf("forgejo reviews url = %q, want the /api/v1 prefix", reviews)
	}
}

// TestResolveBaseDefaultsToGitHub keeps every unconfigured deployment on the
// public GitHub API, i.e. the pre-ci#1207 behaviour.
func TestResolveBaseDefaultsToGitHub(t *testing.T) {
	forge := ResolveBase("")
	if forge.IsForgejo() {
		t.Fatalf("empty base must default to github")
	}
	if forge.APIBase != GitHubAPIBase {
		t.Fatalf("empty base = %q, want %q", forge.APIBase, GitHubAPIBase)
	}
	comments := forge.IssueCommentsURL("msgmate-io/open-chat-go-ci", 1207)
	if want := GitHubAPIBase + "/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; comments != want {
		t.Fatalf("issue comments url = %q, want %q", comments, want)
	}
	issue := forge.IssueURL("msgmate-io/open-chat-go-ci", 1207)
	if want := GitHubAPIBase + "/repos/msgmate-io/open-chat-go-ci/issues/1207"; issue != want {
		t.Fatalf("issue url = %q, want %q", issue, want)
	}
}

// TestRepoFromURL covers the web and API URL shapes of both forges, which is what
// the review endpoint derivation relies on.
func TestRepoFromURL(t *testing.T) {
	cases := []string{
		"https://github.com/msgmate-io/open-chat-go/pull/5",
		"https://api.github.com/repos/msgmate-io/open-chat-go/pulls/5",
		"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/5",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/5",
		"https://git.msgmate.io/msgmate-io/open-chat-go.git",
	}
	for _, raw := range cases {
		repo, ok := RepoFromURL(raw)
		if !ok || repo != "msgmate-io/open-chat-go" {
			t.Fatalf("RepoFromURL(%q) = %q, %v; want msgmate-io/open-chat-go", raw, repo, ok)
		}
	}
	for _, raw := range []string{"", "not a url", "https://github.com/onlyowner"} {
		if repo, ok := RepoFromURL(raw); ok {
			t.Fatalf("RepoFromURL(%q) = %q, want no match", raw, repo)
		}
	}
}

// TestResourceURLRewritesToForgeAPI is the property the comment action needs: a
// tracker URL (human or API shape) becomes a usable REST endpoint.
func TestResourceURLRewritesToForgeAPI(t *testing.T) {
	cases := map[string]string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207":              "/repos/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207": "/repos/msgmate-io/open-chat-go-ci/issues/1207",
		"https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207":        "/repos/msgmate-io/open-chat-go-ci/issues/1207",
	}
	for raw, wantSuffix := range cases {
		endpoint, ok := ResourceURL(raw)
		if !ok {
			t.Fatalf("ResourceURL(%q) did not resolve", raw)
		}
		if !strings.HasSuffix(endpoint, wantSuffix) {
			t.Fatalf("ResourceURL(%q) = %q, want suffix %q", raw, endpoint, wantSuffix)
		}
		if !strings.Contains(endpoint, "/repos/") {
			t.Fatalf("ResourceURL(%q) = %q, want a REST repository endpoint", raw, endpoint)
		}
	}
}
