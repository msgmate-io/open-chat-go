package githublinks

// Self-hosted tracker support (open-chat-go-ci#1207): the ci.msgmate.io
// development loop tracks its work in the Forgejo instance at git.msgmate.io
// (owner `msgmate-io`, repository `open-chat-go-ci`) instead of github.com.
//
// Forgejo serves its REST API on the same host it serves the web UI from, under
// `/api/v1`, so a web issue/pull URL has to be rebased onto the API and an API
// URL has to be mapped back to a clickable web URL. The helpers below do that
// mapping and stay deliberately inert for GitHub URLs (they return "" / the
// input unchanged), so every existing GitHub derivation keeps working exactly as
// before.

import (
	"net/url"
	"strconv"
	"strings"
)

const (
	// selfHostedAPIRoot is the REST API root a self-hosted Forgejo/Gitea
	// serves on its web host.
	selfHostedAPIRoot = "/api/v1"
	// selfHostedAPIPrefix is the REST API repository prefix of a self-hosted
	// Forgejo/Gitea (`/api/v1/repos/{owner}/{repo}/...`).
	selfHostedAPIPrefix = selfHostedAPIRoot + "/repos/"
)

// trackerParts splits a tracker URL into its lower-cased host and the
// repository-relative path segments (`owner`, `repo`, ...), accepting the web
// form (`/{owner}/{repo}/issues/{n}`) as well as the REST API form
// (`https://api.github.com/repos/...`, `https://<host>/api/v1/repos/...`).
// ok is false for anything that is not a tracker URL.
func trackerParts(raw string) (host string, parts []string, isAPI bool, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, false, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return "", nil, false, false
	}
	host = strings.ToLower(parsed.Hostname())
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	switch {
	case host == gitHubAPIHost && len(segments) >= 3 && segments[0] == "repos":
		segments, isAPI = segments[1:], true
	case len(segments) >= 5 && segments[0] == "api" && segments[1] == "v1" && segments[2] == "repos":
		segments, isAPI = segments[3:], true
	}
	if len(segments) < 2 || segments[0] == "" || segments[1] == "" {
		return "", nil, false, false
	}
	return host, segments, isAPI, true
}

// isSelfHostedHost reports whether a host is a self-hosted Forgejo/Gitea host,
// ie a tracker host that is neither github.com nor its API host.
func isSelfHostedHost(host string) bool {
	return host != "" && host != gitHubWebHost && host != gitHubAPIHost
}

// IsTrackerURL reports whether raw is a tracker (GitHub or self-hosted
// Forgejo/Gitea) web or API URL that names a repository.
func IsTrackerURL(raw string) bool {
	_, _, _, ok := trackerParts(raw)
	return ok
}

// TrackerAPIBase returns the REST API base of the tracker raw belongs to:
// `https://api.github.com` for GitHub and `https://{host}/api/v1` for a
// self-hosted Forgejo/Gitea. It returns "" when raw is not a tracker URL.
func TrackerAPIBase(raw string) string {
	host, _, _, ok := trackerParts(raw)
	if !ok {
		return ""
	}
	if !isSelfHostedHost(host) {
		return "https://" + gitHubAPIHost
	}
	return "https://" + host + selfHostedAPIRoot
}

// IssueAPIURL returns the REST API URL of the issue raw names (web or API form)
// on a self-hosted tracker. It returns "" for GitHub URLs and for anything that
// is not an issue URL.
func IssueAPIURL(raw string) string {
	return selfHostedSubresourceAPIURL(raw, "issues")
}

// PullAPIURL returns the REST API URL of the pull request raw names on a
// self-hosted tracker. It returns "" for GitHub URLs and for anything that is
// not a pull request URL.
func PullAPIURL(raw string) string {
	return selfHostedSubresourceAPIURL(raw, "pulls")
}

// IssueCommentsEndpoint returns the issue-comment collection endpoint of a
// self-hosted tracker issue URL; "" for GitHub or non-issue URLs.
func IssueCommentsEndpoint(raw string) string {
	if api := IssueAPIURL(raw); api != "" {
		return api + "/comments"
	}
	return ""
}

// PullReviewsEndpoint returns the review collection endpoint of a self-hosted
// tracker pull request URL; "" for GitHub or non-pull URLs.
func PullReviewsEndpoint(raw string) string {
	if api := PullAPIURL(raw); api != "" {
		return api + "/reviews"
	}
	return ""
}

// selfHostedSubresourceAPIURL renders the REST API URL of one issue/pull
// subresource on a self-hosted tracker, accepting both the web form
// (`/{owner}/{repo}/{issues|pulls|pull}/{n}`) and the API form.
func selfHostedSubresourceAPIURL(raw, resource string) string {
	host, parts, _, ok := trackerParts(raw)
	if !ok || !isSelfHostedHost(host) || len(parts) < 4 {
		return ""
	}
	kind := strings.ToLower(parts[2])
	switch {
	case resource == "issues" && kind == "issues":
	case resource == "pulls" && (kind == "pulls" || kind == "pull"):
	default:
		return ""
	}
	number, err := strconv.Atoi(parts[3])
	if err != nil || number <= 0 {
		return ""
	}
	// The REST path always uses the canonical `pulls` collection, even when the
	// web URL used the singular `/pull/{n}` form.
	return "https://" + host + selfHostedAPIPrefix + parts[0] + "/" + parts[1] + "/" + resource + "/" + strconv.Itoa(number)
}

// selfHostedHumanURL maps a self-hosted tracker REST API URL back to the
// clickable web URL. Values that are not such URLs are returned unchanged, so
// the helper is safe to apply to every relayed link.
func selfHostedHumanURL(trimmed string) string {
	host, parts, isAPI, ok := trackerParts(trimmed)
	if !ok || !isAPISelfHosted(host, isAPI) {
		return trimmed
	}
	return "https://" + host + "/" + strings.Join(parts, "/")
}

// isAPISelfHosted reports whether the parsed URL is the REST API form of a
// self-hosted tracker URL.
func isAPISelfHosted(host string, isAPI bool) bool {
	return isAPI && isSelfHostedHost(host)
}
