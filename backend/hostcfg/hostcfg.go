// Package hostcfg resolves the git forge host the backend talks to (ci#1207).
//
// The development loop of ci.msgmate.io runs entirely against the Forgejo
// instance at git.msgmate.io: the tickets live in
// git.msgmate.io/msgmate-io/open-chat-go-ci, the coding agents clone and push
// over that host and the forge API is Forgejo's REST API, not GitHub's. Until
// now every server-side code path that derives an issue/PR/comment endpoint
// hardcoded "https://api.github.com" (and the sandbox egress gates hardcoded
// github.com), so an agent that was told to work a git.msgmate.io issue could
// open the issue once and then never post a comment, review or label - the loop
// stalled on the first API write.
//
// This package is the single place that answers "which API base, which web
// base" so the call sites cannot drift apart again:
//
//	OPEN_CHAT_GITHUB_API_BASE=https://git.msgmate.io/api/v1
//	OPEN_CHAT_GITHUB_WEB_BASE=https://git.msgmate.io
//
// Both variables are optional: with neither set every helper returns the
// historic GitHub values, so a stock deployment behaves exactly as before and
// the existing per-call `github_api_base` overrides keep winning.
//
// The Forgejo and GitHub REST surfaces agree on the shapes this repository
// uses (`POST /repos/{o}/{r}/issues/{n}/comments`, `PUT /repos/{o}/{r}/pulls/{n}/update-branch`,
// `PATCH /repos/{o}/{r}/pulls/{n}`, `POST /repos/{o}/{r}/pulls/{n}/reviews`,
// issue-label endpoints), so pointing the base at a Forgejo host is a
// configuration change, not a protocol change. The only difference that leaks
// into the code is the credentials: Forgejo tokens are sent as
// `Authorization: token <t>` while a GitHub PAT may be `Bearer`/`token`; both
// hosts accept `token`, so the write paths send `token` when the resolved base
// is not GitHub.
package hostcfg

import (
	"net/url"
	"os"
	"strings"
)

const (
	// EnvAPIBase overrides the forge REST API base, including its API prefix
	// ("https://git.msgmate.io/api/v1" for Forgejo).
	EnvAPIBase = "OPEN_CHAT_GITHUB_API_BASE"
	// EnvWebBase overrides the forge web base used to render clickable links
	// ("https://git.msgmate.io" for Forgejo).
	EnvWebBase = "OPEN_CHAT_GITHUB_WEB_BASE"

	// DefaultAPIBase is the public GitHub REST API base.
	DefaultAPIBase = "https://api.github.com"
	// DefaultWebBase is the public GitHub web base.
	DefaultWebBase = "https://github.com"
	// DefaultHost is the host derived from DefaultAPIBase/DefaultWebBase.
	DefaultHost = "github.com"
	// DefaultAPIHost is the host derived from DefaultAPIBase.
	DefaultAPIHost = "api.github.com"

	// apiSuffix is the path a forge API base carries in front of /repos/.
	apiSuffix = "/api/v1"
)

// APIBase returns the forge REST API base without a trailing slash. An empty
// environment answers DefaultAPIBase, so callers keep the historic behaviour.
func APIBase() string {
	if base := normalizeBase(os.Getenv(EnvAPIBase)); base != "" {
		return base
	}
	return DefaultAPIBase
}

// WebBase returns the forge web base without a trailing slash. It is derived
// from the API base when only that one is configured, so a deployment that
// points the API at a Forgejo host renders links on the same host.
func WebBase() string {
	if base := normalizeBase(os.Getenv(EnvWebBase)); base != "" {
		return base
	}
	if base := normalizeBase(os.Getenv(EnvAPIBase)); base != "" {
		return stripAPISuffix(base)
	}
	return DefaultWebBase
}

// Host returns the host sandbox egress gates must be able to reach for the
// configured forge (github.com for a stock deployment).
func Host() string {
	return HostOf(WebBase())
}

// HostOf extracts the host of a base URL, falling back to DefaultHost for an
// unparsable or empty value.
func HostOf(base string) string {
	trimmed := strings.TrimSpace(base)
	if trimmed == "" {
		return DefaultHost
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return DefaultHost
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return DefaultHost
	}
	return host
}

// IsGitHub reports whether base points at the public GitHub API, ie whether the
// historic GitHub behaviour applies.
func IsGitHub(base string) bool {
	return strings.EqualFold(HostOf(base), DefaultAPIHost)
}

// AuthorizationScheme returns the Authorization scheme that authenticates a
// request against base. Both GitHub and Forgejo accept "Bearer" and "token";
// the historic "Bearer" is kept for GitHub and for any explicit base a caller
// derives itself (local test servers, proxies), while a request that targets the
// forge configured through EnvAPIBase gets the "token" scheme Forgejo
// documents. base may be a full endpoint below the configured API base.
func AuthorizationScheme(base string) string {
	effective := strings.TrimSpace(base)
	if effective == "" {
		effective = APIBase()
	}
	if effective == "" || IsGitHub(effective) {
		return "Bearer"
	}
	configured := normalizeBase(os.Getenv(EnvAPIBase))
	if configured == "" {
		return "Bearer"
	}
	// Only a forge whose API base carries a path prefix ("/api/v1") is a
	// Forgejo-style API; a bare base (local test server, proxy, plain GitHub
	// Enterprise host) keeps the historic Bearer scheme.
	if pathOf(configured) == "/" {
		return "Bearer"
	}
	if isUnderBase(effective, configured) {
		return "token"
	}
	return "Bearer"
}

// isUnderBase reports whether endpoint lives on the same origin as base and
// below its path, ie whether it is an endpoint of that forge's API.
func isUnderBase(endpoint, base string) bool {
	candidate := normalizeBase(endpoint)
	if !strings.EqualFold(HostOf(candidate), HostOf(base)) {
		return false
	}
	basePath := pathOf(base)
	if basePath == "/" || basePath == "" {
		return true
	}
	return strings.HasPrefix(pathOf(candidate), basePath)
}

// pathOf returns the path of a base/endpoint, "/" for an empty one.
func pathOf(base string) string {
	trimmed := strings.TrimSpace(base)
	if trimmed == "" {
		return "/"
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Path == "" {
		return "/"
	}
	return strings.TrimRight(parsed.Path, "/") + "/"
}

// AuthorizationHeader renders the Authorization header value for token against
// base, or "" when there is no token to send.
func AuthorizationHeader(base, token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ""
	}
	return AuthorizationScheme(base) + " " + trimmed
}

// normalizeBase trims whitespace and trailing slashes.
func normalizeBase(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// stripAPISuffix removes a forge API prefix so the web base can be derived from
// an API base ("https://git.msgmate.io/api/v1" => "https://git.msgmate.io").
func stripAPISuffix(base string) string {
	trimmed := normalizeBase(base)
	for _, suffix := range []string{apiSuffix, "/api"} {
		if strings.HasSuffix(strings.ToLower(trimmed), suffix) {
			return normalizeBase(trimmed[:len(trimmed)-len(suffix)])
		}
	}
	return trimmed
}
