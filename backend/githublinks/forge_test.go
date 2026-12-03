package githublinks

import "testing"

// issueCommentEndpointCase is one URL -> REST endpoint expectation.
type issueCommentEndpointCase struct {
	name  string
	input string
	want  string
	ok    bool
}

// TestIssueCommentEndpointForgejo pins the ci#1207 fix: a Forgejo issue URL on
// the private tracker must be rewritten to the forge's issue-comment API instead
// of getting `/comments` appended to a human URL.
func TestIssueCommentEndpointForgejo(t *testing.T) {
	cases := []issueCommentEndpointCase{
		{
			name:  "forgejo issue url",
			input: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want:  "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:    true,
		},
		{
			name:  "forgejo pull url",
			input: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/1234",
			want:  "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/issues/1234/comments",
			ok:    true,
		},
		{
			name:  "forgejo url with trailing slash and .git suffix",
			input: "https://git.msgmate.io/msgmate-io/open-chat-go-ci.git/issues/12/",
			want:  "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/12/comments",
			ok:    true,
		},
		{
			name:  "not an issue url",
			input: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/src/branch/dev/README.md",
			ok:    false,
		},
		{
			name:  "non numeric issue ref",
			input: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/abc",
			ok:    false,
		},
		{name: "empty", input: "   ", ok: false},
		{name: "relative", input: "msgmate-io/open-chat-go-ci#1207", ok: false},
	}
	runIssueCommentEndpointCases(t, cases)
}

// TestIssueCommentEndpointGitHub keeps the pre-existing GitHub behaviour
// unchanged for human and API URLs.
func TestIssueCommentEndpointGitHub(t *testing.T) {
	cases := []issueCommentEndpointCase{
		{
			name:  "github human issue url",
			input: "https://github.com/msgmate-io/open-chat-go/issues/42",
			want:  "https://api.github.com/repos/msgmate-io/open-chat-go/issues/42/comments",
			ok:    true,
		},
		{
			name:  "github human pull url",
			input: "https://github.com/msgmate-io/open-chat-go/pull/42",
			ok:    false,
		},
		{
			name:  "github api issue url",
			input: "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want:  "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:    true,
		},
		{
			name:  "github api issue comments url is already a rest endpoint",
			input: "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			want:  "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:    true,
		},
	}
	runIssueCommentEndpointCases(t, cases)
}

// TestForgejoBaseURLAndDetection pins the forge root and the host detection the
// delivery helpers use to pick a tracker.
func TestForgejoBaseURLAndDetection(t *testing.T) {
	if got, want := ForgejoBaseURL(), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("ForgejoBaseURL() = %q, want %q", got, want)
	}
	if !IsForgejoURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207") {
		t.Fatal("expected a git.msgmate.io issue URL to be detected as forgejo")
	}
	if !IsForgejoURL("msgmate-io/open-chat-go-ci#1207 on git.msgmate.io") {
		t.Fatal("expected a textual git.msgmate.io reference to be detected as forgejo")
	}
	if IsForgejoURL("https://github.com/msgmate-io/open-chat-go/issues/1") {
		t.Fatal("a github.com URL must not be detected as forgejo")
	}
	if IsForgejoURL("  ") {
		t.Fatal("an empty reference must not be detected as forgejo")
	}
}

// runIssueCommentEndpointCases executes the shared table.
func runIssueCommentEndpointCases(t *testing.T, cases []issueCommentEndpointCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := IssueCommentEndpoint(tc.input)
			if ok != tc.ok {
				t.Fatalf("IssueCommentEndpoint(%q) ok = %v, want %v (endpoint %q)", tc.input, ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Fatalf("IssueCommentEndpoint(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if !ok && got != "" {
				t.Fatalf("IssueCommentEndpoint(%q) returned %q with ok=false", tc.input, got)
			}
		})
	}
}
