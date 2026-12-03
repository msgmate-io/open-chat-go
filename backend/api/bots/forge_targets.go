// Forge-aware post-interaction targets (ci#1207).
//
// The authoritative repositories of the automatic development loop live on the
// Forgejo instance at git.msgmate.io; github.com only carries a mirror. The
// post-interaction executor used to hardcode `https://api.github.com`, so a
// finished plan/review turn of a development agent was posted as an issue
// comment on the mirror instead of on the forge issue it was working - the loop
// reported "posted" while the ticket on git.msgmate.io never saw the comment.
//
// Every REST API base is therefore derived from the *target* first: an explicit
// `api_base` on the post action wins, then the host of the issue/pull URL, then
// the configured fallback (OPEN_CHAT_GITHUB_API_BASE), then the public GitHub
// API. Forgejo serves the same resource paths under `/api/v1/repos/...`, so the
// derived base is all the executor needs to talk to either backend.
package bots

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const (
	// forgeAPIBaseEnv overrides the forge REST API base (tests point it at a
	// local server; a self-hosted deployment can pin its own instance).
	forgeAPIBaseEnv = "OPEN_CHAT_FORGE_API_BASE"
	// forgejoHost is the forge hosting the authoritative repositories.
	forgejoHost = "git.msgmate.io"
	// forgejoAPIBase is the default Forgejo REST API base.
	forgejoAPIBase = "https://" + forgejoHost + "/api/v1"
	// githubAPIBase is the public GitHub REST API base.
	githubAPIBase = "https://api.github.com"
	// forgejoAPIPathPrefix is the versioned path of the Forgejo REST API.
	forgejoAPIPathPrefix = "/api/v1/repos/"
	// forgejoAPIVersionSegment marks a URL as Forgejo (not GitHub) REST.
	forgejoAPIVersionSegment = "/api/v1/"
)

// forgeTokenEnv optionally carries a dedicated forge credential. Deployments
// that keep the authoritative repositories on git.msgmate.io can hand the
// development agents a forge token while the mirror keeps using the GitHub one;
// when it is unset the existing github post token is reused.
const forgeTokenEnv = "OPEN_CHAT_FORGE_TOKEN"

// trackerToken resolves the credential for one tracker call: a dedicated forge
// token for forge endpoints, else the github post token, else (for forge
// endpoints only) a forge token even when the github one is set.
func trackerToken(endpoint string) string {
	if strings.Contains(endpoint, forgejoAPIVersionSegment) {
		if forgeToken := strings.TrimSpace(os.Getenv(forgeTokenEnv)); forgeToken != "" {
			return forgeToken
		}
	}
	return strings.TrimSpace(os.Getenv(postGithubTokenEnv))
}

// tokenForEndpoint resolves the credential for an endpoint while honouring an
// explicitly supplied token (tests and callers that already read the env).
func tokenForEndpoint(endpoint, explicit string) string {
	if strings.Contains(endpoint, forgejoAPIVersionSegment) {
		if forgeToken := strings.TrimSpace(os.Getenv(forgeTokenEnv)); forgeToken != "" {
			return forgeToken
		}
	}
	if explicit = strings.TrimSpace(explicit); explicit != "" {
		return explicit
	}
	return trackerToken(endpoint)
}

// defaultAPIBase is the REST API base used when a post action pins none and the
// target URL does not identify one: the OPEN_CHAT_GITHUB_API_BASE override when
// set (existing behaviour), else the public GitHub API.
func defaultAPIBase() string {
	if override := strings.TrimSuffix(strings.TrimSpace(os.Getenv(planImplementationGitHubAPIBaseEnv)), "/"); override != "" {
		return override
	}
	return githubAPIBase
}

// forgeAPIBase is the configured forge REST API base.
func forgeAPIBase() string {
	if override := strings.TrimSuffix(strings.TrimSpace(os.Getenv(forgeAPIBaseEnv)), "/"); override != "" {
		return override
	}
	return forgejoAPIBase
}

// apiBaseForTarget resolves the REST API base for one post action: an explicit
// `api_base`, then the host of the target URL, then the caller's fallback, then
// the process default.
func apiBaseForTarget(explicit, fallback, targetURL string) string {
	if base := strings.TrimSuffix(strings.TrimSpace(explicit), "/"); base != "" {
		return base
	}
	if base := apiBaseFromURL(targetURL); base != "" {
		return base
	}
	if base := strings.TrimSuffix(strings.TrimSpace(fallback), "/"); base != "" {
		return base
	}
	return defaultAPIBase()
}

// apiBaseFromURL infers the REST API base from a tracker URL. It returns "" for
// URLs that name no known host, so the caller keeps its own fallback.
func apiBaseFromURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	path := parsed.EscapedPath()
	if idx := strings.Index(path, forgejoAPIVersionSegment); idx >= 0 {
		// An API URL carries its own base.
		return parsed.Scheme + "://" + parsed.Host + path[:idx] + "/api/v1"
	}
	host := strings.ToLower(parsed.Hostname())
	if host == forgejoHost || strings.HasSuffix(host, "."+forgejoHost) {
		if override := strings.TrimSuffix(strings.TrimSpace(os.Getenv(forgeAPIBaseEnv)), "/"); override != "" {
			return override
		}
		return parsed.Scheme + "://" + parsed.Host + "/api/v1"
	}
	if host == "github.com" || host == "api.github.com" {
		return githubAPIBase
	}
	return ""
}

// issueCommentsEndpoint renders the comment collection endpoint of an issue,
// accepting an API URL (`.../repos/o/r/issues/7`), a web URL
// (`https://git.msgmate.io/o/r/issues/7`) or an already-collected endpoint.
func issueCommentsEndpoint(rawIssue, apiBase string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(rawIssue), "/")
	if trimmed == "" {
		return ""
	}
	base := strings.TrimSuffix(strings.TrimSpace(apiBase), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return trimmed + "/comments"
	}
	path := strings.TrimSuffix(parsed.EscapedPath(), "/")
	if idx := strings.Index(path, "/repos/"); idx >= 0 {
		// Already names the issue resource: keep it as-is unless the caller
		// pinned a different API base (eg a local test server).
		if base == "" || strings.HasPrefix(trimmed, base+"/") {
			return trimmed + "/comments"
		}
		return base + path[idx:] + "/comments"
	}
	if parts := strings.Split(strings.Trim(path, "/"), "/"); len(parts) >= 4 && parts[2] == "issues" {
		if base == "" {
			base = defaultAPIBase()
		}
		return fmt.Sprintf("%s/repos/%s/%s/issues/%s/comments", base, parts[0], parts[1], parts[3])
	}
	return trimmed + "/comments"
}

// isAPIURL reports whether a pull request URL already points at a REST resource
// (GitHub or Forgejo), so it only needs the sub-resource appended.
func isAPIURL(rawURL string) bool {
	if strings.Contains(rawURL, forgejoAPIPathPrefix) {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "api.github.com") && strings.Contains(parsed.EscapedPath(), "/repos/")
}

// setAPIAuthHeaders sets the credentials and content negotiation of one tracker
// API call. Forgejo rejects/ignores the GitHub media type, so the Accept header
// follows the host of the resolved endpoint.
func setAPIAuthHeaders(req *http.Request, token, endpoint string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", apiAcceptHeader(endpoint))
	req.Header.Set("Content-Type", "application/json")
}

// apiAcceptHeader picks the media type for an endpoint.
func apiAcceptHeader(endpoint string) string {
	if strings.Contains(endpoint, forgejoAPIVersionSegment) {
		return "application/json"
	}
	return "application/vnd.github+json"
}
