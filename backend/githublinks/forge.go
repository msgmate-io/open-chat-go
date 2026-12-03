package githublinks

import (
	"net/url"
	"strconv"
	"strings"
)

// Forge-aware issue comment endpoints (ci#1207).
//
// The automatic development loop closes when an agent's final report is posted
// back onto the issue it was dispatched from. That issue now lives on the
// Forgejo tracker (git.msgmate.io/msgmate-io/open-chat-go-ci), while the
// delivery helper only ever built `https://api.github.com/...` endpoints and
// appended `/comments` to whatever `issue_url` it was handed. Posting to a
// human Forgejo URL (`.../issues/1207/comments`) is not a REST endpoint, so the
// report silently failed and the loop stalled.
//
// IssueCommentEndpoint maps a *human* issue URL on either forge onto the REST
// endpoint that accepts a new comment for it:
//
//	https://github.com/owner/name/issues/4
//	=> https://api.github.com/repos/owner/name/issues/4/comments
//	https://git.msgmate.io/owner/name/issues/4
//	=> https://git.msgmate.io/api/v1/repos/owner/name/issues/4/comments
//
// Pull request URLs are accepted as well: both forges collect PR comments
// through their issue comment API.
const (
	// ForgejoWebHost is the authoritative forge hosting the private trackers.
	ForgejoWebHost = "git.msgmate.io"
	// ForgejoAPIPathPrefix is Forgejo's REST root on the same host.
	ForgejoAPIPathPrefix = "/api/v1"
)

// IssueCommentEndpoint returns the REST endpoint that creates a comment on the
// issue (or pull request) named by a human forge URL. The second result is
// false when the URL is not an issue/PR URL on a supported forge, so callers
// can keep their own fallback.
func IssueCommentEndpoint(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	segments := splitPath(parsed.EscapedPath())

	switch host {
	case gitHubWebHost:
		owner, name, number, ok := issueSegments(segments)
		if !ok {
			return "", false
		}
		return "https://" + gitHubAPIHost + "/repos/" + owner + "/" + name + "/issues/" + number + "/comments", true
	case gitHubAPIHost:
		// https://api.github.com/repos/{owner}/{repo}/issues/{n}
		if len(segments) < 5 || segments[0] != "repos" {
			return "", false
		}
		if last := strings.ToLower(segments[len(segments)-1]); last == "comments" {
			// Already the collection endpoint: keep it verbatim.
			return strings.TrimSuffix(strings.TrimSpace(raw), "/"), true
		}
		owner, name, number, ok := issueSegments(segments[1:])
		if !ok {
			return "", false
		}
		return "https://" + gitHubAPIHost + "/repos/" + owner + "/" + name + "/issues/" + number + "/comments", true
	case ForgejoWebHost:
		owner, name, number, ok := issueSegments(segments)
		if !ok {
			return "", false
		}
		return ForgejoBaseURL() + "/repos/" + owner + "/" + name + "/issues/" + number + "/comments", true
	}
	return "", false
}

// IssueEndpoint returns the REST endpoint of the issue/PR resource itself
// (used to resolve a title, not to comment on it).
func IssueEndpoint(raw string) (string, bool) {
	comment, ok := IssueCommentEndpoint(raw)
	if !ok {
		return "", false
	}
	return strings.TrimSuffix(comment, "/comments"), true
}

// PullReviewsEndpoint returns the REST endpoint that creates a review on the
// pull request named by a human forge URL.
func PullReviewsEndpoint(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	segments := splitPath(parsed.EscapedPath())
	base := ""
	switch host {
	case gitHubWebHost:
		base = "https://" + gitHubAPIHost
	case ForgejoWebHost:
		base = ForgejoBaseURL()
	case gitHubAPIHost:
		if len(segments) >= 5 && segments[0] == "repos" && strings.EqualFold(segments[3], "pulls") {
			repo := segments[1] + "/" + strings.TrimSuffix(segments[2], ".git")
			if _, err := strconv.ParseUint(segments[4], 10, 64); err != nil {
				return "", false
			}
			return "https://" + gitHubAPIHost + "/repos/" + repo + "/pulls/" + segments[4] + "/reviews", true
		}
		return "", false
	default:
		return "", false
	}
	if len(segments) < 4 {
		return "", false
	}
	kind := strings.ToLower(segments[2])
	if kind != "pulls" && kind != "pull" {
		return "", false
	}
	if _, err := strconv.ParseUint(segments[3], 10, 64); err != nil {
		return "", false
	}
	repo := segments[0] + "/" + strings.TrimSuffix(segments[1], ".git")
	return base + "/repos/" + repo + "/pulls/" + segments[3] + "/reviews", true
}

// AuthScheme returns the Authorization scheme a forge expects for a personal
// access token: Forgejo documents `token <pat>`, GitHub `Bearer <pat>`. Both
// forges also tolerate the other spelling, so this is belt and braces.
func AuthScheme(endpoint string) string {
	if IsForgejoURL(endpoint) {
		return "token"
	}
	return "Bearer"
}

// ForgejoBaseURL is the Forgejo REST root, e.g.
// `https://git.msgmate.io/api/v1`.
func ForgejoBaseURL() string {
	return "https://" + ForgejoWebHost + ForgejoAPIPathPrefix
}

// IsForgejoURL reports whether a reference points at the Forgejo forge. It is
// how the delivery helpers decide which tracker an issue belongs to.
func IsForgejoURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if strings.Contains(strings.ToLower(trimmed), ForgejoWebHost) {
		return true
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), ForgejoWebHost)
}

// splitPath trims the surrounding slashes and splits a URL path into segments.
func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

// issueSegments reads `{owner}/{name}/{issues|pulls}/{number}` from segments.
func issueSegments(segments []string) (owner, name, number string, ok bool) {
	if len(segments) < 4 {
		return "", "", "", false
	}
	kind := strings.ToLower(segments[2])
	if kind != "issues" && kind != "pulls" {
		return "", "", "", false
	}
	number = segments[3]
	if _, err := strconv.ParseUint(number, 10, 64); err != nil {
		return "", "", "", false
	}
	owner = segments[0]
	name = strings.TrimSuffix(segments[1], ".git")
	if owner == "" || name == "" {
		return "", "", "", false
	}
	return owner, name, number, true
}
