// Forge-aware issue references (ci#1207).
//
// The automatic development loop no longer reads its tickets from github.com
// alone: the tickets it works through live in `msgmate-io/open-chat-go-ci` on the
// Forgejo instance at git.msgmate.io, and the deployment the loop verifies is
// ci.msgmate.io. A helper that only knows `api.github.com` therefore cannot name
// the ticket a run is about, cannot turn the URL the forge API hands back into a
// clickable link, and silently rewrites a Forgejo URL into a github.com one that
// holds no such ticket.
//
// The shapes differ by forge:
//
//	github.com     web  https://github.com/{o}/{r}/issues/{n}
//	               api  https://api.github.com/repos/{o}/{r}/issues/{n}
//	git.msgmate.io web  https://git.msgmate.io/{o}/{r}/issues/{n}
//	               api  https://git.msgmate.io/api/v1/repos/{o}/{r}/issues/{n}
//
// IssueRef is the loop's unit of work and survives a round trip
// (WebURL -> ParseIssueURL -> APIURL) without changing forge, slug or number.
package githublinks

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ForgejoHost is the Forgejo instance that hosts the authoritative CI
// repositories and the private ticket tracker.
const ForgejoHost = "git.msgmate.io"

// CITrackerSlug is the repository the automatic development loop takes its
// tickets from (`ci#<n>`).
const CITrackerSlug = "msgmate-io/open-chat-go-ci"

// ForgejoAPIPrefix is the REST prefix of the Forgejo instance.
const ForgejoAPIPrefix = "/api/v1/repos/"

// Forge names a code host whose issue surface the loop can read.
type Forge string

const (
	// ForgeGitHub is github.com (web) / api.github.com (REST).
	ForgeGitHub Forge = "github"
	// ForgeForgejo is the Forgejo instance at ForgejoHost.
	ForgeForgejo Forge = "forgejo"
	// ForgeUnknown is any host the loop has no read path for.
	ForgeUnknown Forge = ""
)

// Resource kinds, so a pull request is not mistaken for an issue.
const (
	KindIssue = "issues"
	KindPull  = "pulls"
)

// ForgeOfHost maps a hostname to its forge.
func ForgeOfHost(host string) Forge {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case gitHubWebHost, gitHubAPIHost:
		return ForgeGitHub
	case ForgejoHost:
		return ForgeForgejo
	default:
		return ForgeUnknown
	}
}

// APIBaseOfForge is the REST base the loop talks to for a forge. The slash-less
// form is returned so callers can append `/repos/{o}/{r}/...` unchanged: that
// suffix is identical on github.com and on Forgejo, only the base differs.
func APIBaseOfForge(forge Forge) string {
	switch forge {
	case ForgeGitHub:
		return "https://" + gitHubAPIHost
	case ForgeForgejo:
		return "https://" + ForgejoHost + strings.TrimSuffix(ForgejoAPIPrefix, "/")
	default:
		return ""
	}
}

// APIBaseOfURL is APIBaseOfForge for an arbitrary forge URL. It is empty for a
// host the loop cannot read, so a caller can distinguish "no forge configured"
// from "github by default" instead of silently posting a Forgejo URL to GitHub.
func APIBaseOfURL(raw string) string {
	return APIBaseOfForge(ForgeOfURL(raw))
}

// ForgeOfURL maps a repository remote or a forge URL to its forge.
func ForgeOfURL(raw string) Forge {
	parsed, ok := parseAnyURL(raw)
	if !ok {
		return ForgeUnknown
	}
	return ForgeOfHost(parsed.Hostname())
}

// IssueRef is one ticket (or pull request) on a named forge.
type IssueRef struct {
	Forge  Forge
	Host   string
	Slug   string
	Number int
	Kind   string
}

