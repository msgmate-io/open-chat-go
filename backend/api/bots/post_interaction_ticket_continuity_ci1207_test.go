package bots

import (
	"strings"
	"testing"
)

// ci#1207: the implementation dispatch must carry the ticket-continuity
// instruction for the ticket it actually serves, so the autonomous loop keeps
// pushing to the pull request an earlier dispatch already opened instead of
// opening yet another one against `dev`.
func TestBuildPlanImplementationPromptCarriesTicketContinuity(t *testing.T) {
	// The CI tracker lives on the Forgejo instance, so the payload carries a
	// git.msgmate.io issue URL rather than the GitHub mirror.
	issue := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	action := postActionPlanAutoImplement{Number: 1207, Issue: &issue, Bot: "b"}
	prompt := buildPlanImplementationPrompt(action, "the plan", false)

	for _, want := range []string{
		"Ticket continuity (ci#1207):",
		"msgmate-io/open-chat-go-ci#1207",
		"Never open a second pull request for the same ticket number",
		"\nCloses msgmate-io/open-chat-go-ci#1207\n",
		"git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt misses %q:\n%s", want, prompt)
		}
	}
	// The plan itself must still be verbatim and the instructions must not leak
	// into the fenced plan block.
	if !strings.Contains(prompt, "Plan (verbatim):\n```\nthe plan\n```") {
		t.Fatalf("plan block changed:\n%s", prompt)
	}
}

func TestPlanImplementationTicketRef(t *testing.T) {
	forgejoURL := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	apiURL := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"
	githubURL := "https://github.com/msgmate-io/open-chat-go-ci/issues/1207"

	cases := []struct {
		name   string
		action postActionPlanAutoImplement
		want   string
	}{
		{"forge issue url", postActionPlanAutoImplement{Issue: &forgejoURL}, "msgmate-io/open-chat-go-ci#1207"},
		{"forge api url", postActionPlanAutoImplement{Issue: &apiURL}, "msgmate-io/open-chat-go-ci#1207"},
		{"github issue url", postActionPlanAutoImplement{Issue: &githubURL}, "msgmate-io/open-chat-go-ci#1207"},
		{"repo and number", postActionPlanAutoImplement{Repo: "msgmate-io/open-chat-go-ci", Number: 1207}, "msgmate-io/open-chat-go-ci#1207"},
		{"repo with slashes", postActionPlanAutoImplement{Repo: "/msgmate-io/open-chat-go-ci/", Number: 1207}, "msgmate-io/open-chat-go-ci#1207"},
		{"url wins over repo", postActionPlanAutoImplement{Repo: "msgmate-io/other", Number: 1, Issue: &githubURL}, "msgmate-io/open-chat-go-ci#1207"},
		{"number only", postActionPlanAutoImplement{Number: 1207}, ""},
		{"repo only", postActionPlanAutoImplement{Repo: "msgmate-io/open-chat-go-ci"}, ""},
		{"repo without owner", postActionPlanAutoImplement{Repo: "open-chat-go-ci", Number: 1207}, ""},
		{"empty", postActionPlanAutoImplement{}, ""},
	}
	for _, c := range cases {
		got := planImplementationTicketRef(c.action).String()
		if !planImplementationTicketRef(c.action).Valid() {
			got = ""
		}
		if got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// A dispatch whose ticket cannot be resolved must not emit a continuity
// instruction that names the wrong ticket; the prompt still has to be built.
func TestBuildPlanImplementationPromptWithoutResolvableTicket(t *testing.T) {
	prompt := buildPlanImplementationPrompt(postActionPlanAutoImplement{Repo: "o/n"}, "the plan", false)
	if strings.Contains(prompt, "Ticket continuity") {
		t.Fatalf("unresolvable ticket must not produce a continuity instruction:\n%s", prompt)
	}
	if !strings.Contains(prompt, "the plan") {
		t.Fatalf("prompt must still carry the plan:\n%s", prompt)
	}
}
