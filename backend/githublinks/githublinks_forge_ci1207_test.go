package githublinks

import "testing"

// ci#1207: the repository and the tracker live on the project forge
// (git.msgmate.io/msgmate-io/open-chat-go-ci); links and endpoints derived from
// forge URLs must stay on that host instead of falling back to GitHub.
func TestHumanURLUnwrapsBothForges(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"  https://api.github.com/repos/o/r/issues/7  ", "https://github.com/o/r/issues/7"},
		{"https://github.com/o/r/issues/7", "https://github.com/o/r/issues/7"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"},
		{
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/77",
			"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/77",
		},
		{"https://git.msgmate.io/api/v1/repos/", "https://git.msgmate.io/api/v1/repos/"},
		{"https://example.com/repos/o/r/issues/1", "https://example.com/repos/o/r/issues/1"},
	}
	for _, tc := range cases {
		if got := HumanURL(tc.in); got != tc.want {
			t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAPIBaseForHost(t *testing.T) {
	cases := []struct{ host, want string }{
		{"github.com", "https://api.github.com"},
		{"API.GitHub.com", "https://api.github.com"},
		{"git.msgmate.io", "https://git.msgmate.io/api/v1"},
		{"  GIT.MSGmate.io ", "https://git.msgmate.io/api/v1"},
		{"example.com", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := APIBaseForHost(tc.host); got != tc.want {
			t.Fatalf("APIBaseForHost(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestAPIURLDerivesEndpointOnTheOwningForge(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"not a url", ""},
		{"https://github.com/o/r/issues/7", "https://api.github.com/repos/o/r/issues/7"},
		{"https://api.github.com/repos/o/r/pulls/7", "https://api.github.com/repos/o/r/pulls/7"},
		{
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/77/",
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/77",
		},
		{"https://git.msgmate.io/msgmate-io/open-chat-go", ""},
		{"https://example.com/o/r/issues/7", ""},
	}
	for _, tc := range cases {
		if got := APIURL(tc.in); got != tc.want {
			t.Fatalf("APIURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCommentEndpoint(t *testing.T) {
	if got, want := CommentEndpoint("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"),
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("CommentEndpoint = %q, want %q", got, want)
	}
	if got := CommentEndpoint("https://example.com/o/r/issues/7"); got != "" {
		t.Fatalf("CommentEndpoint on an unknown host = %q, want empty", got)
	}
}

func TestAPIBaseFromReference(t *testing.T) {
	if got := APIBase("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("APIBase forge = %q", got)
	}
	if got := APIBase("https://api.github.com/repos/o/r/issues/7"); got != "https://api.github.com" {
		t.Fatalf("APIBase github = %q", got)
	}
	if got := APIBase("git@github.com:o/r.git"); got != "" {
		t.Fatalf("APIBase ssh remote = %q, want empty", got)
	}
}
