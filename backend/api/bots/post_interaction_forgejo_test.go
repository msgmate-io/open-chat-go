package bots

import (
	"strings"
	"testing"
)

// ci#1207: the development trackers moved to the Forgejo instance
// (git.msgmate.io). An agent's post action may therefore carry the *API* URL of
// the issue or pull request it belongs to (`.../api/v1/repos/<owner>/<repo>/...`)
// instead of the GitHub REST shape. Two things must hold:
//
//  1. the derived comment endpoint is the one that URL already names, so a
//     Forgejo post action never loses its comment;
//  2. every URL that is relayed into a prompt or a report is the
//     human-browsable form, so a reader of the issue/PR can actually open it.

func TestCommentTargetEndpointHonoursForgejoIssueURL(t *testing.T) {
	issue := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"
	action := postActionGithubComment{Repo: "msgmate-io/open-chat-go-ci", Number: 1207, Issue: &issue}
	want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"
	if got := commentTargetEndpoint(action, ""); got != want {
		t.Fatalf("commentTargetEndpoint(forgejo) = %q, want %q", got, want)
	}
	// A Forgejo action with only repo+number still falls back to the configured
	// API base (OPEN_CHAT_GIT_API_BASE / OPEN_CHAT_GITHUB_API_BASE).
	action = postActionGithubComment{Repo: "msgmate-io/open-chat-go-ci", Number: 1207}
	want = "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"
	if got := commentTargetEndpoint(action, "https://git.msgmate.io/api/v1/"); got != want {
		t.Fatalf("commentTargetEndpoint(repo+number, forgejo base) = %q, want %q", got, want)
	}
}

func TestReviewTargetEndpointHonoursForgejoPullURL(t *testing.T) {
	pull := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/1204"
	action := postActionPullRequestReview{Repo: "msgmate-io/open-chat-go", Pull: &pull}
	want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/1204/reviews"
	if got := reviewTargetEndpoint(action, ""); got != want {
		t.Fatalf("reviewTargetEndpoint(forgejo api url) = %q, want %q", got, want)
	}
	// The web URL shape (`<host>/<owner>/<repo>/pulls/<n>`) has to resolve too:
	// a dispatcher that reads the tracker UI passes the human URL.
	human := "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/1204/"
	action = postActionPullRequestReview{Pull: &human}
	if got := reviewTargetEndpoint(action, "https://git.msgmate.io/api/v1"); got != want {
		t.Fatalf("reviewTargetEndpoint(forgejo human url) = %q, want %q", got, want)
	}
}

func TestPlanImplementationPromptUsesForgejoHumanURL(t *testing.T) {
	issue := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"
	action := postActionPlanAutoImplement{Repo: "msgmate-io/open-chat-go-ci", Number: 1207, Issue: &issue, Bot: "b"}
	prompt := buildPlanImplementationPrompt(action, "step 1", false)
	if strings.Contains(prompt, "/api/v1/") {
		t.Fatalf("prompt must not carry a Forgejo API URL:\n%s", prompt)
	}
	if !strings.Contains(prompt, "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207") {
		t.Fatalf("prompt must carry the Forgejo web URL:\n%s", prompt)
	}
}
