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
			name: "forgejo api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo web url is left untouched",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo api url without scheme keeps working",
			in:   "//git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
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

func TestAPIBase(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "github web url",
			in:   "https://github.com/msgmate-io/open-chat-go/pull/1027",
			want: "https://api.github.com",
		},
		{
			name: "github api url",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/issues/833",
			want: "https://api.github.com",
		},
		{
			name: "forgejo web url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1",
		},
		{
			name: "forgejo api url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1",
		},
		{
			name: "empty stays empty",
			in:   "",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := APIBase(tc.in); got != tc.want {
				t.Fatalf("APIBase(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRepoSlug(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://github.com/msgmate-io/open-chat-go/issues/1", "msgmate-io/open-chat-go"},
		{"https://api.github.com/repos/msgmate-io/open-chat-go/issues/1", "msgmate-io/open-chat-go"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := RepoSlug(tc.in); got != tc.want {
			t.Fatalf("RepoSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIssueCommentsEndpoint(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{
			name: "github web issue",
			in:   "https://github.com/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:   true,
		},
		{
			name: "github web pull maps onto the issues collection",
			in:   "https://github.com/msgmate-io/open-chat-go/pull/1027",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1027/comments",
			ok:   true,
		},
		{
			name: "github api issue",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:   true,
		},
		{
			name: "forgejo web issue",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:   true,
		},
		{
			name: "forgejo web pull",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1211",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1211/comments",
			ok:   true,
		},
		{
			name: "forgejo api issue",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			ok:   true,
		},
		{
			name: "non issue url is rejected",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/src/branch/dev",
			want: "",
			ok:   false,
		},
		{
			name: "empty is rejected",
			in:   "",
			want: "",
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := IssueCommentsEndpoint(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("IssueCommentsEndpoint(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestPullReviewsEndpoint(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{
			name: "github web pull",
			in:   "https://github.com/msgmate-io/open-chat-go/pull/1027",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1027/reviews",
			ok:   true,
		},
		{
			name: "github api pull",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1027",
			want: "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/1027/reviews",
			ok:   true,
		},
		{
			name: "forgejo web pull",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1211",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1211/reviews",
			ok:   true,
		},
		{
			name: "forgejo api pull",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1211",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1211/reviews",
			ok:   true,
		},
		{
			name: "empty is rejected",
			in:   "",
			want: "",
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := PullReviewsEndpoint(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("PullReviewsEndpoint(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}