// ParseIssueURL parses an issue or pull URL from any supported forge, in its web
// or REST-API shape. A trailing slash, a query string and a fragment are
// tolerated. It returns false for anything it cannot attribute to a known forge,
// because a URL the loop cannot read must never be mistaken for one it can.
func ParseIssueURL(raw string) (IssueRef, bool) {
	parsed, ok := parseAnyURL(raw)
	if !ok {
		return IssueRef{}, false
	}
	forge := ForgeOfHost(parsed.Hostname())
	if forge == ForgeUnknown {
		return IssueRef{}, false
	}
	path := strings.Trim(parsed.EscapedPath(), "/")
	if forge == ForgeForgejo {
		path = strings.Trim(strings.TrimPrefix("/"+path, ForgejoAPIPrefix), "/")
	} else {
		path = strings.Trim(strings.TrimPrefix("/"+path, gitHubReposPath), "/")
	}
	parts := strings.Split(path, "/")
	if len(parts) < 4 {
		return IssueRef{}, false
	}
	slug, ok := normalizeSlug(parts[0] + "/" + parts[1])
	if !ok {
		return IssueRef{}, false
	}
	kind, ok := normalizeKind(parts[2])
	if !ok {
		return IssueRef{}, false
	}
	number, ok := parseNumber(parts[3])
	if !ok {
		return IssueRef{}, false
	}
	return IssueRef{Forge: forge, Host: strings.ToLower(parsed.Hostname()), Slug: slug, Number: number, Kind: kind}, true
}

// ParseIssueRef parses the short references agents and triggers write: a
// canonical URL, `<host>/<owner>/<repo>#<n>`, `owner/repo#<n>`, or a bare
// `ci#<n>` / `gh#<n>` / `#<n>` ticket number. A bare number is a ticket of the
// loop's own tracker: `ci#` on the Forgejo instance, `gh#` on github.com. A ref
// that cannot be resolved is rejected rather than guessed at.
func ParseIssueRef(raw, fallbackHost string) (IssueRef, bool) {
	if ref, ok := ParseIssueURL(raw); ok {
		return ref, true
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return IssueRef{}, false
	}
	host := strings.ToLower(strings.TrimSpace(fallbackHost))
	if host == "" {
		host = ForgejoHost
	}
	fallbackForge := ForgeOfHost(host)
	if fallbackForge == ForgeUnknown {
		return IssueRef{}, false
	}
	lower := strings.ToLower(value)
	switch {
	case strings.HasPrefix(lower, "gh#"):
		number, ok := parseNumber(strings.TrimPrefix(lower, "gh#"))
		if !ok {
			return IssueRef{}, false
		}
		return IssueRef{Forge: ForgeGitHub, Host: gitHubWebHost, Slug: CITrackerSlug, Number: number, Kind: KindIssue}, true
	case strings.HasPrefix(lower, "ci#"), strings.HasPrefix(lower, "#"):
		number, ok := parseNumber(strings.TrimPrefix(strings.TrimPrefix(lower, "ci#"), "#"))
		if !ok {
			return IssueRef{}, false
		}
		return IssueRef{Forge: fallbackForge, Host: host, Slug: CITrackerSlug, Number: number, Kind: KindIssue}, true
	}
	// `<host>/<owner>/<repo>#<n>` or `<owner>/<repo>#<n>`.
	hash := strings.LastIndex(value, "#")
	if hash <= 0 {
		return IssueRef{}, false
	}
	number, ok := parseNumber(value[hash+1:])
	if !ok {
		return IssueRef{}, false
	}
	fields := strings.Split(strings.Trim(value[:hash], "/"), "/")
	switch len(fields) {
	case 3:
		refForge := ForgeOfHost(fields[0])
		if refForge == ForgeUnknown {
			return IssueRef{}, false
		}
		slug, ok := normalizeSlug(fields[1] + "/" + fields[2])
		if !ok {
			return IssueRef{}, false
		}
		return IssueRef{Forge: refForge, Host: strings.ToLower(fields[0]), Slug: slug, Number: number, Kind: KindIssue}, true
	case 2:
		slug, ok := normalizeSlug(fields[0] + "/" + fields[1])
		if !ok {
			return IssueRef{}, false
		}
		return IssueRef{Forge: fallbackForge, Host: host, Slug: slug, Number: number, Kind: KindIssue}, true
	default:
		return IssueRef{}, false
	}
}

