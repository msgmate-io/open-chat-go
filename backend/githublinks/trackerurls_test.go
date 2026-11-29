package githublinks

import "testing"

// TestSelfHostedTrackerMapping covers the ci#1207 Forgejo tracker mapping: the
// ci.msgmate.io development loop files its work at
// https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/<n>, so the helpers
// must derive Forgejo REST endpoints from those web URLs (and map API URLs back
// to clickable web URLs) while leaving GitHub untouched.
func TestSelfHostedTrackerMapping(t *testing.T) {
	const issueWeb = "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	const pullWeb = "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1208"
	const issueAPI = "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"

	t.Run("issue api url from web url", func(t *testing.T) {
		if got := IssueAPIURL(issueWeb); got != issueAPI {
			t.Fatalf("IssueAPIURL(%q) = %q, want %q", issueWeb, got, issueAPI)
		}
	})

	t.Run("issue api url is idempotent", func(t *testing.T) {
		if got := IssueAPIURL(issueAPI); got != issueAPI {
			t.Fatalf("IssueAPIURL(%q) = %q, want %q", issueAPI, got, issueAPI)
		}
	})

	t.Run("issue api url trims whitespace and slashes", func(t *testing.T) {
		if got := IssueAPIURL("  " + issueWeb + "/  "); got != issueAPI {
			t.Fatalf("IssueAPIURL with whitespace = %q, want %q", got, issueAPI)
		}
	})

	t.Run("issue comment endpoint", func(t *testing.T) {
		want := issueAPI + "/comments"
		if got := IssueCommentsEndpoint(issueWeb); got != want {
			t.Fatalf("IssueCommentsEndpoint(%q) = %q, want %q", issueWeb, got, want)
		}
	})

	t.Run("pull api url from web pulls url", func(t *testing.T) {
		want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1208"
		if got := PullAPIURL(pullWeb); got != want {
			t.Fatalf("PullAPIURL(%q) = %q, want %q", pullWeb, got, want)
		}
	})

	t.Run("pull api url from single pull segment", func(t *testing.T) {
		in := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pull/1208"
		want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1208"
		if got := PullAPIURL(in); got != want {
			t.Fatalf("PullAPIURL(%q) = %q, want %q", in, got, want)
		}
	})

	t.Run("pull review endpoint", func(t *testing.T) {
		want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1208/reviews"
		if got := PullReviewsEndpoint(pullWeb); got != want {
			t.Fatalf("PullReviewsEndpoint(%q) = %q, want %q", pullWeb, got, want)
		}
	})

	t.Run("tracker api base", func(t *testing.T) {
		cases := []struct{ in, want string }{
			{issueWeb, "https://git.msgmate.io/api/v1"},
			{issueAPI, "https://git.msgmate.io/api/v1"},
			{"https://api.github.com/repos/acme/widgets/issues/7", "https://api.github.com"},
			{"https://github.com/acme/widgets/issues/7", "https://api.github.com"},
			{"https://example.com/not-a-repo", ""},
			{"", ""},
			{"not a url", ""},
		}
		for _, tc := range cases {
			if got := TrackerAPIBase(tc.in); got != tc.want {
				t.Fatalf("TrackerAPIBase(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("github urls keep github derivations", func(t *testing.T) {
		githubIssue := "https://github.com/msgmate-io/open-chat-go/issues/7"
		if got := IssueAPIURL(githubIssue); got != "" {
			t.Fatalf("IssueAPIURL must not rewrite GitHub URLs, got %q", got)
		}
		githubAPI := "https://api.github.com/repos/msgmate-io/open-chat-go/issues/7"
		if got := IssueCommentsEndpoint(githubAPI); got != "" {
			t.Fatalf("IssueCommentsEndpoint must not rewrite GitHub URLs, got %q", got)
		}
		if got := HumanURL(githubAPI); got != "https://github.com/msgmate-io/open-chat-go/issues/7" {
			t.Fatalf("GitHub human url derivation regressed: %q", got)
		}
	})

	t.Run("non tracker urls are ignored", func(t *testing.T) {
		for _, in := range []string{
			"",
			"   ",
			"not a url",
			"https://git.msgmate.io/msgmate-io",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/not-a-number",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/0",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/src/branch/dev",
		} {
			if got := IssueAPIURL(in); got != "" {
				t.Fatalf("IssueAPIURL(%q) = %q, want empty", in, got)
			}
			if got := PullAPIURL(in); got != "" {
				t.Fatalf("PullAPIURL(%q) = %q, want empty", in, got)
			}
			if IsTrackerURL(in) && in == "https://git.msgmate.io/msgmate-io" {
				t.Fatalf("IsTrackerURL(%q) must be false", in)
			}
		}
	})

	t.Run("is tracker url", func(t *testing.T) {
		if !IsTrackerURL(issueWeb) || !IsTrackerURL(issueAPI) {
			t.Fatal("self-hosted tracker URLs must be recognized")
		}
		if !IsTrackerURL("https://api.github.com/repos/acme/widgets/issues/7") {
			t.Fatal("GitHub API URLs must be recognized")
		}
		if IsTrackerURL("https://example.com/health") {
			t.Fatal("a non tracker URL must not be recognized")
		}
	})

	t.Run("human url maps forgejo api urls back", func(t *testing.T) {
		cases := []struct{ in, want string }{
			{issueAPI, issueWeb},
			{"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1208/reviews", pullWeb + "/reviews"},
			{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", issueWeb},
			// Any host that is not github(.com) is treated as a self-hosted
			// tracker, so its /api/v1 URL maps back onto the web path.
			{"https://git.example.com/api/v1/repos/acme/widgets/issues/7", "https://git.example.com/acme/widgets/issues/7"},
			// A plain web URL of an unrelated host is never rewritten.
			{"https://example.com/acme/widgets/issues/7", "https://example.com/acme/widgets/issues/7"},
		}
		for _, tc := range cases {
			if got := HumanURL(tc.in); got != tc.want {
				t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})
}
