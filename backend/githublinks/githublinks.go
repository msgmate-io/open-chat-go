// Package githublinks normalizes issue/pull-request links so that the same
// helpers serve every tracker the fleet talks to: GitHub (api.github.com) and a
// self-hosted Forgejo/Gitea instance (ci#1207: the open-chat-go-ci tracker lives
// at git.msgmate.io/msgmate-io/open-chat-go-ci).
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost = "api.github.com"
	gitHubWebHost = "github.com"

	// DefaultAPIBase is the REST base used when nothing else is configured.
	DefaultAPIBase = "https://api.github.com"
	// forgejoAPIRoot is the REST root of a Forgejo/Gitea instance.
	forgejoAPIRoot = "/api/v1"
	// reposSegment prefixes the repo resource on both REST APIs.
	reposSegment = "repos"

	// SelfHostedHost is the self-hosted Forgejo instance that carries the
	// open-chat-go-ci tracker (ci#1207). It is exported so the sandbox egress
	// allow-lists, the post-action credential resolution and the docs agree on
	// one host name instead of repeating a literal.
	SelfHostedHost = "git.msgmate.io"
	// SelfHostedAPIBase is the REST base of that instance.
	SelfHostedAPIBase = "https://" + SelfHostedHost + forgejoAPIRoot
)

// HumanURL converts a REST API URL into the equivalent human-browsable web URL,
// so links relayed inside chat messages, coding-agent trigger messages and
// notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not REST API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper
// is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	parsed, ok := parseURL(trimmed)
	if !ok {
		return trimmed
	}
	segments, isAPI := repoPathSegments(parsed)
	if !isAPI || len(segments) == 0 {
		return trimmed
	}
	host := parsed.Host
	scheme := apiScheme(parsed)
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		// api.github.com -> github.com keeps the https scheme.
		host = gitHubWebHost
		scheme = "https"
	}
	return scheme + "://" + host + "/" + strings.Join(segments, "/")
}

// APIBase returns the REST API base URL of the tracker that owns rawURL:
// https://api.github.com for GitHub, <scheme>://<host>/api/v1 for a
// Forgejo/Gitea instance. It returns "" when the host cannot be determined.
func APIBase(rawURL string) string {
	parsed, ok := parseURL(rawURL)
	if !ok {
		return ""
	}
	if isGitHubHost(parsed) {
		return DefaultAPIBase
	}
	return apiScheme(parsed) + "://" + parsed.Host + forgejoAPIRoot
}

// IsGitHubAPIBase reports whether rawBase points at the public GitHub REST API
// (api.github.com), which needs the vendor media type and the GitHub credential.
// Every other base — the self-hosted Forgejo/Gitea instance included — is spoken
// to with the plain JSON media type. A local override such as
// `http://127.0.0.1:9/api/v1` (tests) is not GitHub either.
func IsGitHubAPIBase(rawBase string) bool {
	parsed, ok := parseURL(rawBase)
	if !ok {
		// An empty base means "the default tracker", which is GitHub.
		return strings.TrimSpace(rawBase) == ""
	}
	if !isGitHubHost(parsed) {
		return false
	}
	return true
}

// RepoSlug extracts the `owner/repo` slug from a tracker web or API issue URL.
func RepoSlug(rawURL string) string {
	ref, ok := parseIssueRef(rawURL)
	if !ok {
		return ""
	}
	return ref.Owner + "/" + ref.Repo
}

// IssueCommentsEndpoint derives the REST collection endpoint that accepts a new
// comment on the issue or pull request referenced by rawURL. It understands the
// GitHub and the Forgejo/Gitea web *and* API URL forms, and maps a pull request
// onto the issue collection, which both trackers accept comments on.
func IssueCommentsEndpoint(rawURL string) (string, bool) {
	ref, ok := parseIssueRef(rawURL)
	if !ok {
		return "", false
	}
	return ref.endpoint("issues", "comments"), true
}

// PullReviewsEndpoint derives the REST collection endpoint that accepts a new
// pull-request review for rawURL, for both GitHub and Forgejo/Gitea.
func PullReviewsEndpoint(rawURL string) (string, bool) {
	ref, ok := parseIssueRef(rawURL)
	if !ok {
		return "", false
	}
	return ref.endpoint("pulls", "reviews"), true
}

// issueRef is the tracker-independent identity of one issue or pull request.
type issueRef struct {
	apiBase string
	Owner   string
	Repo    string
	number  string
	// isPull records whether the reference pointed at a pull request.
	isPull bool
}

// endpoint renders `<apiBase>/repos/<owner>/<repo>/<collection>/<n>/<suffix>`.
func (r issueRef) endpoint(collection, suffix string) string {
	return r.apiBase + "/repos/" + r.Owner + "/" + r.Repo + "/" + collection + "/" + r.number + "/" + suffix
}

// parseIssueRef reduces a tracker web or API issue/pull URL to its owning repo
// and number. Web forms look like `{host}/{owner}/{repo}/(issues|pulls)/{n}`,
// REST forms like `{host}/(api/v1/)?repos/{owner}/{repo}/...`.
func parseIssueRef(rawURL string) (issueRef, bool) {
	parsed, ok := parseURL(rawURL)
	if !ok {
		return issueRef{}, false
	}
	segments, _ := repoPathSegments(parsed)
	if len(segments) < 4 {
		return issueRef{}, false
	}
	kind := strings.ToLower(segments[2])
	isPull := kind == "pull" || kind == "pulls"
	if !isPull && kind != "issue" && kind != "issues" {
		return issueRef{}, false
	}
	if segments[0] == "" || segments[1] == "" || segments[3] == "" {
		return issueRef{}, false
	}
	return issueRef{
		apiBase: APIBase(rawURL),
		Owner:   segments[0],
		Repo:    segments[1],
		number:  segments[3],
		isPull:  isPull,
	}, true
}

// repoPathSegments returns the path segments that follow the tracker's repo
// prefix, plus whether rawURL was in REST API form at all. It understands both
// the GitHub (`repos/...`) and the Forgejo/Gitea (`api/v1/repos/...`) shapes.
func repoPathSegments(parsed *url.URL) ([]string, bool) {
	segments := urlSegments(parsed)
	if isGitHubHost(parsed) {
		if len(segments) > 0 && segments[0] == reposSegment {
			return segments[1:], true
		}
		return segments, false
	}
	if len(segments) > 2 && segments[0] == "api" && segments[1] == "v1" && segments[2] == reposSegment {
		return segments[3:], true
	}
	return segments, false
}

// isGitHubHost reports whether parsed points at github.com or api.github.com.
func isGitHubHost(parsed *url.URL) bool {
	host := parsed.Hostname()
	return strings.EqualFold(host, gitHubAPIHost) || strings.EqualFold(host, gitHubWebHost)
}

// parseURL parses rawURL and reports whether it carries a usable host.
// Protocol-relative values (`//host/path`) are accepted.
func parseURL(rawURL string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return nil, false
	}
	return parsed, true
}

// urlSegments returns the non-empty path segments of parsed.
func urlSegments(parsed *url.URL) []string {
	out := make([]string, 0, 6)
	for _, segment := range strings.Split(parsed.EscapedPath(), "/") {
		if segment != "" {
			out = append(out, segment)
		}
	}
	return out
}

// apiScheme reports the scheme to use for API calls to parsed's host.
func apiScheme(parsed *url.URL) string {
	if parsed.Scheme != "" {
		return parsed.Scheme
	}
	return "https"
}
