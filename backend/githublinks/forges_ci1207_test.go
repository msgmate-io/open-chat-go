package githublinks

import "testing"

// TestCI1207ForgejoAPIRegistry pins that the self-hosted CI forge is a known
// backend, so the automatic development loop can point its tracker operations at
// git.msgmate.io/api/v1 instead of api.github.com.
func TestCI1207ForgejoAPIRegistry(t *testing.T) {
	forge, ok := ForgeForHost("git.msgmate.io")
	if !ok {
		t.Fatal("git.msgmate.io must resolve to a known forge")
	}
	if forge.Name != "forgejo" {
		t.Fatalf("forge name = %q, want forgejo", forge.Name)
	}
	if got, want := forge.APIBase(), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("APIBase() = %q, want %q", got, want)
	}

	github, ok := ForgeForHost("API.GitHub.com")
	if !ok {
		t.Fatal("api.github.com must resolve to a known forge")
	}
	if got, want := github.APIBase(), "https://api.github.com"; got != want {
		t.Fatalf("github APIBase() = %q, want %q", got, want)
	}

	if _, ok := ForgeForHost("example.com"); ok {
		t.Fatal("an unrelated host must not resolve to a forge")
	}
	if _, ok := ForgeForHost("  "); ok {
		t.Fatal("an empty host must not resolve to a forge")
	}
}

// TestCI1207APIBaseForURL pins the derivation of the REST API base a dispatch
// carries implicitly through its human tracker link.
func TestCI1207APIBaseForURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "forgejo issue web url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1",
		},
		{
			name: "forgejo pull web url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42/",
			want: "https://git.msgmate.io/api/v1",
		},
		{
			name: "forgejo api url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/api/v1",
		},
		{
			name: "github web url keeps the github api base",
			in:   "https://github.com/msgmate-io/open-chat-go/pull/9",
			want: "https://api.github.com",
		},
		{
			name: "github api url",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/9",
			want: "https://api.github.com",
		},
		{
			name: "unrelated host yields nothing",
			in:   "https://example.com/acme/widgets/issues/1",
			want: "",
		},
		{
			name: "empty yields nothing",
			in:   "   ",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := APIBaseForURL(tc.in); got != tc.want {
				t.Fatalf("APIBaseForURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestCI1207IsAPIURL pins the distinction the comment/review paths rely on: an
// API URL gets the sub-resource appended, a web URL gets rebased.
func TestCI1207IsAPIURL(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"https://api.github.com/repos/acme/widgets/issues/7", true},
		{"https://github.com/acme/widgets/issues/7", false},
		{"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", true},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", false},
		{"https://git.msgmate.io/api/v1", false},
		{"https://example.com/api/v1/repos/acme/widgets/issues/7", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsAPIURL(tc.in); got != tc.want {
			t.Fatalf("IsAPIURL(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// TestCI1207RepoFromURL pins the owner/repo extraction of a self-hosted forge
// link; before ci#1207 an unrecognized host produced no repo, so a review could
// not be posted and the review agent could never close its turn.
func TestCI1207RepoFromURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42/files", "msgmate-io/open-chat-go"},
		{"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://github.com/msgmate-io/open-chat-go/pull/9", "msgmate-io/open-chat-go"},
		{"https://api.github.com/repos/msgmate-io/open-chat-go/pulls/9", "msgmate-io/open-chat-go"},
		{"https://git.msgmate.io/msgmate-io", ""},
		{"https://example.com/acme/widgets/issues/1", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := RepoFromURL(tc.in); got != tc.want {
			t.Fatalf("RepoFromURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestCI1207TrailingNumber pins the issue/pull number extraction used when a
// dispatch only carries a human tracker link.
func TestCI1207TrailingNumber(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", 1207},
		{"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42/", 42},
		{"https://github.com/msgmate-io/open-chat-go/pull/9", 9},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/abc", 0},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/0", 0},
		{"", 0},
	}
	for _, tc := range cases {
		if got := TrailingNumber(tc.in); got != tc.want {
			t.Fatalf("TrailingNumber(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// TestCI1207HumanURLForgejo pins that a Forgejo API link relayed into chat is
// rewritten into a clickable web link.
func TestCI1207HumanURLForgejo(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42",
		},
		{
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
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
