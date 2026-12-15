// Package codercontext materialises, caches and re-injects the compact
// workspace/git-repo context block of a native coder chat (ci#1360, part of
// the token-efficiency umbrella ci#1357).
//
// Every native coder turn used to rediscover its workspace with coder_read /
// coder_list / coder_grep calls, paying tokens for facts that only change when
// the workspace changes. The block built here is a small, hard-bounded summary
// (repo map, branch, dirty state, last commit, toolchain hints and the paths
// the conversation already touched). A turn injects it once into the stable
// prefix of the conversation and reuses it from the cache afterwards; it is
// invalidated as soon as the workspace is observed to change (coder write/edit,
// git state-changing shell command, or a snapshot whose fingerprint differs,
// e.g. a new commit or a branch switch).
package codercontext

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxBlockBytes is the hard byte budget of the rendered block.
	DefaultMaxBlockBytes = 2400
	// MaxBlockBytesEnv overrides the byte budget.
	MaxBlockBytesEnv = "CODER_CONTEXT_BLOCK_MAX_BYTES"
	// MaxTouchedPaths bounds the touched-path section.
	MaxTouchedPaths = 12
	// MaxRepoMapEntries bounds the top-level repo-map section.
	MaxRepoMapEntries = 16
	// MaxKeyFiles bounds the key-file section.
	MaxKeyFiles = 10
	// MaxToolchainHints bounds the toolchain-hint section.
	MaxToolchainHints = 6

	// gitStateNote is rendered once per block and states that the git state
	// above describes tracked files only, so a "clean" tree never means the
	// requested work is already done (ci#1502 / ci#479).
	gitStateNote = "note: the git state above covers tracked files only; untracked files " +
		"(and a \"clean\" tree) never mean the task is done - inspect the paths " +
		"you were given and perform the requested edit instead of asking whether to proceed."

	// CoderWriteTool / CoderEditTool invalidate the cached block.
	CoderWriteTool = "coder_write"
	CoderEditTool  = "coder_edit"
	// CoderReadTool / CoderListTool / CoderGrepTool record touched paths.
	CoderReadTool = "coder_read"
	CoderListTool = "coder_list"
	CoderGrepTool = "coder_grep"
	// CoderBashTool invalidates only for git state-changing commands.
	CoderBashTool = "coder_bash"
)

var (
	logMu  sync.Mutex
	logger = func(format string, args ...interface{}) { log.Printf(format, args...) }
)

// SetLogger routes the block build/invalidate lines into the core logger. A
// nil argument restores the standard library logger.
func SetLogger(fn func(format string, args ...interface{})) {
	logMu.Lock()
	defer logMu.Unlock()
	if fn == nil {
		logger = func(format string, args ...interface{}) { log.Printf(format, args...) }
		return
	}
	logger = fn
}

func logf(format string, args ...interface{}) {
	logMu.Lock()
	fn := logger
	logMu.Unlock()
	fn(format, args...)
}

