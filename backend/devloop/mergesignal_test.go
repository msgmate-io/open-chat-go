package devloop

import (
	"strings"
	"testing"

	"backend/githublinks"
)

// ci#1212: on the split-forge deployment the pull request lives on
// git.msgmate.io and github.com carries a force-pushed mirror, so an empty
// GitHub rollup is not applicable - it must never be read as green or as failed.
func TestMergeSignalForgejoRepositoryIsMirror(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")

	signal := MergeSignalForRepo("open-chat/open-chat-go")
	if signal.Host != "git.msgmate.io" {
		t.Fatalf("gate host = %q, want git.msgmate.io", signal.Host)
	}
	if !signal.Mirror {
		t.Fatal("a git.msgmate.io repository has a github.com mirror; Mirror must be true")
	}
	if got := signal.ReadRollup(0, 0); got != RollupMirrorNotApplicable {
		t.Fatalf("empty mirror rollup read as %q, want %q", got, RollupMirrorNotApplicable)
	}
	if got := signal.ReadRollup(3, 0); got != RollupGreen {
		t.Fatalf("passing rollup read as %q", got)
	}
	if got := signal.ReadRollup(3, 1); got != RollupFailed {
		t.Fatalf("failing rollup read as %q", got)
	}

	url := signal.ChecksURLFor("open-chat/open-chat-go", 234)
	if url != "https://git.msgmate.io/open-chat/open-chat-go/pulls/234" {
		t.Fatalf("gate url = %q", url)
	}

	instruction := signal.Instruction("open-chat/open-chat-go")
	if !strings.Contains(instruction, "not applicable") || !strings.Contains(instruction, "mirror") {
		t.Fatalf("instruction must say the mirror rollup is not applicable: %q", instruction)
	}
	if strings.Contains(instruction, "is the CI host of record") {
		t.Fatalf("a mirror repository must not be described as gated by github: %q", instruction)
	}
}

// A github.com repository is gated by its own rollup, so the same empty rollup is
// unevaluable there: no evidence, no merge.
func TestMergeSignalGitHubRepositoryIsUnevaluableWhenEmpty(t *testing.T) {
	isolateForgeEnv(t)

	signal := MergeSignalForRepo("msgmate-io/open-chat-go-ci")
	if signal.Host != "github.com" {
		t.Fatalf("gate host = %q, want github.com", signal.Host)
	}
	if signal.Mirror {
		t.Fatal("a github.com repository is the gate host, not a mirror")
	}
	if got := signal.ReadRollup(0, 0); got != RollupUnevaluable {
		t.Fatalf("empty rollup on the gate host read as %q, want %q", got, RollupUnevaluable)
	}
	if got := signal.ReadRollup(2, 0); got != RollupGreen {
		t.Fatalf("passing rollup read as %q", got)
	}
	if got := signal.ReadRollup(2, 2); got != RollupFailed {
		t.Fatalf("failing rollup read as %q", got)
	}

	url := signal.ChecksURLFor("msgmate-io/open-chat-go-ci", 245)
	if url != "https://github.com/msgmate-io/open-chat-go-ci/pull/245/checks" {
		t.Fatalf("gate url = %q", url)
	}

	instruction := signal.Instruction("msgmate-io/open-chat-go-ci")
	if !strings.Contains(instruction, "must not be read as green") {
		t.Fatalf("instruction must fail closed on an empty rollup: %q", instruction)
	}
}

// The signal is derived from the same per-repo routing as the REST client, so a
// pinned API base without a web base still names a host instead of rendering an
// empty gate.
func TestMergeSignalWithoutWebBaseUsesAPIBaseHost(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitAPIBase, "https://git.msgmate.io/api/v1")

	signal := MergeSignalForRepo("open-chat/open-chat-go")
	if signal.Host != "git.msgmate.io" {
		t.Fatalf("gate host = %q, want the API base host", signal.Host)
	}
	if !signal.Mirror {
		t.Fatal("routing must still classify the repository as forge-hosted")
	}
}

// No usable reference means no gate to render: the helpers must stay silent
// rather than invent a host.
func TestMergeSignalUnknownRepository(t *testing.T) {
	isolateForgeEnv(t)

	signal := MergeSignalForRepo("")
	if signal.Host != "" {
		t.Fatalf("host = %q, want empty", signal.Host)
	}
	if url := signal.ChecksURLFor("", 1); url != "" {
		t.Fatalf("url = %q, want empty", url)
	}
	if instruction := signal.Instruction(""); instruction != "" {
		t.Fatalf("instruction = %q, want empty", instruction)
	}
	if got := signal.ReadRollup(0, 0); got != RollupUnevaluable {
		t.Fatalf("empty rollup read as %q", got)
	}
}

// ci#1212 clause 2: the gate must fail closed. An empty rollup is a blocking
// verdict with an explicit "no checks ran" reason - never a pass.
func TestMergeVerdictFailsClosedOnEmptyRollup(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")

	forge := MergeSignalForRepo("open-chat/open-chat-go")
	verdict := forge.Verdict("dev", 0, 0)
	if verdict.Allowed {
		t.Fatalf("an empty rollup must not allow a merge: %+v", verdict)
	}
	if verdict.Reading != RollupMirrorNotApplicable {
		t.Fatalf("reading = %q", verdict.Reading)
	}
	if !strings.Contains(verdict.Reason, "not a pass") {
		t.Fatalf("reason must say the empty rollup is not a pass: %q", verdict.Reason)
	}

	t.Setenv(githublinks.EnvGitProvider, "")
	t.Setenv(githublinks.EnvGitWebBase, "")
	github := MergeSignalForRepo("msgmate-io/open-chat-go-ci")
	verdict = github.Verdict("dev", 0, 0)
	if verdict.Allowed {
		t.Fatalf("an unevaluable rollup must not allow a merge: %+v", verdict)
	}
	if verdict.Reading != RollupUnevaluable || !strings.Contains(verdict.Reason, "no checks ran") {
		t.Fatalf("verdict = %+v", verdict)
	}
}

func TestMergeVerdictGreenAndFailed(t *testing.T) {
	isolateForgeEnv(t)

	signal := MergeSignalForRepo("msgmate-io/open-chat-go-ci")
	if verdict := signal.Verdict("dev", 3, 0); !verdict.Allowed {
		t.Fatalf("three passing checks must allow the merge: %+v", verdict)
	}
	if verdict := signal.Verdict("dev", 3, 1); verdict.Allowed {
		t.Fatalf("a failing check must block the merge: %+v", verdict)
	}
	if verdict := signal.Verdict("main", 3, 0); verdict.Allowed {
		t.Fatalf("the gate only decides `dev`: %+v", verdict)
	}
}
