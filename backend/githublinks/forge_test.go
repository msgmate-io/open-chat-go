package githublinks

import "testing"

// TestHumanURLResolvesSelfHostedForge pins ci#1207: the development tracker
// lives on the self-hosted Forgejo (git.msgmate.io), so a REST URL of that forge
// must be relayed to the coding agent as a clickable browser URL, exactly like a
// GitHub API URL is.
func TestHumanURLResolvesSelfHostedForge(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "forge issue api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forge pull api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go/pulls/42/",
			want: "https://git.msgmate.io/open-chat/open-chat-go/pulls/42",
		},
		{
			name: "forge web url is left untouched",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forge host without repo path is left untouched",
			in:   "https://git.msgmate.io/api/v1/user",
			want: "https://git.msgmate.io/api/v1/user",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HumanURL(tc.in); got != tc.want {
				t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if rewritten := tc.in != tc.want; rewritten != IsForgeAPIURL(tc.in) {
				t.Fatalf("IsForgeAPIURL(%q) = %v, want %v", tc.in, IsForgeAPIURL(tc.in), rewritten)
			}
		})
	}
}

// TestForgeBaseURL pins the REST/web base resolution of both forges, so tracker
// calls can be built for whichever forge a repository lives on.
func TestForgeBaseURL(t *testing.T) {
	bases := []struct {
		web string
		api string
	}{
		{web: "https://github.com", api: "https://api.github.com"},
		{web: "https://git.msgmate.io", api: "https://git.msgmate.io/api/v1"},
	}

	for _, tc := range bases {
		if got := APIBaseURL(tc.web); got != tc.api {
			t.Fatalf("APIBaseURL(%q) = %q, want %q", tc.web, got, tc.api)
		}
		if got := WebBaseURL(tc.api); got != tc.web {
			t.Fatalf("WebBaseURL(%q) = %q, want %q", tc.api, got, tc.web)
		}
	}

	// A bare host (as configuration values are written) resolves like its URL.
	if got, want := APIBaseURL("git.msgmate.io"), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("APIBaseURL(bare host) = %q, want %q", got, want)
	}
	if got, want := APIBaseURL("  "), ""; got != want {
		t.Fatalf("APIBaseURL(empty) = %q, want %q", got, want)
	}
	if got, want := WebBaseURL(""), ""; got != want {
		t.Fatalf("WebBaseURL(empty) = %q, want %q", got, want)
	}
}
