// Package forge resolves the REST coordinates of the code forges the automatic
// development loop talks to (open-chat-go-ci#1207):
//
//   - the public GitHub host (github.com / api.github.com), and
//   - the self-hosted Forgejo instance that hosts the private CI tracker
//     (git.msgmate.io/msgmate-io/open-chat-go-ci).
//
// The loop used to be GitHub-only: tracker URLs, REST endpoints, review
// verdicts and the Authorization scheme were spelled for GitHub everywhere. The
// Forgejo migration moved the ci tracker to git.msgmate.io, where the same
// endpoints exist under a different API root and two wire details differ:
//
//	                    GitHub                     Forgejo (git.msgmate.io)
//	api root            https://api.github.com     https://git.msgmate.io/api/v1
//	issue comments      /repos/{o}/{r}/issues/{n}/comments  (same path)
//	pull reviews        /repos/{o}/{r}/pulls/{n}/reviews    (same path)
//	approve verdict     APPROVE                    APPROVED
//	auth header value   "Bearer <token>"           "token <token>"
//	human issue URL     https://github.com/{o}/{r}/issues/{n}
//	                    https://git.msgmate.io/{o}/{r}/issues/{n}
//
// Sending GitHub's "Bearer"/"APPROVE" to Forgejo fails with a 401 / "invalid
// event", which reads like a permission or config problem and silently stops
// the loop - so the forge has to be a value, not an assumption.
//
// Everything here is pure (no network, no env, no globals): callers pass the
// URL or host they were given and get concrete coordinates back, so the same
// code serves the post-interaction executor, the relayed chat links and their
// tests.
package forge

import (
	"net/url"
	"strconv"
	"strings"
)

// Kind identifies one supported forge.
type Kind string

const (
	// KindGitHub is the public github.com forge.
	KindGitHub Kind = "github"
	// KindForgejo is the self-hosted Forgejo forge (git.msgmate.io).
	KindForgejo Kind = "forgejo"
)

const (
	gitHubAPIHost = "api.github.com"
	gitHubWebHost = "github.com"
	forgejoHost   = "git.msgmate.io"

	gitHubAPIBase = "https://api.github.com"
	gitHubWebBase = "https://github.com"
	forgejoAPIURL = "https://" + forgejoHost + "/api/v1"
	forgejoWebURL = "https://" + forgejoHost

	apiV1Prefix = "/api/v1"
	reposPath   = "/repos/"
)

// Target is the resolved coordinate set of one forge.
type Target struct {
	// Kind is the forge family (github or forgejo).
	Kind Kind
	// APIBase is the REST API root without a trailing slash
	// (https://api.github.com, https://git.msgmate.io/api/v1).
	APIBase string
	// WebBase is the browsable root without a trailing slash.
	WebBase string
}

// Known reports whether the target was resolved to a supported forge.
func (t Target) Known() bool {
	return t.Kind != "" && t.APIBase != "" && t.WebBase != ""
}

// GitHub returns the public GitHub target.
func GitHub() Target {
	return Target{Kind: KindGitHub, APIBase: gitHubAPIBase, WebBase: gitHubWebBase}
}

// Forgejo returns the git.msgmate.io Forgejo target.
func Forgejo() Target {
	return Target{Kind: KindForgejo, APIBase: forgejoAPIURL, WebBase: forgejoWebURL}
}

// FromKind maps a forge name carried by a config or dispatch field to its
// target. Unknown names resolve to ok=false so a caller can fall back to the
// URL-derived or default target instead of guessing.
func FromKind(kind string) (Target, bool) {
	switch Kind(strings.ToLower(strings.TrimSpace(kind))) {
	case KindGitHub, "gh":
		return GitHub(), true
	case KindForgejo, "gitea", "codeberg":
		return Forgejo(), true
	default:
		return Target{}, false
	}
}

// Resolve maps a URL or bare host that belongs to a supported forge to its
// target. It accepts the web form (https://git.msgmate.io/o/r/issues/1), the
// API form (https://git.msgmate.io/api/v1/repos/o/r/issues/1,
// https://api.github.com/repos/o/r/issues/1), a https/scp git remote
// (https://git.msgmate.io/o/r.git, git@git.msgmate.io:o/r.git) and a bare host
// (git.msgmate.io). Unknown hosts resolve to ok=false.
func Resolve(raw string) (Target, bool) {
	host, scheme := hostOf(raw)
	switch {
	case host == "":
		return Target{}, false
	case host == gitHubAPIHost, host == gitHubWebHost, host == "www."+gitHubWebHost:
		return GitHub(), true
	case host == forgejoHost:
		target := Forgejo()
		if scheme != "" && scheme != "https" {
			target.APIBase = scheme + "://" + forgejoHost + apiV1Prefix
			target.WebBase = scheme + "://" + forgejoHost
		}
		return target, true
	}
	return Target{}, false
}

// ResolveTarget is the "config first, then URL, then GitHub" resolution the
// post-interaction executor uses: an explicit forge kind wins, then a URL hint
// (issue_url, pull_url or a repo given as a URL), and only then the public
// GitHub default that keeps existing GitHub dispatches working unchanged.
func ResolveTarget(kind, urlHint string) Target {
	if target, ok := FromKind(kind); ok {
		return target
	}
	if target, ok := Resolve(strings.TrimSpace(urlHint)); ok {
		return target
	}
	return GitHub()
}

