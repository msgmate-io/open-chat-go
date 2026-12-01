// Package githublinks normalizes forge (GitHub, Forgejo/Gitea) REST API URLs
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

	// forgeAPIPrefix is the REST prefix shared by Forgejo and Gitea.
	forgeAPIPrefix = "/api/v1"
	// forgeReposPath is the repository collection path below the API prefix.
	forgeReposPath = "/repos/"
	// forgeLinkCommentsSegment addresses issue/PR comments by their *global*
	// comment id; the human URL needs the issue number, which the API path does
	// not carry, so those URLs are left untouched.
	forgeLinkCommentsSegment = "issues/comments/"
	// forgeLinkCommentsSuffix is the trailing collection element of
	// `.../issues/{n}/comments`; the issue page itself is the human target.
	forgeLinkCommentsSuffix = "/comments"

	// SelfHostedForgeHost is the self-hosted Forgejo that hosts the
	// git.msgmate.io/msgmate-io/open-chat-go-ci tracker the automatic
	// development loop runs on (open-chat-go-ci#1207).
	SelfHostedForgeHost = "git.msgmate.io"
	// SelfHostedForgeAPIBase is the REST base of that Forgejo.
	SelfHostedForgeAPIBase = "https://" + SelfHostedForgeHost + forgeAPIPrefix
)

// HumanURL converts a forge REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages, coding-agent trigger messages
// and notifications are clickable in the chat UI.
//
// GitHub:
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//
// Forgejo/Gitea (e.g. the self-hosted git.msgmate.io tracker):
//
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
	if err != nil || parsed == nil || parsed.Host == "" {
		return trimmed
	}
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return humanGitHubURL(trimmed, parsed)
	}
	if web, ok := humanForgejoURL(parsed); ok {
		return web
	}
	return trimmed
}

// IsSelfHostedForge reports whether a URL points at the self-hosted Forgejo
// (API or web surface) that carries the open-chat-go-ci tracker.
func IsSelfHostedForge(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), SelfHostedForgeHost)
}

// SelfHostedForgeWebURL returns the human web URL for a self-hosted forge API
// URL and the input unchanged otherwise.
func SelfHostedForgeWebURL(raw string) string {
	if !IsSelfHostedForge(raw) {
		return strings.TrimSpace(raw)
	}
	return HumanURL(raw)
}

// humanGitHubURL rewrites an api.github.com repository URL to github.com.
func humanGitHubURL(trimmed string, parsed *url.URL) string {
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

// humanForgejoURL rewrites a Forgejo/Gitea `/api/v1/repos/...` URL to the web
// URL on the same host. Repository-scoped paths map 1:1 onto the web tree, so
// the host is preserved and only the API prefix is dropped.
func humanForgejoURL(parsed *url.URL) (string, bool) {
	path := parsed.EscapedPath()
	if !strings.HasPrefix(path, forgeAPIPrefix+forgeReposPath) {
		return "", false
	}
	rest := strings.Trim(strings.TrimPrefix(path, forgeAPIPrefix+forgeReposPath), "/")
	if rest == "" {
		return "", false
	}
	// Drop the `{owner}/{repo}` pair: what remains is the repository-scoped
	// resource path that also addresses the human web tree.
	scoped := rest
	if slash := strings.Index(scoped, "/"); slash >= 0 {
		scoped = scoped[slash+1:]
	} else {
		return "", false
	}
	if slash := strings.Index(scoped, "/"); slash >= 0 {
		scoped = scoped[slash+1:]
	} else {
		// The repository itself has a human page.
		return "https://" + parsed.Host + "/" + rest, true
	}
	// `issues/comments/{id}` addresses a comment by global id; no issue number
	// means no human target, so the caller keeps the original URL.
	if strings.HasPrefix(scoped, forgeLinkCommentsSegment) {
		return "", false
	}
	// `issues/{n}/comments` and `pulls/{n}/comments` are collection listings of
	// a thread page humans already know: link the thread itself.
	rest = strings.TrimSuffix(rest, forgeLinkCommentsSuffix)
	if rest == "" {
		return "", false
	}
	return "https://" + parsed.Host + "/" + rest, true
}
