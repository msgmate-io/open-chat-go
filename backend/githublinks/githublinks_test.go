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
			// ci#1207: the automatic development loop drives the self-hosted
			// Forgejo instance, whose REST paths carry an /api/v1 prefix.
			name: "forgejo issue api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo pull api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42",
		},
		{
			name: "forgejo api url keeps its query",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207?state=open",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207?state=open",
		},
		{
			name: "forgejo web url is left untouched",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			// A plain-http self-hosted instance must not be upgraded to https,
			// otherwise the relayed link points at a port that is not served.
			name: "forgejo api url keeps a plain http scheme",
			in:   "http://forgejo.internal:3000/api/v1/repos/acme/widgets/issues/7",
			want: "http://forgejo.internal:3000/acme/widgets/issues/7",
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

func TestAPIBaseAndWebBase(t *testing.T) {
	t.Run("github defaults", func(t *testing.T) {
		t.Setenv(EnvAPIBase, "")
		t.Setenv(EnvWebBase, "")
		if got := APIBase(); got != DefaultAPIBase {
			t.Fatalf("APIBase() = %q, want %q", got, DefaultAPIBase)
		}
		if got := WebBase(); got != DefaultWebBase {
			t.Fatalf("WebBase() = %q, want %q", got, DefaultWebBase)
		}
	})

	t.Run("forgejo api base derives the web base", func(t *testing.T) {
		t.Setenv(EnvAPIBase, "https://git.msgmate.io/api/v1/")
		t.Setenv(EnvWebBase, "")
		if got, want := APIBase(), "https://git.msgmate.io/api/v1"; got != want {
			t.Fatalf("APIBase() = %q, want %q", got, want)
		}
		if got, want := WebBase(), "https://git.msgmate.io"; got != want {
			t.Fatalf("WebBase() = %q, want %q", got, want)
		}
	})

	t.Run("explicit web base wins", func(t *testing.T) {
		t.Setenv(EnvAPIBase, "https://api.github.com")
		t.Setenv(EnvWebBase, "https://git.msgmate.io/")
		if got, want := WebBase(), "https://git.msgmate.io"; got != want {
			t.Fatalf("WebBase() = %q, want %q", got, want)
		}
	})
}