// hostOf extracts the lower-cased host (and scheme, "" when the input carried
// none) of a URL, an scp-style git remote or a bare host.
func hostOf(raw string) (host string, scheme string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", ""
	}
	if strings.HasPrefix(value, "git@") {
		// scp-style remote: git@git.msgmate.io:msgmate-io/open-chat-go-ci.git
		rest := strings.TrimPrefix(value, "git@")
		if idx := strings.Index(rest, ":"); idx > 0 {
			return strings.ToLower(rest[:idx]), ""
		}
		return "", ""
	}
	if !strings.Contains(value, "://") {
		host := value
		if idx := strings.Index(host, "/"); idx >= 0 {
			host = host[:idx]
		}
		return strings.ToLower(strings.TrimSpace(host)), ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return "", ""
	}
	return strings.ToLower(parsed.Hostname()), parsed.Scheme
}

// IssueCommentURL renders the issue-comment collection endpoint
// (POST <api>/repos/{owner}/{repo}/issues/{n}/comments).
func (t Target) IssueCommentURL(repo string, number int) string {
	base := t.issueBase(repo, number)
	if base == "" {
		return ""
	}
	return base + "/comments"
}

// IssueURL renders the issue endpoint (GET <api>/repos/{owner}/{repo}/issues/{n}).
func (t Target) IssueURL(repo string, number int) string {
	return t.issueBase(repo, number)
}

// PullURL renders the pull-request endpoint (GET <api>/repos/{o}/{r}/pulls/{n}).
func (t Target) PullURL(repo string, number int) string {
	return t.pullBase(repo, number)
}

// PullReviewURL renders the review collection endpoint of one pull request
// (POST <api>/repos/{owner}/{repo}/pulls/{n}/reviews).
func (t Target) PullReviewURL(repo string, number int) string {
	base := t.pullBase(repo, number)
	if base == "" {
		return ""
	}
	return base + "/reviews"
}

func (t Target) issueBase(repo string, number int) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if !t.Known() || slug == "" || number <= 0 {
		return ""
	}
	return t.APIBase + reposPath + slug + "/issues/" + strconv.Itoa(number)
}

func (t Target) pullBase(repo string, number int) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if !t.Known() || slug == "" || number <= 0 {
		return ""
	}
	return t.APIBase + reposPath + slug + "/pulls/" + strconv.Itoa(number)
}

// ReviewEvent maps a caller's review verdict onto the forge's own spelling.
// GitHub answers APPROVE / REQUEST_CHANGES / COMMENT while Forgejo answers
// APPROVED / REQUEST_CHANGES / COMMENT; sending GitHub's APPROVE to Forgejo is
// rejected as an invalid event and the review is lost. Anything that is not an
// explicit approval or change request (an empty value included) normalizes to
// COMMENT on both forges, so a review never changes a pull request's merge
// state by accident.
func (t Target) ReviewEvent(raw string) string {
	const (
		eventApprove        = "APPROVE"
		eventApproved       = "APPROVED"
		eventRequestChanges = "REQUEST_CHANGES"
		eventComment        = "COMMENT"
	)
	switch strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), "-", "_")) {
	case eventApprove, eventApproved:
		if t.Kind == KindForgejo {
			return eventApproved
		}
		return eventApprove
	case eventRequestChanges, "REQUEST_CHANGE":
		return eventRequestChanges
	default:
		return eventComment
	}
}

// AuthHeader renders the Authorization header value the forge accepts for a
// personal access token: GitHub uses the Bearer scheme, Forgejo the token
// scheme. Sending the wrong scheme yields a 401 that reads like a permission
// problem. An empty token yields an empty header so callers can skip the call.
func (t Target) AuthHeader(token string) string {
	value := strings.TrimSpace(token)
	if value == "" {
		return ""
	}
	if t.Kind == KindForgejo {
		return "token " + value
	}
	return "Bearer " + value
}

// HumanURL converts a forge REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent triggers and
// notifications are clickable in the chat UI:
//
//	https://api.github.com/repos/{o}/{r}/issues/{n}        => https://github.com/{o}/{r}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{o}/{r}/pulls/{n} => https://git.msgmate.io/{o}/{r}/pulls/{n}
//
// Values that are not API URLs of a supported forge (already human URLs, empty
// strings, unrelated URLs) are returned trimmed and otherwise unchanged, so the
// helper is safe to apply unconditionally - a web URL never gets an /api/v1
// prefix or a second host.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	target, ok := Resolve(parsed.Hostname())
	if !ok {
		return trimmed
	}
	path := parsed.EscapedPath()
	rest := ""
	switch {
	case strings.HasPrefix(path, apiV1Prefix+reposPath):
		rest = strings.TrimPrefix(path, apiV1Prefix+reposPath)
	case target.Kind == KindGitHub && strings.HasPrefix(path, reposPath):
		rest = strings.TrimPrefix(path, reposPath)
	default:
		return trimmed
	}
	rest = strings.Trim(rest, "/")
	if rest == "" {
		return trimmed
	}
	return target.WebBase + "/" + rest
}

// HumanIssueURL builds the browsable issue/PR URL for a repository slug and
// number on the target forge (the form the dispatch payloads relay).
func (t Target) HumanIssueURL(repo string, number int) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if !t.Known() || slug == "" || number <= 0 {
		return ""
	}
	return t.WebBase + "/" + slug + "/issues/" + strconv.Itoa(number)
}

// RepoFromURL extracts the owner/repo slug of a supported forge web or API URL.
// It returns "" for other hosts and for URLs that carry no repository.
func RepoFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if _, ok := Resolve(trimmed); !ok {
		return ""
	}
	path := ""
	if parsed, err := url.Parse(trimmed); err == nil && parsed != nil {
		path = parsed.EscapedPath()
	}
	path = strings.TrimPrefix(path, apiV1Prefix)
	path = strings.TrimPrefix(path, reposPath)
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	owner := strings.TrimSuffix(parts[0], ".git")
	repo := strings.TrimSuffix(parts[1], ".git")
	if owner == "" || repo == "" {
		return ""
	}
	return owner + "/" + repo
}