// MaxBlockBytes resolves the effective byte budget.
func MaxBlockBytes() int {
	if raw := strings.TrimSpace(os.Getenv(MaxBlockBytesEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMaxBlockBytes
}

// Snapshot is the raw set of facts the block is rendered from. Every field is
// optional: an empty field renders no line, so a partially known workspace
// still produces a usable block.
type Snapshot struct {
	// Workspace names the provisioned workspace (uuid or path).
	Workspace string
	// Repo is the canonical `owner/name` slug of the workspace remote.
	Repo string
	// Branch is the checked-out branch of the workspace.
	Branch string
	// HeadCommit is the abbreviated head commit.
	HeadCommit string
	// LastCommit is the one-line summary of the head commit.
	LastCommit string
	// Dirty reports uncommitted changes in the workspace.
	Dirty bool
	// TopLevelDirs is the repo map (top-level directories).
	TopLevelDirs []string
	// KeyFiles are the files a newcomer needs first (README, module files).
	KeyFiles []string
	// ToolchainHints are the language/toolchain hints of the workspace.
	ToolchainHints []string
	// TouchedPaths are the paths the conversation already looked at.
	TouchedPaths []string
}

// Block is a rendered, bounded context block.
type Block struct {
	// Text is the rendered block, already inside the byte budget.
	Text string
	// Fingerprint identifies the snapshot the block was rendered from.
	Fingerprint string
	// Bytes is len(Text).
	Bytes int
	// BudgetBytes is the budget the block was rendered against.
	BudgetBytes int
	// Truncated reports that at least one section was shortened or dropped.
	Truncated bool
	// BuiltAt is when the block was rendered.
	BuiltAt time.Time
}

// Fingerprint reduces a snapshot to the identity of the workspace state. Two
// snapshots with the same fingerprint render the same block, so the cached one
// is reused; a differing fingerprint is what invalidates the cache.
func Fingerprint(s Snapshot) string {
	parts := []string{
		strings.TrimSpace(s.Workspace),
		strings.TrimSpace(s.Repo),
		strings.TrimSpace(s.Branch),
		strings.TrimSpace(s.HeadCommit),
		strconv.FormatBool(s.Dirty),
		strconv.Itoa(len(s.TopLevelDirs)),
		strconv.Itoa(len(s.KeyFiles)),
		strconv.Itoa(len(s.ToolchainHints)),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:8])
}

// BuildBlock renders the snapshot as a bounded context block. Sections are
// emitted in priority order and stop at the byte budget; whatever does not fit
// is dropped and reported through Block.Truncated plus a log line, so the
// truncation is never silent and the size stays enforced.
func BuildBlock(s Snapshot, maxBytes int) Block {
	if maxBytes <= 0 {
		maxBytes = MaxBlockBytes()
	}
	lines := blockLines(s)
	var b strings.Builder
	b.WriteString("Workspace context (cached, do not re-derive):\n")
	truncated := false
	for i, line := range lines {
		if b.Len()+len(line)+1 > maxBytes {
			truncated = true
			lines = lines[:i]
			break
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	text := b.String()
	if truncated {
		logf("[coder_context] block truncated to %d/%d bytes (budget) for workspace %q repo=%q branch=%q (ci#1360)",
			len(text), maxBytes, s.Workspace, s.Repo, s.Branch)
	} else {
		logf("[coder_context] block built: %d/%d bytes within budget for workspace %q repo=%q (ci#1360)",
			len(text), maxBytes, s.Workspace, s.Repo)
	}
	return Block{
		Text:        text,
		Fingerprint: Fingerprint(s),
		Bytes:       len(text),
		BudgetBytes: maxBytes,
		Truncated:   truncated,
		BuiltAt:     time.Now(),
	}
}

// blockLines renders the snapshot sections in priority order: identity and git
// state first, repo map and touched paths last (they are the first to drop).
func blockLines(s Snapshot) []string {
	var lines []string
	if v := strings.TrimSpace(s.Repo); v != "" {
		lines = append(lines, "repo: "+v)
	}
	if v := strings.TrimSpace(s.Workspace); v != "" {
		lines = append(lines, "workspace: "+v)
	}
	if branch := strings.TrimSpace(s.Branch); branch != "" {
		state := "clean"
		if s.Dirty {
			state = "dirty, uncommitted changes"
		}
		head := branch
		if c := strings.TrimSpace(s.HeadCommit); c != "" {
			head = branch + " @ " + c
		}
		lines = append(lines, "branch: "+head+" ("+state+")")
	}
	if v := strings.TrimSpace(s.LastCommit); v != "" {
		lines = append(lines, "last commit: "+v)
	}
	// The git state above only describes *tracked* files. A workspace whose
	// task input is seeded as untracked files therefore renders as "clean",
	// which reasoning models have read as "the task may already be done" and
	// then ended the turn asking the user whether to proceed instead of doing
	// the requested edit (ci#1502 / ci#479). Spell the rule out once per block
	// so it costs a single stable-prefix line, not a per-turn reminder.
	lines = append(lines, gitStateNote)
	if hints := capped(s.ToolchainHints, MaxToolchainHints); len(hints) > 0 {
		lines = append(lines, "toolchain: "+strings.Join(hints, ", "))
	}
	if files := capped(s.KeyFiles, MaxKeyFiles); len(files) > 0 {
		lines = append(lines, "key files: "+strings.Join(files, ", "))
	}
	if dirs := capped(s.TopLevelDirs, MaxRepoMapEntries); len(dirs) > 0 {
		lines = append(lines, "top level: "+strings.Join(dirs, " "))
	}
	if paths := capped(s.TouchedPaths, MaxTouchedPaths); len(paths) > 0 {
		lines = append(lines, "already opened in this chat: "+strings.Join(paths, ", "))
	}
	lines = append(lines, "Do not re-read a path listed above unless you change it.")
	return lines
}

// capped trims a list to at most n non-empty entries.
func capped(values []string, n int) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		out = append(out, v)
		if len(out) == n {
			break
		}
	}
	return out
}

// Stats reports the block cache activity of one chat. It makes the "fewer
// coder_read/coder_list calls per task" measurement of ci#1360 observable:
// read calls are counted next to the blocks built and the invalidations.
type Stats struct {
	ReadCalls    int
	ListCalls    int
	GrepCalls    int
	BlocksBuilt  int
	CacheHits    int
	Invalidated  int
	WriteCalls   int
	LastModified time.Time
}

// String renders the stats as a single stable, log- and comment-friendly line.
// The umbrella (ci#1357) records this line per task so the reduction in
// coder_read/coder_list calls stays measurable.
func (s Stats) String() string {
	mod := "never"
	if !s.LastModified.IsZero() {
		mod = s.LastModified.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf(
		"reads=%d lists=%d greps=%d blocks=%d hits=%d invalidations=%d writes=%d last=%s",
		s.ReadCalls, s.ListCalls, s.GrepCalls, s.BlocksBuilt, s.CacheHits, s.Invalidated, s.WriteCalls, mod,
	)
}

type entry struct {
	block Block
	snap  Snapshot
	stats Stats
}

// Store caches one rendered block per chat and invalidates it on workspace
// change. It is safe for concurrent use.
type Store struct {
	mu      sync.Mutex
	entries map[string]*entry
}

// NewStore returns an empty cache.
func NewStore() *Store {
	return &Store{entries: map[string]*entry{}}
}

var (
	defaultMu    sync.Mutex
	defaultStore = NewStore()
)

// Default returns the process-wide block cache.
func Default() *Store {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultStore == nil {
		defaultStore = NewStore()
	}
	return defaultStore
}

// Reset drops the process-wide cache. It exists for tests.
func Reset() {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	defaultStore = NewStore()
}

// Put caches the block rendered for the snapshot and returns it together with
// a rebuilt flag: a snapshot whose fingerprint matches the cached one is reused
// (no re-render), a differing one invalidates the entry first (new commit,
// branch switch, dirty flag flipped).
func (st *Store) Put(key string, snap Snapshot, maxBytes int) (Block, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Block{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.entries == nil {
		st.entries = map[string]*entry{}
	}
	if e, ok := st.entries[key]; ok {
		if e.block.Fingerprint != "" && e.block.Fingerprint == Fingerprint(snap) {
			e.stats.CacheHits++
			e.stats.LastModified = time.Now()
			return e.block, false
		}
		if e.block.Fingerprint != "" {
			logf("[coder_context] invalidating chat %s: workspace changed (was branch=%q head=%q dirty=%t, now branch=%q head=%q dirty=%t, ci#1360)",
				key, e.snap.Branch, e.snap.HeadCommit, e.snap.Dirty, snap.Branch, snap.HeadCommit, snap.Dirty)
			e.stats.Invalidated++
		}
	}
	block := BuildBlock(snap, maxBytes)
	e, ok := st.entries[key]
	if !ok {
		e = &entry{}
		st.entries[key] = e
	}
	e.block = block
	e.snap = snap
	e.stats.BlocksBuilt++
	e.stats.LastModified = time.Now()
	return block, true
}

// Cached returns the cached block of a chat without rendering anything. A chat
// whose block was invalidated reports false, so the turn injects nothing
// instead of a stale prefix.
func (st *Store) Cached(key string) (Block, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	e, ok := st.entries[strings.TrimSpace(key)]
	if !ok || strings.TrimSpace(e.block.Text) == "" {
		return Block{}, false
	}
	e.stats.CacheHits++
	return e.block, true
}

// Invalidate drops the cached block of a chat so the next turn re-renders it.
func (st *Store) Invalidate(key, reason string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	e, ok := st.entries[key]
	if !ok {
		return
	}
	e.stats.Invalidated++
	e.block = Block{}
	e.snap = Snapshot{}
	logf("[coder_context] invalidated cached block of chat %s: %s (ci#1360)", key, reason)
}

// Snapshot returns the snapshot the cached block was rendered from.
func (st *Store) Snapshot(key string) (Snapshot, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	e, ok := st.entries[strings.TrimSpace(key)]
	if !ok {
		return Snapshot{}, false
	}
	return e.snap, true
}

// Stats returns the counters of a chat.
func (st *Store) Stats(key string) Stats {
	st.mu.Lock()
	defer st.mu.Unlock()
	if e, ok := st.entries[strings.TrimSpace(key)]; ok {
		return e.stats
	}
	return Stats{}
}

// ObserveToolCall records a coder tool call against a chat: a write or edit
// invalidates the cached block (the workspace no longer matches it), a git
// state-changing bash command invalidates it as well (branch switch, new
// commit), and a read/list/grep call only records the path it touched, so the
// next block can name it and the model need not ask again.
func (st *Store) ObserveToolCall(key, toolName string, args map[string]interface{}) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	toolName = strings.TrimSpace(toolName)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.entries == nil {
		st.entries = map[string]*entry{}
	}
	e, ok := st.entries[key]
	if !ok {
		e = &entry{}
		st.entries[key] = e
	}
	e.stats.LastModified = time.Now()
	switch toolName {
	case CoderWriteTool, CoderEditTool:
		e.stats.WriteCalls++
		e.stats.Invalidated++
		e.block = Block{}
		e.snap = Snapshot{}
		logf("[coder_context] invalidated cached block of chat %s: %s ran (ci#1360)", key, toolName)
	case CoderBashTool:
		command := stringArg(args, "command")
		if IsGitStateChangingCommand(command) {
			e.stats.WriteCalls++
			e.stats.Invalidated++
			e.block = Block{}
			e.snap = Snapshot{}
			logf("[coder_context] invalidated cached block of chat %s: git state-changing command %q (ci#1360)",
				key, firstLine(command))
		}
	case CoderReadTool:
		e.stats.ReadCalls++
		e.snap.TouchedPaths = addTouchedPath(e.snap.TouchedPaths, stringArg(args, "path"))
	case CoderListTool:
		e.stats.ListCalls++
		e.snap.TouchedPaths = addTouchedPath(e.snap.TouchedPaths, stringArg(args, "path"))
	case CoderGrepTool:
		e.stats.GrepCalls++
		e.snap.TouchedPaths = addTouchedPath(e.snap.TouchedPaths, stringArg(args, "path"))
	}
}

// addTouchedPath appends a path to the recently-touched list (most recent
// last), deduplicated and bounded.
func addTouchedPath(paths []string, path string) []string {
	path = strings.TrimSpace(path)
	if path == "" {
		return paths
	}
	out := make([]string, 0, len(paths)+1)
	for _, p := range paths {
		if p != path {
			out = append(out, p)
		}
	}
	out = append(out, path)
	if len(out) > MaxTouchedPaths {
		out = out[len(out)-MaxTouchedPaths:]
	}
	return out
}

// stringArg reads a string argument tolerant of the shapes tool calls use.
func stringArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	switch v := args[key].(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	}
	return ""
}

// IsGitStateChangingCommand reports whether a shell command can change the git
// state the block reports (branch, head commit, dirty flag), so a coder_bash
// call running it must invalidate the block.
func IsGitStateChangingCommand(command string) bool {
	command = strings.ToLower(command)
	if !strings.Contains(command, "git ") {
		return false
	}
	for _, needle := range []string{
		"git checkout", "git switch", "git commit", "git merge", "git rebase",
		"git reset", "git revert", "git cherry-pick", "git stash", "git apply",
		"git am ", "git pull", "git fetch", "git clean", "git restore",
	} {
		if strings.Contains(command, needle) {
			return true
		}
	}
	return false
}

// firstLine shortens a command for a log line.
func firstLine(command string) string {
	if idx := strings.IndexByte(command, '\n'); idx >= 0 {
		command = command[:idx]
	}
	command = strings.TrimSpace(command)
	if len(command) > 120 {
		return command[:120] + "..."
	}
	return command
}

// Inject inserts the rendered block into the stable prefix of the conversation:
// directly after the leading system messages, so it renders at the same
// position on every turn and the provider prompt cache keeps hitting. An empty
// block leaves the messages untouched.
func Inject(messages []map[string]interface{}, blockText string) []map[string]interface{} {
	blockText = strings.TrimSpace(blockText)
	if blockText == "" {
		return messages
	}
	entryMsg := map[string]interface{}{"role": "system", "content": blockText}
	if len(messages) == 0 {
		return []map[string]interface{}{entryMsg}
	}
	idx := 0
	for idx < len(messages) {
		role, _ := messages[idx]["role"].(string)
		if role != "system" {
			break
		}
		idx++
	}
	out := make([]map[string]interface{}, 0, len(messages)+1)
	out = append(out, messages[:idx]...)
	out = append(out, entryMsg)
	out = append(out, messages[idx:]...)
	return out
}

// InjectMessage returns the messages of a chat with its cached context block
// inserted into the stable prefix. It is the one call a turn needs: no cached
// block means the messages are returned unchanged.
func InjectMessage(chatKey string, messages []map[string]interface{}) []map[string]interface{} {
	block, ok := Default().Cached(chatKey)
	if !ok {
		return messages
	}
	return Inject(messages, block.Text)
}
