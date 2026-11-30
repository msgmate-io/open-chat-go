// Package gitforges maps issue and pull-request references onto the REST
// endpoints the automatic-development loop needs, for both public GitHub and
// the self-hosted Forgejo instance the ci repository lives on
// (git.msgmate.io).
//
// Background (ci#1207): the post-interaction loop hardcoded the public GitHub
// API, so an interaction triggered by a git.msgmate.io issue
// (git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207) could neither post its
// plan/report comment back nor resolve the triggering issue's title, which is
// what decides autonomous continuation (ci#1028). The helpers here derive the
// API base, the endpoint and the credential scheme from the reference itself, so
// the loop keeps working across both forges without the caller knowing which one
// it is talking to.
//
// Configuration: OPEN_CHAT_FORGEJO_HOSTS is a comma separated list of Forgejo
// web hosts (default `git.msgmate.io`). References whose host is listed are
// treated as Forgejo (REST base `<host>/api/v1`, `token` authorization scheme);
// everything else keeps the GitHub behaviour. OPEN_CHAT_FORGEJO_REPOS lists the
// `owner/name` slugs living on that instance (e.g.
// `msgmate-io/open-chat-go-ci`) so a dispatch that only carries repo+number and
// no issue URL still resolves against the Forgejo API.
package gitforges

import (
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	// KindGitHub is the public GitHub forge.
	KindGitHub = "github"
	// KindForgejo is a Forgejo/Gitea forge such as git.msgmate.io.
	KindForgejo = "forgejo"

	// ForgejoHostsEnv lists the Forgejo web hosts (comma separated).
	ForgejoHostsEnv = "OPEN_CHAT_FORGEJO_HOSTS"
	// ForgejoReposEnv lists the `owner/name` slugs that live on the Forgejo
	// instance (comma separated), e.g. `msgmate-io/open-chat-go-ci`. Repositories
	// listed here are resolved against the Forgejo API even when the dispatch
	// only carries repo+number and no issue URL.
	ForgejoReposEnv = "OPEN_CHAT_FORGEJO_REPOS"
	// DefaultForgejoHost is the forge hosting the private ci repository.
	DefaultForgejoHost = "git.msgmate.io"

	// githubAPIBase is the public GitHub REST base.
	githubAPIBase = "https://api.github.com"
	// forgejoAPIPath is the REST path prefix of a Forgejo instance.
	forgejoAPIPath = "/api/v1"
	// repoSegment is the path segment every forge puts before `owner/name`.
	repoSegment = "repos"
)

// Ref is a parsed issue or pull-request reference.
type Ref struct {
	// Host is the normalized (lower case, no scheme) forge host.
	Host string
	// Kind is KindGitHub or KindForgejo.
	Kind string
	// Repo is the canonical `owner/name` slug.
	Repo string
	// Number is the issue index or pull-request number.
	Number int
}

// ForgejoHosts returns the configured Forgejo hosts, normalized. The default
// host is always returned when nothing is configured, so a stock deployment
// behaves the same as one that lists git.msgmate.io explicitly.
func ForgejoHosts() []string {
	hosts := []string{}
	for _, part := range strings.Split(os.Getenv(ForgejoHostsEnv), ",") {
		if host := normalizeHost(part); host != "" {
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		hosts = append(hosts, DefaultForgejoHost)
	}
	return hosts
}

// normalizeHost reduces a host or URL to its bare lower-case hostname.
func normalizeHost(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.Index(host, "://"); idx >= 0 {
		host = host[idx+3:]
	}
	if idx := strings.IndexAny(host, "/:"); idx >= 0 {
		host = host[:idx]
	}
	return host
}

// IsForgejoHost reports whether host is a configured Forgejo host.
func IsForgejoHost(host string) bool {
	normalized := normalizeHost(host)
	if normalized == "" {
		return false
	}
	for _, candidate := range ForgejoHosts() {
		if candidate == normalized {
			return true
		}
	}
	return false
}

// ForgejoRepos returns the configured Forgejo repository slugs (`owner/name`).
func ForgejoRepos() []string {
	repos := []string{}
	for _, part := range strings.Split(os.Getenv(ForgejoReposEnv), ",") {
		if slug := normalizeRepo(part); slug != "" {
			repos = append(repos, slug)
		}
	}
	return repos
}

// normalizeRepo reduces an `owner/name` slug (or a repository URL) to its
// lower-case canonical form.
func normalizeRepo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if ref, ok := ParseRef(trimmed); ok {
		return strings.ToLower(ref.Repo)
	}
	if idx := strings.Index(trimmed, "://"); idx >= 0 {
		if parsed, err := url.Parse(trimmed); err == nil && parsed != nil {
			segments := splitPath(parsed.Path)
			if len(segments) >= 2 {
				return strings.ToLower(segments[0] + "/" + segments[1])
			}
		}
		return ""
	}
	return strings.ToLower(strings.Trim(trimmed, "/"))
}

// IsForgejoRepo reports whether a repository slug lives on the Forgejo
// instance. This is what lets a dispatch that only carries repo+number (no
// issue URL) still resolve against git.msgmate.io.
func IsForgejoRepo(repo string) bool {
	slug := normalizeRepo(repo)
	if slug == "" {
		return false
	}
	for _, candidate := range ForgejoRepos() {
		if candidate == slug {
			return true
		}
	}
	return false
}

// RepoAPIBase returns the REST API base a repository lives on.
func RepoAPIBase(repo string) string {
	if IsForgejoRepo(repo) {
		return APIBase(KindForgejo, DefaultForgejoHost)
	}
	return githubAPIBase
}

// Kind returns the forge kind of a host.
func Kind(host string) string {
	if IsForgejoHost(host) {
		return KindForgejo
	}
	return KindGitHub
}

