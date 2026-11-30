// Package githublinks normalizes GitHub (and Forgejo) URLs that are relayed to
// humans.
package githublinks

import (
	"net/url"
	"strings"

	"backend/gitforges"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"
	forgejoAPIPath  = "/api/v1"
)

// HumanURL converts a forge REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger
// messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not forge API URLs (already human URLs, empty strings,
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
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return githubHumanURL(trimmed, parsed)
	}
	if gitforges.IsForgejoAPIBase(trimmed) {
		return forgejoHumanURL(trimmed, parsed)
	}
	return trimmed
}

// githubHumanURL rewrites a public GitHub API URL onto github.com.
func githubHumanURL(trimmed string, parsed *url.URL) string {
	path := parsed.EscapedPath()
	if !strings.HasPrefix(path, gitHubReposPath) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + gitHubWebHost + "/" + rest
}

// forgejoHumanURL rewrites a Forgejo `/api/v1/repos/...` URL onto the forge's
// web host, keeping the query string so paging links survive the rewrite. URLs
// outside the `/repos/` subtree (e.g. `/api/v1/version`) are not browsable
// resources and are returned unchanged.
func forgejoHumanURL(trimmed string, parsed *url.URL) string {
	path := parsed.EscapedPath()
	idx := strings.Index(path, forgejoAPIPath)
	if idx < 0 {
		return trimmed
	}
	rest := strings.Trim(path[idx+len(forgejoAPIPath):], "/")
	// strip the leading "repos/" segment, and only rewrite repository URLs
	if !strings.HasPrefix(rest, strings.Trim(gitHubReposPath, "/")+"/") {
		return trimmed
	}
	rest = strings.TrimPrefix(rest, strings.Trim(gitHubReposPath, "/")+"/")
	if rest == "" {
		return trimmed
	}
	human := "https://" + parsed.Host + "/" + rest
	if parsed.RawQuery != "" {
		human += "?" + parsed.RawQuery
	}
	return human
}
