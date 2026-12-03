package devloop

import (
	"strings"
	"testing"
)

// The briefing is the single string a dispatch hands to a development agent.
// These assertions are the loop's contract: an agent that reads the briefing
// knows the host, the tracker, the trunk, the pull request path and where the
// merge evidence lives - and gets nothing at all for a host the loop cannot
// drive.
func TestDefaultBriefingCoversTheForgeLoop(t *testing.T) {
	t.Setenv(ForgeRepoURLEnv, "")

	briefing := DefaultBriefing()
	if briefing == "" {
		t.Fatal("DefaultBriefing() is empty; the default target must be the forge")
	}

	required := []string{
		"git.msgmate.io",           // the authoritative forge host
		TrackerRepo,                // msgmate-io/open-chat-go-ci
		TrackerRepo + "/issues",    // where the tickets are read
		DoctorCommand,              // preflight before trusting the forge
		ReadinessCommand,           // sandbox capability probe
		"`" + IntegrationTrunk,     // branch off / target dev
		ProductionTrunk,            // never push main
		"pull request merge state", // merge evidence lives on the forge
		RollupUnevaluable.Explain(),
	}
	for _, want := range required {
		if !strings.Contains(briefing, want) {
			t.Errorf("briefing does not mention %q:\n%s", want, briefing)
		}
	}

	// The briefing must never carry a token *value*; it may only name the
	// environment variable contract through the scripts it points at.
	if strings.Contains(briefing, "FORGE_TOKEN=") || strings.Contains(briefing, "token=") {
		t.Errorf("briefing appears to inline credential material:\n%s", briefing)
	}
}

func TestBriefingForGitHubMirror(t *testing.T) {
	briefing := BriefingFor("https://github.com/open-chat/open-chat-go.git")
	if briefing == "" {
		t.Fatal("BriefingFor(github.com) is empty")
	}
	if !strings.Contains(briefing, GitHubHost) {
		t.Errorf("briefing for a GitHub target does not name %s:\n%s", GitHubHost, briefing)
	}
	if strings.Contains(briefing, "missing_cli: tea") {
		t.Errorf("forgejo-only advice leaked into the GitHub briefing:\n%s", briefing)
	}
	if !strings.Contains(briefing, RollupUnevaluable.Explain()) {
		t.Errorf("briefing drops the unevaluable-rollup rule:\n%s", briefing)
	}
}

func TestBriefingForUnknownHostIsEmpty(t *testing.T) {
	if briefing := BriefingFor("https://example.com/some/repo.git"); briefing != "" {
		t.Fatalf("unknown host must fail closed, got:\n%s", briefing)
	}
}

func TestBriefingFollowsTheDispatchRepoURL(t *testing.T) {
	t.Setenv(ForgeRepoURLEnv, "https://github.com/open-chat/open-chat-go.git")
	if briefing := DefaultBriefing(); !strings.Contains(briefing, GitHubHost) {
		t.Fatalf("DefaultBriefing ignores %s:\n%s", ForgeRepoURLEnv, briefing)
	}
}

// A dispatch usually holds either a slug or a ticket URL; both must resolve to
// the same briefing, and a repository the loop does not drive must resolve to
// nothing (so the prompt carries no forge claims instead of wrong ones).
func TestBriefingForRepoSlug(t *testing.T) {
	cases := []struct {
		repo string
		want bool
	}{
		{"msgmate-io/open-chat-go", true},
		{"msgmate-io/open-chat-go-ci", true},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", true},
		{"https://git.msgmate.io/msgmate-io/open-chat-go", true},
		{"open-chat/open-chat-go", true},
		{"openchat/other-project", false},
		{"", false},
		{"https://example.com/some/repo/issues/3", false},
	}
	for _, c := range cases {
		got := BriefingForRepoSlug(c.repo) != ""
		if got != c.want {
			t.Errorf("BriefingForRepoSlug(%q) briefing=%v, want %v", c.repo, got, c.want)
		}
	}

	if briefing := BriefingForRepoSlug("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"); !strings.Contains(briefing, TrackerRepo) {
		t.Errorf("briefing from a tracker issue URL lost the tracker repo:\n%s", briefing)
	}
}

func TestSlugOf(t *testing.T) {
	cases := map[string]string{
		"":                                           "",
		" msgmate-io/open-chat-go ":                  "msgmate-io/open-chat-go",
		"msgmate-io/open-chat-go.git":                "msgmate-io/open-chat-go",
		"https://git.msgmate.io/msgmate-io/open-chat-go.git":                       "msgmate-io/open-chat-go",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207":            "msgmate-io/open-chat-go-ci",
		"https://github.com/open-chat/open-chat-go/pulls/42":                       "open-chat/open-chat-go",
	}
	for in, want := range cases {
		if got := slugOf(in); got != want {
			t.Errorf("slugOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrunkNames(t *testing.T) {
	if IntegrationTrunk != "dev" || ProductionTrunk != "main" {
		t.Fatalf("trunk names drifted: dev=%q main=%q", IntegrationTrunk, ProductionTrunk)
	}
}
