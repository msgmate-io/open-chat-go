// Package ticketcontinuity keeps the automatic development loop on one branch
// per tracker ticket.
//
// Before ci#1207 the loop opened a *fresh* branch and pull request for every
// dispatch of a ticket, so a single tracker issue produced a crowd of
// overlapping pull requests against `dev` (ci#1207 observed eight of them, all
// labelled `test`, all implementing halves of the same change). The loop only
// continues a ticket when it can tell that an open pull request already serves
// it - that decision is implemented here, as a pure predicate, so it is unit
// tested instead of being re-derived inside the agent prompt.
package ticketcontinuity

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Ref is a tracker ticket reference, e.g. msgmate-io/open-chat-go-ci#1207.
type Ref struct {
	Owner  string
	Repo   string
	Number int
}

// String renders the canonical owner/repo#number form used in tracker lines.
func (r Ref) String() string {
	return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number)
}

// Valid reports whether the reference carries everything a tracker line needs.
func (r Ref) Valid() bool {
	return r.Owner != "" && r.Repo != "" && r.Number > 0
}

// PullRequest is the slice of a pull request the loop needs to make the
// continuation decision.
type PullRequest struct {
	Number     int
	HeadBranch string
	Body       string
	Draft      bool
}

// trackerLine matches the standalone tracker line the ci#813 merge gate reads.
// The gate is anchored, so a bullet, a bold marker or a backtick span makes the
// pull request "unlinked" and the line must be matched the same way here.
var trackerLine = regexp.MustCompile(`(?m)^[Cc]loses[ \t]+([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([0-9]+)[ \t]*$`)

// issuePath matches the Forgejo/GitHub issue URL of a ticket, which is what the
// dispatch payload carries when the ticket lives on git.msgmate.io.
var issuePath = regexp.MustCompile(`(?i)/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/issues/([0-9]+)(?:[/?#]|$)`)

// ParseTrackerLine returns every tracker reference a pull request body declares.
func ParseTrackerLine(body string) []Ref {
	var refs []Ref
	for _, m := range trackerLine.FindAllStringSubmatch(body, -1) {
		n, err := strconv.Atoi(m[3])
		if err != nil || n <= 0 {
			continue
		}
		refs = append(refs, Ref{Owner: m[1], Repo: m[2], Number: n})
	}
	return refs
}

// RefFromIssueURL extracts a ticket reference from an issue URL or api path, so
// the same code accepts https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207
// and the /api/v1/repos/<owner>/<repo>/issues/<n> form.
func RefFromIssueURL(raw string) (Ref, bool) {
	m := issuePath.FindStringSubmatch(raw)
	if m == nil {
		return Ref{}, false
	}
	n, err := strconv.Atoi(m[3])
	if err != nil || n <= 0 {
		return Ref{}, false
	}
	return Ref{Owner: m[1], Repo: m[2], Number: n}, true
}

// branchTicket matches a ticket number that appears as its own path or word
// segment of a branch name (feat/ci1207-x, fix-1207, ticket/1207) and does not
// match a longer number that merely contains it (ci#1207 must not match 12078).
var branchTicket = regexp.MustCompile(`(?:^|[^0-9])([0-9]{3,6})(?:[^0-9]|$)`)

// branchNumbers returns the numeric segments of a branch name.
func branchNumbers(branch string) map[int]bool {
	out := map[int]bool{}
	for _, m := range branchTicket.FindAllStringSubmatch(branch, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			out[n] = true
		}
	}
	return out
}

// Serves reports whether the pull request already serves the ticket, either
// because its body declares the anchored tracker line or because its head branch
// names the ticket number. A body that merely mentions the ticket in prose does
// not count: the merge gate would not link it either.
func Serves(pr PullRequest, ref Ref) bool {
	if !ref.Valid() {
		return false
	}
	for _, declared := range ParseTrackerLine(pr.Body) {
		if strings.EqualFold(declared.Owner, ref.Owner) &&
			strings.EqualFold(declared.Repo, ref.Repo) &&
			declared.Number == ref.Number {
			return true
		}
	}
	return branchNumbers(pr.HeadBranch)[ref.Number]
}

// ExistingPullRequest returns the pull request the loop should continue for the
// ticket: the matching one with the lowest number, i.e. the branch that was
// opened first. Continuing it keeps the review, the CI history and the ticket
// link instead of starting a ninth parallel attempt.
func ExistingPullRequest(prs []PullRequest, ref Ref) (PullRequest, bool) {
	var best PullRequest
	found := false
	for _, pr := range prs {
		if !Serves(pr, ref) {
			continue
		}
		if !found || pr.Number < best.Number {
			best, found = pr, true
		}
	}
	return best, found
}

// StatusWriteBackFlag is the flag that makes the ticket write-back idempotent.
// It is exported so the preflight can verify that the dispatch prompt still
// tells the agent how to close the turn on the tracker ticket instead of only
// in its own chat (ci#1207).
const StatusWriteBackFlag = "--comment-if-changed"

// Instruction renders the dispatch instruction that keeps the loop on one branch
// per ticket. It is appended to the implementation prompt so the agent resolves
// the ticket to its existing pull request before creating a new one.
func Instruction(ref Ref) string {
	if !ref.Valid() {
		return ""
	}
	var b strings.Builder
	b.WriteString("Ticket continuity (ci#1207):\n")
	fmt.Fprintf(&b, "- This dispatch serves ticket %s. It may already have an open pull request\n", ref)
	b.WriteString("  from an earlier dispatch; check before you branch.\n")
	b.WriteString("- Continue the pull request that already serves the ticket - the one whose body\n")
	b.WriteString("  carries the anchored tracker line or whose head branch names the ticket\n")
	b.WriteString("  number - and push your work there. Reuse its branch; do not retarget it.\n")
	b.WriteString("- Open a new branch and pull request only when no open pull request serves the\n")
	b.WriteString("  ticket. Never open a second pull request for the same ticket number.\n")
	if body := TrackerLine(ref); body != "" {
		// The ci#813 gate anchors the line at column 0, so it must not be
		// rendered as an indented bullet sub-line: an agent copying it verbatim
		// would otherwise produce an unlinked pull request.
		fmt.Fprintf(&b, "- Keep the standalone tracker line in the pull request body, at column 0\n  and on its own line, exactly as:\n%s\n", body)
	}
	// Opening the pull request is not the end of the turn: this ticket lives on
	// the tracker repository, so a status that only exists in the agent's chat
	// leaves the ticket looking untouched - which is indistinguishable from a
	// stalled loop for whoever reads the tracker next.
	b.WriteString("- When the turn ends, write the status back onto the tracker ticket with\n")
	fmt.Fprintf(&b, "  `forgejo_pr.py ... --comment-file <status.md> %s` (see\n", StatusWriteBackFlag)
	b.WriteString("  DEVELOPMENT.md): one status per state, never one per retry.\n")
	return b.String()
}

// TrackerLine renders the anchored tracker line the ci#813 merge gate requires
// for a ticket.
func TrackerLine(ref Ref) string {
	if !ref.Valid() {
		return ""
	}
	return "Closes " + ref.String()
}
