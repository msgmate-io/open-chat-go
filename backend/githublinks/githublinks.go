// Package githublinks normalizes GitHub URLs that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgejoAPIHost is the Forgejo instance that hosts the CI repository
	// (msgmate-io/open-chat-go-ci) and its issue tracker. Forgejo's REST API
	// mirrors GitHub's layout below `/api/v1`, so a relayed issue/PR link has
	// to be rewritten the same way the GitHub API link is (ci#1207).
	forgejoAPIHost   = "git.msgmate.io"
	forgejoAPIPrefix = "/api/v1/repos/"
)

// HumanURL converts a GitHub (or Forgejo) REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages, coding-agent
// trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not GitHub/Forgejo API URLs (already human URLs, empty
// strings, unrelated URLs) are returned trimmed and otherwise unchanged, so the
// helper is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	path := parsed.EscapedPath()
	switch {
	case strings.EqualFold(parsed.Hostname(), gitHubAPIHost):
		return reposWebURL(path, gitHubReposPath, "https://"+gitHubWebHost+"/", trimmed)
	case strings.EqualFold(parsed.Hostname(), forgejoAPIHost):
		return reposWebURL(path, forgejoAPIPrefix, "https://"+forgejoAPIHost+"/", trimmed)
	}
	return trimmed
}

// reposWebURL maps an API path below prefix onto base, or returns fallback when
// the path does not describe a repository.
func reposWebURL(path, prefix, base, fallback string) string {
	if !strings.HasPrefix(path, prefix) {
		return fallback
	}
	rest := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if rest == "" {
		return fallback
	}
	return base + rest
}
