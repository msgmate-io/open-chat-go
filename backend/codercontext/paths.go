package codercontext

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// ResolvePath normalises an agent-supplied path against the workspace root
// (ci#1667). Coder traces show the same two failures over and over:
// "path is outside the workspace root" and "find: backend/x: No such file or
// directory" - caused by absolute sandbox paths, a doubled root prefix, or a
// guessed module name. ResolvePath never returns a bare failure: it returns a
// workspace-relative path plus, when a request cannot be honoured, a hint that
// names the closest tracked candidate so the agent can self-correct in the same
// turn instead of retrying blind.
//
// The returned path is always relative to the workspace root with the clone
// root prefix stripped, so it can be handed to coder_read/coder_list/coder_grep
// unchanged.
func ResolvePath(root, requested string, tracked []string) (resolved string, hint string, ok bool) {
	root = strings.Trim(strings.TrimSpace(root), "/")
	inv := ResolveInventory(root, tracked)
	req := strings.TrimSpace(requested)
	if req == "" || req == "." || req == "/" {
		return "", "", true
	}
	clean := path.Clean(strings.ReplaceAll(req, "\\", "/"))

	// Strip the clone-root prefix, however often it (or the sandbox prefix in
	// front of it) was echoed by the agent.
	if root != "" {
		for {
			trimmed := strings.TrimPrefix(strings.TrimPrefix(clean, "/"), root+"/")
			if trimmed != strings.TrimPrefix(clean, "/") {
				clean = trimmed
				continue
			}
			if idx := strings.LastIndex(clean, "/"+root+"/"); idx >= 0 {
				clean = clean[idx+len(root)+2:]
				continue
			}
			break
		}
	}
	clean = strings.TrimPrefix(clean, "./")
	if clean == "" || clean == "." {
		return "", "", true
	}
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", fmt.Sprintf("%q escapes the workspace root; all paths are workspace-relative (eg %s)", requested, ctxpExamplePaths(inv, root)), false
	}
	if len(inv) == 0 {
		return clean, "", true
	}
	if ctxpInventoryHas(inv, clean) {
		return clean, "", true
	}
	// An absolute path whose root prefix was unknown: keep the longest suffix
	// that does exist in the inventory.
	parts := strings.Split(clean, "/")
	for i := 1; i < len(parts); i++ {
		if cand := strings.Join(parts[i:], "/"); ctxpInventoryHas(inv, cand) {
			return cand, fmt.Sprintf("%q resolved to the tracked path %q", requested, cand), true
		}
	}
	if best, score := ctxpClosest(inv, clean); score > 0 {
		return clean, fmt.Sprintf("%q is not a tracked path (repository root %s); did you mean %q?", requested, ctxpRootOr(root), best), false
	}
	return clean, fmt.Sprintf("%q is not in the tracked inventory (repository root %s); start from %s", requested, ctxpRootOr(root), ctxpExamplePaths(inv, root)), false
}

// ResolveInventory normalises a tracked-file inventory into paths relative to
// the workspace root with the clone-root prefix stripped, so an inventory from
// `git ls-files` and one from the workspace walker compare equal.
func ResolveInventory(root string, tracked []string) []string {
	root = strings.Trim(strings.TrimSpace(root), "/")
	out := make([]string, 0, len(tracked))
	for _, raw := range tracked {
		clean := ctxpNormaliseRequest(raw)
		if clean == "" {
			continue
		}
		if root != "" {
			clean = strings.TrimPrefix(clean, root+"/")
		}
		if clean == "" {
			continue
		}
		out = append(out, clean)
	}
	return ctxpNormaliseFiles(out)
}

// ExamplePaths renders up to n representative tracked paths, so an error can
// tell the agent what a correct path looks like.
func ExamplePaths(tracked []string, n int) string {
	files := ResolveInventory("", tracked)
	if len(files) == 0 || n <= 0 {
		return "the repository root"
	}
	return strings.Join(ctxpCap(files, n), ", ")
}

func ctxpRootOr(root string) string {
	if root == "" {
		return "the workspace root"
	}
	return root
}

func ctxpExamplePaths(inv []string, root string) string {
	if len(inv) > 0 {
		n := 2
		if len(inv) < n {
			n = len(inv)
		}
		return strings.Join(inv[:n], ", ")
	}
	return ctxpRootOr(root)
}

