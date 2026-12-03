// The forge-side merge evidence (ci#1207 / ci#1212).
//
// On the authoritative forge (git.msgmate.io) a pull request does not carry a
// GitHub `statusCheckRollup`: github.com only mirrors the branches
// (.forgejo/workflows/mirror-main-dev-to-github.yaml), which is why
// MergeSignal.ReadRollup answers RollupMirrorNotApplicable there. The evidence
// on the forge is its own merge state — "mergeable" (no conflicts, not a draft,
// base is the integration trunk) plus the checks the .forgejo/workflows runs
// attach to the head commit — and a reader that only understands GitHub
// rollups therefore reports *every* forge pull request as unevaluable. That is
// what stalled the automatic development loop for open-chat-go-ci tickets: the
// issues live on git.msgmate.io, so do their pull requests, and the loop could
// open a PR but never read a green one.
//
// ForgeMergeState is that evidence and ReadForgeState interprets it with the
// same rule as ReadRollup: absent evidence is never green, and a state read
// from the wrong host carries no authority at all.
package devloop

// ForgeMergeState is the forge-side evidence for one pull request.
type ForgeMergeState struct {
	// Mergeable is the forge's own mergeability verdict for the head commit:
	// no conflicts, not a draft, base is the integration trunk.
	Mergeable bool
	// Checks maps a check/status name to its conclusion ("success",
	// "failure", "pending", "skipped", ...). An empty map means the forge
	// attached no checks to the head commit.
	Checks map[string]string
}

const (
	// RollupForgeBlocked: the forge itself refuses the merge (conflict, draft,
	// wrong base), independently of any check.
	RollupForgeBlocked RollupReading = "forge-not-mergeable"
)

// ReadForgeState interprets the forge-side state of a pull request. It is the
// forge counterpart of ReadRollup and is the reading to use when the signal's
// host is the forge; on a github.com-hosted signal the forge state is not the
// authority, so it is reported as unevaluable rather than as a green light.
func (s MergeSignal) ReadForgeState(state ForgeMergeState) RollupReading {
	if !s.Mirror {
		// The gate lives on github.com for this repository; a forge reading
		// says nothing about it.
		return RollupUnevaluable
	}
	if !state.Mergeable {
		return RollupForgeBlocked
	}
	if len(state.Checks) == 0 {
		// Mergeable but nothing ran: unevaluable, never green.
		return RollupUnevaluable
	}
	for _, conclusion := range state.Checks {
		switch conclusion {
		case "success", "skipped", "neutral":
			// Passing, or deliberately not run.
		case "pending", "queued", "in_progress", "running", "waiting", "":
			// Not decided yet is not green.
			return RollupUnevaluable
		default:
			return RollupFailed
		}
	}
	if s.RequiredCheck == "" {
		return RollupGreen
	}
	if _, ok := state.Checks[s.RequiredCheck]; !ok {
		return RollupGateCheckMissing
	}
	return RollupGreen
}

// MergeableOnForge reports whether the forge state allows the merge, and why not
// when it does not. Like Mergeable, an unevaluable state is always blocking.
func (s MergeSignal) MergeableOnForge(state ForgeMergeState) (bool, RollupReading) {
	reading := s.ReadForgeState(state)
	return reading == RollupGreen, reading
}

// ForgeStatus is one check/status the forge attached to a head commit, as the
// forge API reports it (statuses: {context, status}).
type ForgeStatus struct {
	Context string
	Status  string
}

// IntegrationTrunk is the base a pull request has to target. A forge PR against
// any other base is never mergeable by the loop, whatever its checks say.
const IntegrationTrunk = "dev"

// ForgeMergeStateFromPull assembles the evidence from what the forge API returns
// for a pull request, so the fetch path does not re-derive the rules:
//   - the forge's `mergeable` verdict, plus "not a draft" and "base is dev";
//   - the head commit's statuses, mapped to their conclusions.
//
// A draft or a wrong base yields Mergeable=false, i.e. RollupForgeBlocked — the
// same treatment as a conflict, because in every one of those cases the loop
// must not merge. The forge returns statuses newest first, so when a context
// appears more than once the first (most recent) one wins: a re-run that fixed a
// failure has to be able to turn the PR green.
func ForgeMergeStateFromPull(mergeable, draft bool, base string, statuses []ForgeStatus) ForgeMergeState {
	state := ForgeMergeState{
		Mergeable: mergeable && !draft && base == IntegrationTrunk,
		Checks:    make(map[string]string, len(statuses)),
	}
	for _, status := range statuses {
		if status.Context == "" {
			continue
		}
		if _, seen := state.Checks[status.Context]; seen {
			continue
		}
		state.Checks[status.Context] = status.Status
	}
	return state
}
