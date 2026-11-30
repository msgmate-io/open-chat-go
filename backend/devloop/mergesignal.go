// The merge signal (ci#1212): "merge when green" has to name the host that is
// allowed to say green.
//
// On a repository hosted on git.msgmate.io the pull request is opened on the
// forge and github.com only carries a force-pushed mirror of the branches
// (.forgejo/workflows/mirror-main-dev-to-github.yaml), so an empty GitHub
// `statusCheckRollup` is *not applicable*: it is neither passed nor failed, and
// reading it as either is the defect ci#1212 reports. On a repository hosted on
// github.com the same empty rollup is *unevaluable* and has to be reported
// rather than treated as a green light.
//
// Everything here is pure: it derives the answer from the per-repo forge routing
// of backend/githublinks and never calls a forge.
package devloop

import (
	"fmt"
	"strconv"
	"strings"

	"backend/githublinks"
)

// RollupReading is how one pull request's check rollup must be interpreted.
type RollupReading string

const (
	// RollupGate: the rollup belongs to the host that gates the merge.
	RollupGate RollupReading = "gate"
	// RollupMirrorNotApplicable: the rollup belongs to a mirror host, so its
	// emptiness says nothing about the change.
	RollupMirrorNotApplicable = "not-applicable"
	// RollupUnevaluable: the rollup belongs to the gate host but no check ran, so
	// the merge decision has no evidence and must not be taken.
	RollupUnevaluable = "unevaluable"
	// RollupGreen: the gate host reported checks and they all passed.
	RollupGreen = "green"
	// RollupFailed: the gate host reported at least one non-passing check.
	RollupFailed = "failed"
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
	// ChecksURL renders the per-pull-request URL that shows the gate state.
	ChecksURL string
}

// MergeSignalForRepo resolves the merge signal of a repository from the same
// per-owner forge routing the REST client and the workspace clone use.
func MergeSignalForRepo(repo string) MergeSignal {
	slug := normalizeRepoSlug(repo)
	if slug == "" {
		// Without a repository there is no gate to name; an invented host would
		// read as a resolved signal.
		return MergeSignal{}
	}
	onForgejo := githublinks.RepoOnForgejo(slug)

	host := hostOf(githublinks.WebBaseForRepo(slug))
	if host == "" {
		// A Forgejo deployment that configured only the REST base still has a
		// gate; it is the same host, so the API base names it.
		host = hostOf(githublinks.APIBaseForRepo(slug))
	}

	signal := MergeSignal{Host: host, Mirror: onForgejo}
	if onForgejo {
		signal.Source = "the forge pull request's commit status (the only CI that runs for this repository)"
	} else {
		signal.Source = "the GitHub pull request's check rollup"
	}
	return signal
}

// ChecksURLFor renders the per-pull-request URL that shows the gate state on the
// host the signal names. Forgejo exposes a pull request at /pulls/<n> and GitHub
// exposes its checks at /pull/<n>/checks; the mirror host never gets a URL
// because its check state is not the gate.
func (s MergeSignal) ChecksURLFor(repo string, number int) string {
	if s.Host == "" || number <= 0 {
		return ""
	}
	slug := normalizeRepoSlug(repo)
	if slug == "" {
		return ""
	}
	scheme := "https"
	base := scheme + "://" + s.Host + "/" + slug
	if s.Mirror {
		return base + "/pulls/" + strconv.Itoa(number)
	}
	return base + "/pull/" + strconv.Itoa(number) + "/checks"
}

// ReadRollup classifies a check rollup that belongs to the host the signal names.
// `total` is the number of checks the host reported, `failing` how many of them
// did not pass. A rollup on a host that is not the gate is never green or failed.
func (s MergeSignal) ReadRollup(total, failing int) RollupReading {
	switch {
	case total <= 0:
		if s.Mirror {
			return RollupMirrorNotApplicable
		}
		return RollupUnevaluable
	case failing > 0:
		return RollupFailed
	default:
		return RollupGreen
	}
}

// MergeVerdict is the fail-closed merge decision for one pull request
// (ci#1212, clause 2). `Allowed` is true only when the gate host reported checks
// and all of them passed.
type MergeVerdict struct {
	Allowed bool
	Reading RollupReading
	Reason  string
}

// Verdict decides whether a pull request against `baseBranch` may be merged.
// An empty rollup is never a pass: on the gate host it is unevaluable, and on a
// mirror it is not applicable, and both are reported as blocking.
func (s MergeSignal) Verdict(baseBranch string, total, failing int) MergeVerdict {
	reading := s.ReadRollup(total, failing)
	base := strings.TrimSpace(baseBranch)
	if base != "dev" {
		return MergeVerdict{
			Reading: reading,
			Reason:  "this gate only decides pull requests against `dev`; base `" + base + "` is decided elsewhere",
		}
	}
	switch reading {
	case RollupGreen:
		return MergeVerdict{
			Allowed: true,
			Reading: reading,
			Reason:  fmt.Sprintf("all %d checks on %s passed", total, s.Host),
		}
	case RollupFailed:
		return MergeVerdict{
			Reading: reading,
			Reason:  fmt.Sprintf("%d of %d checks on %s did not pass", failing, total, s.Host),
		}
	case RollupMirrorNotApplicable:
		return MergeVerdict{
			Reading: reading,
			Reason: "no checks ran: " + s.Host + " is the gate host and github.com only carries a mirror, " +
				"so the empty GitHub rollup is not applicable and is not a pass",
		}
	default:
		return MergeVerdict{
			Reading: reading,
			Reason:  "no checks ran on " + s.Host + ": an empty check rollup is never a pass",
		}
	}
}

// Instruction renders the sentence a pull request body has to carry so the next
// reader does not misread an empty mirror rollup (ci#1212, clause 3).
func (s MergeSignal) Instruction(repo string) string {
	if s.Host == "" {
		return ""
	}
	slug := normalizeRepoSlug(repo)
	if !s.Mirror {
		return s.Host + " is the CI host of record for " + slug +
			"; an empty check rollup on a pull request against `dev` means no check ran and must not be read as green (ci#1212)."
	}
	return "this repository lives on " + s.Host + " and github.com carries a force-pushed mirror of its branches, " +
		"so an empty GitHub check rollup is not applicable - the green state has to be read from the forge pull request (ci#1212)."
}

// hostOf returns the hostname of a base URL, or "" when it carries none.
func hostOf(base string) string {
	trimmed := strings.TrimSpace(base)
	if trimmed == "" {
		return ""
	}
	if i := strings.Index(trimmed, "://"); i >= 0 {
		trimmed = trimmed[i+3:]
	}
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		trimmed = trimmed[:i]
	}
	return trimmed
}
