// Package githublinks normalizes forge API URLs that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"

	"backend/gitforge"
)

const (
	gitHubAPIHost    = "api.github.com"
	gitHubWebHost    = "github.com"
	gitHubReposPath  = "/repos/"
	forgejoAPIPrefix = "/api/v1/repos/"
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
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		path := parsed.EscapedPath()
		if !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	}
	// Forgejo (git.msgmate.io and self-hosted instances) serves REST under
	// /api/v1 on the same host as the web UI.
	path := parsed.EscapedPath()
	if !strings.Contains(path, forgejoAPIPrefix) {
		return trimmed
	}
	rest := strings.Trim(path[strings.Index(path, forgejoAPIPrefix)+len(forgejoAPIPrefix):], "/")
	if rest == "" {
		return trimmed
	}
	base := strings.TrimRight("https://"+parsed.Host, "/")
	if forgejo := gitforge.Forgejo(); strings.EqualFold(parsed.Hostname(), hostOf(forgejo.WebBase)) {
		base = forgejo.WebBase
	}
	return base + "/" + rest
}

func hostOf(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	return parsed.Hostname()
}
