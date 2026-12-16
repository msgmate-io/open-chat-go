package codercontext

import (
	"path"
	"sort"
	"strings"
)

// Context-packet caps (ci#1667). The packet is the seed a coder interaction
// starts from, not the repository, so every list is short by construction.
const (
	// MaxPacketBytes is the default byte budget of a rendered packet.
	MaxPacketBytes = 1800
	// MaxPacketModules is the number of modules the packet names.
	MaxPacketModules = 6
	// MaxPacketFilesPerModule is the number of files the packet names per module.
	MaxPacketFilesPerModule = 3
	// MaxPacketPRLinks is the number of related PR links the packet carries.
	MaxPacketPRLinks = 5
)

// PacketInput is the raw material of a context packet: what the ticket says and
// what the workspace actually contains.
type PacketInput struct {
	// TicketTitle is the chat/ticket headline the packet opens with.
	TicketTitle string
	// RepoRoot is the workspace-relative clone root (eg "open-chat-go").
	RepoRoot string
	// ModuleHints are the paths the ticket names (touched modules).
	ModuleHints []string
	// TrackedFiles is the repository inventory, workspace-relative.
	TrackedFiles []string
	// RelatedPRs are the PR/MR links already attached to the ticket.
	RelatedPRs []string
	// MaxBytes overrides MaxPacketBytes when positive.
	MaxBytes int
}

// Packet is a rendered, bounded context seed. It is what turns the first turn
// of an interaction from "list the repository" into "read these three files".
type Packet struct {
	// Text is the rendered packet, never longer than the requested budget.
	Text string
	// Modules are the ranked module keys the packet points at.
	Modules []string
	// Files are the files the packet tells the agent to read first.
	Files []string
	// Bytes is the rendered size in bytes.
	Bytes int
	// Truncated reports whether the budget clipped the packet.
	Truncated bool
}

// BuildContextPacket renders the bounded context packet of an interaction.
//
// The rendering is deterministic: the same input always produces the same
// packet, which keeps the cached prefix of a conversation stable.
func BuildContextPacket(in PacketInput) Packet {
	root := strings.Trim(strings.TrimSpace(in.RepoRoot), "/")
	files := ctxpNormaliseFiles(in.TrackedFiles)
	modules := RankModules(files, in.ModuleHints)
	chosen := ctxpPickFiles(files, modules)

	var b strings.Builder
	if root != "" {
		b.WriteString("context packet: repo " + root + " (all paths are workspace-relative, never absolute)\n")
	} else {
		b.WriteString("context packet: workspace (all paths are workspace-relative, never absolute)\n")
	}
	if title := ctxpSquash(in.TicketTitle); title != "" {
		b.WriteString("ticket: " + title + "\n")
	}
	if len(modules) > 0 {
		b.WriteString("touched modules: " + strings.Join(modules, ", ") + "\n")
	}
	if len(chosen) > 0 {
		b.WriteString("start here (coder_read these first, before any coder_glob/coder_grep):\n")
		for _, f := range chosen {
			b.WriteString("  - " + f + "\n")
		}
	}
	if links := ctxpCap(ctxpDedupe(in.RelatedPRs), MaxPacketPRLinks); len(links) > 0 {
		b.WriteString("related PRs: " + strings.Join(links, " ") + "\n")
	}
	b.WriteString("guidance: start from the files above; use coder_glob/coder_grep/coder_list only to fill a specific gap.\n")

	text := b.String()
	truncated := false
	if limit := ctxpBudget(in.MaxBytes); len(text) > limit {
		text = ctxpClip(text, limit)
		truncated = true
	}
	return Packet{Text: text, Modules: modules, Files: chosen, Bytes: len(text), Truncated: truncated}
}

// RankModules orders the modules of a file inventory: modules the ticket hints
// at first, then the ones with the most tracked files, then by name.
func RankModules(files, hints []string) []string {
	counts := make(map[string]int, len(files))
	for _, f := range files {
		counts[ModuleKeyOf(f)]++
	}
	scored := make([]string, 0, len(counts))
	for mod := range counts {
		scored = append(scored, mod)
	}
	normHints := make([]string, 0, len(hints))
	for _, h := range hints {
		if clean := ctxpNormaliseRequest(h); clean != "" {
			normHints = append(normHints, clean)
		}
	}
	score := func(mod string) int {
		best := 0
		for _, h := range normHints {
			switch {
			case h == mod || strings.HasPrefix(h, mod+"/"):
				if best < 3 {
					best = 3
				}
			case strings.HasPrefix(mod, h+"/") || strings.Contains(mod, h):
				if best < 2 {
					best = 2
				}
			}
		}
		return best
	}
	sort.SliceStable(scored, func(i, j int) bool {
		si, sj := score(scored[i]), score(scored[j])
		if si != sj {
			return si > sj
		}
		if counts[scored[i]] != counts[scored[j]] {
			return counts[scored[i]] > counts[scored[j]]
		}
		return scored[i] < scored[j]
	})
	return ctxpCap(scored, MaxPacketModules)
}

// ModuleKeyOf is the module key of a tracked file: its first two path
// segments when it is deep enough, otherwise the file itself.
func ModuleKeyOf(file string) string {
	parts := strings.Split(strings.TrimSpace(file), "/")
	if len(parts) >= 3 {
		return parts[0] + "/" + parts[1]
	}
	return strings.Join(parts, "/")
}

func ctxpPickFiles(files, modules []string) []string {
	byModule := make(map[string][]string, len(modules))
	for _, f := range files {
		mod := ModuleKeyOf(f)
		byModule[mod] = append(byModule[mod], f)
	}
	out := make([]string, 0, len(modules)*MaxPacketFilesPerModule)
	for _, mod := range modules {
		entries := append([]string(nil), byModule[mod]...)
		base := path.Base(mod)
		sort.SliceStable(entries, func(i, j int) bool {
			pi, pj := ctxpFilePriority(entries[i], base), ctxpFilePriority(entries[j], base)
			if pi != pj {
				return pi < pj
			}
			return entries[i] < entries[j]
		})
		out = append(out, ctxpCap(entries, MaxPacketFilesPerModule)...)
	}
	return out
}

// ctxpFilePriority ranks a file inside its module: the module's own entry point
// first, then other sources, then non-Go files, then tests.
func ctxpFilePriority(file, moduleBase string) int {
	switch {
	case strings.HasSuffix(file, "_test.go") || strings.Contains(file, "_test."):
		return 3
	case path.Base(file) == moduleBase+".go":
		return 0
	case strings.HasSuffix(file, ".go"):
		return 1
	default:
		return 2
	}
}

func ctxpNormaliseFiles(files []string) []string {
	out := make([]string, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, raw := range files {
		clean := ctxpNormaliseRequest(raw)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

func ctxpNormaliseRequest(p string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(p), "./")
	if clean == "" || clean == "." {
		return ""
	}
	clean = strings.TrimPrefix(path.Clean(clean), "/")
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func ctxpBudget(override int) int {
	if override > 0 {
		return override
	}
	return MaxPacketBytes
}

func ctxpClip(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		if b.Len()+len(line) > limit {
			break
		}
		b.WriteString(line)
	}
	if b.Len() == 0 {
		cut := limit
		if cut > len(text) {
			cut = len(text)
		}
		return text[:cut]
	}
	return b.String()
}

func ctxpSquash(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func ctxpDedupe(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func ctxpCap(in []string, max int) []string {
	if max <= 0 || len(in) <= max {
		return in
	}
	return in[:max]
}
