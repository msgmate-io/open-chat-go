// Package githublinks normalizes Git forge API URLs that are relayed to
// humans.
//
// The development loop runs against the Forgejo instance at git.msgmate.io
// (ci#1207) while release automation still speaks GitHub. Issue, pull-request
// and comment links that agents relay into chat messages, coding-agent trigger
// messages and notifications are minted from a forge REST API
// (`https://git.msgmate.io/api/v1/repos/...` or
// `https://api.github.com/repos/...`), which is not clickable in the chat UI.
// This package keeps one helper that turns every API URL the agents can emit
// into its human-browsable web URL, whichever forge produced it.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// ForgejoHost is the deployment's Forgejo instance. Its REST API answers
	// under /api/v1/repos/{owner}/{repo}/... while the web UI serves the same
	// resource under /{owner}/{repo}/....
	ForgejoHost    = "git.msgmate.io"
	forgejoAPIHost = ForgejoHost
	forgejoWebHost = ForgejoHost
	forgejoAPIPath = "/api/v1/repos/"
)

// HumanURL converts a Git forge REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages, coding-agent
// trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/pulls/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/pulls/{n}
//
// Values that are not API URLs (already human URLs, empty strings, unrelated
// URLs) are returned trimmed and otherwise unchanged, so the helper is safe to
// apply unconditionally.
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

	switch {
	case strings.EqualFold(host, gitHubAPIHost):
		return rewrite(trimmed, gitHubWebHost, path, gitHubReposPath)
	case strings.EqualFold(host, forgejoAPIHost):
		return rewrite(trimmed, forgejoWebHost, path, forgejoAPIPath)
	}
	return trimmed
}

// rewrite maps an API path prefix onto the web host, keeping the rest of the
// path (and nothing else) so unrelated query strings are not invented.
func rewrite(original, webHost, path, prefix string) string {
	if !strings.HasPrefix(path, prefix) {
		return original
	}
	rest := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if rest == "" {
		return original
	}
	return "https://" + webHost + "/" + rest
}

const (
	// GitHubAPIBase is the public GitHub REST API base.
	GitHubAPIBase = "https://api.github.com"
	// ForgejoAPIBase is the REST API base of the deployment's Forgejo
	// instance; its repository routes are
	// ForgejoAPIBase + "/repos/{owner}/{repo}/..." - the same shape GitHub
	// uses, which is why one endpoint builder serves both forges.
	ForgejoAPIBase = "https://" + ForgejoHost + "/api/v1"
	// gitHubAccept is the GitHub media type; Forgejo ignores it and answers
	// JSON, so it stays the default for unknown hosts.
	gitHubAccept = "application/vnd.github+json"
	// forgejoAccept is the plain media type Forgejo documents.
	forgejoAccept = "application/json"
)

// DefaultAPIBase is the REST API base used when a post action names only
// repo+number and no forge can be inferred (GitHub, as before ci#1207).
func DefaultAPIBase() string { return GitHubAPIBase }

// IsForgejo reports whether raw points at the deployment's Forgejo instance,
// either as a web URL (https://git.msgmate.io/{owner}/{repo}/...) or as an API
// URL (https://git.msgmate.io/api/v1/repos/...).
func IsForgejo(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), ForgejoHost)
}

// IsAPIURL reports whether raw is already a REST API URL of a supported forge,
// ie a URL that can be appended with a sub-resource path ("/comments",
// "/reviews") as-is.
func IsAPIURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return false
	}
	host := parsed.Hostname()
	path := parsed.EscapedPath()
	switch {
	case strings.EqualFold(host, gitHubAPIHost):
		return strings.HasPrefix(path, gitHubReposPath)
	case strings.EqualFold(host, forgejoAPIHost):
		return strings.HasPrefix(path, forgejoAPIPath)
	}
	return false
}

// APIBaseFor returns the REST API base serving the forge of raw: the Forgejo
// base for git.msgmate.io URLs, the GitHub base otherwise (an unknown or empty
// value keeps the historical GitHub default).
func APIBaseFor(raw string) string {
	if IsForgejo(raw) {
		return ForgejoAPIBase
	}
	return GitHubAPIBase
}

// APIURL maps a human-browsable forge URL onto its REST API URL, so a post
// action that carries a web issue/PR URL can still be driven through the API:
//
//	https://git.msgmate.io/{owner}/{repo}/issues/7
//	=> https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/7
//	https://github.com/{owner}/{repo}/pull/7
//	=> https://api.github.com/repos/{owner}/{repo}/pulls/7
//
// API URLs are returned unchanged, and a value that is neither a known forge
// web URL nor an API URL is returned as-is so legacy callers keep working.
func APIURL(raw string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	if IsAPIURL(trimmed) {
		return trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	host := parsed.Hostname()
	var base string
	switch {
	case strings.EqualFold(host, forgejoWebHost):
		base = ForgejoAPIBase
	case strings.EqualFold(host, gitHubWebHost):
		base = GitHubAPIBase
	default:
		return trimmed
	}
	rest := strings.Trim(parsed.EscapedPath(), "/")
	if rest == "" {
		return trimmed
	}
	// GitHub's web UI says /pull/{n} while the API says /pulls/{n}; Forgejo
	// serves both spellings, so the rewrite is only needed for GitHub.
	if base == GitHubAPIBase {
		rest = replaceSegment(rest, "/pull/", "/pulls/")
	}
	return base + "/repos/" + rest
}

// replaceSegment replaces the first occurrence of old inside path.
func replaceSegment(path, old, new string) string {
	idx := strings.Index(path, old)
	if idx < 0 {
		return path
	}
	return path[:idx] + new + path[idx+len(old):]
}

// AcceptHeader returns the Accept header value to send to the forge serving
// raw: Forgejo answers plain JSON, GitHub keeps its media type.
func AcceptHeader(raw string) string {
	if IsForgejo(raw) {
		return forgejoAccept
	}
	return gitHubAccept
}

// AuthorizationValue returns the Authorization header value for token when
// talking to the forge serving raw. Forgejo documents `token <pat>` while
// GitHub documents `Bearer <pat>`; using the wrong scheme on either forge is a
// silent 401, so the choice is made here once.
func AuthorizationValue(raw, token string) string {
	token = strings.TrimSpace(token)
	if IsForgejo(raw) {
		return "token " + token
	}
	return "Bearer " + token
}
