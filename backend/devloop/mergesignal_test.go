package devloop

import "testing"

func TestSignalForHost(t *testing.T) {
	cases := []struct {
		url    string
		host   string
		mirror bool
	}{
		{"git@github.com:msgmate-io/open-chat-go.git", GitHubHost, false},
		{"https://github.com/msgmate-io/open-chat-go", GitHubHost, false},
		{"ssh://git@github.com/msgmate-io/open-chat-go.git", GitHubHost, false},
		{"git@git.msgmate.io:open-chat/open-chat-go.git", ForgejoHost, true},
		{"https://git.msgmate.io/open-chat/open-chat-go.git", ForgejoHost, true},
		{"", "", false},
	}
	for _, c := range cases {
		got := SignalFor(c.url)
		if got.Host != c.host {
			t.Fatalf("SignalFor(%q).Host = %q, want %q", c.url, got.Host, c.host)
		}
		if got.Mirror != c.mirror {
			t.Fatalf("SignalFor(%q).Mirror = %v, want %v", c.url, got.Mirror, c.mirror)
		}
		if c.host == GitHubHost && got.RequiredCheck != GateCheckName {
			t.Fatalf("SignalFor(%q).RequiredCheck = %q, want %q", c.url, got.RequiredCheck, GateCheckName)
		}
	}
}

// ci#1212: a github.com-hosted dev PR whose rollup is empty is unevaluable, and
// an unevaluable rollup must never be read as green.
func TestGitHubEmptyRollupIsUnevaluableAndBlocking(t *testing.T) {
	sig := SignalFor("git@github.com:msgmate-io/open-chat-go.git")
	if sig.Mirror {
		t.Fatal("github.com must be the gating host for a github.com-hosted repository")
	}
	reading := sig.ReadRollup(nil)
	if reading != RollupUnevaluable {
		t.Fatalf("empty rollup reading = %q, want %q", reading, RollupUnevaluable)
	}
	if !reading.Blocks() {
		t.Fatal("an unevaluable rollup must block the merge")
	}
	if ok, _ := sig.Mergeable(nil); ok {
		t.Fatal("Mergeable must be false for an absent rollup")
	}
	if reading.Explain() == "" {
		t.Fatal("Explain must describe the unevaluable rollup")
	}
}

// A rollup that ran but does not contain the gate check is just as unevaluable.
func TestMissingGateCheckIsUnevaluable(t *testing.T) {
	sig := SignalFor("git@github.com:msgmate-io/open-chat-go.git")
	checks := map[string]string{"some-other-job": "success"}
	if got := sig.ReadRollup(checks); got != RollupGateCheckMissing {
		t.Fatalf("reading = %q, want %q", got, RollupGateCheckMissing)
	}
	if ok, _ := sig.Mergeable(checks); ok {
		t.Fatal("Mergeable must be false when PR Gate is absent")
	}
}

func TestGatePassingIsGreen(t *testing.T) {
	sig := SignalFor("git@github.com:msgmate-io/open-chat-go.git")
	checks := map[string]string{GateCheckName: "success"}
	if got := sig.ReadRollup(checks); got != RollupGreen {
		t.Fatalf("reading = %q, want %q", got, RollupGreen)
	}
	ok, reading := sig.Mergeable(checks)
	if !ok || reading != RollupGreen {
		t.Fatalf("Mergeable = %v/%q, want true/%q", ok, reading, RollupGreen)
	}
	if reading.Blocks() {
		t.Fatal("a green reading must not block")
	}
}

func TestFailingGateBlocks(t *testing.T) {
	sig := SignalFor("git@github.com:msgmate-io/open-chat-go.git")
	checks := map[string]string{GateCheckName: "failure"}
	if got := sig.ReadRollup(checks); got != RollupFailed {
		t.Fatalf("reading = %q, want %q", got, RollupFailed)
	}
	if !RollupFailed.Blocks() {
		t.Fatal("a failing rollup must block")
	}
}

// On the forge-hosted repository the GitHub rollup is a mirror artefact: it is
// not applicable, and that is not the same thing as green.
func TestForgeMirrorRollupIsNotApplicable(t *testing.T) {
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	if !sig.Mirror {
		t.Fatal("git.msgmate.io must be treated as the authoritative forge with a GitHub mirror")
	}
	if got := sig.ReadRollup(nil); got != RollupMirrorNotApplicable {
		t.Fatalf("reading = %q, want %q", got, RollupMirrorNotApplicable)
	}
	if RollupMirrorNotApplicable == RollupGreen {
		t.Fatal("not-applicable must not alias green")
	}
}

func TestGateCheckNameIsStable(t *testing.T) {
	// The branch protection entry, the workflow job name and this constant have
	// to stay identical; changing one without the others silently re-opens ci#1212.
	if GateCheckName != "PR Gate" {
		t.Fatalf("GateCheckName = %q, want %q", GateCheckName, "PR Gate")
	}
}
