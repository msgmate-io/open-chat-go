// Package githublinks: self-hosted forge (Gitea/Forgejo) URL handling.
//
// The open-chat development loop spans two trackers (ci#1207):
//
//	code + pull requests   GitHub      https://github.com/msgmate-io/open-chat-go
//	CI tickets (open-chat-go-ci)      https://git.msgmate.io/msgmate-io/open-chat-go-ci
//
// Forgejo speaks the Gitea REST API, whose paths are shaped differently from
// GitHub's:
//
//	GitHub (web)   https://github.com/{owner}/{repo}/issues/{n}
//	GitHub (api)   https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	Forgejo (web)  https://git.msgmate.io/{owner}/{repo}/issues/{n}
//	Forgejo (api)  https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//
// A Forgejo *web* issue URL can therefore not be turned into a comment endpoint
// by appending `/comments` (that only works for an API URL, and only on GitHub
// does the API live on the `api.` sibling host). The helpers below normalize both
// providers so a tracker URL relayed in a dispatch/trigger config turns into a
// working endpoint regardless of which forge produced it.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	// forgeAPIReposPrefix is the Gitea/Forgejo repository API path prefix.
	forgeAPIReposPrefix = "/api/v1/repos/"
	// forgeAPISegment is the API version segment inside a Gitea/Forgejo path.
	forgeAPISegment = "api/v1/"
)

// gitHubHosts are the public GitHub hosts. They are never treated as a
// self-hosted forge, otherwise a github.com web URL would be rewritten into a
// `/api/v1/repos/...` path that does not exist there.
var gitHubHosts = map[string]bool{
	"github.com":     true,
	"www.github.com": true,
	"api.github.com": true,
}

// IsGitHubHost reports whether host (or host:port) belongs to public GitHub.
func IsGitHubHost(host string) bool {
	normalized := strings.ToLower(strings.TrimSpace(host))
	if idx := strings.Index(normalized, ":"); idx >= 0 {
		normalized = normalized[:idx]
	}
	return gitHubHosts[normalized]
}

// IsForgeAPIURL reports whether raw is a Gitea/Forgejo REST API URL
// (`.../api/v1/repos/...`), ie the API form produced by the self-hosted forge.
func IsForgeAPIURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" {
		return false
	}
	return strings.Contains(parsed.Path, forgeAPIReposPrefix)
}

// ForgeHumanURL converts a Gitea/Forgejo API URL into the equivalent
// human-browsable web URL, eg
//
//	https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207
//	=> https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207
//
// Non-Forgejo-API values are returned trimmed and otherwise unchanged, so the
// helper is safe to apply unconditionally.
func ForgeHumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" || IsGitHubHost(parsed.Host) {
		return trimmed
	}
	idx := strings.Index(parsed.Path, forgeAPIReposPrefix)
	if idx < 0 {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(parsed.Path[idx:], forgeAPIReposPrefix), "/")
	if rest == "" {
		return trimmed
	}
	return forgeScheme(parsed) + "://" + parsed.Host + "/" + rest
}

// ForgeIssueEndpoint returns the REST API endpoint of one issue or pull request
// on a self-hosted Gitea/Forgejo instance, accepting either the web or the API
// form of the URL. The second return value is false when raw does not identify a
// single forge issue/PR (including any github.com URL).
func ForgeIssueEndpoint(raw string) (string, bool) {
	parsed, parts, ok := forgeIssuePath(raw)
	if !ok {
		return "", false
	}
	offset := 0
	if parts[0] == "repos" {
		offset = 1
	}
	return forgeScheme(parsed) + "://" + parsed.Host + forgeAPIReposPrefix +
		parts[offset] + "/" + parts[offset+1] + "/" + parts[offset+2] + "/" + parts[offset+3], true
}

// ForgeIssueCommentEndpoint returns the comment-collection API endpoint for a
// forge issue, accepting either the web or the API form of the URL.
//
// A pull request is an issue in Gitea/Forgejo, so both URL kinds resolve to the
// `issues/{n}/comments` collection (there is no `pulls/{n}/comments` route).
func ForgeIssueCommentEndpoint(raw string) (string, bool) {
	parsed, parts, ok := forgeIssuePath(raw)
	if !ok {
		return "", false
	}
	offset := 0
	if parts[0] == "repos" {
		offset = 1
	}
	return forgeScheme(parsed) + "://" + parsed.Host + forgeAPIReposPrefix +
		parts[offset] + "/" + parts[offset+1] + "/issues/" + parts[offset+3] + "/comments", true
}

// ForgePullReviewEndpoint returns the review-collection API endpoint for a pull
// request on a self-hosted Gitea/Forgejo instance, accepting either the web or
// the API form of the URL. Gitea/Forgejo keep reviews under `pulls/{n}/reviews`
// (unlike comments, which live on the issue route), so this cannot reuse
// ForgeIssueCommentEndpoint. An `issues/{n}` URL is not a pull request and is
// rejected.
func ForgePullReviewEndpoint(raw string) (string, bool) {
	parsed, parts, ok := forgeIssuePath(raw)
	if !ok {
		return "", false
	}
	offset := 0
	if parts[0] == "repos" {
		offset = 1
	}
	if parts[offset+2] != "pulls" {
		return "", false
	}
	return forgeScheme(parsed) + "://" + parsed.Host + forgeAPIReposPrefix +
		parts[offset] + "/" + parts[offset+1] + "/pulls/" + parts[offset+3] + "/reviews", true
}

// ForgeRepoAndNumber splits a forge issue or pull URL (web or API form) into its
// `owner/repo` slug and numeric reference.
func ForgeRepoAndNumber(raw string) (string, string, bool) {
	_, parts, ok := forgeIssuePath(raw)
	if !ok {
		return "", "", false
	}
	offset := 0
	if parts[0] == "repos" {
		offset = 1
	}
	return parts[offset] + "/" + parts[offset+1], parts[offset+3], true
}

// forgeIssuePath parses raw into its URL plus the path segments of the
// normalized `[repos/]{owner}/{repo}/(issues|pulls)/{n}` shape.
func forgeIssuePath(raw string) (*url.URL, []string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return nil, nil, false
	}
	if IsGitHubHost(parsed.Host) {
		return nil, nil, false
	}
	path := strings.Trim(parsed.Path, "/")
	path = strings.TrimPrefix(path, forgeAPISegment)
	if path == "" {
		return nil, nil, false
	}
	parts := strings.Split(path, "/")
	offset := 0
	if parts[0] == "repos" {
		offset = 1
	}
	if len(parts) < offset+4 {
		return nil, nil, false
	}
	if kind := parts[offset+2]; kind != "issues" && kind != "pulls" {
		return nil, nil, false
	}
	if !isNumeric(parts[offset+3]) {
		return nil, nil, false
	}
	return parsed, parts, true
}

// forgeScheme returns the URL scheme, defaulting to https.
func forgeScheme(parsed *url.URL) string {
	if parsed != nil && parsed.Scheme != "" {
		return parsed.Scheme
	}
	return "https"
}

// isNumeric reports whether raw is a non-empty decimal number.
func isNumeric(raw string) bool {
	if raw == "" {
		return false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
