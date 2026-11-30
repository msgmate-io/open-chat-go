// Package githublinks normalizes git-forge REST API URLs that are relayed to
// humans (chat messages, coding-agent trigger messages, notifications) into the
// equivalent human-browsable web URLs.
//
// It understands both forges the automatic development loop drives (ci#1207):
//
//	GitHub:  https://api.github.com/repos/{owner}/{repo}/...  =>  https://github.com/{owner}/{repo}/...
//	Forgejo: https://{host}/api/v1/repos/{owner}/{repo}/...  =>  https://{host}/{owner}/{repo}/...
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgejoAPIPrefix is the REST prefix of a Forgejo/Gitea instance
	// (including the self-hosted git.msgmate.io that hosts the
	// open-chat-go-ci tracker). The human URL is the same path with this
	// prefix removed, on the same host.
	forgejoAPIPrefix = "/api/v1/repos/"
)

// HumanURL converts a git-forge REST API URL into the equivalent
// human-browsable web URL, so links relayed inside chat messages,
// coding-agent trigger messages and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not recognized forge API URLs (already human URLs, empty
// strings, unrelated URLs) are returned trimmed and otherwise unchanged, so the
// helper is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	if parsed.Hostname() == "" {
		return trimmed
	}
	path := parsed.EscapedPath()

	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if !strings.HasPrefix(path, gitHubReposPath) || rest == "" {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	}

	// Self-hosted Forgejo/Gitea: strip the REST prefix but keep the host (and
	// therefore any port) so a non-public instance still links correctly.
	rest := strings.Trim(strings.TrimPrefix(path, forgejoAPIPrefix), "/")
	if !strings.HasPrefix(path, forgejoAPIPrefix) || rest == "" {
		return trimmed
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + parsed.Host + "/" + rest
}
