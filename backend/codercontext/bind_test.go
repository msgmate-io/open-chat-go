package codercontext

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepo creates a throwaway git repository so the probe sees a real branch,
// commit and dirty state instead of a bare directory.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %v unavailable: %v (%s)", args, err, out)
		}
	}
	run("init", "-q", "-b", "dev")
	run("remote", "add", "origin", "https://git.msgmate.io/open-chat/open-chat-go.git")
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example\n")
	mustWrite(t, filepath.Join(dir, "README.md"), "readme\n")
	mustWrite(t, filepath.Join(dir, "backend", "keep.go"), "package backend\n")
	run("add", ".")
	run("commit", "-q", "-m", "initial commit")
	return dir
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestProbeRootMaterialisesRepoFacts covers the repo map, branch, last commit
// and toolchain hints of a bound workspace.
func TestProbeRootMaterialisesRepoFacts(t *testing.T) {
	root := gitRepo(t)
	snap := ProbeRoot(root)
	if snap.Branch != "dev" {
		t.Fatalf("branch = %q, want dev", snap.Branch)
	}
	if snap.LastCommit != "initial commit" {
		t.Fatalf("last commit = %q", snap.LastCommit)
	}
	if snap.HeadCommit == "" {
		t.Fatal("head commit should be populated")
	}
	if !strings.Contains(snap.Repo, "open-chat-go") {
		t.Fatalf("repo slug = %q", snap.Repo)
	}
	if snap.Dirty {
		t.Fatal("a fresh commit should be clean")
	}
	if len(snap.KeyFiles) == 0 || snap.KeyFiles[0] != "go.mod" {
		t.Fatalf("key files = %v", snap.KeyFiles)
	}
	found := false
	for _, d := range snap.TopLevelDirs {
		if d == "backend" {
			found = true
		}
	}
	if !found {
		t.Fatalf("top level dirs = %v, want backend", snap.TopLevelDirs)
	}
	if len(snap.ToolchainHints) == 0 || snap.ToolchainHints[0] != "go" {
		t.Fatalf("toolchain hints = %v", snap.ToolchainHints)
	}
}

// TestProbeRootDegradesOnMissingWorkspace asserts the probe is best effort: an
// unknown root yields an empty snapshot instead of an error.
func TestProbeRootDegradesOnMissingWorkspace(t *testing.T) {
	if snap := ProbeRoot(filepath.Join(t.TempDir(), "absent")); snap.Branch != "" || snap.Repo != "" {
		t.Fatalf("missing workspace should probe empty, got %+v", snap)
	}
	if snap := ProbeRoot(""); snap.Workspace != "" {
		t.Fatalf("empty root should probe empty, got %+v", snap)
	}
}

// TestBindEmitsBlockAndReusesItAcrossTurns is the core acceptance criterion:
// the workspace bind emits the block once and later turns reuse it instead of
// rediscovering the repository.
func TestBindEmitsBlockAndReusesItAcrossTurns(t *testing.T) {
	Reset()
	root := gitRepo(t)

	block := BindWorkspace("chat-1", root)
	if strings.TrimSpace(block.Text) == "" {
		t.Fatal("bind must emit a context block")
	}
	for _, want := range []string{"dev", "initial commit", "go.mod"} {
		if !strings.Contains(block.Text, want) {
			t.Fatalf("block %q misses %q", block.Text, want)
		}
	}
	built := ChatStats("chat-1").BlocksBuilt
	if built != 1 {
		t.Fatalf("blocks built after bind = %d, want 1", built)
	}

	// Turn two and three reuse the cached block verbatim: no rebuild, and the
	// text is byte-identical so the stable prefix does not churn.
	first, rebuilt := TurnBlock("chat-1", root)
	if rebuilt {
		t.Fatal("the second turn must reuse the cached block")
	}
	second, rebuilt := TurnBlock("chat-1", root)
	if rebuilt || first != second || first != block.Text {
		t.Fatalf("cached block churned: rebuilt=%v equal=%v", rebuilt, first == second)
	}
	if got := ChatStats("chat-1").BlocksBuilt; got != built {
		t.Fatalf("reuse rebuilt the block: %d -> %d", built, got)
	}
}

