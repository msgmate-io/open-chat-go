package codercontext

import (
	"strings"
	"testing"
)

func packetTestInventory() []string {
	return []string{
		"backend/api/msgmate/coder_context_bind.go",
		"backend/api/msgmate/coder_context_bind_test.go",
		"backend/codercontext/bind.go",
		"backend/codercontext/context.go",
		"backend/codercontext/context_test.go",
		"backend/codercontext/packet.go",
		"frontend/src/app/chat/chat.component.ts",
		"docs/DEVELOPMENT.md",
	}
}

func TestBuildContextPacketSeedsBoundedContext(t *testing.T) {
	p := BuildContextPacket(PacketInput{
		TicketTitle:  "perf(context):   make the automatic git repository context tool useful",
		RepoRoot:     "open-chat-go",
		ModuleHints:  []string{"backend/codercontext"},
		TrackedFiles: packetTestInventory(),
		RelatedPRs:   []string{"https://git.msgmate.io/open-chat/open-chat-go/pulls/42", "https://git.msgmate.io/open-chat/open-chat-go/pulls/42"},
		MaxBytes:     1200,
	})
	if p.Bytes > 1200 {
		t.Fatalf("packet exceeds budget: %d bytes", p.Bytes)
	}
	for _, want := range []string{
		"context packet: repo open-chat-go",
		"ticket: perf(context): make the automatic git repository context tool useful",
		"touched modules: backend/codercontext",
		"start here (coder_read these first",
		"related PRs:",
	} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("packet misses %q:\n%s", want, p.Text)
		}
	}
	// The hinted module wins and the entry point is listed before its tests.
	if len(p.Modules) == 0 || p.Modules[0] != "backend/codercontext" {
		t.Fatalf("hinted module not ranked first: %v", p.Modules)
	}
	if len(p.Files) == 0 || !strings.HasPrefix(p.Files[0], "backend/codercontext/") ||
		strings.HasSuffix(p.Files[0], "_test.go") {
		t.Fatalf("hinted module files not first and tests not deferred: %v", p.Files)
	}
	// Duplicate PR links are collapsed.
	if strings.Count(p.Text, "pulls/42") != 1 {
		t.Fatalf("duplicate PR link not deduped:\n%s", p.Text)
	}
	// Deterministic: the same input renders the same packet.
	if again := BuildContextPacket(PacketInput{
		TicketTitle:  "perf(context):   make the automatic git repository context tool useful",
		RepoRoot:     "open-chat-go",
		ModuleHints:  []string{"backend/codercontext"},
		TrackedFiles: packetTestInventory(),
		RelatedPRs:   []string{"https://git.msgmate.io/open-chat/open-chat-go/pulls/42", "https://git.msgmate.io/open-chat/open-chat-go/pulls/42"},
		MaxBytes:     1200,
	}); again.Text != p.Text {
		t.Fatal("packet rendering is not deterministic")
	}
}

func TestBuildContextPacketEmptyInputIsSafe(t *testing.T) {
	p := BuildContextPacket(PacketInput{})
	if p.Bytes != len(p.Text) || p.Bytes == 0 {
		t.Fatalf("unexpected packet: %+v", p)
	}
	if p.Modules != nil && len(p.Modules) != 0 {
		t.Fatalf("expected no modules, got %v", p.Modules)
	}
}

func TestRankModulesPrefersHintsThenSize(t *testing.T) {
	mods := RankModules(packetTestInventory(), []string{"frontend"})
	if len(mods) == 0 || mods[0] != "frontend/src" {
		t.Fatalf("hint not ranked first: %v", mods)
	}
	if len(mods) > MaxPacketModules {
		t.Fatalf("too many modules: %v", mods)
	}
}

func TestResolvePathHandlesWorkspaceRootConfusion(t *testing.T) {
	inv := packetTestInventory()
	cases := []struct {
		name     string
		request  string
		wantPath string
		wantHint bool
	}{
		{name: "plain relative", request: "backend/codercontext/context.go", wantPath: "backend/codercontext/context.go"},
		{name: "sandbox absolute", request: "/workspace/abc/open-chat-go/backend/codercontext/context.go", wantPath: "backend/codercontext/context.go"},
		{name: "root prefixed", request: "./backend/codercontext/", wantPath: "backend/codercontext"},
		{name: "doubled root", request: "open-chat-go/open-chat-go/backend/codercontext/context.go", wantPath: "backend/codercontext/context.go"},
		{name: "missing dir", request: "backend/accountmanagement", wantPath: "backend/accountmanagement", wantHint: true},
		{name: "escape", request: "../secrets", wantPath: "", wantHint: true},
	}
	for _, tc := range cases {
		got, hint, ok := ResolvePath("open-chat-go", tc.request, inv)
		if tc.wantHint {
			if ok || hint == "" {
				t.Fatalf("%s: expected a hint, got ok=%v hint=%q", tc.name, ok, hint)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s: expected ok, got hint %q", tc.name, hint)
		}
		if got != tc.wantPath {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.wantPath)
		}
	}
}

func TestResolvePathSuggestsClosestTrackedPath(t *testing.T) {
	_, hint, ok := ResolvePath("open-chat-go", "backend/codercontext/packet_test.go", packetTestInventory())
	if ok {
		t.Fatal("unknown path must not resolve")
	}
	if !strings.Contains(hint, "did you mean") {
		t.Fatalf("hint does not suggest a candidate: %q", hint)
	}
	if !strings.Contains(hint, "codercontext") {
		t.Fatalf("hint names the wrong candidate: %q", hint)
	}
}

func TestMeasureAdoptionBeforeAndAfterPacket(t *testing.T) {
	blind := MeasureAdoption([]string{
		"coder_list", "coder_glob", "coder_grep", "coder_list", "coder_read",
	})
	if blind.Used() || blind.ExploratoryBeforeRead != 4 || blind.Exploratory != 4 {
		t.Fatalf("unexpected blind adoption: %+v", blind)
	}
	if blind.FirstCall != CallExploratory {
		t.Fatalf("first call kind = %s", CallKindName(blind.FirstCall))
	}

	seeded := MeasureAdoption([]string{"coder_context", "coder_read", "coder_edit", "coder_bash"})
	if !seeded.Used() || seeded.Exploratory != 0 || seeded.ExploratoryBeforeRead != 0 {
		t.Fatalf("unexpected seeded adoption: %+v", seeded)
	}
	if !strings.Contains(seeded.String(), "context_calls=1") {
		t.Fatalf("telemetry line missing counters: %s", seeded.String())
	}
}

func TestAdoptionTrackerRecordsPerChat(t *testing.T) {
	tr := newAdoptionTracker()
	tr.Record("chat-a", "coder_context")
	tr.Record("chat-a", "coder_read")
	tr.Record("chat-b", "coder_glob")
	if a := tr.Adoption("chat-a"); !a.Used() || a.Calls != 2 {
		t.Fatalf("chat-a adoption = %+v", a)
	}
	if b := tr.Adoption("chat-b"); b.Used() || b.Exploratory != 1 {
		t.Fatalf("chat-b adoption = %+v", b)
	}
	summary := tr.AdoptionSummary()
	if len(summary) != 2 || !strings.Contains(summary[0], "chat=chat-a") {
		t.Fatalf("summary = %v", summary)
	}
	tr.Reset("chat-a")
	if a := tr.Adoption("chat-a"); a.Calls != 0 {
		t.Fatalf("reset left a trace: %+v", a)
	}
}
