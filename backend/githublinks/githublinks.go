// Package githublinks normalizes git tracker URLs (GitHub and the self-hosted
// Forgejo instance git.msgmate.io) that are relayed to humans and to agents.
//
// The development loop of ci.msgmate.io runs on the Forgejo instance
// (git.msgmate.io, ci#1207): its issues and pull requests are the canonical
// tracker records, while github.com is only a read-only mirror. Both trackers
// expose a REST API that mirrors the GitHub layout, so one pair of helpers
// (HumanURL for API -> web, APIURL for web -> API) covers both and keeps every
// relayed link and every derived endpoint on the tracker the URL came from.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// ForgejoHost is the self-hosted Forgejo instance hosting the msgmate-io
	// repositories and the issue tracker the development agents work from
	// (ci#1207).
	ForgejoHost = "git.msgmate.io"
	// forgejoAPIPrefix is the versioned prefix of the Forgejo REST API; after
	// it the layout matches the GitHub REST API (/repos/{owner}/{repo}/...).
	forgejoAPIPrefix = "/api/v1"

	// gitHubWebPullSegment is the GitHub web pull-request path segment, which
	// the REST API spells "pulls".
	gitHubWebPullSegment = "/pull/"
	// apiPullSegment is the pull-request path segment of both REST APIs.
	apiPullSegment = "/pulls/"
)

// APIBaseForURL returns the REST API base of the tracker a URL belongs to:
// https://api.github.com for GitHub URLs and https://git.msgmate.io/api/v1 for
// the Forgejo instance. ok is false for any other host, so callers keep their
// configured default instead of guessing.
func APIBaseForURL(raw string) (base string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return "", false
	}
	switch {
	case strings.EqualFold(parsed.Hostname(), gitHubAPIHost), strings.EqualFold(parsed.Hostname(), gitHubWebHost):
		return "https://" + gitHubAPIHost, true
	case strings.EqualFold(parsed.Hostname(), ForgejoHost):
		return "https://" + ForgejoHost + forgejoAPIPrefix, true
	}
	return "", false
}

// IsForgejoURL reports whether raw points at the Forgejo instance. A plain URL
// is decided by its host; a textual reference that merely mentions the host
// (eg "msgmate-io/open-chat-go-ci#1207 on git.msgmate.io") counts as well, so
// delivery helpers route it to the right forge instead of defaulting to GitHub.
func IsForgejoURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed != nil && parsed.Hostname() != "" {
		return strings.EqualFold(parsed.Hostname(), ForgejoHost)
	}
	return strings.Contains(strings.ToLower(trimmed), ForgejoHost)
}

// HumanURL converts a tracker REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger messages
// and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not tracker API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper
// is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	host := parsed.Hostname()
	path := parsed.EscapedPath()
	var rest, webHost string
	switch {
	case strings.EqualFold(host, gitHubAPIHost):
		if !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		rest = strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		webHost = gitHubWebHost
	case strings.EqualFold(host, ForgejoHost):
		apiReposPath := forgejoAPIPrefix + gitHubReposPath
		if !strings.HasPrefix(path, apiReposPath) {
			return trimmed
		}
		rest = strings.Trim(strings.TrimPrefix(path, apiReposPath), "/")
		webHost = ForgejoHost
	default:
		return trimmed
	}
	if rest == "" {
		return trimmed
	}
	return "https://" + webHost + "/" + rest
}

// APIURL converts a tracker web URL into the equivalent REST API URL. Tracker
// API URLs are returned unchanged, and so is anything that does not belong to a
// known tracker (empty strings included), which makes the helper safe to apply
// before deriving an API endpoint.
//
//	https://github.com/{owner}/{repo}/issues/{n}
//	=> https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/{owner}/{repo}/pulls/{n}
//	=> https://git.msgmate.io/api/v1/repos/{owner}/{repo}/pulls/{n}
func APIURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	host := parsed.Hostname()
	path := parsed.EscapedPath()
	query := parsed.RawQuery
	apiReposPath := forgejoAPIPrefix + gitHubReposPath
	switch {
	case strings.EqualFold(host, gitHubAPIHost):
		return trimmed
	case strings.EqualFold(host, ForgejoHost):
		if strings.HasPrefix(path, forgejoAPIPrefix+"/") {
			return trimmed
		}
		path = normalizeWebPullSegment(path)
		rest := strings.Trim(path, "/")
		if rest == "" {
			return trimmed
		}
		return joinTrackerPath("https://"+ForgejoHost+apiReposPath, rest, query)
	case strings.EqualFold(host, gitHubWebHost):
		if strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		path = normalizeWebPullSegment(path)
		rest := strings.Trim(path, "/")
		if rest == "" {
			return trimmed
		}
		return joinTrackerPath("https://"+gitHubAPIHost+gitHubReposPath, rest, query)
	}
	return trimmed
}

// RepoFromURL extracts the canonical `owner/name` slug of a tracker URL (web or
// API, GitHub or Forgejo). A bare `owner/name` value is returned as-is. Values
// that belong to an unknown host yield "" so a caller never derives an endpoint
// against a repository it did not identify.
func RepoFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		slug := strings.Trim(strings.TrimSuffix(trimmed, ".git"), "/")
		parts := strings.Split(slug, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return ""
		}
		return slug
	}
	if _, ok := APIBaseForURL(trimmed); !ok {
		return ""
	}
	path := parsed.EscapedPath()
	path = strings.TrimPrefix(path, forgejoAPIPrefix)
	path = strings.TrimPrefix(path, gitHubReposPath)
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// normalizeWebPullSegment rewrites a GitHub web pull-request segment (`pull`)
// anywhere in the path into the REST API segment (`pulls`) both trackers use.
// An already-API path (`/pulls/`) is left untouched.
func normalizeWebPullSegment(path string) string {
	return strings.ReplaceAll(path, gitHubWebPullSegment, apiPullSegment)
}

// joinTrackerPath joins a tracker API collection base with a repository path and
// preserves the original query string.
func joinTrackerPath(base, rest, query string) string {
	joined := strings.TrimSuffix(base, "/") + "/" + rest
	if query != "" {
		joined += "?" + query
	}
	return joined
}
