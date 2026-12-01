// Package forgehost resolves the REST API and human endpoints of the git forge
// a development ticket or pull request lives on (ci#1207).
//
// The automatic development loop was written against a single forge: comments,
// issue-title lookups and pull-request reviews were derived on
// https://api.github.com with the GitHub path shape (/repos/{owner}/{name}/...).
// The CI deployment and its tracker repository live on Forgejo at
// https://git.msgmate.io, whose REST surface is /api/v1/repos/{owner}/{name}/...
// A write derived with the GitHub base therefore lands on the wrong host (or on
// a mirror that has no issue tracker), which is exactly the class of failure
// that stops the loop from driving its own tickets.
//
// This package is the single place where the provider is decided, so callers
// never hardcode either host:
//
//	forge := forgehost.ResolveBase("")            // configured forge
//	forge.IssueCommentsURL("msgmate-io/open-chat-go-ci", 1207)
//
// Nothing changes for a GitHub deployment: with no forge configuration present
// the resolved forge is the public GitHub REST API, so every existing call site
// keeps its current behaviour.
package forgehost

import (
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	// ProviderGitHub is the public GitHub forge.
	ProviderGitHub = "github"
	// ProviderForgejo is a Forgejo/Gitea forge (its REST base ends in /api/v1).
	ProviderForgejo = "forgejo"

	// GitHubAPIBase is the public GitHub REST API base.
	GitHubAPIBase = "https://api.github.com"
	// GitHubWebBase is the public GitHub web base.
	GitHubWebBase = "https://github.com"
	// DefaultForgejoWebBase is the CI deployment's Forgejo instance; it is the
	// fallback web base when a Forgejo API base is configured without one.
	DefaultForgejoWebBase = "https://git.msgmate.io"

	// ProviderEnv selects the forge provider ("github" or "forgejo"). Unset or
	// unknown values keep the GitHub behaviour.
	ProviderEnv = "OPEN_CHAT_GIT_PROVIDER"
	// APIBaseEnv overrides the forge REST API base (eg
	// https://git.msgmate.io/api/v1). Tests point it at a local server.
	APIBaseEnv = "OPEN_CHAT_GIT_API_BASE"
	// WebBaseEnv overrides the human-browsable web base of the forge.
	WebBaseEnv = "OPEN_CHAT_GIT_WEB_BASE"

	// forgejoAPIPrefix is the Forgejo/Gitea REST path prefix.
	forgejoAPIPrefix = "/api/v1"
	// gitHubAPIHost and gitHubWebHost name the public GitHub hosts.
	gitHubAPIHost = "api.github.com"
	gitHubWebHost = "github.com"
	// defaultForgejoHost is the bare host of DefaultForgejoWebBase, used to
	// recognize the CI forge host without re-parsing the base URL.
	defaultForgejoHost = "git.msgmate.io"
	// reposPath is the repository collection path shared by both forges.
	reposPath = "/repos/"
)

// Forge is one resolved forge: its provider, the repository REST API base
// (without a trailing slash) and the human web base (without a trailing slash).
type Forge struct {
	Provider string
	APIBase  string
	WebBase  string
}

// IsForgejo reports whether the forge speaks the Forgejo/Gitea REST surface.
func (f Forge) IsForgejo() bool {
	return f.Provider == ProviderForgejo
}

// GitHub is the public GitHub forge.
func GitHub() Forge {
	return Forge{Provider: ProviderGitHub, APIBase: GitHubAPIBase, WebBase: GitHubWebBase}
}

// FromEnv resolves the configured forge. With nothing configured it is the
// public GitHub REST API, so an unconfigured deployment is unchanged.
func FromEnv() Forge {
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv(APIBaseEnv)), "/")
	webBase := strings.TrimRight(strings.TrimSpace(os.Getenv(WebBaseEnv)), "/")
	provider := strings.ToLower(strings.TrimSpace(os.Getenv(ProviderEnv)))
	if apiBase == "" && webBase == "" && provider == "" {
		return GitHub()
	}
	if provider == "" {
		provider = inferProvider(apiBase, webBase)
	}
	return normalize(Forge{Provider: provider, APIBase: apiBase, WebBase: webBase})
}

// ResolveBase turns an explicit API base into a Forge. An empty base means
// "whatever is configured" (FromEnv). The provider is inferred from the base so
// a base that names GitHub never gets the Forgejo path shape and vice versa.
func ResolveBase(apiBase string) Forge {
	trimmed := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if trimmed == "" {
		return FromEnv()
	}
	return normalize(Forge{Provider: inferProvider(trimmed, ""), APIBase: trimmed})
}

// ForRepo resolves the forge of an owner/name repository reference. A bare slug
// has no host, so the configured forge is used (FromEnv).
func ForRepo(repo string) Forge {
	trimmed := strings.TrimSpace(repo)
	if strings.Contains(trimmed, "://") {
		if forge, ok := ForURL(trimmed); ok {
			return forge
		}
	}
	return FromEnv()
}

