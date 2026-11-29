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
	return ForgeFromEnv().HumanURL(raw)
}

// HumanURL is the forge-bound variant of the package level HumanURL helper.
func (f Forge) HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	host := strings.ToLower(parsed.Hostname())
	if host != gitHubAPIHost && !f.HostsURL(host) {
		return trimmed
	}
	path := parsed.EscapedPath()
	for _, marker := range []string{gitHubReposPath, "/api/v1/repos/", "/api/v3/repos/"} {
		if !strings.HasPrefix(path, marker) {
			continue
		}
		rest := strings.Trim(strings.TrimPrefix(path, marker), "/")
		if rest == "" {
			return trimmed
		}
		web := f.WebBase
		if host == gitHubAPIHost {
			// A public GitHub API URL always maps to the public web host,
			// independent of the forge the loop is configured for.
			web = "https://" + gitHubWebHost
		}
		if web == "" {
			return trimmed
		}
		return strings.TrimRight(web, "/") + "/" + rest
	}
	return trimmed
}
