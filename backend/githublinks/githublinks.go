// Package githublinks normalizes forge URLs that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgejoWebHost is the Forgejo instance the CI deployment and the
	// automatic development loop run on (ci#1207). Unlike GitHub its REST API
	// lives on the same host as the web UI, under the /api/v1 prefix, so an
	// API issue URL only has to lose that prefix to become browsable.
	forgejoWebHost = "git.msgmate.io"
	forgejoAPIPath = "/api/v1/repos/"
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
	host := parsed.Hostname()
	path := parsed.EscapedPath()

	// GitHub serves the API from a host of its own.
	if strings.EqualFold(host, gitHubAPIHost) {
		return rebased(trimmed, gitHubWebHost, path, gitHubReposPath)
	}
	// Forgejo serves the API from the web host itself (ci#1207).
	if strings.EqualFold(host, forgejoWebHost) {
		return rebased(trimmed, forgejoWebHost, path, forgejoAPIPath)
	}
	return trimmed
}

// rebased maps an API path onto the equivalent web path of webHost. It returns
// the untouched value when the path is not an API repository path or carries no
// repository at all, so unrelated API URLs are never rewritten.
func rebased(raw, webHost, path, apiPrefix string) string {
	if !strings.HasPrefix(path, apiPrefix) {
		return raw
	}
	rest := strings.Trim(strings.TrimPrefix(path, apiPrefix), "/")
	if rest == "" {
		return raw
	}
	return "https://" + webHost + "/" + rest
}