// ParseRef parses an issue or pull-request reference. Accepted shapes:
//
//	https://github.com/{owner}/{repo}/issues/{n}
//	https://github.com/{owner}/{repo}/pull/{n}
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	https://api.github.com/repos/{owner}/{repo}/pulls/{n}
//	https://git.msgmate.io/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//
// A trailing `/comments` or `/reviews` collection URL is rejected: it does not
// name a single issue or pull request.
func ParseRef(raw string) (Ref, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Ref{}, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return Ref{}, false
	}
	ref := Ref{Host: normalizeHost(parsed.Hostname())}
	ref.Kind = Kind(ref.Host)

	segments := splitPath(parsed.Path)
	rest := segments
	if idx := indexOf(segments, repoSegment); idx >= 0 {
		if idx+2 >= len(segments) {
			return Ref{}, false
		}
		ref.Repo = segments[idx+1] + "/" + segments[idx+2]
		rest = segments[idx+3:]
	} else if len(segments) >= 2 {
		ref.Repo = segments[0] + "/" + segments[1]
		rest = segments[2:]
	} else {
		return Ref{}, false
	}

	number := 0
	for idx := 0; idx+1 < len(rest); idx++ {
		switch rest[idx] {
		case "issues", "pull", "pulls":
			if parsed, err := strconv.Atoi(rest[idx+1]); err == nil {
				number = parsed
			}
		}
	}
	if number == 0 && len(rest) == 1 {
		if parsed, err := strconv.Atoi(rest[0]); err == nil {
			number = parsed
		}
	}
	if number <= 0 {
		return Ref{}, false
	}
	ref.Number = number
	return ref, true
}

// splitPath returns the non-empty path segments of a URL path.
func splitPath(path string) []string {
	segments := []string{}
	for _, segment := range strings.Split(path, "/") {
		if trimmed := strings.TrimSpace(segment); trimmed != "" {
			segments = append(segments, trimmed)
		}
	}
	return segments
}

// indexOf returns the first position of value in values, or -1.
func indexOf(values []string, value string) int {
	for idx, candidate := range values {
		if strings.EqualFold(candidate, value) {
			return idx
		}
	}
	return -1
}

// NormalizeAPIBase trims an API base and falls back to the public GitHub API,
// so a caller that lost its configuration still talks to GitHub.
func NormalizeAPIBase(base string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		return githubAPIBase
	}
	return trimmed
}

// APIBase returns the REST API base of a forge.
func APIBase(kind, host string) string {
	if kind == KindForgejo || IsForgejoHost(host) {
		return "https://" + normalizeHost(host) + forgejoAPIPath
	}
	return githubAPIBase
}

// APIBaseForReference returns the REST API base a reference belongs to.
func APIBaseForReference(raw string) (string, bool) {
	ref, ok := ParseRef(raw)
	if !ok {
		return "", false
	}
	return APIBase(ref.Kind, ref.Host), true
}

// IsForgejoAPIBase reports whether an API base points at a Forgejo instance,
// either by host or by its `/api/v1` path prefix.
func IsForgejoAPIBase(base string) bool {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed == nil {
		return false
	}
	if IsForgejoHost(parsed.Hostname()) {
		return true
	}
	return strings.Contains(parsed.Path, forgejoAPIPath)
}

// AuthScheme returns the Authorization scheme a forge API expects. Forgejo (and
// Gitea) document `token`, GitHub accepts `Bearer`; sending the wrong scheme
// would make every comment silently fail with a 401.
func AuthScheme(base string) string {
	if IsForgejoAPIBase(base) {
		return "token"
	}
	return "Bearer"
}

// AuthorizationHeader renders the Authorization header value for a forge.
func AuthorizationHeader(base, token string) string {
	return AuthScheme(base) + " " + strings.TrimSpace(token)
}

// RepoIssueEndpoint is the single-issue endpoint of an explicit API base.
func RepoIssueEndpoint(base, repo string, number int) string {
	prefix, ok := repoPrefix(repo, number)
	if !ok {
		return ""
	}
	return NormalizeAPIBase(base) + prefix + "/issues/" + strconv.Itoa(number)
}

// RepoIssueCommentsEndpoint is the comment collection endpoint of an issue.
func RepoIssueCommentsEndpoint(base, repo string, number int) string {
	endpoint := RepoIssueEndpoint(base, repo, number)
	if endpoint == "" {
		return ""
	}
	return endpoint + "/comments"
}

// RepoPullReviewsEndpoint is the review collection endpoint of a pull request.
func RepoPullReviewsEndpoint(base, repo string, number int) string {
	prefix, ok := repoPrefix(repo, number)
	if !ok {
		return ""
	}
	return NormalizeAPIBase(base) + prefix + "/pulls/" + strconv.Itoa(number) + "/reviews"
}

// repoPrefix renders the `/repos/{owner}/{name}` path of a valid target.
func repoPrefix(repo string, number int) (string, bool) {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if slug == "" || number <= 0 {
		return "", false
	}
	return "/repos/" + slug, true
}

// IssueEndpoint is the single-issue endpoint of a reference.
func IssueEndpoint(ref Ref) string {
	return RepoIssueEndpoint(APIBase(ref.Kind, ref.Host), ref.Repo, ref.Number)
}

// CommentsEndpoint is the comment collection endpoint of a reference.
func CommentsEndpoint(ref Ref) string {
	return RepoIssueCommentsEndpoint(APIBase(ref.Kind, ref.Host), ref.Repo, ref.Number)
}

// PullReviewsEndpoint is the review collection endpoint of a reference.
func PullReviewsEndpoint(ref Ref) string {
	return RepoPullReviewsEndpoint(APIBase(ref.Kind, ref.Host), ref.Repo, ref.Number)
}
