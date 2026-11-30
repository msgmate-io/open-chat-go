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
	seen := map[string]bool{}
	for _, flag := range documented {
		if seen[flag] {
			continue
		}
		seen[flag] = true
		if !strings.Contains(string(body), `"`+flag+`"`) {
			t.Errorf("playbook documents %s but %s does not define it", flag, script)
		}
	}

	// The three flags the prompt relies on for a correct pull request: the head
	// branch, the ticket whose `Closes` line the merge gate needs, and the
	// explicit trunk (the script refuses `main`).
	for _, required := range []string{"--head", "--ticket"} {
		if !seen[required] {
			t.Errorf("playbook no longer documents %s:\n%s", required, playbook)
		}
	}
}
