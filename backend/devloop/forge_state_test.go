package devloop

import "testing"

// ci#1207: on the forge the merge evidence is the forge's own merge state, not
// a GitHub rollup. A mergeable forge PR whose checks all passed is green.
func TestForgeMergeStateGreen(t *testing.T) {
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	if !sig.Mirror {
		t.Fatal("git.msgmate.io must be the authoritative forge with a github.com mirror")
	}
	state := ForgeMergeState{
		Mergeable: true,
		Checks:    map[string]string{"PR Gate": "success", "forge / go": "success"},
	}
	ok, reading := sig.MergeableOnForge(state)
	if !ok || reading != RollupGreen {
		t.Fatalf("MergeableOnForge = %v/%q, want true/%q", ok, reading, RollupGreen)
	}
	if reading.Blocks() {
		t.Fatal("a green forge reading must not block")
	}
}

// A forge PR the forge itself refuses (conflict, draft, wrong base) is blocked
// even when every check passed.
func TestForgeNotMergeableBlocks(t *testing.T) {
	sig := SignalFor("git@git.msgmate.io:open-chat/open-chat-go.git")
	state := ForgeMergeState{
		Mergeable: false,
		Checks:    map[string]string{"PR Gate": "success"},
	}
	if got := sig.ReadForgeState(state); got != RollupForgeBlocked {
		t.Fatalf("reading = %q, want %q", got, RollupForgeBlocked)
	}
	if ok, _ := sig.MergeableOnForge(state); ok {
		t.Fatal("a forge-blocked PR must not be mergeable")
	}
	if !RollupForgeBlocked.Blocks() {
		t.Fatal("a forge-blocked reading must block")
	}
	if RollupForgeBlocked.Explain() == "" {
		t.Fatal("Explain must describe a forge-blocked reading")
	}
}

// A mergeable forge PR with no checks attached has no evidence: unevaluable,
// never green. This is the ci#1212 rule applied to the forge.
func TestForgeNoChecksIsUnevaluable(t *testing.T) {
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	state := ForgeMergeState{Mergeable: true}
	if got := sig.ReadForgeState(state); got != RollupUnevaluable {
		t.Fatalf("reading = %q, want %q", got, RollupUnevaluable)
	}
	if ok, _ := sig.MergeableOnForge(state); ok {
		t.Fatal("a forge PR with no checks must not be mergeable")
	}
}

// A pending forge check is not green; a failing one blocks.
func TestForgeCheckStates(t *testing.T) {
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	pending := ForgeMergeState{
		Mergeable: true,
		Checks:    map[string]string{"PR Gate": "running"},
	}
	if got := sig.ReadForgeState(pending); got != RollupUnevaluable {
		t.Fatalf("pending reading = %q, want %q", got, RollupUnevaluable)
	}
	failed := ForgeMergeState{
		Mergeable: true,
		Checks:    map[string]string{"PR Gate": "failure"},
	}
	if got := sig.ReadForgeState(failed); got != RollupFailed {
		t.Fatalf("failed reading = %q, want %q", got, RollupFailed)
	}
	empty := ForgeMergeState{
		Mergeable: true,
		Checks:    map[string]string{"PR Gate": ""},
	}
	if got := sig.ReadForgeState(empty); got != RollupUnevaluable {
		t.Fatalf("empty-conclusion reading = %q, want %q", got, RollupUnevaluable)
	}
}

// On a github.com-hosted repository the forge state is not the authority: it
// must never be read as a green light.
func TestForgeStateHasNoAuthorityOnGitHubHost(t *testing.T) {
	sig := SignalFor("git@github.com:msgmate-io/open-chat-go.git")
	state := ForgeMergeState{
		Mergeable: true,
		Checks:    map[string]string{GateCheckName: "success"},
	}
	if got := sig.ReadForgeState(state); got != RollupUnevaluable {
		t.Fatalf("reading = %q, want %q", got, RollupUnevaluable)
	}
	if ok, _ := sig.MergeableOnForge(state); ok {
		t.Fatal("forge state must not green-light a github.com-hosted PR")
	}
}

// When the signal names a required check, the forge has to report that exact
// check; checks that ran without it are just as unevaluable.
func TestForgeRequiredCheckMissing(t *testing.T) {
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	sig.RequiredCheck = GateCheckName
	state := ForgeMergeState{
		Mergeable: true,
		Checks:    map[string]string{"some-other-job": "success"},
	}
	if got := sig.ReadForgeState(state); got != RollupGateCheckMissing {
		t.Fatalf("reading = %q, want %q", got, RollupGateCheckMissing)
	}
}
