// Package githublinks normalizes git-forge API URLs that are relayed to humans.
//
// The development loop of ci.msgmate.io runs on the Forgejo instance at
// git.msgmate.io (ci#1207): tickets live in msgmate-io/open-chat-go-ci and code
// review happens in msgmate-io/open-chat-go, but agents, notifications and
// trigger messages used to receive raw *API* URLs. GitHub API URLs were already
// rewritten by this package; without the Forgejo table below every ticket and
// pull-request link an agent relays stayed an unclickable
// https://git.msgmate.io/api/v1/repos/... URL.
package githublinks

import (
	"net/url"
	"strings"
)

// apiURLMapping maps an API host plus its repos path prefix onto the
// human-browsable web base of the same forge.
type apiURLMapping struct {
	// apiHost is the hostname serving the REST API.
	apiHost string
	// reposPath is the path prefix the API uses for repositories.
	reposPath string
	// webBase is the scheme+host (+ optional path) used by the web UI.
	webBase string
}

// knownAPIHosts are the forges whose API URLs are relayed in this deployment.
// GitHub is the public mirror; git.msgmate.io is the authoritative Forgejo.
var knownAPIHosts = []apiURLMapping{
	{apiHost: "api.github.com", reposPath: "/repos/", webBase: "https://github.com"},
	{apiHost: "git.msgmate.io", reposPath: "/api/v1/repos/", webBase: "https://git.msgmate.io"},
}

// HumanURL converts a forge REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger
// messages and notifications are clickable in the chat UI.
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
	for _, mapping := range knownAPIHosts {
		if !strings.EqualFold(parsed.Hostname(), mapping.apiHost) {
			continue
		}
		path := parsed.EscapedPath()
		if !strings.HasPrefix(path, mapping.reposPath) {
			continue
		}
		rest := strings.Trim(strings.TrimPrefix(path, mapping.reposPath), "/")
		if rest == "" {
			return trimmed
		}
		return mapping.webBase + "/" + rest
	}
	return trimmed
}
