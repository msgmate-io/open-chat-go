package msgmate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

// contextBlockAttached reports whether any string leaf of the tool-init payload
// carries the rendered workspace context block.
func contextBlockAttached(toolInit map[string]interface{}, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	for _, v := range toolInit {
		section, ok := v.(map[string]interface{})
		if !ok {
			continue
		}
		for _, raw := range section {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) == text {
				return true
			}
		}
	}
	return false
}

// TestBoundWorkspaceChatReceivesContextBlockWithoutToolCalls is the ci#1360
// sandbox assertion: a coder chat started on a bound workspace receives the
// workspace context block inside its tool-init payload, i.e. before the model
// has issued a single coder_read/coder_list/coder_grep call, and the block is
// reused (no rebuild) on the following turn.
func TestBoundWorkspaceChatReceivesContextBlockWithoutToolCalls(t *testing.T) {
	root := sandboxRepo(t)
	chat := "chat-sandbox-assertion-" + t.Name()

	toolInit := map[string]interface{}{}
	block := BindAndAttachCoderContext(toolInit, chat, root)

	if strings.TrimSpace(block.Text) == "" {
		t.Fatalf("workspace bind produced an empty context block")
	}
	if block.BudgetBytes <= 0 || len(block.Text) > block.BudgetBytes {
		t.Fatalf("context block is %d bytes, budget is %d", len(block.Text), block.BudgetBytes)
	}
	if !contextBlockAttached(toolInit, block.Text) {
		t.Fatalf("tool-init payload does not carry the context block: %#v", toolInit)
	}

	// The following turn reuses the cached block: same text, no git re-read.
	turnText, _ := CoderContextForTurn(chat, root)
	if strings.TrimSpace(turnText) == "" {
		t.Fatalf("cached context block was not reusable on the following turn")
	}
	if turnText != block.Text {
		t.Fatalf("context block changed without a repository change")
	}
}
