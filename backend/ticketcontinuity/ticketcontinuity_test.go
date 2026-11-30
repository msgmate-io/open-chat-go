package ticketcontinuity

import (
	"strings"
	"testing"
)

var ref = Ref{Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207}

func TestParseTrackerLineAnchored(t *testing.T) {
	body := "Body text.\n\nCloses msgmate-io/open-chat-go-ci#1207\n"
	refs := ParseTrackerLine(body)
	if len(refs) != 1 || refs[0] != ref {
		t.Fatalf("got %v want [%v]", refs, ref)
	}
	for _, deco := range []string{
		"- Closes msgmate-io/open-chat-go-ci#1207",
		"**Closes msgmate-io/open-chat-go-ci#1207**",
		"`Closes msgmate-io/open-chat-go-ci#1207`",
		"Closes msgmate-io/open-chat-go-ci#1207 and more",
		"see Closes msgmate-io/open-chat-go-ci#1207",
	} {
		if refs := ParseTrackerLine(deco); len(refs) != 0 {
			t.Fatalf("%q must not satisfy the anchored tracker line, got %v", deco, refs)
		}
	}
}

func TestRefFromIssueURL(t *testing.T) {
	for _, raw := range []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		"https://github.com/msgmate-io/open-chat-go-ci/issues/1207",
	} {
		got, ok := RefFromIssueURL(raw)
		if !ok || got != ref {
			t.Fatalf("%s => %v %v, want %v", raw, got, ok, ref)
		}
	}
	if _, ok := RefFromIssueURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1207"); ok {
		t.Fatal("a pull request URL is not a ticket")
	}
}

func TestServes(t *testing.T) {
	cases := []struct {
		name string
		pr   PullRequest
		want bool
	}{
		{"tracker line", PullRequest{Number: 1, Body: "x\nCloses msgmate-io/open-chat-go-ci#1207\n"}, true},
		{"branch ticket", PullRequest{Number: 2, HeadBranch: "feat/ci1207-dev-loop"}, true},
		{"branch ticket plain", PullRequest{Number: 3, HeadBranch: "ci-1207-forge"}, true},
		{"prose mention only", PullRequest{Number: 4, Body: "implements ci#1207 partly"}, false},
		{"longer number", PullRequest{Number: 5, HeadBranch: "feat/ci12078-x"}, false},
		{"other ticket", PullRequest{Number: 6, Body: "Closes msgmate-io/open-chat-go-ci#1208\n"}, false},
		{"other repo", PullRequest{Number: 7, Body: "Closes msgmate-io/other#1207\n"}, false},
	}
	for _, c := range cases {
		if got := Serves(c.pr, ref); got != c.want {
			t.Fatalf("%s: Serves=%v want %v", c.name, got, c.want)
		}
	}
}

func TestExistingPullRequestPicksOldest(t *testing.T) {
	prs := []PullRequest{
		{Number: 233, HeadBranch: "feat/ci1207-ticket-dedupe"},
		{Number: 227, Body: "Closes msgmate-io/open-chat-go-ci#1207\n"},
		{Number: 240, Body: "unrelated"},
	}
	got, ok := ExistingPullRequest(prs, ref)
	if !ok || got.Number != 227 {
		t.Fatalf("got %v %v want 227", got, ok)
	}
	if _, ok := ExistingPullRequest([]PullRequest{{Number: 9, Body: "no link"}}, ref); ok {
		t.Fatal("must not continue an unrelated pull request")
	}
}

func TestInstruction(t *testing.T) {
	got := Instruction(ref)
	for _, want := range []string{
		"msgmate-io/open-chat-go-ci#1207",
		"Continue the pull request that already serves the ticket",
		"Never open a second pull request for the same ticket number",
		// ci#1207: a turn that stops at the pull request leaves the tracker
		// ticket untouched, which reads as a stalled loop.
		"--comment-if-changed",
		"write the status back onto the tracker ticket",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("instruction misses %q:\n%s", want, got)
		}
	}
	// The rendered tracker line must sit at column 0: the ci#813 gate anchors
	// it, so an indented bullet would be rejected as unlinked. Assert the exact
	// line the agent is told to copy.
	if !strings.Contains(got, "\n"+TrackerLine(ref)+"\n") {
		t.Fatalf("instruction must carry the tracker line unindented:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, TrackerLine(ref)) && line != TrackerLine(ref) {
			t.Fatalf("tracker line is decorated: %q", line)
		}
	}
	if Instruction(Ref{}) != "" {
		t.Fatal("an invalid reference must not produce an instruction")
	}
	if TrackerLine(Ref{}) != "" {
		t.Fatal("an invalid reference must not produce a tracker line")
	}
	// The rendered tracker line must satisfy the gate parser it feeds.
	if refs := ParseTrackerLine(TrackerLine(ref)); len(refs) != 1 || refs[0] != ref {
		t.Fatalf("tracker line does not round-trip: %v", refs)
	}
}
