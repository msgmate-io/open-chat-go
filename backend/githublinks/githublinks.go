// Package githublinks normalizes forge URLs that are relayed to humans.
//
// The project runs its automatic development loop against two forges: GitHub
// (msgmate-io/open-chat-go, msgmate-io/open-chat-go-ci) and the self-hosted
// Forgejo instance git.msgmate.io, which hosts the very same repositories and
// the tickets the loop works on. Both expose a REST API below a separate API
// path prefix, and both hand out API URLs in their payloads. This package
// turns those API URLs into the human-browsable web URLs so links relayed in
// chat messages, coding-agent trigger messages and notifications stay
// clickable for either forge.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgeAPIPrefix is the REST API path prefix a Forgejo/Gitea instance
	// serves repository endpoints below, eg
	// https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207
	forgeAPIPrefix = "/api/v1/repos/"
	// forgeAPIVersionPrefix is the same prefix without the repository segment,
	// used for the instance level endpoints the loop also reads.
	forgeAPIVersionPrefix = "/api/v1"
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
	path := parsed.EscapedPath()

	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return githubHumanURL(parsed, path, trimmed)
	}
	return forgeHumanURL(parsed, path, trimmed)
}

// githubHumanURL rewrites an api.github.com repository URL.
func githubHumanURL(parsed *url.URL, path, fallback string) string {
	if !strings.HasPrefix(path, gitHubReposPath) {
		return fallback
	}
	rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
	if rest == "" {
		return fallback
	}
	return "https://" + gitHubWebHost + "/" + rest
}

// forgeHumanURL rewrites a self-hosted Forgejo/Gitea API URL. The API lives on
// the same host as the web UI, so only the API path prefix is stripped. Any
// extra prefix the instance is mounted below (a reverse proxy sub path) is
// preserved.
func forgeHumanURL(parsed *url.URL, path, fallback string) string {
	if parsed.Host == "" {
		return fallback
	}
	idx := strings.Index(path, forgeAPIPrefix)
	if idx < 0 {
		return fallback
	}
	prefix := path[:idx]
	rest := strings.Trim(path[idx+len(forgeAPIPrefix):], "/")
	if rest == "" {
		return fallback
	}
	return "https://" + parsed.Host + prefix + "/" + rest
}

// APIBaseURL returns the REST API base URL for a forge web URL, so the loop can
// build API calls for whichever forge a repository lives on.
//
//	https://github.com                      => https://api.github.com
//	https://git.msgmate.io                  => https://git.msgmate.io/api/v1
//	https://git.msgmate.io/msgmate-io/x     => https://git.msgmate.io/api/v1
//
// An empty input yields an empty result; unparsable input is returned trimmed.
func APIBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == gitHubWebHost || host == gitHubAPIHost {
		return "https://" + gitHubAPIHost
	}
	// Everything else is treated as a self-hosted forge. Only a path prefix that
	// precedes the API marker is kept (a reverse proxy sub path); repository and
	// resource segments are dropped so a repository URL yields the instance base.
	path := strings.TrimSuffix(parsed.EscapedPath(), "/")
	if idx := strings.Index(path, forgeAPIVersionPrefix); idx >= 0 {
		path = path[:idx]
	} else {
		path = ""
	}
	return "https://" + parsed.Host + path + forgeAPIVersionPrefix
}

// WebBaseURL is the inverse of APIBaseURL: it returns the human web base for a
// forge API base URL, which the loop needs to build the pull request links it
// posts back onto a ticket.
func WebBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return "https://" + gitHubWebHost
	}
	path := strings.TrimSuffix(parsed.EscapedPath(), "/")
	if idx := strings.Index(path, forgeAPIVersionPrefix); idx >= 0 {
		path = path[:idx]
	}
	return "https://" + parsed.Host + path
}

// IsForgeAPIURL reports whether raw is a self-hosted forge API URL, ie a URL
// whose path starts with the Forgejo/Gitea API prefix.
func IsForgeAPIURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" {
		return false
	}
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return false
	}
	return strings.HasPrefix(parsed.EscapedPath(), forgeAPIVersionPrefix)
}
