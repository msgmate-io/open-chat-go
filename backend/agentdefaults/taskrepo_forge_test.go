package agentdefaults

import (
	"testing"

	"backend/githublinks"
)

// ci#1207: role bots and dispatch tags name their task repository as a bare
// `owner/name` slug. RepoPrefix completes such a slug with github.com, which on
// the split-forge deployment provisions the agent workspace from the wrong host
// (the repository is not visible there at all). The completion must follow the
// same per-owner forge routing as the REST client.
func TestTaskRepoClonePrefixRoutesBareSlugToForge(t *testing.T) {
	t.Setenv(githublinks.EnvGitProvider, githublinks.ProviderForgejo)
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitForgejoOwners, "open-chat")

	// A host-less reference of a Forgejo-owned repository is completed with the
	// self-hosted forge.
	if got := taskRepoClonePrefix(RepoPrefix("open-chat/open-chat-go"), "open-chat/open-chat-go"); got != "https://git.msgmate.io/" {
		t.Fatalf("bare forgejo slug completed with %q, want the forge base", got)
	}

	// A github.com-owned repository keeps github.com.
	if got := taskRepoClonePrefix(RepoPrefix("msgmate-io/open-chat-go-ci"), "msgmate-io/open-chat-go-ci"); got != "https://github.com/" {
		t.Fatalf("github slug completed with %q, want https://github.com/", got)
	}
}

// An explicitly pinned host is authoritative and is never rewritten, even when
// the forge routing would prefer another host.
func TestTaskRepoClonePrefixKeepsExplicitHost(t *testing.T) {
	t.Setenv(githublinks.EnvGitProvider, githublinks.ProviderForgejo)
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitForgejoOwners, "open-chat")

	const pinned = "https://git.example.com/"
	if got := taskRepoClonePrefix(pinned, "open-chat/open-chat-go"); got != pinned {
		t.Fatalf("explicit prefix rewritten to %q, want %q", got, pinned)
	}
}

// On a plain GitHub deployment nothing changes: the historical completion stays.
func TestTaskRepoClonePrefixGitHubDeployment(t *testing.T) {
	t.Setenv(githublinks.EnvGitProvider, "")
	t.Setenv(githublinks.EnvGitWebBase, "")
	t.Setenv(githublinks.EnvGitAPIBase, "")
	t.Setenv(githublinks.EnvGitForgejoOwners, "")

	if got := taskRepoClonePrefix(RepoPrefix("msgmate-io/open-chat-go"), "msgmate-io/open-chat-go"); got != "https://github.com/" {
		t.Fatalf("github deployment completed with %q, want https://github.com/", got)
	}
}
