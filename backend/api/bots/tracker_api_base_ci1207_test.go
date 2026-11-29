package bots

import "testing"

// TestTrackerAPIBaseResolvesForgejo covers ci#1207: the ci.msgmate.io
// development loop files its tickets in the self-hosted Forgejo at
// git.msgmate.io, so the post actions must be able to address that tracker
// instead of the public GitHub API. Only helpers whose behaviour this ticket
// defines are asserted here.
func TestTrackerAPIBaseResolvesForgejo(t *testing.T) {
	const (
		forgejoBase = "https://git.msgmate.io/api/v1"
		repo        = "msgmate-io/open-chat-go-ci"
	)

	t.Run("defaults to github", func(t *testing.T) {
		t.Setenv(postTrackerAPIBaseEnv, "")
		if got := resolveTrackerAPIBase("", nil); got != gitHubAPIDefaultBase {
			t.Fatalf("resolveTrackerAPIBase() = %q, want %q", got, gitHubAPIDefaultBase)
		}
	})

	t.Run("env selects the forgejo api root", func(t *testing.T) {
		t.Setenv(postTrackerAPIBaseEnv, forgejoBase+"/")
		if got := resolveTrackerAPIBase("", nil); got != forgejoBase {
			t.Fatalf("resolveTrackerAPIBase() = %q, want %q", got, forgejoBase)
		}
	})

	t.Run("explicit api base wins over the env", func(t *testing.T) {
		t.Setenv(postTrackerAPIBaseEnv, forgejoBase)
		if got := resolveTrackerAPIBase("http://127.0.0.1:1/api/v3", nil); got != "http://127.0.0.1:1/api/v3" {
			t.Fatalf("explicit api base ignored: %q", got)
		}
	})

	t.Run("tracker url wins over the env", func(t *testing.T) {
		t.Setenv(postTrackerAPIBaseEnv, "")
		web := "https://git.msgmate.io/" + repo + "/issues/1207"
		if got := resolveTrackerAPIBase("", &web); got != forgejoBase {
			t.Fatalf("resolveTrackerAPIBase(tracker url) = %q, want %q", got, forgejoBase)
		}
	})

	t.Run("comment endpoint follows the tracker", func(t *testing.T) {
		t.Setenv(postTrackerAPIBaseEnv, "")
		action := postActionGithubComment{Repo: repo, Number: 1207}
		wantGitHub := gitHubAPIDefaultBase + "/repos/" + repo + "/issues/1207/comments"
		if got := commentTargetEndpoint(action, ""); got != wantGitHub {
			t.Fatalf("github comment endpoint = %q, want %q", got, wantGitHub)
		}
		t.Setenv(postTrackerAPIBaseEnv, forgejoBase)
		wantForgejo := forgejoBase + "/repos/" + repo + "/issues/1207/comments"
		if got := commentTargetEndpoint(action, ""); got != wantForgejo {
			t.Fatalf("forgejo comment endpoint = %q, want %q", got, wantForgejo)
		}
	})

	t.Run("accept header follows the tracker", func(t *testing.T) {
		githubEndpoint := gitHubAPIDefaultBase + "/repos/" + repo + "/issues/1/comments"
		if got := trackerAcceptHeader(githubEndpoint); got != "application/vnd.github+json" {
			t.Fatalf("github accept header = %q", got)
		}
		forgejoEndpoint := forgejoBase + "/repos/" + repo + "/issues/1/comments"
		if got := trackerAcceptHeader(forgejoEndpoint); got != "application/json" {
			t.Fatalf("forgejo accept header = %q", got)
		}
	})
}
