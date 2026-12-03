// The merge signal (ci#1212): "merge when green" has to name the host that is
// allowed to say green.
//
// On a repository hosted on git.msgmate.io the pull request is opened on the
// forge and github.com only carries a mirror of the branches
// (.forgejo/workflows/mirror-main-dev-to-github.yaml), so an empty GitHub
// `statusCheckRollup` is *not applicable*: it is neither passed nor failed, and
// reading it as either is the defect ci#1212 reports. On a repository hosted on
// github.com the same empty rollup is *unevaluable* and has to be reported
// rather than treated as a green light.
//
// Re-derived from the closed PR msgmate-io/open-chat-go#245 (superseded by
// #270, which does not carry the file), deliberately kept stdlib-only so it
// compiles in any checkout and cannot collide with the forge-routing helpers
// landing in parallel.
package devloop

import (
	"strings"
)

// GateCheckName is the single GitHub check that has to be present and passing
// for a pull request against `dev` to be mergeable. It is produced by
// .github/workflows/pr-gate.yaml, and the `dev` branch protection entry names
// exactly this string, so all three move together.
const GateCheckName = "PR Gate"

// RollupReading is how one pull request's check rollup must be interpreted.
type RollupReading string

const (
	// RollupGate: the rollup belongs to the host that gates the merge.
	RollupGate RollupReading = "gate"
	// RollupMirrorNotApplicable: the rollup belongs to a mirror host, so its
	// emptiness says nothing about the change.
	RollupMirrorNotApplicable RollupReading = "not-applicable"
	// RollupUnevaluable: the rollup belongs to the gate host but no check ran,
	// so the merge decision has no evidence and must not be taken.
	RollupUnevaluable RollupReading = "unevaluable"
	// RollupGreen: the gate host reported the gate check and it passed.
	RollupGreen RollupReading = "green"
	// RollupFailed: the gate host reported at least one non-passing check.
	RollupFailed RollupReading = "failed"
	// RollupGateCheckMissing: checks ran on the gate host but not the named gate
	// check, which is just as unevaluable as an empty rollup.
	RollupGateCheckMissing RollupReading = "gate-check-missing"
)

// MergeSignal names the forge whose check state decides whether a pull request
// against `dev` may be merged.
type MergeSignal struct {
	// Host is the forge hostname that carries the gate.
	Host string
	// Source describes the state that has to be read on that host.
	Source string
	// Mirror reports that github.com carries only a mirror of this repository's
	// branches, which makes its rollup not applicable.
	Mirror bool
	// RequiredCheck is the check name that must be present and passing.
	RequiredCheck string
}

// ForgejoHost is the forge that hosts the authoritative repository and runs the
// .forgejo/workflows suites.
const ForgejoHost = "git.msgmate.io"

// GitHubHost is where the public mirror lives.
const GitHubHost = "github.com"

// SignalFor derives the merge signal from a repository's origin URL, e.g.
// "git@github.com:msgmate-io/open-chat-go.git" or
// "https://git.msgmate.io/open-chat/open-chat-go.git".
func SignalFor(repoURL string) MergeSignal {
	host := hostOf(repoURL)
	switch host {
	case GitHubHost:
		// GitHub hosts the gate: the PR check rollup on github.com is the
		// authority, but only once the gate check is actually present.
		return MergeSignal{
			Host:          GitHubHost,
			Source:        "github.com pull request check rollup",
			Mirror:        false,
			RequiredCheck: GateCheckName,
		}
	case ForgejoHost:
		return MergeSignal{
			Host:          ForgejoHost,
			Source:        "forge pull request merge state (.forgejo/workflows)",
			Mirror:        true,
			RequiredCheck: "",
		}
	default:
		// Unknown host: do not invent a green light. The caller has to treat the
		// empty required check as unevaluable.
		return MergeSignal{
			Host:          host,
			Source:        "unrecognised host — no gating evidence",
			Mirror:        false,
			RequiredCheck: GateCheckName,
		}
	}
}

// ReadRollup interprets the check rollup of a pull request hosted on the signal's
// host. checks maps a check name to its conclusion ("success", "failure",
// "neutral", "skipped", ...); an empty map means the host reported no checks at
// all — which is the situation ci#1212 is about.
func (s MergeSignal) ReadRollup(checks map[string]string) RollupReading {
	if s.Mirror {
		return RollupMirrorNotApplicable
	}
	if len(checks) == 0 {
		// An absent rollup is never green.
		return RollupUnevaluable
	}
	for _, conclusion := range checks {
		if conclusion != "success" && conclusion != "skipped" && conclusion != "neutral" {
			return RollupFailed
		}
	}
	if s.RequiredCheck == "" {
		return RollupGreen
	}
	if _, ok := checks[s.RequiredCheck]; !ok {
		return RollupGateCheckMissing
	}
	return RollupGreen
}

// Mergeable reports whether the signal allows the merge, and why not when it
// does not. An absent or unevaluable rollup is always blocking.
func (s MergeSignal) Mergeable(checks map[string]string) (bool, RollupReading) {
	reading := s.ReadRollup(checks)
	return reading == RollupGreen, reading
}

// Blocks reports whether a reading must stop a merge.
func (r RollupReading) Blocks() bool {
	switch r {
	case RollupGreen, RollupMirrorNotApplicable:
		return false
	default:
		return true
	}
}

// Explain renders a human sentence for a reading, so logs and PR comments never
// again say "green" about an empty rollup.
func (r RollupReading) Explain() string {
	switch r {
	case RollupGreen:
		return "green: " + GateCheckName + " passed"
	case RollupFailed:
		return "blocked: at least one check on the gating host did not pass"
	case RollupUnevaluable:
		return "not yet: the gating host reported no checks at all, which is unevaluable — never green"
	case RollupGateCheckMissing:
		return "not yet: checks ran but " + GateCheckName + " is absent, which is unevaluable — never green"
	case RollupMirrorNotApplicable:
		return "not applicable: this host only mirrors the branches; read the forge instead"
	case RollupForgeBlocked:
		return "blocked: the forge itself will not merge this pull request (conflict, draft or wrong base)"
	default:
		return string(r)
	}
}

// hostOf extracts the hostname from a git remote URL in any of the shapes git
// accepts (https, ssh with and without the ssh:// prefix, scp-like).
func hostOf(repoURL string) string {
	u := strings.TrimSpace(repoURL)
	if u == "" {
		return ""
	}
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 {
			rest = rest[at+1:]
		}
		if slash := strings.IndexAny(rest, "/"); slash >= 0 {
			rest = rest[:slash]
		}
		return strings.TrimSuffix(rest, ":")
	}
	// scp-like: git@host:owner/repo.git
	if at := strings.Index(u, "@"); at >= 0 {
		rest := u[at+1:]
		if colon := strings.Index(rest, ":"); colon >= 0 {
			return rest[:colon]
		}
	}
	if slash := strings.Index(u, "/"); slash >= 0 {
		return u[:slash]
	}
	return u
}
