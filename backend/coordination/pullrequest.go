package coordination

import "strings"

// closeKeywords are the closing keywords a forge honours on a pull request
// body. They are matched case-insensitively at the start of a line.
var closeKeywords = []string{
	"close", "closes", "closed",
	"fix", "fixes", "fixed",
	"resolve", "resolves", "resolved",
}

// PullRequest is the minimal view of one pull request the dispatcher needs to
// decide whether a ticket is already being developed. Number and State are the
// forge's own values; Body is the raw description the claim is parsed from.
type PullRequest struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Body   string `json:"body"`
}

// IsOpen reports whether the pull request is still in flight. An empty state is
// treated as open: the forge listing is already filtered by the caller in that
// case, and refusing an unknown state would silently allow a duplicate.
func (pr PullRequest) IsOpen() bool {
	state := strings.ToLower(strings.TrimSpace(pr.State))
	return state == "" || state == "open" || state == "opened"
}

// ClaimedTickets returns the ticket numbers a pull request body claims as
// closed. The match is anchored at the start of a line - the same rule the CI
// merge gate applies - so a body that merely mentions a ticket in prose does not
// claim it: a false claim would make the loop believe a ticket is in flight and
// stall it, a missed claim only costs one duplicate.
//
// Both the bare form (`Closes #1207`) and the cross-repository form the loop
// actually writes (`Closes msgmate-io/open-chat-go-ci#1207`) are accepted,
// because the ticket tracker is its own repository on git.msgmate.io.
func ClaimedTickets(body string) []string {
	var claimed []string
	seen := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		ticket := claimedTicketOfLine(line)
		if ticket == "" || seen[ticket] {
			continue
		}
		seen[ticket] = true
		claimed = append(claimed, ticket)
	}
	return claimed
}

// claimedTicketOfLine parses one line of a pull request body.
func claimedTicketOfLine(line string) string {
	trimmed := strings.TrimLeft(strings.TrimSpace(line), "-*+ \t")
	lower := strings.ToLower(trimmed)
	for _, keyword := range closeKeywords {
		if !strings.HasPrefix(lower, keyword) {
			continue
		}
		rest := trimmed[len(keyword):]
		// The keyword must be a word of its own (`Fixes:` and `closes #12` pass,
		// `closedby` does not).
		if rest != "" {
			if c := rest[0]; c != ':' && c != '#' && c != ' ' && c != '\t' {
				continue
			}
		}
		return ticketNumber(rest)
	}
	return ""
}

// ticketNumber extracts the trailing number of a reference such as
// `msgmate-io/open-chat-go-ci#1207`, `#1207` or `1207`.
func ticketNumber(ref string) string {
	ref = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), ":"))
	hash := strings.LastIndex(ref, "#")
	if hash < 0 {
		return onlyDigits(ref)
	}
	return onlyDigits(ref[hash+1:])
}

func onlyDigits(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return strings.TrimLeft(value, "0")
}

// OpenPullRequestForTicket returns the open pull request that already develops
// the ticket, if any (ci#1207).
//
// The automatic development loop used to dispatch a fresh agent for every
// webhook delivery and let it open a pull request of its own, which is how one
// CI ticket accumulated more than twenty competing pull requests. The
// dispatcher asks this first and, when it returns ok, continues the existing
// pull request instead of starting a duplicate. The lowest number wins so the
// choice is stable across dispatches.
func OpenPullRequestForTicket(ticket string, prs []PullRequest) (PullRequest, bool) {
	want := ticketRefNumber(ticket)
	if want == "" {
		return PullRequest{}, false
	}
	var best PullRequest
	found := false
	for _, pr := range prs {
		if !pr.IsOpen() {
			continue
		}
		if !claimsTicket(pr.Body, want) {
			continue
		}
		if !found || pr.Number < best.Number {
			best, found = pr, true
		}
	}
	return best, found
}

// ticketRefNumber reduces `ci#1207`, `#1207`,
// `msgmate-io/open-chat-go-ci#1207` and `1207` to the bare ticket number so
// callers may pass whatever the webhook delivered. The lane-spelling rules of
// normaliseTicket (ci#744) apply first, then the last `#` segment is taken. A
// reference that carries no number yields "", which never matches a claim - an
// unidentifiable ticket must not be silently merged into an existing pull
// request.
func ticketRefNumber(ticket string) string {
	canonical := normaliseTicket(ticket)
	if hash := strings.LastIndex(canonical, "#"); hash >= 0 {
		canonical = canonical[hash+1:]
	}
	return onlyDigits(canonical)
}

func claimsTicket(body, want string) bool {
	for _, claimed := range ClaimedTickets(body) {
		if claimed == want {
			return true
		}
	}
	return false
}
