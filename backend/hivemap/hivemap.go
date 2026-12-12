// Package hivemap provides the cached repo-map retrieval primitives that back
// the hive-mind tools (`hive_repo_map`, `hive_symbol_lookup`,
// `hive_file_digest`). The index is built once per (workspace, commit)
// signature and reused, so a coder chat can orient itself without re-reading
// whole files. Responses are byte-capped and carry a stable hash so a repeated
// identical lookup is answered from a digest instead of the full payload.
//
// See docs/hive-retrieval.md for when to use these over `coder_read`.
package hivemap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// DefaultByteCap bounds a single hive tool response.
const DefaultByteCap = 4096

// maxIndexedFiles bounds a single index build.
var maxIndexedFiles = 20000

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".venv": true, "__pycache__": true, ".integrations": true,
}

// FileEntry is the bounded per-file summary kept in the index.
type FileEntry struct {
	Path  string   `json:"path"`
	Lines int      `json:"lines"`
	Bytes int      `json:"bytes"`
	Hash  string   `json:"hash"`
	Funcs []string `json:"functions,omitempty"`
	Types []string `json:"types,omitempty"`
}

// Symbol is one declaration location.
type Symbol struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Path string `json:"path"`
	Line int    `json:"line"`
}

// Index is the cached structural view of one workspace revision.
type Index struct {
	Workspace string
	Signature string
	Files     []FileEntry
	Symbols   map[string][]Symbol
}

// Cache holds indexes keyed by (workspace root, commit signature) so a chat
// never rebuilds per call.
type Cache struct {
	mu      sync.Mutex
	entries map[string]*Index
	builds  int64
	hits    int64
}

// NewCache returns an empty index cache.
func NewCache() *Cache { return &Cache{entries: map[string]*Index{}} }

// Stats reports how many index builds happened versus cache hits.
func (c *Cache) Stats() (builds, hits int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.builds, c.hits
}

// Get returns the cached index for root and signature, building it once if
// needed. Concurrent callers share a single build per signature.
func (c *Cache) Get(root, signature string) (*Index, error) {
	key := root + "\x00" + signature
	c.mu.Lock()
	if idx, ok := c.entries[key]; ok {
		c.hits++
		c.mu.Unlock()
		return idx, nil
	}
	c.mu.Unlock()

	idx, err := BuildIndex(root, signature)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if existing, ok := c.entries[key]; ok { // lost the race: keep one copy
		c.hits++
		c.mu.Unlock()
		return existing, nil
	}
	c.entries[key] = idx
	c.builds++
	c.mu.Unlock()
	return idx, nil
}

// Signature is a cheap revision marker for root: the git HEAD commit when the
// workspace is a checkout, otherwise a hash of the top-level entry list.
func Signature(root string) string {
	if sha := gitHead(root); sha != "" {
		return "git:" + sha
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "unknown"
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
	return "dir:" + hex.EncodeToString(sum[:])[:12]
}

func gitHead(root string) string {
	raw, err := os.ReadFile(filepath.Join(root, ".git", "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(head, "ref: ") {
		return head
	}
	ref := strings.TrimSpace(strings.TrimPrefix(head, "ref: "))
	sha, err := os.ReadFile(filepath.Join(root, ".git", filepath.FromSlash(ref)))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(sha))
}

// BuildIndex walks root once and indexes every source file it can parse.
func BuildIndex(root, signature string) (*Index, error) {
	idx := &Index{Workspace: filepath.Base(root), Signature: signature, Symbols: map[string][]Symbol{}}
	var paths []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries never fail the whole build
		}
		if d.IsDir() {
			if path != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(paths) >= maxIndexedFiles {
			return filepath.SkipAll
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", root, err)
	}
	sort.Strings(paths)

	for _, rel := range paths {
		entry, syms, ok := indexFile(root, rel)
		if !ok {
			continue
		}
		idx.Files = append(idx.Files, entry)
		for _, s := range syms {
			idx.Symbols[s.Name] = append(idx.Symbols[s.Name], s)
		}
	}
	return idx, nil
}

func indexFile(root, rel string) (FileEntry, []Symbol, bool) {
	abs := filepath.Join(root, rel)
	info, err := os.Stat(abs)
	if err != nil || info.Size() > 2<<20 {
		return FileEntry{}, nil, false
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return FileEntry{}, nil, false
	}
	sum := sha256.Sum256(data)
	entry := FileEntry{
		Path:  filepath.ToSlash(rel),
		Lines: strings.Count(string(data), "\n") + 1,
		Bytes: len(data),
		Hash:  hex.EncodeToString(sum[:])[:12],
	}
	if !strings.HasSuffix(rel, ".go") {
		return entry, nil, true
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, abs, data, parser.SkipObjectResolution)
	if err != nil {
		return entry, nil, true
	}
	var syms []Symbol
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				if recv := receiverName(d.Recv.List[0].Type); recv != "" {
					name = recv + "." + name
				}
			}
			entry.Funcs = append(entry.Funcs, name)
			syms = append(syms, Symbol{Name: name, Kind: "func", Path: entry.Path, Line: fset.Position(d.Pos()).Line})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					entry.Types = append(entry.Types, ts.Name.Name)
					syms = append(syms, Symbol{Name: ts.Name.Name, Kind: "type", Path: entry.Path, Line: fset.Position(ts.Pos()).Line})
				}
			}
		}
	}
	// Also record short names so `hive_symbol_lookup Foo` finds methods too.
	for _, s := range syms {
		if i := strings.LastIndex(s.Name, "."); i > 0 {
			short := s.Name[i+1:]
			idxAlias := Symbol{Name: short, Kind: s.Kind, Path: s.Path, Line: s.Line}
			syms = append(syms, idxAlias)
		}
	}
	return entry, syms, true
}

func receiverName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return receiverName(t.X)
	case *ast.IndexExpr:
		return receiverName(t.X)
	}
	return ""
}

// capBytes truncates payload to limit bytes on a line boundary.
func capBytes(payload string, limit int) string {
	if limit <= 0 {
		limit = DefaultByteCap
	}
	if len(payload) <= limit {
		return payload
	}
	cut := payload[:limit]
	if i := strings.LastIndex(cut, "\n"); i > 0 {
		cut = cut[:i]
	}
	omitted := len(payload) - len(cut)
	return fmt.Sprintf("%s\n... (+%d bytes omitted; narrow the query or raise `limit`)", cut, omitted)
}

func payloadHash(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return "sha256:" + hex.EncodeToString(sum[:])[:16]
}

// digestCache remembers response hashes so identical repeat lookups stay cheap.
type digestCache struct {
	mu   sync.Mutex
	seen map[string]string
}

func (d *digestCache) wrap(key, payload string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = map[string]string{}
	}
	hash := payloadHash(key + "\x00" + payload)
	if prev, ok := d.seen[key]; ok && prev == hash {
		return fmt.Sprintf("{\"digest\":%q,\"repeat\":true,\"note\":\"identical result already returned in this chat; payload not re-sent\"}", hash)
	}
	d.seen[key] = hash
	return fmt.Sprintf("{\"digest\":%q,\"data\":%q}", hash, payload)
}

var (
	defaultCache   = NewCache()
	defaultDigests = &digestCache{}
)

// ResetCaches drops the process-wide caches (tests only).
func ResetCaches() { defaultCache = NewCache(); defaultDigests = &digestCache{} }

// IndexStats exposes the process-wide cache counters.
func IndexStats() (builds, hits int64) { return defaultCache.Stats() }
