package devloop

import (
	"strings"
	"testing"
)

// ci#1207: the automatic development loop dispatches coding agents onto the
// repositories of this deployment, which are served by the self-hosted Forgejo at
// git.msgmate.io. The durable agent playbooks only describe github.com and its
// `gh` CLI, so the dispatch prompt has to carry the forge routing itself or the
// agent retries `gh pr create` forever and the loop stalls.
func TestForgePlaybookForgejoRepo(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")

	got := ForgePlaybook("open-chat/open-chat-go", "msgmate-io/open-chat-go-ci#1207")
	if got == "" {
		t.Fatalf("ForgePlaybook() returned an empty block for a Forgejo-hosted repo")
	}
	for _, want := range []string{
		"https://git.msgmate.io",          // the forge that actually serves the repo
		"https://git.msgmate.io/api/v1",   // the REST base the agent must use instead of gh
		"`gh` CLI",                        // explicit warning not to retry the gh tooling
		"`dev`",                           // trunk the pull request targets
		"msgmate-io/open-chat-go-ci#1207", // tracker ticket it serves
		"Authorization: token",            // how to authenticate without echoing the secret
		"ci#1212",                         // the merge-signal clause the prompt must carry
		"mirror",                          // github.com is only a mirror of this repo
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("ForgePlaybook() = %q, want it to contain %q", got, want)
		}
	}
}

func TestForgePlaybookGitHubRepoStaysEmpty(t *testing.T) {
	// The split deployment keeps its tracker on github.com and its code on
	// git.msgmate.io, so a github.com reference must keep the previously rendered
	// prompt byte-identical: no forge block at all.
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")

	if got := ForgePlaybook("msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci#1207"); got != "" {
		t.Fatalf("ForgePlaybook() = %q for a github.com repo, want an empty block", got)
	}
	if got := ForgePlaybook("https://github.com/msgmate-io/open-chat-go", ""); got != "" {
		t.Fatalf("ForgePlaybook() = %q for a github.com URL, want an empty block", got)
	}
}

func TestForgePlaybookDefaultDeploymentIsSilent(t *testing.T) {
	// A plain GitHub deployment never gains a Forgejo block, whatever the repo.
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")
	t.Setenv("OPEN_CHAT_GITHUB_API_BASE", "")

	for _, repo := range []string{"open-chat/open-chat-go", "msgmate-io/open-chat-go-ci", "", "  "} {
		if got := ForgePlaybook(repo, "msgmate-io/open-chat-go-ci#1207"); got != "" {
			t.Fatalf("ForgePlaybook(%q) = %q on a GitHub deployment, want an empty block", repo, got)
		}
	}
}

func TestForgePlaybookWithoutTicketLine(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")

	got := ForgePlaybook("open-chat/open-chat-go", "")
	if got == "" {
		t.Fatalf("ForgePlaybook() returned an empty block for a Forgejo-hosted repo")
	}
	if strings.Contains(got, "Tracker ticket:") {
		t.Fatalf("ForgePlaybook() = %q, want no tracker bullet without a ticket", got)
	}
}

func TestForgePlaybookNeverLeaksCredentials(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")
	// A token-shaped environment value must never reach the rendered prompt.
	t.Setenv("OPEN_CHAT_GITHUB_POST_TOKEN", "ghp_example_should_not_appear")

	if got := ForgePlaybook("open-chat/open-chat-go", "msgmate-io/open-chat-go-ci#1207"); strings.Contains(got, "ghp_example_should_not_appear") {
		t.Fatalf("ForgePlaybook() leaked an environment credential: %q", got)
	}
}