// ForURL resolves the forge a raw repository, API or web URL belongs to. It
// reports false for a URL that does not name a known forge host, so callers can
// fall back to ResolveBase("").
func ForURL(raw string) (Forge, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Forge{}, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return Forge{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	base := scheme + "://" + parsed.Host
	path := parsed.EscapedPath()
	switch {
	case host == gitHubAPIHost:
		// An API URL names the forge itself; keep the host, drop the path.
		return normalize(Forge{Provider: ProviderGitHub, APIBase: base}), true
	case host == gitHubWebHost:
		return GitHub(), true
	case strings.Contains(path, forgejoAPIPrefix):
		idx := strings.Index(path, forgejoAPIPrefix)
		return normalize(Forge{Provider: ProviderForgejo, APIBase: base + path[:idx+len(forgejoAPIPrefix)]}), true
	case strings.EqualFold(host, defaultForgejoHost):
		return normalize(Forge{Provider: ProviderForgejo, APIBase: base + forgejoAPIPrefix}), true
	}
	return Forge{}, false
}

// normalize fills in the provider defaults and strips trailing slashes.
func normalize(f Forge) Forge {
	f.APIBase = strings.TrimRight(strings.TrimSpace(f.APIBase), "/")
	f.WebBase = strings.TrimRight(strings.TrimSpace(f.WebBase), "/")
	if f.Provider != ProviderForgejo {
		f.Provider = ProviderGitHub
	}
	if f.Provider == ProviderForgejo {
		if f.APIBase == "" {
			f.APIBase = DefaultForgejoWebBase + forgejoAPIPrefix
		}
	} else if f.APIBase == "" {
		f.APIBase = GitHubAPIBase
	}
	if f.WebBase == "" {
		if f.Provider == ProviderForgejo {
			f.WebBase = webBaseOf(f.APIBase)
		} else {
			f.WebBase = GitHubWebBase
		}
	}
	return f
}

// inferProvider guesses the provider from a base URL. A GitHub host always wins
// so a deployment that names GitHub keeps the GitHub behaviour; anything else
// that carries the Forgejo REST prefix or the CI forge host is Forgejo.
func inferProvider(apiBase, webBase string) string {
	for _, candidate := range []string{apiBase, webBase} {
		lower := strings.ToLower(strings.TrimSpace(candidate))
		if lower == "" {
			continue
		}
		parsed, err := url.Parse(lower)
		if err != nil || parsed == nil {
			continue
		}
		host := strings.ToLower(parsed.Hostname())
		if host == gitHubAPIHost || host == gitHubWebHost || strings.HasSuffix(host, "."+gitHubWebHost) {
			return ProviderGitHub
		}
	}
	for _, candidate := range []string{apiBase, webBase} {
		lower := strings.ToLower(strings.TrimSpace(candidate))
		if lower == "" {
			continue
		}
		parsed, err := url.Parse(lower)
		if err != nil || parsed == nil {
			continue
		}
		host := strings.ToLower(parsed.Hostname())
		if strings.Contains(parsed.Path, forgejoAPIPrefix) || strings.EqualFold(host, defaultForgejoHost) {
			return ProviderForgejo
		}
	}
	return ProviderGitHub
}

// webBaseOf strips the REST prefix from an API base to get the web base.
func webBaseOf(apiBase string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if idx := strings.Index(trimmed, forgejoAPIPrefix); idx > 0 {
		return trimmed[:idx]
	}
	return hostOf(trimmed)
}

// hostOf returns the scheme://host part of a URL, falling back to the known CI
// forge host when the input does not carry one.
func hostOf(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" {
		return DefaultForgejoWebBase
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + parsed.Host
}

// ResourceURL converts a web or API URL of one repository resource (issue, pull
// request, comment, ...) on either supported forge into the canonical REST API
// URL the automation posts to. It is the URL-level entry point for the post
// actions, whose payloads may carry a human or an API URL from either forge:
//
//	https://github.com/o/r/issues/5
//	=> https://api.github.com/repos/o/r/issues/5
//	https://git.msgmate.io/o/r/pulls/5
//	=> https://git.msgmate.io/api/v1/repos/o/r/pulls/5
//
// The web pull-request path (/pull/N) is normalized to the API form (/pulls/N).
// An already-API URL is returned unchanged. It reports false when the URL is not
// a repository resource URL of a known forge.
func ResourceURL(rawURL string) (string, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return "", false
	}
	forge, ok := ForURL(trimmed)
	if !ok {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.Trim(parsed.EscapedPath(), "/")
	apiShaped := host == gitHubAPIHost || strings.Contains("/"+path, forgejoAPIPrefix+reposPath)
	if apiShaped && !strings.Contains("/"+path, reposPath) {
		return "", false
	}
	rest := repoResourceTail(parsed.EscapedPath())
	rest = normalizeResourcePath(rest)
	if strings.Count(strings.Split(rest, "?")[0], "/") < 2 {
		// A resource URL always names owner/repo/<resource>/<id>.
		return "", false
	}
	return forge.APIBase + reposPath + rest, true
}

// repoResourceTail strips the optional REST prefix and the repository collection
// segment from a URL path and returns the owner/name/<resource>... tail. Web
// paths carry no collection segment, so the owner stays the first segment either
// way.
func repoResourceTail(rawPath string) string {
	path := "/" + strings.Trim(rawPath, "/")
	for _, prefix := range []string{forgejoAPIPrefix + reposPath, reposPath} {
		if idx := strings.Index(path, prefix); idx >= 0 {
			return strings.Trim(strings.TrimPrefix(path[idx:], prefix), "/")
		}
	}
	if idx := strings.Index(path, forgejoAPIPrefix+"/"); idx >= 0 {
		return strings.Trim(strings.TrimPrefix(path[idx:], forgejoAPIPrefix+"/"), "/")
	}
	return strings.Trim(path, "/")
}

// normalizeResourcePath rewrites the web pull-request path into its API shape.
func normalizeResourcePath(rest string) string {
	segments := strings.Split(rest, "/")
	if len(segments) < 3 {
		return rest
	}
	if segments[2] == "pull" {
		segments[2] = "pulls"
	}
	return strings.Join(segments, "/")
}

// RepoFromURL extracts the owner/name repository slug from a web or API URL of
// either supported forge:
//
//	https://github.com/o/r/pull/5                          => o/r
//	https://api.github.com/repos/o/r/pulls/5               => o/r
//	https://git.msgmate.io/o/r/pulls/5                     => o/r
//	https://git.msgmate.io/api/v1/repos/o/r/pulls/5        => o/r
//
// It reports false when no repository slug can be recovered.
func RepoFromURL(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return "", false
	}
	path := "/" + strings.Trim(parsed.EscapedPath(), "/")
	for _, prefix := range []string{forgejoAPIPrefix + reposPath, reposPath, forgejoAPIPrefix + "/"} {
		if idx := strings.Index(path, prefix); idx >= 0 {
			path = strings.TrimPrefix(path[idx:], prefix)
			break
		}
	}
	segments := strings.Split(strings.Trim(path, "/"), "/")
	if len(segments) < 2 || segments[0] == "" || segments[1] == "" {
		return "", false
	}
	return segments[0] + "/" + strings.TrimSuffix(segments[1], ".git"), true
}

