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
	// forgeAPIReposPath is the repository path prefix of the self-hosted forge
	// (Forgejo) REST API (ci#1207), e.g.
	// https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207
	forgeAPIReposPath = "/api/v1/repos/"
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
// The self-hosted Forgejo tracker (git.msgmate.io, ci#1207) is handled
// host-agnostically: any `{host}/api/v1/repos/...` path is rewritten, so the
// automatic development loop can relay tracker links for the primary forge
// without a hard-coded host list.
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
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) && strings.HasPrefix(path, gitHubReposPath) {
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	}
	// Self-hosted Forgejo API form: {host}/api/v1/repos/{owner}/{repo}/...
	if parsed.Hostname() != "" && strings.HasPrefix(path, forgeAPIReposPath) {
		rest := strings.Trim(strings.TrimPrefix(path, forgeAPIReposPath), "/")
		if rest == "" {
			return trimmed
		}
		host := parsed.Host
		return parsed.Scheme + "://" + host + "/" + rest
	}
	return trimmed
}
