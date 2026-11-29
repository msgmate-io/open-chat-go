// Package githublinks normalizes GitHub (and self-hosted Gitea/Forgejo) URLs
// that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"

	"backend/forgehost"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"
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
// Values that are not forge API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper is
// safe to apply unconditionally. Public GitHub URLs are always recognized, even
// when the deployment is configured against a self-hosted forge (ci#1207): chat
// history and mirrors carry both.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	webHost, ok := webHostForAPIHost(parsed.Hostname())
	if !ok {
		return trimmed
	}
	path := parsed.EscapedPath()
	// GitHub serves the REST API at the root; Gitea/Forgejo prefix it with
	// /api/v1. Accept both by anchoring on the /repos/ segment.
	idx := strings.Index(path, gitHubReposPath)
	if idx < 0 {
		return trimmed
	}
	rest := strings.Trim(path[idx+len(gitHubReposPath):], "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + webHost + "/" + rest
}

// webHostForAPIHost maps a forge API host to its web host. Public GitHub is
// always mapped; the configured forge is mapped when it is self-hosted.
func webHostForAPIHost(host string) (string, bool) {
	if strings.EqualFold(host, gitHubAPIHost) {
		return gitHubWebHost, true
	}
	if host == "" {
		return "", false
	}
	if strings.EqualFold(host, forgehost.APIHost()) {
		return forgehost.WebHost(), true
	}
	return "", false
}
