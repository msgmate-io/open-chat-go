package codercontext

import (
	"strings"
	"testing"
)

func testSnapshot(branch, head string, dirty bool) Snapshot {
	return Snapshot{
		Workspace:      "ws-1",
		Repo:           "open-chat/open-chat-go",
		Branch:         branch,
		HeadCommit:     head,
		LastCommit:     "fix: something",
		Dirty:          dirty,
		TopLevelDirs:   []string{"backend", "frontend", "docs"},
		KeyFiles:       []string{"go.mod", "DEVELOPMENT.md"},
		ToolchainHints: []string{"go 1.22", "node 20"},
	}
}

// ci#1360: binding a workspace emits a bounded block holding the repo map, the
// git state and the toolchain hints, so the first turn needs no coder_read.
func TestBuildBlockEmitsAndIsBounded(t *testing.T) {
	block := BuildBlock(testSnapshot("dev", "abc1234", false), 0)
	for _, want := range []string{"repo: open-chat/open-chat-go", "branch: dev @ abc1234 (clean)", "last commit: fix: something", "toolchain: go 1.22", "top level: backend frontend docs"} {
		if !strings.Contains(block.Text, want) {
			t.Fatalf("block missing %q:\n%s", want, block.Text)
		}
	}
	if block.Bytes != len(block.Text) || block.Fingerprint == "" || block.Truncated {
		t.Fatalf("unexpected block metadata: %+v", block)
	}

	// A budget that keeps the identity/git sections but cannot hold the repo map
	// proves that priority ordering holds and the truncation is reported.
	tiny := BuildBlock(testSnapshot("dev", "abc1234", true), 200)
	if tiny.Bytes > 200 {
		t.Fatalf("block exceeds hard budget: %d > 200", tiny.Bytes)
	}
	if !tiny.Truncated {
		t.Fatalf("expected truncation to be reported for a 200 byte budget")
	}
	if !strings.Contains(tiny.Text, "dirty, uncommitted changes") {
		t.Fatalf("priority sections must survive truncation:\n%s", tiny.Text)
	}
	if strings.Contains(tiny.Text, "top level:") {
		t.Fatalf("low priority repo map must be dropped first:\n%s", tiny.Text)
	}
}

// ci#1360: the block lands in the stable prefix, directly after the leading
// system messages, so provider prompt caching keeps hitting across turns.
func TestInjectIntoStablePrefix(t *testing.T) {
	messages := []map[string]interface{}{
		{"role": "system", "content": "you are the coder"},
		{"role": "user", "content": "hi"},
	}
	injected := Inject(messages, "Workspace context: x")
	if len(injected) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(injected))
	}
	if injected[1]["content"] != "Workspace context: x" {
		t.Fatalf("block must follow the system prompt, got %v", injected[1])
	}
	if len(messages) != 2 {
		t.Fatalf("Inject must not mutate the caller's slice")
	}
	if got := Inject(messages, "  "); len(got) != 2 {
		t.Fatalf("empty block must leave messages untouched")
	}
}

// ci#1360: the block is built once and reused across turns; a changed snapshot
// (new commit, branch switch, dirty flip) invalidates it.
func TestStoreReuseAndInvalidateOnSnapshotChange(t *testing.T) {
	st := NewStore()
	first, rebuilt := st.Put("chat-1", testSnapshot("dev", "abc1234", false), 0)
	if !rebuilt {
		t.Fatalf("first Put must build the block")
	}
	second, rebuilt := st.Put("chat-1", testSnapshot("dev", "abc1234", false), 0)
	if rebuilt {
		t.Fatalf("identical snapshot must reuse the cached block")
	}
	if second.Text != first.Text {
		t.Fatalf("reused block changed:\n%s\n---\n%s", first.Text, second.Text)
	}
	if _, ok := st.Cached("chat-1"); !ok {
		t.Fatalf("expected a cached block for chat-1")
	}

	if _, rebuilt := st.Put("chat-1", testSnapshot("main", "def5678", false), 0); !rebuilt {
		t.Fatalf("branch switch must rebuild the block")
	}
	if _, rebuilt := st.Put("chat-1", testSnapshot("main", "def5678", true), 0); !rebuilt {
		t.Fatalf("dirty flip must rebuild the block")
	}
	if gens := st.Stats("chat-1").Invalidated; gens != 2 {
		t.Fatalf("expected 2 invalidations, got %d", gens)
	}
	if st.Stats("chat-1").BlocksBuilt != 3 {
		t.Fatalf("expected 3 builds, got %d", st.Stats("chat-1").BlocksBuilt)
	}
}

