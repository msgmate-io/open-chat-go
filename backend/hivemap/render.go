package hivemap

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Load builds (or reuses) the cached index of root for its current revision
// signature. The expensive walk happens once per (root, commit); every later
// lookup is a cache hit - that is what lets a coder chat orient itself without
// re-reading files.
func Load(root string) (*Index, error) {
	return defaultCache.Get(root, Signature(root))
}

// Lookup is Load with an explicit signature; callers that already resolved the
// revision (a workspace bind or a commit change) pass it to avoid the stat.
func Lookup(root, signature string) (*Index, error) {
	if signature == "" {
		signature = Signature(root)
	}
	return defaultCache.Get(root, signature)
}

// Cap bounds a rendered payload to limit bytes (DefaultByteCap when limit <= 0)
// on a line boundary and appends an omission marker.
func Cap(payload string, limit int) string { return capBytes(payload, limit) }

// DigestLenient wraps payload with its stable hash and returns only the digest
// for a byte-identical repeat within the same process. key scopes the repeat
// detection (e.g. "repo_map:<workspace>" or "file_digest:<path>").
func DigestLenient(key, payload string) string { return defaultDigests.wrap(key, payload) }

// RenderRepoMap renders a bounded orientation map: directories with file counts,
// the largest files and (for a query) the matching paths. Nothing here is a file
// body, so it is far cheaper than reading the tree.
func RenderRepoMap(idx *Index, query string, limit int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workspace: %s\nrevision: %s\nindexed_files: %d\n",
		idx.Workspace, idx.Signature, len(idx.Files))

	dirs := map[string]int{}
	var biggest []FileEntry
	query = strings.ToLower(strings.TrimSpace(query))
	var matches []string
	totalBytes := 0
	for _, f := range idx.Files {
		dir := filepath.ToSlash(filepath.Dir(f.Path))
		dirs[dir]++
		totalBytes += f.Bytes
		biggest = append(biggest, f)
		if query != "" && strings.Contains(strings.ToLower(f.Path), query) {
			matches = append(matches, fmt.Sprintf("  %s (%d lines, %s)", f.Path, f.Lines, f.Hash))
		}
	}
	fmt.Fprintf(&b, "indexed_bytes: %d\n\n", totalBytes)

	if len(matches) > 0 {
		fmt.Fprintf(&b, "matching_paths (%d):\n%s\n\n", len(matches), strings.Join(matches, "\n"))
	}

	names := make([]string, 0, len(dirs))
	for dir := range dirs {
		names = append(names, dir)
	}
	sort.Slice(names, func(i, j int) bool {
		if dirs[names[i]] != dirs[names[j]] {
			return dirs[names[i]] > dirs[names[j]]
		}
		return names[i] < names[j]
	})
	b.WriteString("directories (file count):\n")
	for _, dir := range names {
		fmt.Fprintf(&b, "  %s/ (%d)\n", dir, dirs[dir])
	}

	sort.Slice(biggest, func(i, j int) bool { return biggest[i].Bytes > biggest[j].Bytes })
	if len(biggest) > 8 {
		biggest = biggest[:8]
	}
	b.WriteString("\nlargest_files:\n")
	for _, f := range biggest {
		fmt.Fprintf(&b, "  %s (%d lines, %d bytes)\n", f.Path, f.Lines, f.Bytes)
	}
	b.WriteString("\nnext: hive_symbol_lookup(name) or hive_file_digest(path); use coder_read only for a body you must edit.")
	return Cap(b.String(), limit)
}

// RenderSymbolLookup renders every indexed declaration matching name (case
// insensitive, substring match, methods also match their short name).
func RenderSymbolLookup(idx *Index, name string, limit int) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return Cap("error: `name` is required", limit)
	}
	type hit struct {
		sym Symbol
	}
	var hits []hit
	for key, syms := range idx.Symbols {
		if !strings.Contains(strings.ToLower(key), name) {
			continue
		}
		for _, s := range syms {
			hits = append(hits, hit{sym: s})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].sym.Path != hits[j].sym.Path {
			return hits[i].sym.Path < hits[j].sym.Path
		}
		return hits[i].sym.Line < hits[j].sym.Line
	})
	if len(hits) == 0 {
		return Cap(fmt.Sprintf("no indexed declaration matches %q in %s (revision %s); scan source files with coder_glob/coder_grep",
			name, idx.Workspace, idx.Signature), limit)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "workspace: %s\nrevision: %s\nmatches: %d\n", idx.Workspace, idx.Signature, len(hits))
	for _, h := range hits {
		fmt.Fprintf(&b, "  %s %s:%d\n", h.sym.Kind, h.sym.Path, h.sym.Line)
	}
	b.WriteString("\nnext: hive_file_digest(path) for the declaring file; coder_read only the lines you must change.")
	return Cap(b.String(), limit)
}

var (
	lastSeenMu sync.Mutex
	lastSeen   = map[string]string{}
)

// RenderFileDigest renders the bounded summary of one indexed file plus its
// content hash and whether the content changed since the previous digest of that
// path (the cheap "recent diff" signal a repeated lookup needs).
func RenderFileDigest(root string, idx *Index, path string, limit int) string {
	path = strings.TrimSpace(path)
	clean := filepath.ToSlash(filepath.Clean(path))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") {
		return Cap("error: `path` must be a workspace-relative file path", limit)
	}
	var entry *FileEntry
	for i := range idx.Files {
		if idx.Files[i].Path == clean {
			entry = &idx.Files[i]
			break
		}
	}
	if entry == nil {
		return Cap(fmt.Sprintf("no indexed file %q in %s (revision %s); use hive_repo_map(query) to find the path",
			clean, idx.Workspace, idx.Signature), limit)
	}

	lastSeenMu.Lock()
	previous, seen := lastSeen[clean]
	lastSeen[clean] = entry.Hash
	lastSeenMu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "path: %s\ncontent_hash: %s\nlines: %d\nbytes: %d\n",
		entry.Path, entry.Hash, entry.Lines, entry.Bytes)
	if seen {
		if previous == entry.Hash {
			b.WriteString("changed_since_last_digest: false\n")
		} else {
			fmt.Fprintf(&b, "changed_since_last_digest: true (was %s)\n", previous)
		}
	} else {
		b.WriteString("changed_since_last_digest: unknown (first digest in this process)\n")
	}
	if len(entry.Types) > 0 {
		fmt.Fprintf(&b, "types: %s\n", strings.Join(entry.Types, ", "))
	}
	if len(entry.Funcs) > 0 {
		fmt.Fprintf(&b, "functions: %s\n", strings.Join(entry.Funcs, ", "))
	}
	b.WriteString("\nnext: call coder_read with offset/limit for the lines you must edit; the hash tells you whether a previous read is still valid.")
	return Cap(b.String(), limit)
}
