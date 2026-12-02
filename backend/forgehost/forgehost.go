// Package forgehost resolves which git forge the automatic development loop is
// talking to (ci#1207).
//
// open-chat-go drives the automatic development loop over tracker APIs: it posts
// comments and plan comments to issues, submits pull request reviews, resolves
// issue titles and relays links into chat. All of that used to hardcode
// github.com / api.github.com. This project's CI tickets, however, live on the
// self-hosted forge at git.msgmate.io, so the loop has to resolve the forge per
// target instead of assuming GitHub.
//
// Resolution order:
//
//  1. Per-URL inference (ForURL): api.github.com is GitHub, a URL that carries a
//     Forgejo/Gitea `.../api/v1/...` path is that Forgejo/Gitea, and a web URL on
//     the configured (or default) forge host is that forge.
//  2. Configuration (Default): OPEN_CHAT_GIT_PROVIDER, OPEN_CHAT_GIT_API_BASE and
//     OPEN_CHAT_GIT_WEB_BASE.
//  3. Public GitHub - an unconfigured deployment behaves exactly as before.
//
// Nothing here stores or prints credential material: the helpers only decide
// which base URL and which header spelling a request for a given forge needs.
package forgehost

import (
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	// ProviderGitHub is the public github.com forge.
	ProviderGitHub = "github"
	// ProviderForgejo is a self-hosted Forgejo instance (git.msgmate.io).
	ProviderForgejo = "forgejo"
	// ProviderGitea is a self-hosted Gitea instance (API compatible with Forgejo).
	ProviderGitea = "gitea"

	// EnvProvider selects the default forge provider ("github", "forgejo",
	// "gitea"). Empty means "infer from the bases, else GitHub".
	EnvProvider = "OPEN_CHAT_GIT_PROVIDER"
	// EnvAPIBase is the default API base of the forge, eg
	// https://git.msgmate.io/api/v1.
	EnvAPIBase = "OPEN_CHAT_GIT_API_BASE"
	// EnvWebBase is the default human web base, eg https://git.msgmate.io.
	EnvWebBase = "OPEN_CHAT_GIT_WEB_BASE"
	// EnvToken is the token variable the loop reads when a forge request needs
	// one; the value itself is only ever forwarded, never logged.
	EnvToken = "OPEN_CHAT_GIT_TOKEN"

	// DefaultForgeHost is the host of the self-hosted tracker this project's CI
	// tickets live on. It is only a name here; nothing is dialed from this file.
	DefaultForgeHost = "git.msgmate.io"

	gitHubAPIHost  = "api.github.com"
	gitHubWebHost  = "github.com"
	gitHubAPIBase  = "https://api.github.com"
	gitHubWebBase  = "https://github.com"
	forgejoAPIPath = "/api/v1"
)

// Forge is one resolved git forge.
type Forge struct {
	// Provider is ProviderGitHub, ProviderForgejo or ProviderGitea.
	Provider string
	// APIBase is the REST base without a trailing slash, eg
	// https://api.github.com or https://git.msgmate.io/api/v1.
	APIBase string
	// WebBase is the human web base without a trailing slash.
	WebBase string
}

// IsGitHub reports whether the forge is public github.com.
func (f Forge) IsGitHub() bool { return normalizeProvider(f.Provider) == ProviderGitHub }

// IsForgejo reports whether the forge speaks the Forgejo/Gitea API.
func (f Forge) IsForgejo() bool {
	switch normalizeProvider(f.Provider) {
	case ProviderForgejo, ProviderGitea:
		return true
	}
	return false
}

// Name renders the forge for error messages ("github", "forgejo", "gitea").
func (f Forge) Name() string {
	if provider := normalizeProvider(f.Provider); provider != "" {
		return provider
	}
	return ProviderGitHub
}

// AcceptHeader is the Accept value the forge needs to answer with its native
// JSON payload. GitHub wants the vendor media type, Forgejo/Gitea plain JSON.
func (f Forge) AcceptHeader() string {
	if f.IsForgejo() {
		return "application/json"
	}
	return "application/vnd.github+json"
}

