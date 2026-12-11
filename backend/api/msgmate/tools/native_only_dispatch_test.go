package tools

import (
	"strings"
	"testing"
)

// removedOpencodeBots are the opencode-era bots that no longer exist in the hive
// mind (ci#1229). They may survive only in the retirement/alias registry, never
// as a dispatch target or a fallback named in a prompt-facing surface.
var removedOpencodeBots = []string{
	"issue-plan-bot",
	"issue-repl-bot",
	"open-chat-go-ci-admin",
	"consolidate-changes-bot",
}

// TestDispatchAgentToolNamesOnlyNativeBots keeps the tool description - the text
// a lead model reads when it decides whom to dispatch - free of the removed
// opencode names, so no turn can treat a dead bot as a valid fallback (ci#1229).
func TestDispatchAgentToolNamesOnlyNativeBots(t *testing.T) {
	desc := CoderDispatchAgentToolDef.Description
	botParam, _ := CoderDispatchAgentToolDef.Parameters["bot"].(map[string]interface{})
	paramDesc, _ := botParam["description"].(string)
	for _, surface := range []string{desc, paramDesc} {
		for _, dead := range removedOpencodeBots {
			if strings.Contains(surface, dead) {
				t.Fatalf("dispatch tool surface still names removed bot %q: %q", dead, surface)
			}
		}
		if !strings.Contains(surface, "msgmate-coder-") {
			t.Fatalf("dispatch tool surface names no native msgmate-coder bot: %q", surface)
		}
	}
}
