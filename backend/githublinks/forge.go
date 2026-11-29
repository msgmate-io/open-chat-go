package githublinks

import (
	"net/url"
	"os"
	"strings"
)

// This file makes the tracker endpoints the automatic development loop talks to
// forge-aware (ci#1207). The loop runs against two forges:
//
//	github  - api.github.com, web github.com (the public mirror)
//	forgejo - git.msgmate.io, api https://git.msgmate.io/api/v1 (the CI forge
//	          that actually hosts the open-chat-go-ci tickets and their PRs)
//
// The Forgejo REST API mirrors the GitHub path shapes after its `/api/v1` prefix
// (`/repos/{owner}/{repo}/issues/{n}/comments`,
// `/repos/{owner}/{repo}/pulls/{n}/reviews`, ...), but the *identifiers* the
// dispatchers attach to a post action are web URLs (`https://git.msgmate.io/...`)
// or Forgejo API URLs (`.../api/v1/repos/...`). Hardcoding `api.github.com` and
// inferring repositories from `github.com` therefore silently produced no target
// endpoint for ci tickets, and the loop's reports, plans and reviews were never
// posted anywhere.
//
// Forge is the single place that resolves the configured provider, the web base
// and the API base, and that turns any issue/pull URL of that forge into the
// endpoint the core must call.

const (
	// ForgeProviderGitHub is the public GitHub forge.
	ForgeProviderGitHub = "github"
	// ForgeProviderForgejo is the self-hosted Forgejo/Gitea forge.
	ForgeProviderForgejo = "forgejo"

	// EnvForgeProvider selects the forge provider ("github" or "forgejo").
	EnvForgeProvider = "OPEN_CHAT_GIT_PROVIDER"
	// EnvForgeBaseURL is the forge's browsable base URL (provider: forgejo in
	// the git integration bootstrap is `https://git.msgmate.io`).
	EnvForgeBaseURL = "OPEN_CHAT_GIT_BASE_URL"
	// EnvForgeAPIBase overrides the REST API base when it cannot be derived
	// from the web base (eg a proxy in front of the forge).
	EnvForgeAPIBase = "OPEN_CHAT_GIT_API_BASE"
	// EnvGitHubAPIBase is the legacy GitHub-only API base override; it still
	// wins for the github provider so existing deployments keep working.
	EnvGitHubAPIBase = "OPEN_CHAT_GITHUB_API_BASE"

	// DefaultForgejoBase is the CI forge of this project (git.msgmate.io).
	DefaultForgejoBase = "https://git.msgmate.io"
	// DefaultGitHubWebBase is the public GitHub web base.
	DefaultGitHubWebBase = "https://github.com"
	// DefaultGitHubAPIBase is the public GitHub REST API base.
	DefaultGitHubAPIBase = "https://api.github.com"
)

// Forge identifies the tracker the development loop talks to.
type Forge struct {
	// Provider is ForgeProviderGitHub or ForgeProviderForgejo.
	Provider string
	// WebBase is the browsable base URL, without a trailing slash.
	WebBase string
	// APIBase is the REST API base, without a trailing slash.
	APIBase string
}

// NormalizeProvider coerces a raw provider name; anything that is not an
// explicit forgejo/gitea spelling stays github, which is the historical
// default of every endpoint helper in this package.
func NormalizeProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ForgeProviderForgejo, "gitea", "forgejo/gitea":
		return ForgeProviderForgejo
	default:
		return ForgeProviderGitHub
	}
}