// AuthHeader is the Authorization header value for a token of this forge.
// GitHub uses "Bearer"; Forgejo/Gitea document "token", which is the spelling
// every supported build accepts.
func (f Forge) AuthHeader(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	if f.IsForgejo() {
		return "token " + token
	}
	return "Bearer " + token
}

// Host returns the hostname of the configured forge, or "" when that forge is
// public GitHub with its well-known hosts (github.com/api.github.com), whose
// probes are already part of every allowlist. Callers use it to add exactly one
// extra probe/target for a self-hosted forge.
func Host() string {
	forge := Default()
	if forge.IsGitHub() {
		return ""
	}
	web := strings.TrimRight(strings.TrimSpace(forge.WebBase), "/")
	if web == "" {
		return ""
	}
	if parsed, err := url.Parse(web); err == nil && parsed != nil && parsed.Host != "" {
		host := strings.ToLower(parsed.Hostname())
		if host == gitHubWebHost || host == gitHubAPIHost {
			return ""
		}
		return parsed.Host
	}
	return ""
}

// IssuesEndpoint renders the issue collection endpoint of a repository.
func (f Forge) IssuesEndpoint(repo string, number int) string {
	return f.entityEndpoint("issues", repo, number)
}

// PullsEndpoint renders the pull request collection endpoint of a repository.
func (f Forge) PullsEndpoint(repo string, number int) string {
	return f.entityEndpoint("pulls", repo, number)
}

// IssueCommentsEndpoint renders the comment collection endpoint of one issue.
func (f Forge) IssueCommentsEndpoint(repo string, number int) string {
	return f.IssuesEndpoint(repo, number) + "/comments"
}

// ReviewsEndpoint renders the review collection endpoint of one pull request.
func (f Forge) ReviewsEndpoint(repo string, number int) string {
	return f.PullsEndpoint(repo, number) + "/reviews"
}

// entityEndpoint renders `<api>/repos/<owner/name>/<kind>/<n>`.
func (f Forge) entityEndpoint(kind, repo string, number int) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	base := strings.TrimRight(strings.TrimSpace(f.APIBase), "/")
	if base == "" {
		base = gitHubAPIBase
	}
	if repo == "" || number <= 0 {
		return ""
	}
	return base + "/repos/" + repo + "/" + kind + "/" + strconv.Itoa(number)
}

// gitHubForge is the fallback public GitHub forge.
func gitHubForge() Forge {
	return Forge{Provider: ProviderGitHub, APIBase: gitHubAPIBase, WebBase: gitHubWebBase}
}

// forgejoForge builds a Forgejo/Gitea forge from its web base.
func forgejoForge(webBase, provider string) Forge {
	web := strings.TrimRight(strings.TrimSpace(webBase), "/")
	if web == "" {
		web = "https://" + DefaultForgeHost
	}
	if normalizeProvider(provider) == "" {
		provider = ProviderForgejo
	}
	return Forge{Provider: normalizeProvider(provider), APIBase: web + forgejoAPIPath, WebBase: web}
}

// Default resolves the configured default forge. With no OPEN_CHAT_GIT_*
// configuration it is public GitHub, so every existing deployment keeps its
// exact previous behaviour.
func Default() Forge {
	provider := normalizeProvider(os.Getenv(EnvProvider))
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvAPIBase)), "/")
	webBase := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvWebBase)), "/")

	switch provider {
	case ProviderGitHub:
		forge := gitHubForge()
		if apiBase != "" {
			forge.APIBase = apiBase
		}
		if webBase != "" {
			forge.WebBase = webBase
		}
		return forge
	case ProviderForgejo, ProviderGitea:
		forge := forgejoForge(firstNonEmpty(webBase, webBaseFromAPIBase(apiBase)), provider)
		if apiBase != "" {
			forge.APIBase = apiBase
		}
		return forge
	}
	// Unconfigured provider: infer it from an explicit base, else GitHub.
	if apiBase != "" && !isGitHubAPIBase(apiBase) {
		forge := forgejoForge(firstNonEmpty(webBase, webBaseFromAPIBase(apiBase)), ProviderForgejo)
		forge.APIBase = apiBase
		return forge
	}
	if webBase != "" && !isGitHubWebBase(webBase) {
		forge := forgejoForge(webBase, ProviderForgejo)
		if apiBase != "" {
			forge.APIBase = apiBase
		}
		return forge
	}
	forge := gitHubForge()
	if apiBase != "" {
		forge.APIBase = apiBase
	}
	return forge
}

