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
	// ci#1207: the authoritative repositories of the automatic development loop
	// live on the msgmate forge, whose REST API nests the same /repos/{o}/{r}
	// resource under a versioned prefix. A forge API URL relayed to a human must
	// therefore be rebased onto the forge web host rather than left as a REST URL.
	forgejoHost           = "git.msgmate.io"
	forgejoAPIPathPrefix  = "/api/v1"
	forgejoAPIReposSuffix = "/repos/"
)

// HumanURL converts a tracker REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger
// messages and notifications are clickable in the chat UI.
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
	// ci#1207: a forge API URL carries the same resource under /api/v1.
	if strings.EqualFold(host, forgejoHost) {
		if !strings.HasPrefix(path, forgejoAPIPathPrefix+forgejoAPIReposSuffix) {
			return trimmed
		}
		rest := strings.Trim(strings.TrimPrefix(path, forgejoAPIPathPrefix+forgejoAPIReposSuffix), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + forgejoHost + "/" + rest
	}
	if !strings.EqualFold(host, gitHubAPIHost) {
		return trimmed
	}
	if !strings.HasPrefix(path, gitHubReposPath) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + gitHubWebHost + "/" + rest
}
