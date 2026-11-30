package githublinks

import "testing"

func TestHumanURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "issue api url becomes web url",
			in:   "https://api.github.com/repos/a-little-world/little-world-backend/issues/920",
			want: "https://github.com/a-little-world/little-world-backend/issues/920",
		},
		{
			name: "pull api url becomes web url",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1027",
			want: "https://github.com/msgmate-io/open-chat-go/pulls/1027",
		},
		{
			name: "comment api url becomes web url",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/issues/comments/123",
			want: "https://github.com/msgmate-io/open-chat-go/issues/comments/123",
		},
		{
			name: "human url is left untouched",
			in:   "https://github.com/a-little-world/little-world-backend/issues/920",
			want: "https://github.com/a-little-world/little-world-backend/issues/920",
		},
		{
			name: "surrounding whitespace is trimmed",
			in:   "  https://api.github.com/repos/acme/widgets/issues/7  ",
			want: "https://github.com/acme/widgets/issues/7",
		},
		{
			name: "trailing slash is dropped",
			in:   "https://api.github.com/repos/acme/widgets/issues/7/",
			want: "https://github.com/acme/widgets/issues/7",
		},
		{
			name: "host match is case insensitive",
			in:   "https://API.GitHub.com/repos/acme/widgets/issues/7",
			want: "https://github.com/acme/widgets/issues/7",
		},
		{
			name: "unrelated host is left untouched",
			in:   "https://example.com/repos/acme/widgets/issues/7",
			want: "https://example.com/repos/acme/widgets/issues/7",
		},
		{
			name: "api host without repos path is left untouched",
			in:   "https://api.github.com/user",
			want: "https://api.github.com/user",
		},
		{
			name: "repos path without repository is left untouched",
			in:   "https://api.github.com/repos/",
			want: "https://api.github.com/repos/",
		},
		{
			name: "empty stays empty",
			in:   "   ",
			want: "",
		},
		{
			name: "self-hosted forge issue api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "self-hosted forge pull api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/234",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/234",
		},
		{
			name: "self-hosted forge comment api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/comments/998877",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/comments/998877",
		},
		{
			name: "self-hosted forge human url is left untouched",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "self-hosted forge api url below a sub path keeps the prefix",
			in:   "https://example.com/git/api/v1/repos/acme/widgets/issues/7",
			want: "https://example.com/git/acme/widgets/issues/7",
		},
		{
			name: "self-hosted forge instance api url without repository is left untouched",
			in:   "https://git.msgmate.io/api/v1/version",
			want: "https://git.msgmate.io/api/v1/version",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HumanURL(tc.in); got != tc.want {
				t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAPIBaseURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "github web host", in: "https://github.com", want: "https://api.github.com"},
		{name: "github repository url", in: "https://github.com/msgmate-io/open-chat-go", want: "https://api.github.com"},
		{name: "github api host stays", in: "https://api.github.com", want: "https://api.github.com"},
		{name: "self-hosted forge host", in: "https://git.msgmate.io", want: "https://git.msgmate.io/api/v1"},
		{name: "self-hosted forge repository url", in: "https://git.msgmate.io/msgmate-io/open-chat-go-ci", want: "https://git.msgmate.io/api/v1"},
		{name: "self-hosted forge api url is idempotent", in: "https://git.msgmate.io/api/v1", want: "https://git.msgmate.io/api/v1"},
		{name: "self-hosted forge below a sub path", in: "https://example.com/git/api/v1/repos/acme/widgets", want: "https://example.com/git/api/v1"},
		{name: "scheme-less host", in: "git.msgmate.io", want: "https://git.msgmate.io/api/v1"},
		{name: "empty", in: "  ", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := APIBaseURL(tc.in); got != tc.want {
				t.Fatalf("APIBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestWebBaseURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "github api host", in: "https://api.github.com", want: "https://github.com"},
		{name: "self-hosted forge api base", in: "https://git.msgmate.io/api/v1", want: "https://git.msgmate.io"},
		{name: "self-hosted forge api base below a sub path", in: "https://example.com/git/api/v1", want: "https://example.com/git"},
		{name: "web base is left alone", in: "https://git.msgmate.io", want: "https://git.msgmate.io"},
		{name: "empty", in: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WebBaseURL(tc.in); got != tc.want {
				t.Fatalf("WebBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestIsForgeAPIURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{name: "self-hosted forge issue api url", in: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", want: true},
		{name: "self-hosted forge version endpoint", in: "https://git.msgmate.io/api/v1/version", want: true},
		{name: "self-hosted forge web url", in: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", want: false},
		{name: "github api url", in: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1", want: false},
		{name: "empty", in: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsForgeAPIURL(tc.in); got != tc.want {
				t.Fatalf("IsForgeAPIURL(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