// ForRepo resolves the forge that hosts an "owner/name" repository slug. A slug
// carries no host, so this is the configured default: no guess is made about a
// self-hosted host that was not configured.
func ForRepo(repo string) Forge { return Default() }

// ForURL resolves the forge a tracker URL belongs to. The boolean is false when
// the value is not a forge URL at all (an unrelated link, a relative path, "").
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
	if host == gitHubAPIHost || host == gitHubWebHost {
		return gitHubForge(), true
	}
	web, ok := forgejoWebBaseFromURL(trimmed)
	if !ok {
		return Forge{}, false
	}
	return forgejoForge(web, configuredForgejoProvider()), true
}

// ResolveBase returns the API base to use for a target URL, falling back to the
// configured default and finally to public GitHub.
func ResolveBase(raw string) string {
	if forge, ok := ForURL(raw); ok && strings.TrimSpace(forge.APIBase) != "" {
		return forge.APIBase
	}
	return Default().APIBase
}

// HumanURL converts a forge REST API URL of either provider into the equivalent
// browsable web URL, so links relayed into chat, coding-agent trigger messages
// and notifications stay clickable:
//
//	https://api.github.com/repos/{o}/{r}/issues/{n}          => https://github.com/{o}/{r}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{o}/{r}/issues/{n}  => https://git.msgmate.io/{o}/{r}/issues/{n}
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
	path := parsed.EscapedPath()
	rest := ""
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		if !strings.HasPrefix(path, "/repos/") {
			return trimmed
		}
		rest = strings.Trim(strings.TrimPrefix(path, "/repos/"), "/")
		if rest == "" {
			return trimmed
		}
		return webURLFor(gitHubWebBase, rest)
	}
	web, ok := forgejoWebBaseFromURL(trimmed)
	if !ok {
		return trimmed
	}
	marker := forgejoAPIPath + "/repos/"
	idx := strings.Index(path, marker)
	if idx < 0 {
		return trimmed
	}
	rest = strings.Trim(strings.TrimPrefix(path[idx:], marker), "/")
	if rest == "" {
		return trimmed
	}
	return webURLFor(web, rest)
}

// IssueAPIURL maps an issue reference (API or web URL of either forge) onto the
// REST endpoint of the issue itself.
func IssueAPIURL(raw string) (string, bool) { return entityAPIURL(raw, "issues", "issues") }

// PullAPIURL maps a pull request reference (API or web URL of either forge) onto
// the REST endpoint of the pull request itself.
func PullAPIURL(raw string) (string, bool) { return entityAPIURL(raw, "pulls", "pull") }

// entityAPIURL recognises the API and the web spelling of an issue/pull URL and
// returns the canonical REST URL on the API base of its forge.
func entityAPIURL(raw, kind, webSpelling string) (string, bool) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", false
	}
	forge, ok := ForURL(trimmed)
	if !ok {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return "", false
	}
	repo, number, ok := repoAndNumberFromPath(parsed.EscapedPath(), kind, webSpelling)
	if !ok {
		return "", false
	}
	endpoint := forge.entityEndpoint(kind, repo, number)
	if endpoint == "" {
		return "", false
	}
	return endpoint, true
}

// RepoFromURL extracts the "owner/name" slug from a forge URL of either provider
// (API or web spelling).
func RepoFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	segments := strings.Split(strings.Trim(parsed.EscapedPath(), "/"), "/")
	for i, segment := range segments {
		if segment == "repos" && i+2 < len(segments) {
			return segments[i+1] + "/" + segments[i+2]
		}
	}
	if len(segments) >= 2 && segments[0] != "" && segments[1] != "" {
		return segments[0] + "/" + segments[1]
	}
	return ""
}

