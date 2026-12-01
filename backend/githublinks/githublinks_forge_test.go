package githublinks

import "testing"

// Guard for open-chat-go-ci#1207: the automatic development loop runs on the
// self-hosted Forgejo tracker, so its REST URLs (not only api.github.com ones)
// must be relayed to humans as clickable web URLs.
func TestHumanURLForgejo(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "issue on the self-hosted tracker",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "pull request on the self-hosted tracker",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/261",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/261",
		},
		{
			name: "issue comments collection links the thread",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "global comment id is not derivable",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/comments/4242",
			want: "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/comments/4242",
		},
		{
			name: "already human forge URL",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "bare repository API URL",
			in:   "https://git.msgmate.io/api/v1/repos/",
			want: "https://git.msgmate.io/api/v1/repos/",
		},
		{
			name: "github issue still rewritten",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207",
			want: "https://github.com/msgmate-io/open-chat-go/issues/1207",
		},
		{
			name: "other gitea host",
			in:   "https://code.example.org/api/v1/repos/acme/widgets/issues/3",
			want: "https://code.example.org/acme/widgets/issues/3",
		},
		{
			name: "non forge URL untouched",
			in:   "https://example.org/whatever",
			want: "https://example.org/whatever",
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

func TestIsSelfHostedForge(t *testing.T) {
	trues := []string{
		SelfHostedForgeAPIBase,
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
	}
	for _, in := range trues {
		if !IsSelfHostedForge(in) {
			t.Fatalf("IsSelfHostedForge(%q) = false, want true", in)
		}
	}
	falses := []string{"", "https://github.com/msgmate-io/open-chat-go", "https://api.github.com/repos/a/b/issues/1"}
	for _, in := range falses {
		if IsSelfHostedForge(in) {
			t.Fatalf("IsSelfHostedForge(%q) = true, want false", in)
		}
	}
	if got := SelfHostedForgeWebURL("https://git.msgmate.io/api/v1/repos/o/n/issues/7"); got != "https://git.msgmate.io/o/n/issues/7" {
		t.Fatalf("SelfHostedForgeWebURL = %q", got)
	}
}
