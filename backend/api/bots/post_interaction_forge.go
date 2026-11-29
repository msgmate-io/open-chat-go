package bots

import (
	"net/url"
	"os"
	"strings"
)

// ci#1207: the ci.msgmate.io tracker repository (msgmate-io/open-chat-go-ci)
// lives on the self-hosted forge at git.msgmate.io, so the automatic
// development loop must talk to the Forgejo REST API instead of the GitHub one
// when it posts its plan/report comments and resolves the triggering issue
// title. Everything else (pull requests of msgmate-io/open-chat-go, `gh` inside
// the coding sandbox) stays on GitHub.
//
// Forgejo mirrors GitHub's path shape for the endpoints used here
// (/repos/{owner}/{repo}/issues/{index}[/comments]); only the API root differs
// ("/api/v1" prefix), which is why a single derivation covers both forges.
const (
	// forgeHost is the self-hosted forge (Forgejo) of the msgmate-io org.
	forgeHost = "git.msgmate.io"
	// forgeAPIRoot is the REST API root of that forge.
	forgeAPIRoot = "https://" + forgeHost + "/api/v1"
	// forgeAPIReposPrefix is the repository path prefix inside the forge API.
	forgeAPIReposPrefix = "/repos/"
	// forgeTrackerRepo is the automatic development loop's tracker repository.
	forgeTrackerRepo = "msgmate-io/open-chat-go-ci"
	// forgeTokenEnv holds a token able to comment on/resolve forge issues. It
	// falls back to the GitHub post token when unset so a single credential
	// re-used by the forge keeps working.
	forgeTokenEnv = "OPEN_CHAT_FORGE_POST_TOKEN"
)

// forgeAPIBaseEnv overrides the forge REST API root (tests point it at a local
// server; the value below is the deployment default).
var forgeAPIBaseEnv = "OPEN_CHAT_FORGE_API_BASE"

// forgeAPIBase returns the forge REST API root without a trailing slash.
func forgeAPIBase() string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv(forgeAPIBaseEnv)), "/"); base != "" {
		return base
	}
	return forgeAPIRoot
}

// isForgeHost reports whether a URL's host is the self-hosted forge.
func isForgeHost(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), forgeHost)
}

// isForgeTrackerRepo reports whether a repository slug is the tracker repo the
// development loop files and closes its issues in.
func isForgeTrackerRepo(repo string) bool {
	return strings.EqualFold(strings.Trim(strings.TrimSpace(repo), "/"), forgeTrackerRepo)
}

// forgeRepoSegmentFromIssueURL extracts "{owner}/{repo}" from a web
// (https://git.msgmate.io/owner/repo/issues/7) or API
// (https://git.msgmate.io/api/v1/repos/owner/repo/issues/7) issue URL.
func forgeRepoSegmentFromIssueURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	// Drop a leading "api/v1/repos" (API form) when present.
	if len(segments) >= 3 && segments[0] == "api" && segments[1] == "v1" && segments[2] == "repos" {
		segments = segments[3:]
	}
	if len(segments) < 2 {
		return ""
	}
	return segments[0] + "/" + segments[1]
}

// forgeCommentCollectionEndpoint derives the forge comment collection endpoint
// for an issue reference. It accepts an explicit issue URL (web or API form) or
// a repo+number pair and reports false for every reference the forge does not
// serve, so callers keep their GitHub default in that case.
func forgeCommentCollectionEndpoint(issueURL, repo string, number int) (string, bool) {
	if trimmed := strings.TrimSpace(issueURL); trimmed != "" {
		if !isForgeHost(trimmed) {
			return "", false
		}
		repoFromURL := forgeRepoSegmentFromIssueURL(trimmed)
		if repoFromURL == "" {
			return "", false
		}
		index := trailingNumber(trimmed)
		if index == 0 {
			return "", false
		}
		return forgeIssueCommentEndpoint(repoFromURL, index), true
	}
	if number <= 0 || !isForgeTrackerRepo(repo) {
		return "", false
	}
	return forgeIssueCommentEndpoint(strings.Trim(strings.TrimSpace(repo), "/"), number), true
}

// forgeIssueCommentEndpoint builds the comment collection endpoint of a forge
// issue.
func forgeIssueCommentEndpoint(repo string, number int) string {
	return forgeAPIBase() + forgeAPIReposPrefix + strings.Trim(repo, "/") + "/issues/" + itoa(number) + "/comments"
}

// forgeIssueEndpoint builds the single-issue endpoint of a forge issue.
func forgeIssueEndpoint(repo string, number int) string {
	return forgeAPIBase() + forgeAPIReposPrefix + strings.Trim(repo, "/") + "/issues/" + itoa(number)
}

// forgeToken returns the token used against the forge, falling back to the
// GitHub post token when no dedicated forge token is configured.
func forgeToken(githubToken string) string {
	if token := strings.TrimSpace(os.Getenv(forgeTokenEnv)); token != "" {
		return token
	}
	return strings.TrimSpace(githubToken)
}

// apiTokenFor returns the token that matches the API a request goes to. Forge
// endpoints prefer the dedicated forge token so the automatic development loop
// (ci#1207) can keep its tracker credential separate from the GitHub PAT;
// GitHub endpoints keep the GitHub token.
func apiTokenFor(endpoint, githubToken string) string {
	if isForgeHost(endpoint) {
		return forgeToken(githubToken)
	}
	return strings.TrimSpace(githubToken)
}

// apiAuthHeader returns the Authorization header value for an API endpoint.
// Forgejo wants the `token` scheme, GitHub wants `Bearer`.
func apiAuthHeader(endpoint, token string) string {
	if isForgeHost(endpoint) {
		return "token " + token
	}
	return "Bearer " + token
}

// apiAcceptHeader returns the Accept header value for an API endpoint.
func apiAcceptHeader(endpoint string) string {
	if isForgeHost(endpoint) {
		return "application/json"
	}
	return "application/vnd.github+json"
}

// trailingNumber returns the last numeric path segment of a URL (the issue
// index), or 0 when the URL has none.
func trailingNumber(raw string) int {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return 0
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) == 0 {
		return 0
	}
	number := 0
	for _, ch := range segments[len(segments)-1] {
		if ch < '0' || ch > '9' {
			return 0
		}
		number = number*10 + int(ch-'0')
	}
	return number
}

// itoa formats a small non-negative integer without pulling strconv into the
// call sites above.
func itoa(value int) string {
	if value <= 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