// ForgeFromEnv resolves the configured forge. An explicit provider wins;
// without one the presence of a non-GitHub web base (`git.msgmate.io`) still
// selects forkejo, so a deployment that only pins the base URL keeps working.
func ForgeFromEnv() Forge {
	web := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvForgeBaseURL)), "/")
	api := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvForgeAPIBase)), "/")
	override := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitHubAPIBase)), "/")

	provider := ForgeProviderGitHub
	if raw := strings.TrimSpace(os.Getenv(EnvForgeProvider)); raw != "" {
		provider = NormalizeProvider(raw)
	} else if web != "" && !isGitHubWebBase(web) {
		provider = ForgeProviderForgejo
	}

	if web == "" {
		if provider == ForgeProviderForgejo {
			web = DefaultForgejoBase
		} else {
			web = DefaultGitHubWebBase
		}
	}
	if api == "" {
		switch provider {
		case ForgeProviderForgejo:
			api = web + "/api/v1"
		default:
			// A GitHub Enterprise style deployment keeps its API on the same
			// host; the public forge uses the separate api.github.com host.
			if isGitHubWebBase(web) {
				api = DefaultGitHubAPIBase
			} else {
				api = web + "/api/v3"
			}
		}
	}
	if override != "" {
		// The legacy GitHub override is a full API base, never a host: an
		// override equal to the public API keeps the github provider.
		api = override
	}
	return Forge{Provider: provider, WebBase: web, APIBase: api}
}

// IsForgejo reports whether the forge is a Forgejo/Gitea instance.
func (f Forge) IsForgejo() bool { return f.Provider == ForgeProviderForgejo }

// AuthorizationHeader renders the Authorization header value for an API token.
// Forgejo/Gitea expect the `token <pat>` scheme for personal access tokens,
// GitHub expects `Bearer`.
func (f Forge) AuthorizationHeader(token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ""
	}
	if f.IsForgejo() {
		return "token " + trimmed
	}
	return "Bearer " + trimmed
}

// RepoURL renders the web URL of one repository.
func (f Forge) RepoURL(repo string) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if slug == "" {
		return ""
	}
	return f.WebBase + "/" + slug
}

// IssueAPIURL renders the REST endpoint of one issue.
func (f Forge) IssueAPIURL(repo string, number int) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if slug == "" || number <= 0 {
		return ""
	}
	return f.APIBase + "/repos/" + slug + "/issues/" + itoa(number)
}

// IssueCommentEndpoint renders the comment collection endpoint of one issue.
func (f Forge) IssueCommentEndpoint(repo string, number int) string {
	issue := f.IssueAPIURL(repo, number)
	if issue == "" {
		return ""
	}
	return issue + "/comments"
}

// PullAPIURL renders the REST endpoint of one pull request.
func (f Forge) PullAPIURL(repo string, number int) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if slug == "" || number <= 0 {
		return ""
	}
	return f.APIBase + "/repos/" + slug + "/pulls/" + itoa(number)
}

// PullReviewEndpoint renders the review collection endpoint of one pull request.
func (f Forge) PullReviewEndpoint(repo string, number int) string {
	pull := f.PullAPIURL(repo, number)
	if pull == "" {
		return ""
	}
	return pull + "/reviews"
}

// RepoFromURL extracts `owner/repo` from any URL of this forge: a web URL, an
// API URL (with or without the `/api/v1` prefix) or a clone URL with `.git`.
func (f Forge) RepoFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return ""
	}
	path := strings.Trim(parsed.EscapedPath(), "/")
	for _, prefix := range []string{"api/v1/repos/", "api/v3/repos/"} {
		if strings.HasPrefix(path, prefix) {
			path = strings.TrimPrefix(path, prefix)
			break
		}
	}
	if path == strings.Trim(parsed.EscapedPath(), "/") && strings.HasPrefix(path, "repos/") && isAPIHost(parsed.Hostname()) {
		path = strings.TrimPrefix(path, "repos/")
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return ""
	}
	owner := strings.TrimSpace(parts[0])
	repo := strings.TrimSuffix(strings.TrimSpace(parts[1]), ".git")
	if owner == "" || repo == "" {
		return ""
	}
	return owner + "/" + repo
}

