// Package trackerhost resolves which forge the automatic development loop
// writes back to (ci#1207).
//
// The loop was written against GitHub: the post-interaction executor posted
// issue comments, pull-request reviews and issue-title lookups to the literal
// `https://api.github.com`, and only ever sent the GitHub `Authorization: Bearer`
// scheme. Since ci#1207 the authoritative tracker of the loop is the Forgejo
// instance at `git.msgmate.io` (its REST API lives under `/api/v1` and expects
// `Authorization: token <pat>`), so a run whose tickets live there silently
// failed every write-back and the automatic development stopped.
//
// This package centralises the three pieces that differ between the providers —
// API base, auth scheme and the human/web form of a link — behind env overrides,
// so every call site asks one place instead of hardcoding GitHub:
//
//	OPEN_CHAT_TRACKER_API_BASE   e.g. https://git.msgmate.io/api/v1
//	OPEN_CHAT_GITHUB_API_BASE    legacy alias, still honoured (tests point it
//	                             at a local server)
//	OPEN_CHAT_TRACKER_WEB_BASE   e.g. https://git.msgmate.io (derived from the
//	                             API base when unset)
//
// Nothing here reads or logs a credential: callers pass the token in.
package trackerhost

import (
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"backend/githublinks"
)

const (
	// EnvAPIBase overrides the tracker REST API base.
	EnvAPIBase = "OPEN_CHAT_TRACKER_API_BASE"
	// EnvLegacyAPIBase is the pre-ci#1207 GitHub-only override.
	EnvLegacyAPIBase = "OPEN_CHAT_GITHUB_API_BASE"
	// EnvWebBase overrides the tracker web base used for human links.
	EnvWebBase = "OPEN_CHAT_TRACKER_WEB_BASE"

	// DefaultAPIBase is the GitHub REST API base (unchanged default).
	DefaultAPIBase = "https://api.github.com"
	// DefaultWebBase is the GitHub web base.
	DefaultWebBase = "https://github.com"
	// ForgejoAPIPath is the Forgejo/Gitea REST prefix under a web base.
	ForgejoAPIPath = "/api/v1"

	// authSchemeForgejo is the Gitea/Forgejo personal-access-token scheme.
	authSchemeForgejo = "token"
	// authSchemeGitHub is the GitHub bearer scheme.
	authSchemeGitHub = "Bearer"
)

// APIBase returns the tracker REST API base (no trailing slash).
func APIBase() string {
	for _, env := range []string{EnvAPIBase, EnvLegacyAPIBase} {
		if base := strings.TrimRight(strings.TrimSpace(os.Getenv(env)), "/"); base != "" {
			return base
		}
	}
	return DefaultAPIBase
}

// WebBase returns the tracker web base (no trailing slash).
func WebBase() string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvWebBase)), "/"); base != "" {
		return base
	}
	return WebBaseOf(APIBase())
}

// WebBaseOf derives the web base of an API base: Forgejo serves its REST API
// under `<web>/api/v1`, GitHub under a separate `api.` host.
func WebBaseOf(apiBase string) string {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		return DefaultWebBase
	}
	if idx := strings.Index(base, ForgejoAPIPath+"/"); idx > 0 {
		return base[:idx]
	}
	if strings.HasSuffix(base, ForgejoAPIPath) {
		return strings.TrimSuffix(base, ForgejoAPIPath)
	}
	if trimmed := strings.TrimPrefix(base, "https://api."); trimmed != base {
		return "https://" + trimmed
	}
	if trimmed := strings.TrimPrefix(base, "http://api."); trimmed != base {
		return "http://" + trimmed
	}
	return base
}

// ForgejoAPIBase renders the REST API base of a Forgejo/Gitea web base
// (`https://git.msgmate.io` -> `https://git.msgmate.io/api/v1`).
func ForgejoAPIBase(webBase string) string {
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	if base == "" {
		return ""
	}
	if IsForgejo(base) {
		return base
	}
	return base + ForgejoAPIPath
}

// IsForgejo reports whether an API/web base is served by Forgejo/Gitea rather
// than GitHub. A base is Forgejo when it carries the `/api/v1` prefix or when it
// is the loop's own instance; everything else keeps the GitHub behaviour, so the
// existing GitHub deployments are unaffected.
func IsForgejo(base string) bool {
	lowered := strings.ToLower(strings.TrimSpace(base))
	if lowered == "" {
		return false
	}
	if strings.Contains(lowered, ForgejoAPIPath+"/") || strings.HasSuffix(lowered, ForgejoAPIPath) {
		return true
	}
	return strings.Contains(lowered, "git.msgmate.io")
}

// AuthScheme returns the Authorization scheme to use for a base.
func AuthScheme(base string) string {
	if IsForgejo(base) {
		return authSchemeForgejo
	}
	return authSchemeGitHub
}

