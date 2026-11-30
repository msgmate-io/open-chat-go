package githublinks

import "testing"

// ci#1207: dispatch tags and role-bot pins name their task repository as a bare
// `owner/name` slug. On the split-forge deployment that slug belongs to the
// self-hosted Forgejo instance, so the workspace of a dispatch has to be cloned
// from git.msgmate.io - cloning it from github.com provisions an empty or wrong
// checkout that the automatic development loop then records as a started run.
func TestCloneBaseForRepoForgejo(t *testing.T) {
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(EnvGitForgejoOwners, "open-chat")

	cases := []struct {
		name string
		repo string
		want string
	}{
		{"bare slug of a forgejo owner", "open-chat/open-chat-go", "https://git.msgmate.io/"},
		{"full forgejo url keeps its host", "https://git.msgmate.io/msgmate-io/open-chat-go", "https://git.msgmate.io/"},
		{"explicit github url stays on github", "https://github.com/msgmate-io/open-chat-go", "https://github.com/"},
		{"github owned slug stays on github", "msgmate-io/open-chat-go-ci", "https://github.com/"},
	}
	for _, tc := range cases {
		if got := CloneBaseForRepo(tc.repo); got != tc.want {
			t.Fatalf("%s: CloneBaseForRepo(%q) = %q, want %q", tc.name, tc.repo, got, tc.want)
		}
	}
}

func TestCloneBaseForRepoGitHubDefault(t *testing.T) {
	t.Setenv(EnvGitProvider, "")
	t.Setenv(EnvGitWebBase, "")
	t.Setenv(EnvGitAPIBase, "")
	t.Setenv(EnvGitHubAPIBase, "")

	if got := CloneBaseForRepo("msgmate-io/open-chat-go"); got != "https://github.com/" {
		t.Fatalf("github default = %q, want https://github.com/", got)
	}
}

// A Forgejo deployment whose web base is unusable (garbage value) must fall back
// to github.com rather than emit a broken clone URL that no git client accepts.
func TestCloneBaseForRepoUnusableWebBase(t *testing.T) {
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "://not-a-url")
	t.Setenv(EnvGitForgejoOwners, "open-chat")

	if got := CloneBaseForRepo("open-chat/open-chat-go"); got != "https://github.com/" {
		t.Fatalf("unusable web base = %q, want https://github.com/", got)
	}
}