// APIURLFor converts an issue/pull URL of this forge into its REST form. An
// input that already is an API URL is returned trimmed. A URL of a different
// forge (or a non-forge URL) yields "", so callers can fall back instead of
// calling the wrong host.
func (f Forge) APIURLFor(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.Trim(parsed.EscapedPath(), "/")
	if isAPIPath(path, host, f) {
		return trimmed
	}
	if !f.HostsURL(parsed.Hostname()) {
		return ""
	}
	if path == "" {
		return ""
	}
	// A browsable URL carries the repo slug directly after the host, while the
	// REST API nests it under `/repos/`.
	if !strings.HasPrefix(path, "repos/") {
		path = "repos/" + path
	}
	return f.APIBase + "/" + path
}

// HostsURL reports whether the host belongs to this forge (the web host, the
// api host or a subdomain of the web host).
func (f Forge) HostsURL(host string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(host))
	if trimmed == "" {
		return false
	}
	for _, candidate := range []string{f.WebBase, f.APIBase} {
		if candidate == "" {
			continue
		}
		parsed, err := url.Parse(candidate)
		if err != nil || parsed == nil {
			continue
		}
		apiHost := strings.ToLower(parsed.Hostname())
		if apiHost == "" {
			continue
		}
		if trimmed == apiHost || strings.HasSuffix(trimmed, "."+apiHost) {
			return true
		}
	}
	return false
}

// IssueCommentEndpointFor derives the comment collection endpoint from an issue
// URL (web or API form). It returns "" when the URL is not an issue of this
// forge.
func (f Forge) IssueCommentEndpointFor(raw string) string {
	apiURL := f.APIURLFor(raw)
	if apiURL == "" {
		return ""
	}
	if strings.HasSuffix(apiURL, "/comments") {
		return apiURL
	}
	if !strings.Contains(apiURL, "/issues/") {
		return ""
	}
	return apiURL + "/comments"
}

// PullReviewEndpointFor derives the review collection endpoint from a pull
// request URL (web or API form). It returns "" when the URL is not a pull
// request of this forge.
func (f Forge) PullReviewEndpointFor(raw string) string {
	apiURL := f.APIURLFor(raw)
	if apiURL == "" {
		return ""
	}
	if strings.HasSuffix(apiURL, "/reviews") {
		return apiURL
	}
	if !strings.Contains(apiURL, "/pulls/") {
		return ""
	}
	return apiURL + "/reviews"
}

// apiPathMarkers are the path shapes that identify an already-REST URL.
var apiPathMarkers = []string{"api/v1/repos/", "api/v3/repos/"}

// isAPIPath reports whether the escaped path already addresses the REST API.
func isAPIPath(path, host string, f Forge) bool {
	for _, marker := range apiPathMarkers {
		if strings.Contains(path, marker) {
			return true
		}
	}
	if strings.HasPrefix(path, "repos/") && isAPIHost(host) {
		return true
	}
	if f.APIBase != "" {
		if parsed, err := url.Parse(f.APIBase); err == nil && parsed != nil {
			if host == strings.ToLower(parsed.Hostname()) && strings.HasPrefix(path, "repos/") {
				return true
			}
		}
	}
	return false
}

// isAPIHost reports whether the host is a known forge API host.
func isAPIHost(host string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(host))
	if trimmed == "" {
		return false
	}
	if trimmed == "api.github.com" {
		return true
	}
	// Forgejo/Gitea expose the API under `/api/v1` on the same host as the web
	// UI, so only the explicit api.github.com host is unambiguous here.
	return false
}

// isGitHubWebBase reports whether a web base is the public GitHub forge.
func isGitHubWebBase(web string) bool {
	trimmed := strings.ToLower(strings.TrimRight(strings.TrimSpace(web), "/"))
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "://") {
		if parsed, err := url.Parse(trimmed); err == nil && parsed != nil {
			trimmed = strings.ToLower(parsed.Hostname())
		}
	}
	return trimmed == "github.com" || trimmed == "www.github.com"
}

// itoa renders a positive integer without pulling strconv into every caller.
func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
