// Package githublinks normalizes forge URLs that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"

	"backend/hostcfg"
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
//
// The configured forge (ci#1207) is honoured too, so a deployment that runs the
// development loop on git.msgmate.io rewrites its API URLs onto its own web
// base:
//
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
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
	rest, ok := reposPathRest(path)
	if !ok {
		return trimmed
	}
	host := parsed.Hostname()
	webBase := ""
	switch {
	case strings.EqualFold(host, gitHubAPIHost):
		// A GitHub API URL always belongs on github.com, whatever forge this
		// deployment runs its own loop on.
		webBase = "https://" + gitHubWebHost
	case strings.EqualFold(host, hostcfg.HostOf(hostcfg.APIBase())):
		webBase = hostcfg.WebBase()
	default:
		return trimmed
	}
	return strings.TrimRight(webBase, "/") + "/" + rest
}

// reposPathRest returns the "{owner}/{repo}/..." tail of a forge API path,
// accepting both the bare GitHub form ("/repos/...") and the prefixed forge
// form ("/api/v1/repos/...").
func reposPathRest(path string) (string, bool) {
	if rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/"); strings.HasPrefix(path, gitHubReposPath) && rest != "" {
		return rest, true
	}
	marker := gitHubReposPath
	idx := strings.Index(path, marker)
	if idx <= 0 {
		return "", false
	}
	rest := strings.Trim(path[idx+len(marker):], "/")
	if rest == "" {
		return "", false
	}
	return rest, true
}
