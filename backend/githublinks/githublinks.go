// Package githublinks normalizes git-host URLs that are relayed to humans and
// resolves the REST/web base of the forge a repository lives on (ci#1207).
//
// The automatic development loop works against more than one forge: the public
// code lives on github.com, while the development tracker and the private
// integration repositories live on the self-hosted Forgejo at git.msgmate.io.
// Relay code that assumed `api.github.com` shapes produced links that were not
// clickable for the self-hosted forge, so every helper here resolves the forge
// from the URL itself instead of hardcoding GitHub.
package githublinks

import (
	"strings"

	"net/url"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgeAPIPathPrefix is the REST prefix of a self-hosted Forgejo/Gitea:
	// https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
	forgeAPIPathPrefix = "/api/v1"
	// forgeReposPath is the REST path below the API prefix.
	forgeReposPath = "/repos/"

	// ForgejoHost is the self-hosted forge the development tracker lives on.
	ForgejoHost = "git.msgmate.io"
)

// HumanURL converts a git-host REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages,
// coding-agent trigger messages and notifications are clickable in the chat UI.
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
	if err != nil || parsed == nil || parsed.Host == "" {
		return trimmed
	}
	web, rest, ok := SplitAPIURL(parsed)
	if !ok || rest == "" {
		return trimmed
	}
	return "https://" + web + "/" + rest
}

// SplitAPIURL splits a forge REST API URL into the web host and the browser
// path below `/repos/`. It recognises the GitHub shape (`api.github.com/repos/…`)
// and the self-hosted Forgejo/Gitea shape (`{host}/api/v1/repos/…`). ok is false
// for any other URL.
func SplitAPIURL(parsed *url.URL) (webHost, rest string, ok bool) {
	if parsed == nil {
		return "", "", false
	}
	host := parsed.Hostname()
	path := parsed.EscapedPath()
	if strings.EqualFold(host, gitHubAPIHost) {
		if !strings.HasPrefix(path, gitHubReposPath) {
			return "", "", false
		}
		return gitHubWebHost, strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/"), true
	}
	if host == "" {
		return "", "", false
	}
	// A self-hosted forge serves its REST API under /api/v1 on the web host.
	if !strings.HasPrefix(path, forgeAPIPathPrefix+forgeReposPath) {
		return "", "", false
	}
	rest = strings.Trim(strings.TrimPrefix(path, forgeAPIPathPrefix+forgeReposPath), "/")
	return host, rest, true
}

// IsForgeAPIURL reports whether raw is a git-host REST API URL, i.e. whether
// HumanURL would rewrite it.
func IsForgeAPIURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return false
	}
	_, rest, ok := SplitAPIURL(parsed)
	return ok && rest != ""
}

// APIBaseURL returns the REST base of the forge that hosts webBase, so callers
// can build API URLs without knowing the forge brand:
//
//	https://github.com            => https://api.github.com
//	https://git.msgmate.io        => https://git.msgmate.io/api/v1
//
// An empty or unparsable input yields "".
func APIBaseURL(webBase string) string {
	host := hostOf(webBase)
	if host == "" {
		return ""
	}
	if strings.EqualFold(host, gitHubWebHost) {
		return "https://" + gitHubAPIHost
	}
	return "https://" + host + forgeAPIPathPrefix
}

// WebBaseURL returns the browser base of the forge behind apiBase:
//
//	https://api.github.com         => https://github.com
//	https://git.msgmate.io/api/v1  => https://git.msgmate.io
//
// An empty or unparsable input yields "".
func WebBaseURL(apiBase string) string {
	host := hostOf(apiBase)
	if host == "" {
		return ""
	}
	if strings.EqualFold(host, gitHubAPIHost) {
		return "https://" + gitHubWebHost
	}
	return "https://" + host
}

// hostOf extracts the lowercase host of raw, tolerating a bare host without a
// scheme (as used by configuration values).
func hostOf(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		// Bare host, optionally with a path such as "git.msgmate.io/api/v1".
		if idx := strings.Index(trimmed, "/"); idx >= 0 {
			trimmed = trimmed[:idx]
		}
		return strings.ToLower(trimmed)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return ""
	}
	return strings.ToLower(parsed.Host)
}
