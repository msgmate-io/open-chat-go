// Package githublinks normalizes git-forge API URLs that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"
	// forgejoAPIPrefix is the REST prefix of Gitea/Forgejo hosts. The
	// automatic development loop of ci#1207 runs against
	// https://git.msgmate.io (provider forgejo), whose issue and pull request
	// links look like
	//
	//	https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207
	//
	// and must be relayed as the browsable
	//
	//	https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207
	forgejoAPIPrefix = "/api/v1/repos/"
)

// HumanURL converts a git-forge REST API URL into the equivalent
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
	if err != nil || parsed == nil {
		return trimmed
	}
	path := parsed.EscapedPath()

	webHost := ""
	reposPath := ""
	switch {
	case strings.EqualFold(parsed.Hostname(), gitHubAPIHost) &&
		strings.HasPrefix(path, gitHubReposPath):
		webHost, reposPath = gitHubWebHost, gitHubReposPath
	case strings.HasPrefix(path, forgejoAPIPrefix):
		// A Forgejo/Gitea API URL lives on the web host itself, so the
		// browsable URL only drops the /api/v1 prefix.
		webHost, reposPath = parsed.Host, forgejoAPIPrefix
	default:
		return trimmed
	}

	rest := strings.Trim(strings.TrimPrefix(path, reposPath), "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + webHost + "/" + rest
}
