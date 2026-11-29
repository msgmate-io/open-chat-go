// Package githublinks normalizes the forge URLs that are relayed to humans.
//
// The automatic development loop is tracker-driven: issue links, plan comments,
// pull request links and review verdicts are relayed into chat messages,
// coding-agent trigger messages and notifications. Those messages are rendered
// in the chat UI, so an API URL must be rewritten into the browsable one, and a
// self-hosted forge (the ci#1207 Forgejo at git.msgmate.io) must be understood
// just like github.com. See forges.go for the forge registry.
package githublinks

import (
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgejoAPIHost hosts the CI tracker of open-chat-go-ci (ci#1207). Its REST
	// API is rooted at /api/v1, while the browsable path is the same path
	// without that root.
	forgejoAPIHost   = "git.msgmate.io"
	forgejoAPIPrefix = "/api/v1"
)

// HumanURL converts a REST API URL into the equivalent human-browsable web URL,
// so links relayed inside chat messages, coding-agent trigger messages and
// notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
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
	parsed, ok := parseURL(trimmed)
	if !ok {
		return trimmed
	}
	forge, ok := ForgeForHost(parsed.Hostname())
	if !ok {
		return trimmed
	}
	path := parsed.EscapedPath()
	if forge.APIPath != "" {
		// Forgejo: strip the API root and the /repos/ collection prefix.
		if !strings.HasPrefix(path, forge.APIPath+"/") {
			return trimmed
		}
		path = strings.TrimPrefix(path, forge.APIPath)
		if !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
	} else if !strings.HasPrefix(path, gitHubReposPath) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
	if rest == "" {
		return trimmed
	}
	return "https://" + forge.WebHost + "/" + rest
}