// SetAuth stamps the token onto a request with the scheme the target expects.
// The request URL is inspected, so a caller that resolved an endpoint itself
// still gets the right scheme.
func SetAuth(req *http.Request, token string) {
	if req == nil {
		return
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	target := ""
	if req.URL != nil {
		target = req.URL.String()
	}
	req.Header.Set("Authorization", AuthScheme(target)+" "+token)
}

// HumanURL converts a tracker REST API URL into its human-browsable form. GitHub
// URLs keep the githublinks behaviour; a Forgejo API URL drops the `/api/v1`
// prefix so a prompt or comment links the issue a human can open.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	marker := ForgejoAPIPath + "/"
	if idx := strings.Index(trimmed, marker); idx > 0 {
		return trimmed[:idx] + "/" + strings.Trim(trimmed[idx+len(marker):], "/")
	}
	return githublinks.HumanURL(trimmed)
}

// IssueEndpoint is the REST endpoint of a single issue.
func IssueEndpoint(apiBase, repo string, number int) string {
	base, slug := normalize(apiBase, repo)
	if base == "" || slug == "" || number <= 0 {
		return ""
	}
	return base + "/repos/" + slug + "/issues/" + strconv.Itoa(number)
}

// IssueCommentsEndpoint is the comment collection endpoint of a single issue.
func IssueCommentsEndpoint(apiBase, repo string, number int) string {
	endpoint := IssueEndpoint(apiBase, repo, number)
	if endpoint == "" {
		return ""
	}
	return endpoint + "/comments"
}

// PullReviewsEndpoint is the review collection endpoint of a single pull
// request. Forgejo exposes it under the same `/repos/{slug}/pulls/{n}/reviews`
// shape as GitHub.
func PullReviewsEndpoint(apiBase, repo string, number int) string {
	base, slug := normalize(apiBase, repo)
	if base == "" || slug == "" || number <= 0 {
		return ""
	}
	return base + "/repos/" + slug + "/pulls/" + strconv.Itoa(number) + "/reviews"
}

// normalize cleans an API base and a repository slug, falling back to the
// configured base when the caller passes none.
func normalize(apiBase, repo string) (string, string) {
	return NormalizeAPIBase(apiBase), strings.Trim(strings.TrimSpace(repo), "/")
}

// NormalizeAPIBase turns whatever base a caller has - empty, a Forgejo web base
// (`https://git.msgmate.io`) or a REST API base - into a usable REST API base.
// An empty base falls back to the configured one, so a call site that only knows
// the web URL of a ticket still writes back to the right API.
func NormalizeAPIBase(apiBase string) string {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = APIBase()
	}
	if IsForgejo(base) && !strings.Contains(base, ForgejoAPIPath) {
		base += ForgejoAPIPath
	}
	return base
}

// splitIssueURL extracts owner/repo and the number from a tracker issue or pull
// request URL, in either its API (`.../repos/{slug}/issues/{n}`) or its web
// (`.../{slug}/issues/{n}`) form. It returns "" / 0 when the URL does not
// identify a single item.
func splitIssueURL(rawURL string) (string, int) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", 0
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return "", 0
	}
	segments := []string{}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	for i := len(segments) - 1; i >= 1; i-- {
		kind := strings.ToLower(segments[i-1])
		if kind != "issues" && kind != "pulls" && kind != "pull" {
			continue
		}
		number := issueNumber(segments[i])
		if number <= 0 {
			return "", 0
		}
		// Drop the API prefixes (repos/, api/v1/repos/) and keep the last two
		// remaining path segments as the owner/repo slug.
		repoPath := segments[:i-1]
		if len(repoPath) >= 1 && strings.EqualFold(repoPath[len(repoPath)-1], "repos") {
			repoPath = repoPath[:len(repoPath)-1]
		}
		if len(repoPath) < 2 {
			return "", 0
		}
		slug := repoPath[len(repoPath)-2] + "/" + repoPath[len(repoPath)-1]
		return slug, number
	}
	return "", 0
}

// IssueCommentsEndpointFromURL turns a tracker issue URL - API or human web form,
// GitHub or Forgejo - into the comment collection endpoint of the tracked item.
// It returns "" when the URL carries no issue, so callers can fall back to
// repo+number.
func IssueCommentsEndpointFromURL(rawURL, apiBase string) string {
	repo, number := splitIssueURL(rawURL)
	if repo == "" || number == 0 {
		return ""
	}
	return IssueCommentsEndpoint(apiBase, repo, number)
}

// PullReviewsEndpointFromURL turns a tracker pull-request URL into its review
// collection endpoint, mirroring IssueCommentsEndpointFromURL.
func PullReviewsEndpointFromURL(rawURL, apiBase string) string {
	repo, number := splitIssueURL(rawURL)
	if repo == "" || number == 0 {
		return ""
	}
	return PullReviewsEndpoint(apiBase, repo, number)
}

// issueNumber parses the numeric tail of a URL segment, returning 0 when it is not
// a positive decimal number.
func issueNumber(segment string) int {
	value, err := strconv.Atoi(strings.TrimSpace(segment))
	if err != nil || value <= 0 {
		return 0
	}
	return value
}