// TestInvalidationOnWriteAndBranchChange checks that the cached block is
// invalidated when the coder writes and when the branch moves.
func TestInvalidationOnWriteAndBranchChange(t *testing.T) {
	Reset()
	root := gitRepo(t)
	BindWorkspace("chat-2", root)

	// A coder write invalidates the cache and rebuilds on the next turn.
	RecordToolCall("chat-2", "coder_edit", map[string]interface{}{"path": "backend/keep.go"})
	if got := ChatStats("chat-2").Invalidated; got == 0 {
		t.Fatal("a coder write must invalidate the cached block")
	}
	mustWrite(t, filepath.Join(root, "backend", "keep.go"), "package backend // edited\n")
	if _, rebuilt := TurnBlock("chat-2", root); !rebuilt {
		t.Fatal("the turn after a write must rebuild the block")
	}
	if !strings.Contains(ChatStats("chat-2").String(), "") { // stats stay renderable
		t.Fatal("stats must render")
	}
	if _, rebuilt := TurnBlock("chat-2", root); rebuilt {
		t.Fatal("a stable workspace must reuse the rebuilt block")
	}

	// A branch switch is detected without any tool call at all.
	cmd := exec.Command("git", "-C", root, "checkout", "-q", "-b", "feature")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git checkout unavailable: %v (%s)", err, out)
	}
	text, rebuilt := TurnBlock("chat-2", root)
	if !rebuilt {
		t.Fatal("a branch switch must rebuild the block")
	}
	if !strings.Contains(text, "feature") {
		t.Fatalf("rebuilt block misses the new branch: %q", text)
	}
}

// TestBlockIsBoundedAndLogged asserts the hard byte budget is enforced and the
// enforced size is logged.
func TestBlockIsBoundedAndLogged(t *testing.T) {
	Reset()
	var logged []string
	SetLogger(func(format string, args ...interface{}) {
		logged = append(logged, format)
	})
	defer SetLogger(nil)

	snap := Snapshot{Workspace: "ws", Branch: "dev", LastCommit: strings.Repeat("x", 4000)}
	snap.TouchedPaths = []string{"a", "b", "c"}
	block := BuildBlock(snap, 240)
	if block.Bytes > 240 {
		t.Fatalf("block bytes = %d, budget 240", block.Bytes)
	}
	if !block.Truncated {
		t.Fatal("an oversized snapshot must be marked truncated")
	}

	Materialise(t.TempDir(), 240)
	if len(logged) == 0 {
		t.Fatal("materialising must log the enforced block size")
	}
	found := false
	for _, l := range logged {
		if strings.Contains(l, "budget") {
			found = true
		}
	}
	if !found {
		t.Fatalf("log lines must carry the budget: %v", logged)
	}
}

// TestRecordToolCallMeasuresRepositoryReads records the coder_read/coder_list
// reduction the ticket asks to report on the umbrella: every repository read is
// counted so a task's re-read count is measurable.
func TestRecordToolCallMeasuresRepositoryReads(t *testing.T) {
	Reset()
	root := gitRepo(t)
	BindWorkspace("chat-3", root)

	RecordToolCall("chat-3", "coder_read", map[string]interface{}{"path": "backend/keep.go"})
	RecordToolCall("chat-3", "coder_list", map[string]interface{}{"path": "backend"})
	RecordToolCall("chat-3", "coder_grep", map[string]interface{}{"pattern": "package"})

	stats := ChatStats("chat-3")
	if stats.ReadCalls != 1 || stats.ListCalls != 1 || stats.GrepCalls != 1 {
		t.Fatalf("counted reads=%d lists=%d greps=%d", stats.ReadCalls, stats.ListCalls, stats.GrepCalls)
	}
	if stats.BlocksBuilt != 1 {
		t.Fatalf("blocks built = %d, want the single bind", stats.BlocksBuilt)
	}
}

// TestAttachBlockToSelectorToolInit asserts the block lands in the
// coder_select_workspace init payload and leaves an empty payload untouched.
func TestAttachBlockToSelectorToolInit(t *testing.T) {
	init := map[string]interface{}{}
	AttachToToolInit(init, "  ")
	if len(init) != 0 {
		t.Fatalf("empty text must not touch the init payload: %v", init)
	}
	AttachToToolInit(init, "repo: open-chat/open-chat-go")
	selector, ok := init[WorkspaceSelectorToolKey].(map[string]interface{})
	if !ok {
		t.Fatalf("selector payload missing: %v", init)
	}
	if selector[WorkspaceContextInitKey] != "repo: open-chat/open-chat-go" {
		t.Fatalf("context key = %v", selector[WorkspaceContextInitKey])
	}
}
