// Package githublinks normalizes GitHub and Forgejo/Gitea API URLs that are
// relayed to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"
	// forgejoAPIReposPath is the Forgejo/Gitea REST prefix (ci#1207). The
	// development loop runs against git.msgmate.io, whose API URLs look like
	// https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}; the
	// human-browsable URL drops the /api/v1 segment on the same host.
	forgejoAPIReposPath = "/api/v1/repos/"
)

// HumanURL converts a GitHub REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger
// messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//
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
	host := parsed.Hostname()
	if host == "" {
		return trimmed
	}
	path := parsed.EscapedPath()
	if strings.EqualFold(host, gitHubAPIHost) {
		return githubHumanURL(trimmed, path)
	}
	return forgejoHumanURL(trimmed, host, path)
}

func githubHumanURL(trimmed, path string) string {
	if !strings.HasPrefix(path, gitHubReposPath) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + gitHubWebHost + "/" + rest
}

// forgejoHumanURL maps a Forgejo/Gitea REST URL onto its human-browsable
// counterpart on the same host. The /api/v1 prefix is the only stable marker
// (the instance host is deployment-specific), so it is what the mapping keys
// on; anything else is returned unchanged.
func forgejoHumanURL(trimmed, host, path string) string {
	if !strings.HasPrefix(path, forgejoAPIReposPath) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, forgejoAPIReposPath), "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + host + "/" + rest
}
