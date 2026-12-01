// Package githublinks normalizes forge (GitHub / self-hosted Forgejo) URLs
// that are relayed to humans.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// Self-hosted Forgejo/Gitea instances (git.msgmate.io) serve their
	// GitHub-compatible REST API on the web host itself, under the /api/v1
	// prefix (legacy /api/v3 on older Gitea). Because the web UI mirrors the
	// same owner/repo path, an API URL only has to lose that prefix to become
	// browsable - which is what keeps tracker links in the automatic
	// development loop clickable (ci#1207).
	forgeAPIPathV1 = "/api/v1"
	forgeAPIPathV3 = "/api/v3"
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
// Values that are not forge API URLs (already human URLs, empty strings,
// unrelated URLs, non-repository API routes) are returned trimmed and
// otherwise unchanged, so the helper is safe to apply unconditionally.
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
		return forgeWebURL(gitHubWebHost, path, gitHubReposPath, trimmed)
	}
	// A self-hosted forge (git.msgmate.io) serves GitHub-compatible REST routes
	// under /api/v1 (and /api/v3 on older Gitea), while its web UI mirrors the
	// same owner/repo path on the same host.
	for _, prefix := range []string{forgeAPIPathV1, forgeAPIPathV3} {
		if strings.HasPrefix(path, prefix+gitHubReposPath) {
			return forgeWebURL(parsed.Hostname(), path, prefix+gitHubReposPath, trimmed)
		}
	}
	return trimmed
}

// forgeWebURL maps an API repo path (with apiPrefix already including the
// /repos/ segment) of host webHost onto its human-browsable web URL. It
// returns fallback unchanged when the path carries no repo remainder.
func forgeWebURL(webHost, path, apiPrefix, fallback string) string {
	if !strings.HasPrefix(path, apiPrefix) {
		return fallback
	}
	rest := strings.Trim(strings.TrimPrefix(path, apiPrefix), "/")
	if rest == "" || webHost == "" {
		return fallback
	}
	return "https://" + webHost + "/" + rest
}