// TrackerRef is the reference of a ticket of the loop's own CI tracker on the
// Forgejo instance, i.e. what a bare `ci#<n>` means.
func TrackerRef(number int) IssueRef {
	return IssueRef{Forge: ForgeForgejo, Host: ForgejoHost, Slug: CITrackerSlug, Number: number, Kind: KindIssue}
}

// WebURL renders the human-browsable URL of the reference. A pull request keeps
// its `/pulls/` kind, so a link never points at an unrelated issue number.
func (r IssueRef) WebURL() string {
	host := r.Host
	if host == "" {
		host = hostForForge(r.Forge)
	}
	if host == gitHubAPIHost {
		host = gitHubWebHost
	}
	if host == "" || r.Slug == "" || r.Number <= 0 {
		return ""
	}
	return fmt.Sprintf("https://%s/%s/%s/%d", host, r.Slug, kindOrIssue(r.Kind), r.Number)
}

// APIURL renders the REST endpoint the loop polls for the reference.
func (r IssueRef) APIURL() string {
	host := r.Host
	if host == "" {
		host = hostForForge(r.Forge)
	}
	if r.Slug == "" || r.Number <= 0 {
		return ""
	}
	switch ForgeOfHost(host) {
	case ForgeGitHub:
		return fmt.Sprintf("https://%s/repos/%s/%s/%d", gitHubAPIHost, r.Slug, kindOrIssue(r.Kind), r.Number)
	case ForgeForgejo:
		return fmt.Sprintf("https://%s%s%s/%s/%d", ForgejoHost, ForgejoAPIPrefix, r.Slug, kindOrIssue(r.Kind), r.Number)
	default:
		return ""
	}
}

// Reference renders the short `owner/repo#n` form used in commits, PR bodies and
// dispatch tags.
func (r IssueRef) Reference() string {
	return fmt.Sprintf("%s#%d", r.Slug, r.Number)
}

// TrackerLine renders the merge-gate tracker line of the reference. It has to
// stand alone on its own line, unscoped and unformatted, or the gate (ci#813)
// treats the pull request as unlinked.
func (r IssueRef) TrackerLine() string {
	return "Closes " + r.Reference()
}

func hostForForge(forge Forge) string {
	switch forge {
	case ForgeGitHub:
		return gitHubWebHost
	case ForgeForgejo:
		return ForgejoHost
	default:
		return ""
	}
}

func normalizeKind(raw string) (string, bool) {
	switch strings.ToLower(raw) {
	case "issue", KindIssue:
		return KindIssue, true
	case "pull", "pulls", "merge_requests":
		return KindPull, true
	default:
		return "", false
	}
}

func kindOrIssue(kind string) string {
	if kind == KindPull {
		return KindPull
	}
	return KindIssue
}

// parseAnyURL accepts a full URL, an ssh remote (`git@host:owner/repo.git`) and a
// plain `host/owner/repo` path, so a caller can hand it an origin remote.
func parseAnyURL(raw string) (*url.URL, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, false
	}
	if !strings.Contains(value, "://") {
		// scp-like: git@host:owner/repo.git
		if at := strings.Index(value, "@"); at >= 0 {
			rest := value[at+1:]
			if colon := strings.Index(rest, ":"); colon > 0 {
				host := rest[:colon]
				path := strings.TrimSuffix(rest[colon+1:], ".git")
				return &url.URL{Scheme: "https", Host: host, Path: "/" + strings.TrimPrefix(path, "/")}, true
			}
		}
		if strings.Contains(value, "@") || !strings.Contains(value, "/") {
			return nil, false
		}
		parsed, err := url.Parse("https://" + strings.TrimSuffix(value, ".git"))
		if err != nil || parsed.Host == "" {
			return nil, false
		}
		return parsed, true
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return nil, false
	}
	return parsed, true
}

func normalizeSlug(slug string) (string, bool) {
	trimmed := strings.Trim(strings.TrimSuffix(strings.TrimSpace(slug), ".git"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	return strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1]), true
}

func parseNumber(raw string) (int, bool) {
	number, err := strconv.Atoi(strings.Trim(strings.TrimSpace(raw), "/"))
	if err != nil || number <= 0 {
		return 0, false
	}
	return number, true
}
