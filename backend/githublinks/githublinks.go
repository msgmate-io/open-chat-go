// Package githublinks normalizes forge (GitHub and Forgejo) URLs that are relayed
// to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"
	// forgejoReposPath is the REST prefix of the Forgejo instance that hosts the
	// authoritative CI repositories and the private ticket tracker (ci#1207).
	forgejoReposPath = "/api/v1/repos/"
)

// HumanURL converts a forge REST API URL into the equivalent human-browsable web
// URL, so links relayed inside chat messages, coding-agent trigger messages and
// notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Both forges are covered because the automatic development loop reads its
// tickets from the Forgejo tracker at git.msgmate.io while the public mirror
// still lives on github.com (ci#1207). A Forgejo URL is never rewritten into a
// github.com one - that produced links to a repository that does not hold the
// ticket.
//
// Values that are not forge API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper is
// safe to apply unconditionally.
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
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if rest == "" || !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	case strings.EqualFold(parsed.Hostname(), ForgejoHost):
		rest := strings.Trim(strings.TrimPrefix(path, forgejoReposPath), "/")
		if rest == "" || !strings.HasPrefix(path, forgejoReposPath) {
			return trimmed
		}
		return "https://" + ForgejoHost + "/" + rest
	default:
		return trimmed
	}
}
