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
	// forgejoAPIPath is the Forgejo/Gitea REST prefix. Since ci#1207 the loop's
	// tickets also live on git.msgmate.io, whose API URLs look like
	// https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}.
	forgejoAPIPath = "/api/v1"
)

// HumanURL converts a GitHub or Forgejo REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages, coding-agent
// trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not API URLs (already human URLs, empty strings, unrelated
// URLs) are returned trimmed and otherwise unchanged, so the helper is safe to
// apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	if !strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		// A Forgejo API URL keeps its host and only loses the REST prefix, so a
		// link relayed from a git.msgmate.io ticket opens the ticket a human can
		// read instead of a JSON API document.
		if webBase := forgejoWebBase(trimmed); webBase != "" {
			return webBase
		}
		return trimmed
	}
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

// forgejoWebBase rewrites a Forgejo/Gitea REST API URL into its web form. It
// returns "" when the input is not a Forgejo API URL, so callers can fall back.
func forgejoWebBase(raw string) string {
	marker := forgejoAPIPath + "/repos/"
	idx := strings.Index(raw, marker)
	if idx <= 0 {
		return ""
	}
	rest := strings.Trim(strings.TrimPrefix(raw[idx+len(marker):], "/"), "/")
	if rest == "" {
		return ""
	}
	return strings.TrimRight(raw[:idx], "/") + "/" + rest
}
