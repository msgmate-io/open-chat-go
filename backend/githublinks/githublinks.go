// Package githublinks normalizes GitHub URLs that are relayed to humans.
package githublinks

import (
	"strings"

	"backend/gitforges"
)

// HumanURL converts a forge REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger messages
// and notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not forge API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper
// is safe to apply unconditionally. The forge itself comes from
// backend/gitforges, which keeps the self-hosted git.msgmate.io deployment
// working (ci#1207).
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if human, ok := gitforges.RewriteAPIToWebURL(trimmed); ok {
		return human
	}
	return trimmed
}