func ctxpInventoryHas(inv []string, p string) bool {
	idx := sort.SearchStrings(inv, p)
	if idx < len(inv) && inv[idx] == p {
		return true
	}
	// Directories are prefixes of their entries.
	if idx > 0 && strings.HasPrefix(inv[idx-1], p+"/") {
		return true
	}
	if idx < len(inv) && strings.HasPrefix(inv[idx], p+"/") {
		return true
	}
	return false
}

// ctxpClosest returns the tracked path that shares the most leading and
// trailing path segments with want, plus its score.
func ctxpClosest(inv []string, want string) (string, int) {
	best, bestScore := "", 0
	wantParts := strings.Split(want, "/")
	// SearchStrings ordering makes the tie-break (smallest path) stable.
	for _, f := range inv {
		parts := strings.Split(f, "/")
		score := 0
		for i := 0; i < len(wantParts) && i < len(parts); i++ {
			if wantParts[i] != parts[i] {
				break
			}
			score++
		}
		for i := 1; i <= len(wantParts) && i <= len(parts); i++ {
			if wantParts[len(wantParts)-i] != parts[len(parts)-i] {
				break
			}
			score += 2
		}
		if score > bestScore {
			best, bestScore = f, score
		}
	}
	return best, bestScore
}

// CallKind classifies a recorded coder tool call, which is how context-tool
// adoption and the exploratory-call count per ticket become measurable.
type CallKind int

const (
	// CallContext is the automatic repository-context tool.
	CallContext CallKind = iota
	// CallExploratory is a blind sweep (list/glob/grep) before a concrete read.
	CallExploratory
	// CallTargeted is a direct read/edit/write call on a known path.
	CallTargeted
	// CallOther is anything else.
	CallOther
)

// ClassifyCall maps a tool name to its CallKind.
func ClassifyCall(name string) CallKind {
	switch strings.TrimSpace(name) {
	case "coder_context", "coder_repo_context", "coder_workspace":
		return CallContext
	case "coder_list", "coder_glob", "coder_grep":
		return CallExploratory
	case "coder_read", "coder_edit", "coder_write", "coder_bash", "coder_git":
		return CallTargeted
	default:
		return CallOther
	}
}

// CallKindName is the stable telemetry label of a CallKind.
func CallKindName(k CallKind) string {
	switch k {
	case CallContext:
		return "context"
	case CallExploratory:
		return "exploratory"
	case CallTargeted:
		return "targeted"
	default:
		return "other"
	}
}

// Adoption summarises how one interaction used its context.
type Adoption struct {
	// Calls is the total number of recorded tool calls.
	Calls int
	// Context is the number of context-tool calls.
	Context int
	// Exploratory is the number of list/glob/grep calls.
	Exploratory int
	// FirstCall is the kind of the first recorded call.
	FirstCall CallKind
	// ExploratoryBeforeRead counts exploratory calls that happened before the
	// first read/edit/write of a concrete file.
	ExploratoryBeforeRead int
}

// Used reports whether the interaction actually reached for the context tool.
func (a Adoption) Used() bool { return a.Context > 0 }

// String renders the single telemetry line of an interaction.
func (a Adoption) String() string {
	return fmt.Sprintf("context_calls=%d exploratory_calls=%d exploratory_before_first_read=%d first_call=%s calls=%d",
		a.Context, a.Exploratory, a.ExploratoryBeforeRead, CallKindName(a.FirstCall), a.Calls)
}

// MeasureAdoption classifies a recorded tool-call sequence.
func MeasureAdoption(calls []string) Adoption {
	a := Adoption{Calls: len(calls)}
	touchedFile := false
	for i, name := range calls {
		kind := ClassifyCall(name)
		if i == 0 {
			a.FirstCall = kind
		}
		switch kind {
		case CallContext:
			a.Context++
		case CallExploratory:
			a.Exploratory++
			if !touchedFile {
				a.ExploratoryBeforeRead++
			}
		case CallTargeted:
			switch name {
			case "coder_read", "coder_edit", "coder_write":
				touchedFile = true
			}
		}
	}
	return a
}
