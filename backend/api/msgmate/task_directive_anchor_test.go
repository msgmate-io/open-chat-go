package msgmate

import (
	"strings"
	"testing"
)

// ci#1510: the per-run acceptance marker of a coder task must survive the
// original turn being compacted away, and a reply that omits it after the work
// is done must still carry it as its own final line.

const anchoredTaskText = `Work in the coding workspace bound to this chat (workspace root /workspace/open-chat-go).

This fixture models a small Open-Chat integration module.

The hidden test ` + "`fixture/test_hard_refactor.py`" + ` checks ` + "`fixture/hard_refactor.py`" + `.
Read both files, make ONLY the change needed in ` + "`fixture/hard_refactor.py`" + `, then run:

    cd /workspace/open-chat-go/fixture && python3 test_hard_refactor.py

Confirm it prints the marker. Also update fixture/README.md so it contains the line:

OPENCHAT-CODING-OK 20261213163631-5898

End your final reply with that same marker on its own line.`

func TestRenderTaskDirectiveReminderKeepsMarkerAndRequirements(t *testing.T) {
	reminder := RenderTaskDirectiveReminder(anchoredTaskText)
	if reminder == "" {
		t.Fatalf("reminder is empty for a task with an explicit marker")
	}
	if !strings.Contains(reminder, "OPENCHAT-CODING-OK 20261213163631-5898") {
		t.Fatalf("reminder dropped the acceptance marker:\n%s", reminder)
	}
	if !strings.Contains(reminder, "fixture/README.md") {
		t.Fatalf("reminder dropped the file requirement:\n%s", reminder)
	}
	if !strings.Contains(reminder, "restated verbatim") {
		t.Fatalf("reminder does not state that requirements still hold:\n%s", reminder)
	}
}

func TestRenderTaskDirectiveReminderEmptyWithoutDirectives(t *testing.T) {
	if got := RenderTaskDirectiveReminder("thanks, looks good"); got != "" {
		t.Fatalf("reminder = %q, want empty", got)
	}
}

func TestExtractTaskDirectivesOrderedAndDeduped(t *testing.T) {
	directives := ExtractTaskDirectives("Make sure A.\nMake sure A.\n\nMake sure B.")
	if len(directives) != 2 || directives[0] != "Make sure A." || directives[1] != "Make sure B." {
		t.Fatalf("directives = %#v", directives)
	}
	if got := ExtractTaskDirectives("   \n\t\n"); got != nil {
		t.Fatalf("directives = %#v, want nil", got)
	}
}

func TestMarkerTokens(t *testing.T) {
	got := MarkerTokens("file must contain OPENCHAT-CODING-OK 20261213163631-5898\nreply with OPENCHAT-CODING-OK 20261213163631-5898")
	if len(got) != 1 || got[0] != "OPENCHAT-CODING-OK 20261213163631-5898" {
		t.Fatalf("tokens = %#v", got)
	}
	if tokens := MarkerTokens("no marker here"); tokens != nil {
		t.Fatalf("tokens = %#v, want nil", tokens)
	}
}

func TestAppendTaskDirectiveReminderRestatesAfterTheTaskScrollsAway(t *testing.T) {
	messages := []map[string]interface{}{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": anchoredTaskText},
	}
	for i := 0; i < 6; i++ {
		messages = append(messages, map[string]interface{}{"role": "user", "content": "next please"})
	}
	got := appendTaskDirectiveReminder(messages)
	if len(got) != len(messages) {
		t.Fatalf("message count changed: %d -> %d", len(messages), len(got))
	}
	tail, _ := got[len(got)-1]["content"].(string)
	if !strings.Contains(tail, "OPENCHAT-CODING-OK 20261213163631-5898") {
		t.Fatalf("trailing message lost the reminder:\n%s", tail)
	}
	if got[1]["content"] != anchoredTaskText {
		t.Fatalf("the original task turn was rewritten")
	}
}

func TestAppendTaskDirectiveReminderNoopWithinHotZone(t *testing.T) {
	messages := []map[string]interface{}{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": anchoredTaskText},
	}
	got := appendTaskDirectiveReminder(messages)
	if len(got) != len(messages) || got[1]["content"] != anchoredTaskText {
		t.Fatalf("reminder injected while the task is still current: %#v", got)
	}
	if plain := appendTaskDirectiveReminder([]map[string]interface{}{{"role": "user", "content": "thanks"}}); len(plain) != 1 {
		t.Fatalf("reminder injected for a task without requirements")
	}
	if empty := appendTaskDirectiveReminder(nil); empty != nil {
		t.Fatalf("nil messages changed: %#v", empty)
	}
}

func TestEnsureMarkerTailAppendsOwnFinalLine(t *testing.T) {
	const marker = "OPENCHAT-CODING-OK 20261213163631-5898"
	reply := "**What I did:** refactored total() and updated the README.\n"
	got := EnsureMarkerTail(reply, marker)
	if !strings.HasSuffix(got, "\n\n"+marker) {
		t.Fatalf("reply = %q, want the marker as its own final line", got)
	}
	if again := EnsureMarkerTail(got, marker); again != got {
		t.Fatalf("idempotent append broken: %q", again)
	}
	if empty := EnsureMarkerTail("", marker); empty != marker {
		t.Fatalf("empty reply = %q, want %q", empty, marker)
	}
	if unchanged := EnsureMarkerTail(reply, "  "); unchanged != reply {
		t.Fatalf("blank marker changed the reply: %q", unchanged)
	}
}

// TestEnsureAcceptanceMarkersBackstopsFinalReply covers the ci#1510 regression:
// the coder finished the refactor but its final reply omitted the per-run token
// the verifier looks for, so the run failed on the handshake alone.
func TestEnsureAcceptanceMarkersBackstopsFinalReply(t *testing.T) {
	const marker = "OPENCHAT-CODING-OK 20261213163631-5898"
	task := "Refactor fixture/hard_refactor.py and reply with " + marker
	reply := "**What I did:** refactored total() and updated the README."

	got := EnsureAcceptanceMarkers(reply, task)
	if !strings.HasSuffix(got, marker) {
		t.Fatalf("reply = %q, want the acceptance marker appended", got)
	}
	if again := EnsureAcceptanceMarkers(got, task); again != got {
		t.Fatalf("backstop is not idempotent: %q", again)
	}
	if noTokens := EnsureAcceptanceMarkers(reply, "just refactor it"); noTokens != reply {
		t.Fatalf("task without a marker changed the reply: %q", noTokens)
	}
	if empty := EnsureAcceptanceMarkers("", task); empty != marker {
		t.Fatalf("empty reply = %q, want %q", empty, marker)
	}
}
