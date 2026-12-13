package msgmate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"backend/agentdefaults"
	"backend/codercontext"
)

// sandboxRepo materialises a tiny git repo on disk that stands in for a bound
// coding sandbox workspace.
func sandboxRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module sandbox\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatalf("mkdir backend: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backend", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir
}

// TestBoundWorkspaceChatReceivesContextBlockWithoutToolCalls is the ci#1360
// sandbox assertion: a coder chat started on a bound workspace receives the
// workspace context block inside the coder_select_workspace tool init payload,
// i.e. before the model has issued a single coder_read/coder_list/coder_grep
// call.
func TestBoundWorkspaceChatReceivesContextBlockWithoutToolCalls(t *testing.T) {
	codercontext.ResetCache()
	root := sandboxRepo(t)
	const chat = "chat-sandbox-assertion"

	toolInit := map[string]interface{}{}
	block := BindAndAttachCoderContext(toolInit, chat, root)
	if strings.TrimSpace(block.Text) == "" {
		t.Fatalf("bind produced an empty context block")
	}

	selector, ok := toolInit[agentdefaults.WorkspaceSelectorTool].(map[string]interface{})
	if !ok {
		t.Fatalf("tool init is missing the %s selector entry", agentdefaults.WorkspaceSelectorTool)
	}
	text, ok := selector[coderContextInitKey].(string)
	if !ok || strings.TrimSpace(text) == "" {
		t.Fatalf("tool init selector is missing the %s context block", coderContextInitKey)
	}
	if !strings.Contains(text, "branch:") {
		t.Fatalf("context block does not report the branch: %q", text)
	}
	if block.BudgetBytes <= 0 || len(text) > block.BudgetBytes {
		t.Fatalf("context block size %d violates budget %d", len(text), block.BudgetBytes)
	}

	// No coder tool ran, yet the block is already available for the next turn.
	turnText, _ := CoderContextForTurn(chat, root)
	if strings.TrimSpace(turnText) == "" {
		t.Fatalf("cached context block was not reusable on the following turn")
	}
}