// cleanRepo trims slashes and spaces from an owner/name reference and drops a
// scheme://host prefix, so a full repository URL can be passed as well.
func cleanRepo(repo string) string {
	trimmed := strings.Trim(strings.TrimSpace(repo), "/")
	if strings.Contains(trimmed, "://") {
		if parsed, err := url.Parse(trimmed); err == nil && parsed != nil {
			trimmed = strings.Trim(parsed.EscapedPath(), "/")
			trimmed = strings.TrimSuffix(trimmed, ".git")
		}
	}
	return trimmed
}

// reposURL renders the repository collection endpoint for this forge.
func (f Forge) reposURL(repo string) string {
	return f.APIBase + reposPath + cleanRepo(repo)
}

// IssueURL is the REST endpoint of one issue on this forge.
func (f Forge) IssueURL(repo string, number int) string {
	return f.reposURL(repo) + "/issues/" + strconv.Itoa(number)
}

// IssueCommentsURL is the REST endpoint a new issue comment is POSTed to.
func (f Forge) IssueCommentsURL(repo string, number int) string {
	return f.IssueURL(repo, number) + "/comments"
}

// PullURL is the REST endpoint of one pull request on this forge.
func (f Forge) PullURL(repo string, number int) string {
	return f.reposURL(repo) + "/pulls/" + strconv.Itoa(number)
}

// ReviewsURL is the REST endpoint a new pull-request review is POSTed to.
func (f Forge) ReviewsURL(repo string, number int) string {
	return f.PullURL(repo, number) + "/reviews"
}

// HumanURL converts a forge REST API URL into the equivalent human-browsable
// web URL, so links relayed inside chat messages and notifications are
// clickable in the chat UI. GitHub and Forgejo forms are both handled:
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not forge API URLs are returned trimmed and otherwise
// unchanged, so the helper is safe to apply unconditionally.
func HumanURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return trimmed
	}
	host := strings.ToLower(parsed.Hostname())
	path := parsed.EscapedPath()
	switch {
	case host == gitHubAPIHost:
		if !strings.HasPrefix(path, reposPath) || strings.Trim(path[len(reposPath):], "/") == "" {
			return trimmed
		}
		return webURL(GitHubWebBase, strings.TrimPrefix(path, reposPath))
	case strings.Contains(path, forgejoAPIPrefix+reposPath):
		idx := strings.Index(path, forgejoAPIPrefix+reposPath)
		rest := strings.TrimPrefix(path[idx:], forgejoAPIPrefix+reposPath)
		if strings.Trim(rest, "/") == "" {
			return trimmed
		}
		scheme := parsed.Scheme
		if scheme == "" {
			scheme = "https"
		}
		return webURL(scheme+"://"+parsed.Host, rest)
	}
	return trimmed
}

// webURL joins a web base and a /repos/ relative path into a human URL.
func webURL(webBase, rest string) string {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		return webBase
	}
	return webBase + "/" + rest
}