// ci#1360: a coder write/edit invalidates the cached block; read/list/grep only
// record the path so the next block names it.
func TestObserveToolCallInvalidatesAndRecordsPaths(t *testing.T) {
	st := NewStore()
	if _, rebuilt := st.Put("chat-2", testSnapshot("dev", "abc1234", false), 0); !rebuilt {
		t.Fatalf("expected an initial build")
	}
	st.ObserveToolCall("chat-2", CoderReadTool, map[string]interface{}{"path": "backend/api/msgmate/openai.go"})
	snap, _ := st.Snapshot("chat-2")
	if len(snap.TouchedPaths) != 1 {
		t.Fatalf("read must record the touched path, got %v", snap.TouchedPaths)
	}
	if _, ok := st.Cached("chat-2"); !ok {
		t.Fatalf("a read must not invalidate the block")
	}

	st.ObserveToolCall("chat-2", CoderEditTool, map[string]interface{}{"path": "backend/api/msgmate/openai.go"})
	if _, ok := st.Cached("chat-2"); ok {
		t.Fatalf("a coder edit must invalidate the cached block")
	}

	if !IsGitStateChangingCommand("git checkout -b feature/x") || !IsGitStateChangingCommand("git commit -m wip") {
		t.Fatalf("git state-changing commands must be detected")
	}
	if IsGitStateChangingCommand("go test ./backend/codercontext/...") || IsGitStateChangingCommand("git status") {
		t.Fatalf("pure reads must not invalidate")
	}
	st.ObserveToolCall("chat-2", CoderBashTool, map[string]interface{}{"command": "git switch dev"})
	if got := st.Stats("chat-2").Invalidated; got != 2 {
		t.Fatalf("expected 2 invalidations, got %d", got)
	}
}

// ci#1360: the reduction in coder_read/coder_list calls per task is observable
// through the per-chat counters recorded on the umbrella ci#1357.
func TestStatsCountReadsAgainstBlocks(t *testing.T) {
	st := NewStore()
	st.Put("chat-3", testSnapshot("dev", "abc1234", false), 0)
	st.ObserveToolCall("chat-3", CoderReadTool, map[string]interface{}{"path": "a.go"})
	st.ObserveToolCall("chat-3", CoderListTool, map[string]interface{}{"path": "backend"})
	st.ObserveToolCall("chat-3", CoderGrepTool, map[string]interface{}{"path": "backend"})
	stats := st.Stats("chat-3")
	if stats.ReadCalls != 1 || stats.ListCalls != 1 || stats.GrepCalls != 1 || stats.BlocksBuilt != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

// ci#1502 / ci#479: a clean tree says nothing about untracked task input, so
// every block carries the explicit "clean does not mean done" note. Without it
// the coder sandbox hard-refactor run inspected the fixture, found no tracked
// changes and ended the turn asking whether to proceed instead of editing.
func TestBuildBlockWarnsCleanTreeIsNotDone(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		block := BuildBlock(testSnapshot("dev", "abc1234", dirty), 0)
		if !strings.Contains(block.Text, gitStateNote) {
			t.Fatalf("block (dirty=%v) missing the untracked-files note:\n%s", dirty, block.Text)
		}
	}
}
