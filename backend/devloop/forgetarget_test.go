package devloop

import (
	"strings"
	"testing"
)

func TestTargetForRoutesForgeAndMirror(t *testing.T) {
	cases := []struct {
		repo   string
		host   string
		cli    string
		mirror bool
	}{
		{"https://git.msgmate.io/open-chat/open-chat-go.git", ForgejoHost, "tea", true},
		{"git@git.msgmate.io:open-chat/open-chat-go.git", ForgejoHost, "tea", true},
		{"https://github.com/msgmate-io/open-chat-go.git", GitHubHost, "gh", false},
		{"git@github.com:msgmate-io/open-chat-go.git", GitHubHost, "gh", false},
		// An unknown host must not be given a client: driving `gh` there would
		// address a host that cannot answer.
		{"https://gitlab.example.com/a/b.git", "gitlab.example.com", "", false},
	}
	for _, tc := range cases {
		target := TargetFor(tc.repo)
		if target.Host != tc.host {
			t.Fatalf("%s: host = %q, want %q", tc.repo, target.Host, tc.host)
		}
		if target.CLIName != tc.cli {
			t.Fatalf("%s: cli = %q, want %q", tc.repo, target.CLIName, tc.cli)
		}
		if target.Signal.Mirror != tc.mirror {
			t.Fatalf("%s: mirror = %v, want %v", tc.repo, target.Signal.Mirror, tc.mirror)
		}
	}
}

func TestDefaultTargetIsTheForge(t *testing.T) {
	t.Setenv(ForgeRepoURLEnv, "")
	target := DefaultTarget()
	if target.Host != ForgejoHost || target.CLIName != "tea" {
		t.Fatalf("default target must be the forge, got %#v", target)
	}
	t.Setenv(ForgeRepoURLEnv, "https://github.com/msgmate-io/open-chat-go.git")
	if got := DefaultTarget(); got.Host != GitHubHost || got.CLIName != "gh" {
		t.Fatalf("FORGE_REPO_URL must override the default target, got %#v", got)
	}
}

func TestTrackerURLsAreForgeScoped(t *testing.T) {
	forge := TargetFor(DefaultForgeRepoURL)
	if got, want := forge.TrackerIssuesURL(), "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues"; got != want {
		t.Fatalf("issues url = %q, want %q", got, want)
	}
	if got, want := forge.IssueURL("#1207"), "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("issue url = %q, want %q", got, want)
	}
	// Nothing is invented for an unusable ticket number or an unknown host.
	if got := forge.IssueURL("1207?ref=x"); got != "" {
		t.Fatalf("non-numeric ticket must not produce a URL, got %q", got)
	}
	if got := TargetFor("https://gitlab.example.com/a/b.git").TrackerIssuesURL(); got != "" {
		t.Fatalf("unknown host must not produce a tracker URL, got %q", got)
	}
}

func TestClosesLineIsAnchored(t *testing.T) {
	forge := TargetFor(DefaultForgeRepoURL)
	line := forge.ClosesLine("#1207")
	if want := "Closes msgmate-io/open-chat-go-ci#1207"; line != want {
		t.Fatalf("closes line = %q, want %q", line, want)
	}
	if strings.Contains(line, "-") && strings.HasPrefix(line, "- ") {
		t.Fatalf("closes line must not be bulleted (the ci#813 gate is anchored): %q", line)
	}
	if forge.ClosesLine("") != "" || forge.ClosesLine("dev") != "" {
		t.Fatal("closes line must stay empty without a numeric ticket")
	}
}

