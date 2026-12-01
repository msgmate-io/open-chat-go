package devloop_test

// ci#1207: the Forgejo playbook that is rendered into the implementation
// dispatch prompt tells the agent that the fastest way to open its pull request
// is `python3 development/scripts/forgejo_pr.py ...` with a concrete set of
// flags. That instruction is the only write-back path a dispatched agent has on
// git.msgmate.io (`gh` cannot talk to Forgejo), so a prompt that names a flag the
// script does not accept - or a script that lost a flag the prompt relies on -
// makes every agent stall on its own pull request while the loop looks healthy.
//
// This test pins the two halves together: every `--flag` the playbook documents
// must exist in the script's argparse surface, and the playbook must keep naming
// the script at all.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"backend/devloop"
)

func TestForgePlaybookDocumentsRealForgejoPRFlags(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")
	t.Setenv("OPEN_CHAT_GIT_FORGEJO_OWNERS", "open-chat,msgmate-io,ci")

	playbook := devloop.ForgePlaybook("open-chat/open-chat-go", "msgmate-io/open-chat-go-ci#1207")
	if playbook == "" {
		t.Fatal("ForgePlaybook returned an empty block for a Forgejo repository")
	}

	script := "development/scripts/forgejo_pr.py"
	if !strings.Contains(playbook, script) {
		t.Fatalf("playbook no longer names %s as the write-back path:\n%s", script, playbook)
	}

	body, err := os.ReadFile(filepath.Join("..", "..", script))
	if err != nil {
		t.Fatalf("read %s: %v", script, err)
	}

	documented := regexp.MustCompile(`--[a-z][a-z-]+`).FindAllString(playbook, -1)
	if len(documented) == 0 {
		t.Fatalf("playbook documents no forgejo_pr.py flags:\n%s", playbook)
	}
	// The queue selector (ci#1207) is the second script the playbook tells an
	// agent to run, so its flags are documented by the same block and must be
	// resolvable too.
	queueBody, err := os.ReadFile(filepath.Join("..", "..", "development/scripts/devloop_ticket_queue.py"))
	if err != nil {
		t.Fatalf("read development/scripts/devloop_ticket_queue.py: %v", err)
	}
	if !strings.Contains(playbook, "development/scripts/devloop_ticket_queue.py") {
		t.Errorf("playbook no longer tells a ticket-less turn how to select the next ticket:\n%s", playbook)
	}
	for _, required := range []string{"NEXT=none", "devloop_pr_preflight.sh"} {
		if !strings.Contains(playbook, required) {
			t.Errorf("playbook no longer documents the queue contract (%s):\n%s", required, playbook)
		}
	}
	known := string(body) + "\n" + string(queueBody)
	seen := map[string]bool{}
	for _, flag := range documented {
		if seen[flag] {
			continue
		}
		seen[flag] = true
		if !strings.Contains(known, `"`+flag+`"`) {
			t.Errorf("playbook documents %s but neither script defines it", flag)
		}
	}

	// The three flags the prompt relies on for a correct pull request: the head
	// branch, the ticket whose `Closes` line the merge gate needs, and the
	// discovery mode that stops a re-dispatch from opening a sibling. Plus the
	// ticket write-back (ci#1207): a turn's status must land on the tracker, or
	// the ticket stays untouched while the loop is in fact working.
	for _, required := range []string{"--head", "--ticket", "--find", "--comment-file", "--comment-if-changed"} {
		if !seen[required] {
			t.Errorf("playbook no longer documents %s:\n%s", required, playbook)
		}
	}
	if !strings.Contains(playbook, "--find msgmate-io/open-chat-go-ci#1207") {
		t.Errorf("playbook does not name the tracker ticket in the --find hint:\n%s", playbook)
	}
	// The authoritative "is there already a pull request for this ticket?"
	// answer is the ticket preflight; --find is only the light lookup. Losing
	// this bullet is how a re-dispatch ends up branching from scratch again.
	if !strings.Contains(playbook, "development/scripts/devloop_pr_preflight.sh --ticket msgmate-io/open-chat-go-ci#1207") {
		t.Errorf("playbook no longer names the ticket preflight as the discovery step:\n%s", playbook)
	}
	for _, action := range []string{"ACTION=push-existing", "ACTION=create-new", "ACTION=review-manual", "MERGE_INTO="} {
		if !strings.Contains(playbook, action) {
			t.Errorf("playbook no longer explains %s:\n%s", action, playbook)
		}
	}
	// ci#1207: the review-manual block is supplementary. The playbook must say
	// so, or an agent treats it as a terminal state and waits for a human while
	// its branch keeps its old content.
	if !strings.Contains(playbook, "not a reason to stop and wait") {
		t.Errorf("playbook no longer says the manual-merge block is not terminal:\n%s", playbook)
	}
	// ci#1207: opening the pull request is only half of a turn. The tracker
	// ticket lives in a different repository than the code, so without a
	// write-back the loop looks healthy while the ticket never moves and the
	// next reader cannot tell a finished turn from a stalled one.
	for _, required := range []string{"--comment-file", "--comment-if-changed", "Write the status back"} {
		if !strings.Contains(playbook, required) {
			t.Errorf("playbook no longer documents the ticket write-back (%s):\n%s", required, playbook)
		}
	}
	if strings.TrimSpace(ticketLineIn(playbook)) == "" {
		t.Errorf("playbook no longer names the tracker ticket the status belongs to:\n%s", playbook)
	}
}

// ticketLineIn returns the `- Tracker ticket: ...` line the playbook rendered.
func ticketLineIn(playbook string) string {
	for _, raw := range strings.Split(playbook, "\n") {
		if strings.HasPrefix(raw, "- Tracker ticket: ") {
			return strings.TrimPrefix(raw, "- Tracker ticket: ")
		}
	}
	return ""
}
