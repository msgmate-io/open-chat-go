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

// IsAPIURL reports whether raw is a REST API URL of either supported forge
// (GitHub `https://api.github.com/repos/...` or a Forgejo/Gitea
// `https://{host}/api/v1/repos/...`). It lets callers keep an already-API URL
// untouched instead of rebasing it onto a web host (ci#1207).
func IsAPIURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return false
	}
	path := parsed.EscapedPath()
	if strings.HasPrefix(path, forgejoAPIPrefix) {
		return true
	}
	return strings.EqualFold(parsed.Hostname(), gitHubAPIHost) && strings.HasPrefix(path, gitHubReposPath)
}

// APIURL is the inverse of HumanURL: it converts a human-browsable issue or pull
// request URL into the REST API URL of the same forge, so the automatic
// development loop can address the tracker it was triggered from (ci#1207).
//
//	https://github.com/{o}/{r}/issues/{n}       => https://api.github.com/repos/{o}/{r}/issues/{n}
//	https://github.com/{o}/{r}/pull/{n}         => https://api.github.com/repos/{o}/{r}/pulls/{n}
//	https://{host}/{o}/{r}/issues/{n}           => https://{host}/api/v1/repos/{o}/{r}/issues/{n}
//	https://{host}/{o}/{r}/pulls/{n}            => https://{host}/api/v1/repos/{o}/{r}/pulls/{n}
//
// A value that already is an API URL, an empty string or a URL without an
// issue/pull shape is returned trimmed and otherwise unchanged, so the helper is
// safe to apply to every tracker link the loop handles. Callers only pass forge
// links (issue_url / pull_url of a post action, trigger tags).
func APIURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return trimmed
	}
	path := parsed.EscapedPath()
	// Already an API URL of either forge.
	if strings.HasPrefix(path, gitHubReposPath) || strings.HasPrefix(path, forgejoAPIPrefix) {
		return trimmed
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 4 {
		return trimmed
	}
	owner, repo, kind := parts[0], parts[1], parts[2]
	if owner == "" || repo == "" {
		return trimmed
	}
	number := parts[3]
	if number == "" {
		return trimmed
	}
	switch kind {
	case "issues":
	case "pull", "pulls":
		kind = "pulls"
	default:
		return trimmed
	}
	rest := strings.Join([]string{"repos", owner, repo, kind, number}, "/")
	if strings.EqualFold(parsed.Hostname(), gitHubWebHost) {
		return "https://" + gitHubAPIHost + "/" + rest
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + parsed.Host + strings.TrimSuffix(forgejoAPIPrefix, "/repos/") + "/" + rest
}
