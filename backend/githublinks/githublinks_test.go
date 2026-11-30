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
		// ci#1207: the automatic development loop drives the self-hosted
		// Forgejo tracker at git.msgmate.io/open-chat/open-chat-go-ci, so its
		// REST URLs must resolve to clickable human URLs as well.
		{
			name: "forgejo issue api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/open-chat/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo pull api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go/pulls/359",
			want: "https://git.msgmate.io/open-chat/open-chat-go/pulls/359",
		},
		{
			name: "forgejo comment api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go-ci/issues/comments/4812",
			want: "https://git.msgmate.io/open-chat/open-chat-go-ci/issues/comments/4812",
		},
		{
			name: "forgejo host with port keeps the port",
			in:   "https://forgejo.internal:3000/api/v1/repos/acme/widgets/issues/7",
			want: "https://forgejo.internal:3000/acme/widgets/issues/7",
		},
		{
			name: "forgejo human url is left untouched",
			in:   "https://git.msgmate.io/open-chat/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/open-chat/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo api url without repository is left untouched",
			in:   "https://git.msgmate.io/api/v1/repos/",
			want: "https://git.msgmate.io/api/v1/repos/",
		},
		{
			name: "forgejo non-repos api path is left untouched",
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

// TestAPIURL covers the inverse direction used by the post-interaction
// executor: the loop receives human-readable tracker links and must address the
// REST API of the same forge (ci#1207).
func TestAPIURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "github issue web url becomes api url",
			in:   "https://github.com/msgmate-io/open-chat-go/issues/1207",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207",
		},
		{
			name: "github pull web url becomes api url",
			in:   "https://github.com/msgmate-io/open-chat-go/pull/1027",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1027",
		},
		{
			name: "github api url is left untouched",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207",
		},
		{
			name: "forgejo issue web url becomes api url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo pull web url becomes api url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/359",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/359",
		},
		{
			name: "forgejo api url is left untouched",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo host with port keeps the port",
			in:   "https://forgejo.internal:3000/acme/widgets/issues/7",
			want: "https://forgejo.internal:3000/api/v1/repos/acme/widgets/issues/7",
		},
		{
			name: "non issue url is left untouched",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go",
		},
		{
			name: "empty stays empty",
			in:   "   ",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := APIURL(tc.in); got != tc.want {
				t.Fatalf("APIURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestIsAPIURL(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"https://api.github.com/repos/acme/widgets/issues/7", true},
		{"https://git.msgmate.io/api/v1/repos/acme/widgets/issues/7", true},
		{"https://github.com/acme/widgets/issues/7", false},
		{"https://git.msgmate.io/acme/widgets/issues/7", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsAPIURL(tc.in); got != tc.want {
			t.Fatalf("IsAPIURL(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
