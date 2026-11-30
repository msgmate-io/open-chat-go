// Package githublinks normalizes git-host URLs that are relayed to humans and
// resolves which git host (and REST API base) the server talks to.
//
// Historically the server only knew github.com/api.github.com. The automatic
// development loop now also drives issues on the self-hosted Forgejo instance
// git.msgmate.io, so both shapes are first-class here (ci#1207).
package githublinks

import (
	"net"
	"net/url"
	"os"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgejoAPIPrefix is the REST prefix of a Forgejo (Gitea) instance, e.g.
	// https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}.
	forgejoAPIPrefix = "/api/v1"
	// forgejoReposPath follows forgejoAPIPrefix.
	forgejoReposPath = "/repos/"

	// EnvAPIBase overrides the REST API base of the git host the server posts
	// to, e.g. https://git.msgmate.io/api/v1 (Forgejo) or
	// https://api.github.com (GitHub, default).
	EnvAPIBase = "OPEN_CHAT_GIT_API_BASE"
	// EnvWebBase overrides the human-browsable base of that git host, e.g.
	// https://git.msgmate.io (Forgejo) or https://github.com (GitHub, default).
	EnvWebBase = "OPEN_CHAT_GIT_WEB_BASE"

	// DefaultAPIBase is the public GitHub REST API base.
	DefaultAPIBase = "https://" + gitHubAPIHost
	// DefaultWebBase is the public GitHub web base.
	DefaultWebBase = "https://" + gitHubWebHost
)

// APIBase returns the REST API base the server should post to. It honours
// OPEN_CHAT_GIT_API_BASE so the same code path drives a self-hosted Forgejo
// instance, and defaults to the public GitHub API. The value is returned
// without a trailing slash.
func APIBase() string {
	if base := normalizeBase(os.Getenv(EnvAPIBase)); base != "" {
		return base
	}
	return DefaultAPIBase
}

// WebBase returns the human-browsable base of the git host, derived from
// OPEN_CHAT_GIT_WEB_BASE, then from OPEN_CHAT_GIT_API_BASE (stripping the
// Forgejo `/api/v1` suffix), then the public GitHub web host.
func WebBase() string {
	if base := normalizeBase(os.Getenv(EnvWebBase)); base != "" {
		return base
	}
	if base := normalizeBase(os.Getenv(EnvAPIBase)); base != "" {
		return trimAPISuffix(base)
	}
	return DefaultWebBase
}

// HumanURL converts a git-host REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages,
// coding-agent trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not recognized API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper
// is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return trimmed
	}
	webHost, rest, ok := splitAPIURL(parsed.EscapedPath(), parsed.Hostname())
	if !ok {
		return trimmed
	}
	// A self-hosted instance can serve the web UI on the same non-default port
	// as its API, so keep the port when the page stays on the API host.
	if port := parsed.Port(); port != "" && strings.EqualFold(webHost, parsed.Hostname()) {
		webHost += ":" + port
	}
	query := ""
	if parsed.RawQuery != "" {
		query = "?" + parsed.RawQuery
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + webHost + "/" + rest + query
}

// splitAPIURL splits an API path into the web host the equivalent page lives on
// and the repository-relative tail. It recognizes three shapes:
//
//   - Forgejo: `{any host}/api/v1/repos/{owner}/{repo}/...` (web host = the
//     same host, the `/api/v1` prefix is dropped);
//   - GitHub: `api.github.com/repos/{owner}/{repo}/...` (web host = github.com);
//   - the configured API base of OPEN_CHAT_GIT_API_BASE, when it is set.
//
// Anything else reports ok=false and the caller leaves the URL untouched.
func splitAPIURL(path, host string) (string, string, bool) {
	if rest, ok := reposTailForPrefix(path, forgejoAPIPrefix+forgejoReposPath); ok {
		return host, rest, true
	}
	if strings.EqualFold(host, gitHubAPIHost) {
		if rest, ok := reposTailForPrefix(path, gitHubReposPath); ok {
			return gitHubWebHost, rest, true
		}
	}
	if apiBase := normalizeBase(os.Getenv(EnvAPIBase)); apiBase != "" {
		if parsed, err := url.Parse(apiBase); err == nil && strings.EqualFold(parsed.Hostname(), host) {
			prefix := strings.TrimRight(parsed.EscapedPath(), "/") + gitHubReposPath
			if prefix == gitHubReposPath || prefix == "/"+gitHubReposPath {
				prefix = gitHubReposPath
			}
			if rest, ok := reposTailForPrefix(path, prefix); ok {
				webHost := hostFromBase(WebBase())
				if webHost == "" {
					webHost = host
				}
				return webHost, rest, true
			}
		}
	}
	return "", "", false
}