// TestPRBodyDerivesTheAnchoredClosesLine is the ci#1222 salvage of #276: the
// gate line is derived from the ticket number, never assembled from prose. Each
// case is a way an agent hand-writes the line and gets an unlinked pull request
// (ci#813 gate rejects anything that is not the bare line).
func TestPRBodyDerivesTheAnchoredClosesLine(t *testing.T) {
	forge := TargetFor(DefaultForgeRepoURL)
	const want = "Closes msgmate-io/open-chat-go-ci#1222"
	cases := []struct {
		name string
		body string
	}{
		{"bulleted", "## What\n\n- " + want + "\n"},
		{"backticked", "## What\n\n`" + want + "`\n"},
		{"bold", "## What\n\n**" + want + "**\n"},
		{"bullet-bold-backtick", "## What\n\n- **`" + want + "`**\n"},
		{"trailing sentence", "## What\n\n" + want + " because the gate needs it.\n"},
		{"wrong repo", "## What\n\nCloses msgmate-io/open-chat-go#1222\n"},
		{"already anchored", "## What\n\n" + want + "\n"},
		{"no closes line", "## What\n\nNothing here.\n"},
		{"crlf", "## What\r\n\r\n- " + want + "\r\n"},
		{"empty body", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := forge.PRBodyWithCloses(tc.body, "#1222")
			if !forge.HasClosesLine(got, "1222") {
				t.Fatalf("derived body has no anchored closes line: %q", got)
			}
			// Exactly one gate line: a second one (e.g. the hand-written
			// variant left in place) would make the gate ambiguous.
			count := 0
			for _, line := range strings.Split(got, "\n") {
				if strings.Contains(line, "Closes ") {
					count++
					if line != want {
						t.Fatalf("closes line is not anchored: %q", line)
					}
				}
			}
			if count != 1 {
				t.Fatalf("body must carry exactly one closes line, got %d: %q", count, got)
			}
		})
	}

	// A hand-written variant alone is never accepted, so a caller can fail
	// closed instead of opening an unlinked pull request.
	for _, bad := range []string{
		"- " + want,
		"`" + want + "`",
		"**" + want + "**",
		"- **`" + want + "`**",
		want + " trailing",
		"Closes msgmate-io/open-chat-go#1222",
		"closes " + strings.TrimPrefix(want, "Closes "),
	} {
		if forge.HasClosesLine(bad, "1222") {
			t.Fatalf("hand-written variant must not pass as the anchored line: %q", bad)
		}
	}

	// An unusable ticket number leaves the body untouched rather than inventing
	// a line for a ticket that does not exist.
	body := "## What\n\n- " + want + "\n"
	if got := forge.PRBodyWithCloses(body, "1222?ref=x"); got != body {
		t.Fatalf("a non-numeric ticket must not rewrite the body, got %q", got)
	}
	if got := forge.PRBodyWithCloses(body, ""); got != body {
		t.Fatalf("a missing ticket must not rewrite the body, got %q", got)
	}
}

func TestPRCreateCommandAddressesTheForge(t *testing.T) {
	forge := TargetFor(DefaultForgeRepoURL)
	argv := forge.PRCreateCommand("open-chat/open-chat-go", "dev", "feat/x")
	if len(argv) == 0 || argv[0] != "tea" {
		t.Fatalf("forge PR create must use the forge CLI, got %#v", argv)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{"pr create", "--login git.msgmate.io", "--base dev", "--head feat/x"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("PR create argv %q misses %q", joined, want)
		}
	}
	gh := TargetFor("https://github.com/msgmate-io/open-chat-go.git").PRCreateCommand("msgmate-io/open-chat-go", "dev", "feat/x")
	if len(gh) == 0 || gh[0] != "gh" {
		t.Fatalf("github PR create must use gh, got %#v", gh)
	}
	if argv := TargetFor("https://gitlab.example.com/a/b.git").PRCreateCommand("a/b", "dev", "feat/x"); argv != nil {
		t.Fatalf("unknown host must not produce a PR command, got %#v", argv)
	}
	if argv := forge.PRCreateCommand("open-chat/open-chat-go", "dev", ""); argv != nil {
		t.Fatalf("a missing head branch must not produce a PR command, got %#v", argv)
	}
}

func TestParseTrackerIssueAcceptsBothHosts(t *testing.T) {
	cases := []struct {
		raw    string
		number string
		ok     bool
	}{
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "1207", true},
		{"https://github.com/msgmate-io/open-chat-go-ci/issues/1207", "1207", true},
		{"git@git.msgmate.io:msgmate-io/open-chat-go-ci.git", "", false},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207/", "1207", true},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/1207", "", false},
		{"https://github.com/msgmate-io/open-chat-go/issues/1207", "", false},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207?ref=x", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		number, ok := ParseTrackerIssue(tc.raw)
		if ok != tc.ok || number != tc.number {
			t.Fatalf("%q: got (%q,%v), want (%q,%v)", tc.raw, number, ok, tc.number, tc.ok)
		}
	}
}

func TestPromptNotesNameTheForgeAndTracker(t *testing.T) {
	notes := TargetFor(DefaultForgeRepoURL).PromptNotes()
	for _, want := range []string{
		git_ForgejoNote(),
		"msgmate-io/open-chat-go-ci",
		"Closes msgmate-io/open-chat-go-ci#<n>",
		// ci#1207: a sandbox has no `tea`, so the notes must name the REST
		// helper that actually opens the pull request, with the repo spelled
		// the way the forge API expects it.
		"development/scripts/forge_pr_create.sh --repo open-chat/open-chat-go",
		"missing_cli: tea",
	} {
		if !strings.Contains(notes, want) {
			t.Fatalf("prompt notes miss %q:\n%s", want, notes)
		}
	}
	if notes := TargetFor("https://gitlab.example.com/a/b.git").PromptNotes(); notes != "" {
		t.Fatalf("unknown host must not render notes, got %q", notes)
	}
}

// git_ForgejoNote keeps the assertion above readable.
func git_ForgejoNote() string {
	return "- Forge: " + ForgejoHost
}
