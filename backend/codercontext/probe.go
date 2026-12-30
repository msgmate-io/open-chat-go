package codercontext

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// probeTimeout bounds every git invocation of ProbeRoot so a hung or huge
// repository can never stall a turn.
const probeTimeout = 2 * time.Second

// probeMaxTopLevelDirs and probeMaxKeyFiles keep the snapshot cheap: the block
// is rendered from a handful of names, not from a directory walk.
const (
	probeMaxTopLevelDirs = 12
	probeMaxKeyFiles     = 8
	probeMaxTouched      = 12
)

// probeKeyFiles are the marker files that identify a repository's shape.
var probeKeyFiles = []string{
	"go.mod", "go.sum", "package.json", "Cargo.toml", "pyproject.toml",
	"requirements.txt", "Gemfile", "pom.xml", "Makefile", "Dockerfile",
	"docker-compose.yml", "README.md", "development/README.md", "DEVELOPMENT.md",
}

// probeSkipDirs never contribute to the repository map.
var probeSkipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true,
	"target": true, "__pycache__": true,
}

// ProbeRoot materialises the snapshot of the workspace at root: repository map,
// current branch, dirty state, last commit and toolchain hints. It is best
// effort by design - every probe degrades to an empty field instead of failing
// a turn - so it never returns an error and never panics on a missing git
// binary, a bare sandbox directory or a non-repository.
func ProbeRoot(root string) Snapshot {
	root = strings.TrimSpace(root)
	snap := Snapshot{}
	if root == "" {
		return snap
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return snap
	}
	snap.Workspace = filepath.Base(root)

	snap.Repo = repoSlug(probeGit(root, "config", "--get", "remote.origin.url"))
	snap.Branch = probeGit(root, "rev-parse", "--abbrev-ref", "HEAD")
	if head := probeGit(root, "rev-parse", "--short", "HEAD"); head != "" {
		snap.HeadCommit = head
		snap.LastCommit = probeGit(root, "log", "-1", "--format=%s")
	}
	if probeGit(root, "status", "--porcelain") != "" {
		snap.Dirty = true
	}

	snap.TopLevelDirs = probeTopLevelDirs(root)
	snap.KeyFiles = probePresentKeyFiles(root)
	snap.ToolchainHints = probeToolchainHints(root, snap.KeyFiles)
	return snap
}

// Materialise probes the workspace, renders the bounded context block and logs
// the enforced size, so a workspace bind emits the block once and later turns
// can reuse it from the store. A non-positive maxBytes falls back to the
// configured budget.
func Materialise(root string, maxBytes int) (Snapshot, Block) {
	snap := ProbeRoot(root)
	if maxBytes <= 0 {
		maxBytes = MaxBlockBytes()
	}
	block := BuildBlock(snap, maxBytes)
	log.Printf("codercontext: materialised block workspace=%q bytes=%d budget=%d truncated=%v",
		snap.Workspace, block.Bytes, maxBytes, block.Truncated)
	return snap, block
}

// MaterialiseWithStore is Materialise plus caching: the rendered block is
// stored under key so later turns reuse it instead of re-reading the
// repository, and a new commit or a dirty-tree change rebuilds it.
func MaterialiseWithStore(st *Store, key, root string, maxBytes int) (Block, bool) {
	if st == nil {
		st = Default()
	}
	snap := ProbeRoot(root)
	if maxBytes <= 0 {
		maxBytes = MaxBlockBytes()
	}
	block, rebuilt := st.Put(key, snap, maxBytes)
	log.Printf("codercontext: workspace=%q key=%q bytes=%d budget=%d truncated=%v rebuilt=%v",
		snap.Workspace, key, block.Bytes, maxBytes, block.Truncated, rebuilt)
	return block, rebuilt
}

// probeGit runs one git command rooted at dir and returns its trimmed first
// line, or "" when git is missing, slow or the directory is not a repository.
func probeGit(dir string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	full := append([]string{"-C", dir}, args...)
	out, err := exec.CommandContext(ctx, "git", full...).Output()
	if err != nil {
		return ""
	}
	return clip(strings.TrimSpace(string(out)), 160)
}

// repoSlug reduces a remote URL to its owner/repo form.
func repoSlug(remote string) string {
	remote = strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	if remote == "" {
		return ""
	}
	if i := strings.Index(remote, "://"); i >= 0 {
		remote = remote[i+3:]
		if j := strings.Index(remote, "@"); j >= 0 && j < strings.Index(remote, "/") {
			remote = remote[j+1:]
		}
		if k := strings.Index(remote, "/"); k >= 0 {
			remote = remote[k+1:]
		}
	} else if i := strings.Index(remote, ":"); i >= 0 {
		remote = remote[i+1:]
	}
	parts := strings.Split(strings.Trim(remote, "/"), "/")
	if len(parts) < 2 {
		return clip(strings.Join(parts, "/"), 80)
	}
	return clip(strings.Join(parts[len(parts)-2:], "/"), 80)
}

// probeTopLevelDirs lists the top-level directories that make up the repo map.
func probeTopLevelDirs(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	dirs := make([]string, 0, probeMaxTopLevelDirs)
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || probeSkipDirs[name] {
			continue
		}
		dirs = append(dirs, name)
		if len(dirs) == probeMaxTopLevelDirs {
			break
		}
	}
	return dirs
}

// probePresentKeyFiles keeps the marker files that actually exist at the root.
func probePresentKeyFiles(root string) []string {
	files := make([]string, 0, probeMaxKeyFiles)
	for _, name := range probeKeyFiles {
		if len(files) == probeMaxKeyFiles {
			break
		}
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && !info.IsDir() {
			files = append(files, name)
		}
	}
	return files
}

// probeToolchainHints derives the language/build hints from the marker files.
func probeToolchainHints(root string, keyFiles []string) []string {
	have := map[string]bool{}
	for _, f := range keyFiles {
		have[f] = true
	}
	order := []struct{ file, hint string }{
		{"go.mod", "go"},
		{"package.json", "node"},
		{"Cargo.toml", "rust"},
		{"pyproject.toml", "python"},
		{"requirements.txt", "python"},
		{"Gemfile", "ruby"},
		{"pom.xml", "java"},
		{"Makefile", "make"},
		{"Dockerfile", "docker"},
	}
	hints := make([]string, 0, 6)
	for _, o := range order {
		if have[o.file] && len(hints) < 6 {
			hints = append(hints, o.hint)
		}
	}
	if info, err := os.Stat(filepath.Join(root, ".github", "workflows")); err == nil && info.IsDir() {
		hints = append(hints, "ci:github")
	}
	return hints
}

// clip bounds a probe value so a pathological remote or commit subject can
// never eat the block budget.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
