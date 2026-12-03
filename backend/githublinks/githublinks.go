// Package githublinks normalizes forge URLs that are relayed to humans and
// derives the REST endpoints the automatic development loop posts back to.
//
// ci#1207: the authoritative forge of this project moved to git.msgmate.io
// (repository + tracker: msgmate-io/open-chat-go-ci) while github.com only
// carries a mirror of the branches. Everything that used to assume
// api.github.com therefore had to learn the forge shape
// (https://git.msgmate.io/api/v1/repos/...) or the development loop silently
// posted its reports and follow-ups to a host that has no API at that path.
package githublinks

import (
	"net/url"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// ForgejoHost is the forge hosting the repository and the private tracker
	// (msgmate-io/open-chat-go-ci). Its REST API is served on the same host as
	// the human UI, under /api/v1.
	ForgejoHost = "git.msgmate.io"
	// forgejoAPIPath is the forge's REST API mount point.
	forgejoAPIPath = "/api/v1"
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
// Values that are not API URLs of a known forge (already human URLs, empty
// strings, unrelated URLs) are returned trimmed and otherwise unchanged, so the
// helper is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	host := strings.ToLower(parsed.Hostname())
	path := parsed.EscapedPath()
	switch host {
	case gitHubAPIHost:
		if !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	case ForgejoHost:
		apiPrefix := forgejoAPIPath + gitHubReposPath
		if !strings.HasPrefix(path, apiPrefix) {
			return trimmed
		}
		rest := strings.Trim(strings.TrimPrefix(path, apiPrefix), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + ForgejoHost + "/" + rest
	}
	return trimmed
}

// APIBaseForHost maps a forge hostname to the base URL of its REST API.
// github.com speaks api.github.com, the forge serves its v1 API under
// /api/v1 on the same host. An unknown host maps to "" so callers never invent
// an endpoint.
func APIBaseForHost(host string) string {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case gitHubWebHost, gitHubAPIHost:
		return "https://" + gitHubAPIHost
	case ForgejoHost:
		return "https://" + ForgejoHost + forgejoAPIPath
	}
	return ""
}

// APIBase derives the REST API base of the forge that hosts raw (a repository,
// issue or pull request URL, in its human or API shape). An empty result means
// "unknown host" - never a fallback to api.github.com.
func APIBase(raw string) string {
	parsed, ok := parseHTTP(raw)
	if !ok {
		return ""
	}
	return APIBaseForHost(parsed.Hostname())
}

// APIURL normalizes a single issue or pull request reference into the REST
// endpoint that serves it on the host it belongs to. It accepts both the human
// shape (a dispatch carries https://git.msgmate.io/<owner>/<repo>/issues/<n>)
// and the already-API shape, and returns "" for anything that is not an
// issue/pull reference on a known forge.
func APIURL(raw string) string {
	parsed, ok := parseHTTP(raw)
	if !ok {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	rest := strings.Trim(parsed.EscapedPath(), "/")
	switch host {
	case gitHubAPIHost:
		rest = strings.TrimPrefix(rest, "repos/")
	case ForgejoHost:
		rest = strings.TrimPrefix(rest, strings.TrimPrefix(forgejoAPIPath, "/")+"/repos/")
		rest = strings.TrimPrefix(rest, "repos/")
	case gitHubWebHost:
		// human shape: <owner>/<repo>/issues/<n>
	default:
		return ""
	}
	base := APIBaseForHost(host)
	if base == "" || !looksLikeItemPath(rest) {
		return ""
	}
	return base + "/repos/" + rest
}

// CommentEndpoint derives the comment-collection endpoint of an issue or pull
// request reference, on the forge that hosts it. It returns "" when the
// reference is not recognisable, so callers keep their own fallback.
func CommentEndpoint(raw string) string {
	if endpoint := APIURL(raw); endpoint != "" {
		return endpoint + "/comments"
	}
	return ""
}

// looksLikeItemPath reports whether a trimmed path is <owner>/<repo>/(issues|pulls)/<n>.
func looksLikeItemPath(rest string) bool {
	segments := strings.Split(rest, "/")
	if len(segments) < 4 {
		return false
	}
	if segments[0] == "" || segments[1] == "" || segments[3] == "" {
		return false
	}
	return segments[2] == "issues" || segments[2] == "pulls"
}

// RepoFromURL extracts "owner/repo" from a repository, issue or pull request
// URL on a known forge, in either the human or the REST shape. It returns ""
// for anything it cannot attribute to owner+repo on github.com or the forge.
func RepoFromURL(raw string) string {
	parsed, ok := parseHTTP(raw)
	if !ok {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	rest := strings.Trim(parsed.EscapedPath(), "/")
	switch host {
	case gitHubAPIHost, ForgejoHost:
		rest = strings.TrimPrefix(rest, strings.TrimPrefix(forgejoAPIPath, "/")+"/")
		rest = strings.TrimPrefix(rest, strings.TrimPrefix(gitHubReposPath, "/"))
	case gitHubWebHost:
		// human shape: <owner>/<repo>[/...]
	default:
		return ""
	}
	segments := strings.Split(rest, "/")
	if len(segments) < 2 || segments[0] == "" || segments[1] == "" {
		return ""
	}
	return segments[0] + "/" + segments[1]
}

// parseHTTP parses an absolute http(s) URL, rejecting everything else (git
// remotes, relative paths, empty strings).
func parseHTTP(raw string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return nil, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, false
	}
	return parsed, true
}