// IsAPIURL reports whether raw is a recognized git-host REST API repository
// URL (GitHub `/repos/...` or Forgejo `/api/v1/repos/...`), i.e. whether
// HumanURL would rewrite it.
func IsAPIURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return false
	}
	_, _, ok := splitAPIURL(parsed.EscapedPath(), parsed.Hostname())
	return ok
}

// RepoFromURL extracts the `owner/repo` slug from a git-host web or REST API
// URL. It handles GitHub (`github.com/{owner}/{repo}/...`,
// `api.github.com/repos/{owner}/{repo}/...`) and Forgejo
// (`git.msgmate.io/{owner}/{repo}/...`,
// `git.msgmate.io/api/v1/repos/{owner}/{repo}/...`) shapes, and returns an empty
// string when no slug can be derived.
func RepoFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return ""
	}
	path := parsed.EscapedPath()
	if apiTail, ok := apiPathTail(path); ok {
		return slugFromPath(apiTail)
	}
	return slugFromPath(path)
}

// apiPathTail returns the repository-relative tail of an API path, for either
// the Forgejo or the GitHub shape.
func apiPathTail(path string) (string, bool) {
	for _, prefix := range []string{forgejoAPIPrefix + forgejoReposPath, gitHubReposPath} {
		if rest, ok := reposTailForPrefix(path, prefix); ok {
			return rest, true
		}
	}
	return "", false
}

// slugFromPath returns the first two path segments as `owner/repo`.
func slugFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// GitHosts returns the hostnames of the configured git host that are NOT part
// of the public GitHub defaults. It is empty when the server talks to
// github.com, so callers can append the result to their built-in allow lists
// unconditionally (ci#1207).
func GitHosts() []string {
	hosts := []string{}
	seen := map[string]bool{}
	for _, raw := range []string{APIBase(), WebBase()} {
		host := hostFromBase(raw)
		if host == "" || seen[host] || isDefaultGitHubHost(host) {
			continue
		}
		seen[host] = true
		hosts = append(hosts, host)
	}
	return hosts
}

// hostFromBase extracts the hostname of a base URL, ignoring IP literals.
func hostFromBase(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || net.ParseIP(host) != nil {
		return ""
	}
	return host
}

// isDefaultGitHubHost reports whether host is a public GitHub endpoint that the
// built-in allow lists already cover.
func isDefaultGitHubHost(host string) bool {
	switch host {
	case gitHubWebHost, gitHubAPIHost, "uploads.github.com", "codeload.github.com", "objects.githubusercontent.com":
		return true
	}
	return false
}

// reposTailForPrefix returns the repository-relative tail of path when it
// starts with the given `.../repos/` prefix.
func reposTailForPrefix(path, prefix string) (string, bool) {
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	rest := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if rest == "" {
		return "", false
	}
	return rest, true
}

func normalizeBase(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// trimAPISuffix strips a trailing Forgejo `/api/v1` segment so the web base can
// be derived from an API base.
func trimAPISuffix(base string) string {
	if strings.HasSuffix(base, forgejoAPIPrefix) {
		return strings.TrimSuffix(base, forgejoAPIPrefix)
	}
	return base
}
