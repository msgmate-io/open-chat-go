package githublinks

import "testing"

// ci#1207: the development loop of ci.msgmate.io runs on the Forgejo instance
// git.msgmate.io, so the URL helpers must handle Forgejo API/web URLs next to
// the GitHub ones and keep every relayed link on the tracker it came from.

func TestHumanURLForgejo(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42",
		},
		{
			in:   "  https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/ ",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			// A Forgejo web URL is already human-browsable.
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			// The API root without a repository is left alone.
			in:   "https://git.msgmate.io/api/v1/version",
			want: "https://git.msgmate.io/api/v1/version",
		},
	}
	for _, tc := range cases {
		if got := HumanURL(tc.in); got != tc.want {
			t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAPIURLForgejo(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			// The web pull segment is spelled `pulls` in the REST API.
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go/pull/42",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42",
		},
		{
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			in:   "https://github.com/msgmate-io/open-chat-go/issues/7?x=1",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/7?x=1",
		},
		{
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/issues/7",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/7",
		},
		{
			in:   "",
			want: "",
		},
		{
			in:   "https://example.invalid/msgmate-io/open-chat-go/issues/7",
			want: "https://example.invalid/msgmate-io/open-chat-go/issues/7",
		},
	}
	for _, tc := range cases {
		if got := APIURL(tc.in); got != tc.want {
			t.Fatalf("APIURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAPIBaseForURLAndRepo(t *testing.T) {
	cases := []struct {
		in      string
		base    string
		ok      bool
		repo    string
		forgejo bool
	}{
		{
			in:      "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			base:    "https://git.msgmate.io/api/v1",
			ok:      true,
			repo:    "msgmate-io/open-chat-go-ci",
			forgejo: true,
		},
		{
			in:   "https://github.com/msgmate-io/open-chat-go/pull/7",
			base: "https://api.github.com",
			ok:   true,
			repo: "msgmate-io/open-chat-go",
		},
		{
			in: "https://example.invalid/msgmate-io/open-chat-go",
		},
		{
			in:   "msgmate-io/open-chat-go-ci",
			repo: "msgmate-io/open-chat-go-ci",
		},
	}
	for _, tc := range cases {
		base, ok := APIBaseForURL(tc.in)
		if base != tc.base || ok != tc.ok {
			t.Fatalf("APIBaseForURL(%q) = (%q,%v), want (%q,%v)", tc.in, base, ok, tc.base, tc.ok)
		}
		if got := RepoFromURL(tc.in); got != tc.repo {
			t.Fatalf("RepoFromURL(%q) = %q, want %q", tc.in, got, tc.repo)
		}
		if got := IsForgejoURL(tc.in); got != tc.forgejo {
			t.Fatalf("IsForgejoURL(%q) = %v, want %v", tc.in, got, tc.forgejo)
		}
	}
}