// repoAndNumberFromPath finds the repository slug and the item number in an API
// or web path (`repos/o/r/issues/7`, `o/r/pull/7`, `group/sub/r/issues/7`).
func repoAndNumberFromPath(path, kind, webSpelling string) (string, int, bool) {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	for i, segment := range segments {
		if segment != kind && segment != webSpelling {
			continue
		}
		if i < 2 || i+1 >= len(segments) {
			continue
		}
		number, err := strconv.Atoi(segments[i+1])
		if err != nil || number <= 0 {
			continue
		}
		return segments[i-2] + "/" + segments[i-1], number, true
	}
	return "", 0, false
}

// forgejoWebBaseFromURL derives the web base of a Forgejo/Gitea URL: the part
// before /api/v1 of an API URL, or scheme://host of a web URL. Only hosts that
// are recognisably a forge qualify (an api/v1 path, the configured web base or
// the default forge host).
func forgejoWebBaseFromURL(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" {
		return "", false
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	origin := scheme + "://" + parsed.Host
	host := strings.ToLower(parsed.Hostname())
	if idx := strings.Index(parsed.EscapedPath(), forgejoAPIPath); idx >= 0 {
		return origin, true
	}
	if configured := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvWebBase)), "/"); configured != "" && sameWebBase(configured, origin) {
		return configured, true
	}
	if host == DefaultForgeHost {
		return origin, true
	}
	return "", false
}

// webBaseFromAPIBase turns an API base into its web base
// (https://git.msgmate.io/api/v1 => https://git.msgmate.io).
func webBaseFromAPIBase(apiBase string) string {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" {
		return ""
	}
	if idx := strings.Index(apiBase, forgejoAPIPath); idx > 0 {
		return apiBase[:idx]
	}
	return apiBase
}

// webURLFor joins a web base and a repo relative rest path. GitHub and
// Forgejo/Gitea both serve `/pulls/{n}` under the web UI, so the path is carried
// over verbatim and only trimmed.
func webURLFor(webBase, rest string) string {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		return webBase
	}
	return strings.TrimRight(webBase, "/") + "/" + rest
}

// configuredForgejoProvider returns the configured Forgejo-family provider,
// defaulting to Forgejo.
func configuredForgejoProvider() string {
	if normalizeProvider(os.Getenv(EnvProvider)) == ProviderGitea {
		return ProviderGitea
	}
	return ProviderForgejo
}

// normalizeProvider canonicalises a provider spelling.
func normalizeProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderGitHub, "gh", "github.com", "api.github.com":
		return ProviderGitHub
	case ProviderForgejo, "forgejo.org":
		return ProviderForgejo
	case ProviderGitea, "gitea.io":
		return ProviderGitea
	}
	return ""
}

// isGitHubAPIBase reports whether an API base points at public GitHub.
func isGitHubAPIBase(apiBase string) bool {
	trimmed := strings.TrimRight(strings.ToLower(strings.TrimSpace(apiBase)), "/")
	return trimmed == gitHubAPIBase || trimmed == "http://"+gitHubAPIHost
}

// isGitHubWebBase reports whether a web base points at public GitHub.
func isGitHubWebBase(webBase string) bool {
	trimmed := strings.TrimRight(strings.ToLower(strings.TrimSpace(webBase)), "/")
	return trimmed == gitHubWebBase || trimmed == "http://"+gitHubWebHost
}

// sameWebBase compares two scheme://host bases leniently.
func sameWebBase(a, b string) bool {
	trim := func(value string) string {
		value = strings.ToLower(strings.TrimRight(strings.TrimSpace(value), "/"))
		value = strings.TrimPrefix(value, "https://")
		return strings.TrimPrefix(value, "http://")
	}
	return trim(a) == trim(b)
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
