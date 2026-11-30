// Package githublinks normalizes git-forge URLs that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgeAPIPrefix is the REST API prefix of a Gitea/Forgejo instance
	// (`OPEN_CHAT_GIT_API_BASE`, eg https://git.msgmate.io/api/v1). The API is
	// served from the same host as the web UI, so unlike GitHub only the prefix
	// has to be dropped to get back to a browsable URL.
	forgeAPIPrefix = "/api/v1"
	forgeReposPath = "/repos/"
)

// HumanURL converts a git-forge REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages,
// coding-agent trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}   (ci#1207)
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// The Forgejo form matters because the trackers of this project moved to
// git.msgmate.io: a dispatcher that relays the API URL of a Gitea/Forgejo issue
// (the shape the trigger receives) used to leak a link that no human can open,
// so every automatic development loop pointed its reader at a dead page.
//
// Values that are not git-forge API URLs (already human URLs, empty strings,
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
	path := parsed.EscapedPath()

	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		if !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	}

	// Forgejo/Gitea: same host for API and web UI, `/api/v1` marks the API.
	if !strings.HasPrefix(path, forgeAPIPrefix+forgeReposPath) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, forgeAPIPrefix+forgeReposPath), "/")
	if rest == "" {
		return trimmed
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	host := parsed.Host
	if host == "" {
		host = parsed.Opaque
	}
	if host == "" {
		return trimmed
	}
	return scheme + "://" + host + "/" + rest
}
