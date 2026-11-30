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
	// forgejoAPIPrefix is the REST path prefix used by Forgejo/Gitea, which is
	// what git.msgmate.io (the primary development host, ci#1207) serves.
	forgejoAPIPrefix = "/api/v1"
	// forgejoReposPath is the repo collection below forgejoAPIPrefix.
	forgejoReposPath = "/repos/"
)

// HumanURL converts a code-host REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages,
// coding-agent trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Both GitHub and Forgejo/Gitea API URLs are handled, because the development
// loop runs against git.msgmate.io while older links point at GitHub. Values
// that are not API URLs (already human URLs, empty strings, unrelated URLs) are
// returned trimmed and otherwise unchanged, so the helper is safe to apply
// unconditionally.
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
		return rewriteAPIPath(trimmed, "https://"+gitHubWebHost, path, gitHubReposPath)
	}
	// Forgejo/Gitea: /api/v1/repos/{owner}/{repo}/... on the same host.
	if rest, ok := strings.CutPrefix(path, forgejoAPIPrefix+forgejoReposPath); ok {
		rest = strings.Trim(rest, "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + parsed.Host + "/" + rest
	}
	return trimmed
}

// rewriteAPIPath replaces the API path prefix with a web URL base. It returns
// the input unchanged when the path does not carry a repository.
func rewriteAPIPath(raw, webBase, path, reposPath string) string {
	if !strings.HasPrefix(path, reposPath) {
		return raw
	}
	rest := strings.Trim(strings.TrimPrefix(path, reposPath), "/")
	if rest == "" {
		return raw
	}
	return webBase + "/" + rest
}
