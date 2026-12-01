// Package gitforges resolves the git forge a deployment - and therefore its
// automated development loop - talks to, so the CI automation is not hardwired
// to github.com (ci#1207).
//
// A deployment may develop against a self-hosted Forgejo/Gitea instance
// (`https://git.msgmate.io`, the msgmate-io mirror that now hosts the
// `msgmate-io/open-chat-go-ci` issue tracker) instead of github.com. Every
// place that built a REST endpoint from a literal `https://api.github.com` plus
// `/repos/{owner}/{name}/...` resolves the base through this package instead,
// which yields:
//
//	GitHub   REST base https://api.github.com      web base https://github.com
//	Forgejo  REST base https://git.msgmate.io/api/v1
//	         web  base https://git.msgmate.io
//
// Forgejo speaks a GitHub-compatible REST subset under `/api/v1` (issue
// comments, pull-request reviews, pull requests, issue edits), so the existing
// GitHub-shaped clients keep working once the base URL is rebased.
//
// The forge is chosen from the environment:
//
//	OPEN_CHAT_GIT_FORGE     github | forgejo | gitea | auto (default: auto)
//	OPEN_CHAT_GIT_HOST      web host of the self-hosted forge (default git.msgmate.io)
//	OPEN_CHAT_GIT_API_BASE  explicit REST base override
//
// With `auto` the public GitHub API stays the default, so a stock deployment
// behaves exactly as before; a deployment opts into the self-hosted forge by
// pinning a host/API base, or per call by passing the host of the URL an
// interaction came from (an interaction triggered on a git.msgmate.io issue is
// always answered on git.msgmate.io).
package gitforges

import (
	"net/url"
	"strings"

	"backend/runtimecfg"
)

// Kind identifies a forge flavour.
type Kind string

const (
	// KindGitHub is the public GitHub forge (and any GitHub-compatible host
	// that exposes its REST API at the root).
	KindGitHub Kind = "github"
	// KindForgejo is a self-hosted Forgejo instance.
	KindForgejo Kind = "forgejo"
	// KindGitea is a self-hosted Gitea instance (same REST layout as Forgejo).
	KindGitea Kind = "gitea"
)

// Environment levers understood by the package.
const (
	// EnvForge selects the forge flavour: github, forgejo, gitea or auto.
	EnvForge = "OPEN_CHAT_GIT_FORGE"
	// EnvHost is the web host of the self-hosted forge (eg git.msgmate.io).
	EnvHost = "OPEN_CHAT_GIT_HOST"
	// EnvAPIBase overrides the forge REST base (eg https://git.msgmate.io/api/v1).
	EnvAPIBase = "OPEN_CHAT_GIT_API_BASE"
)

// Defaults and well-known bases.
const (
	// DefaultHost is the self-hosted forge of the msgmate deployment.
	DefaultHost = "git.msgmate.io"
	// apiPathSegment is where Forgejo/Gitea mount their GitHub-compatible REST
	// API.
	apiPathSegment = "/api/v1"
	// reposPathSegment is the repository collection of the REST layout shared by
	// GitHub, Forgejo and Gitea.
	reposPathSegment = "/repos/"
	// ForgejoAPIBase is the REST base of the default self-hosted forge.
	ForgejoAPIBase = "https://" + DefaultHost + apiPathSegment
	// ForgejoWebBase is the browsable base of the default self-hosted forge.
	ForgejoWebBase = "https://" + DefaultHost
	// GitHubAPIBase is the public GitHub REST base.
	GitHubAPIBase = "https://api.github.com"
	// GitHubWebBase is the public GitHub web base.
	GitHubWebBase = "https://github.com"
)

// Forge is the resolved forge of one call.
type Forge struct {
	// Kind is the forge flavour.
	Kind Kind
	// APIBase is the REST base without a trailing slash.
	APIBase string
	// WebBase is the browsable base without a trailing slash.
	WebBase string
}

// IsSelfHosted reports whether the forge is a self-hosted Forgejo/Gitea.
func (f Forge) IsSelfHosted() bool {
	return f.Kind == KindForgejo || f.Kind == KindGitea
}

// Host returns the bare host of the forge web base (no scheme, no path).
func (f Forge) Host() string {
	return hostOnly(f.WebBase)
}

// Resolve returns the forge selected by the environment plus optional
// extraHosts (hosts the caller knows are self-hosted, eg the host of the issue
// URL an interaction was triggered from). It never fails: an unusable
// configuration degrades to public GitHub.
func Resolve(extraHosts ...string) Forge {
	return resolveWith(envGetter(), extraHosts...)
}

// APIBaseFor returns the REST base an endpoint of repo must be rendered
// against.
func APIBaseFor(repo string) string {
	return Resolve(hostOnly(repo)).APIBase
}

// WebBaseFor returns the browsable base matching APIBaseFor.
func WebBaseFor(repo string) string {
	return Resolve(hostOnly(repo)).WebBase
}

// APIBaseForURL returns the REST base an endpoint built for rawURL must use:
// when rawURL itself points at a self-hosted forge, that forge's API base wins,
// otherwise the deployment default applies.
func APIBaseForURL(rawURL string) string {
	return Resolve(hostOnly(rawURL)).APIBase
}

// RewriteWebPullURL rebases a browsable pull-request URL onto the API base of
// the forge that owns it, so `gh`-style web links and API links of a
// self-hosted forge resolve to the same endpoint:
//
//	https://git.msgmate.io/{o}/{r}/pulls/{n}
//	=> https://git.msgmate.io/api/v1/repos/{o}/{r}/pulls/{n}
//
// GitHub URLs are reported as not rewritten (ok=false) because their web and
// API hosts already differ and the callers keep the GitHub shape there.
func RewriteWebPullURL(rawURL string) (string, bool) {
	return rewriteWebURL(envGetter(), rawURL, "pulls", "pull")
}

// RewriteWebIssueURL rebases a browsable issue URL of a self-hosted forge onto
// its API base, ie
//
//	https://git.msgmate.io/{o}/{r}/issues/{n}
//	=> https://git.msgmate.io/api/v1/repos/{o}/{r}/issues/{n}
//
// ok=false means "not a self-hosted forge issue URL, keep it as it is".
func RewriteWebIssueURL(rawURL string) (string, bool) {
	return rewriteWebURL(envGetter(), rawURL, "issues")
}

// RewriteAPIToWebURL converts a forge REST API URL into the browsable URL of
// the same object, so links relayed into chat messages stay clickable:
//
//	https://api.github.com/repos/{o}/{r}/issues/{n}          => https://github.com/{o}/{r}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{o}/{r}/issues/{n}   => https://git.msgmate.io/{o}/{r}/issues/{n}
//
// ok=false means "not a forge API URL of a known forge, keep it unchanged".
func RewriteAPIToWebURL(rawURL string) (string, bool) {
	return rewriteAPIToWebURL(envGetter(), rawURL)
}

// rewriteAPIToWebURL is the testable core of RewriteAPIToWebURL.
func rewriteAPIToWebURL(get func(string) string, rawURL string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return "", false
	}
	path := parsed.EscapedPath()
	if hostMatches(parsed.Hostname(), GitHubAPIBase) {
		if rest, ok := trimReposPrefix(path, ""); ok {
			return GitHubWebBase + "/" + rest, true
		}
		return "", false
	}
	forge := resolveWith(get, parsed.Hostname())
	if !forge.IsSelfHosted() || !hostMatches(parsed.Hostname(), forge.APIBase) {
		return "", false
	}
	if rest, ok := trimReposPrefix(path, apiPathSegment); ok {
		return forge.WebBase + "/" + rest, true
	}
	return "", false
}

// trimReposPrefix strips an optional API prefix plus "/repos/" from path and
// reports whether path carried that structure with something left over.
func trimReposPrefix(path, apiPrefix string) (string, bool) {
	trimmed := path
	if apiPrefix != "" {
		if !strings.HasPrefix(trimmed, apiPrefix+"/") {
			return "", false
		}
		trimmed = strings.TrimPrefix(trimmed, apiPrefix)
	}
	if !strings.HasPrefix(trimmed, reposPathSegment) {
		return "", false
	}
	rest := strings.Trim(strings.TrimPrefix(trimmed, reposPathSegment), "/")
	if rest == "" {
		return "", false
	}
	return rest, true
}

// rewriteWebURL is the testable core of RewriteWebIssueURL/RewriteWebPullURL.
func rewriteWebURL(get func(string) string, rawURL string, kinds ...string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return "", false
	}
	host := parsed.Hostname()
	if host == "" {
		return "", false
	}
	forge := resolveWith(get, host)
	if !forge.IsSelfHosted() {
		return "", false
	}
	if !hostMatches(host, forge.WebBase) && !hostMatches(host, forge.APIBase) {
		return "", false
	}
	parts := strings.Split(strings.Trim(parsed.EscapedPath(), "/"), "/")
	if len(parts) < 4 {
		return "", false
	}
	matched := ""
	for _, kind := range kinds {
		if parts[2] == kind {
			matched = kind
			break
		}
	}
	if matched == "" {
		return "", false
	}
	// Forgejo/Gitea only expose the plural REST collection, while the browsable
	// URL of a single pull request ends in `/pull/{n}`; normalise it.
	switch matched {
	case "pull":
		matched = "pulls"
	case "issue":
		matched = "issues"
	}
	parts[2] = matched
	rest := strings.Join(append([]string{"repos", parts[0], parts[1]}, parts[2:]...), "/")
	return forge.APIBase + "/" + rest, true
}

// IsSelfHostedURL reports whether rawURL belongs to a self-hosted forge.
func IsSelfHostedURL(rawURL string) bool {
	host := hostOnly(rawURL)
	if host == "" {
		return false
	}
	return Resolve(host).IsSelfHosted()
}

// resolveWith is the pure resolver; get reads a configuration value.
func resolveWith(get func(string) string, extraHosts ...string) Forge {
	github := Forge{Kind: KindGitHub, APIBase: GitHubAPIBase, WebBase: GitHubWebBase}

	kind := strings.ToLower(envValue(get, EnvForge))
	apiOverride := normalizeBase(envValue(get, EnvAPIBase))
	// The per-URL host wins over the deployment default: an interaction that
	// came from a self-hosted forge must be answered on that forge.
	host := firstNonEmpty(append(append([]string{}, extraHosts...), envValue(get, EnvHost))...)

	// An explicit github flavour always means public GitHub (or the API base
	// the operator pinned, which is what the stub tests do).
	if kind == string(KindGitHub) {
		if apiOverride != "" {
			github.APIBase = apiOverride
		}
		return github
	}
	// An explicit API base decides on its own.
	if apiOverride != "" {
		if hostLooksLikeGitHub(apiOverride) {
			github.APIBase = apiOverride
			return github
		}
		return forgeFromHost(apiOverride, forgeKind(kind))
	}
	// Otherwise the host decides; no host means "nothing configured".
	if host != "" {
		if hostLooksLikeGitHub(host) {
			return github
		}
		return forgeFromHost(host, forgeKind(kind))
	}
	// A forced self-hosted flavour without a host falls back to the deployment
	// forge; `auto`/unset keeps public GitHub.
	if kind == string(KindForgejo) || kind == string(KindGitea) {
		return forgeFromHost(DefaultHost, forgeKind(kind))
	}
	return github
}

// forgeKind maps the OPEN_CHAT_GIT_FORGE value to a forge Kind.
func forgeKind(requested string) Kind {
	if requested == string(KindGitea) {
		return KindGitea
	}
	return KindForgejo
}

// forgeFromHost builds a Forge from a host or a full API base.
func forgeFromHost(raw string, kind Kind) Forge {
	host := normalizeBase(raw) // adds a scheme, trims trailing slashes
	if parsed, err := url.Parse(host); err == nil && parsed != nil && parsed.Hostname() != "" {
		host = parsed.Scheme + "://" + parsed.Host
	}
	if strings.HasSuffix(host, apiPathSegment) {
		host = strings.TrimSuffix(host, apiPathSegment)
	}
	if kind == "" {
		kind = KindForgejo
	}
	return Forge{Kind: kind, APIBase: host + apiPathSegment, WebBase: host}
}

// envGetter reads a single runtime configuration value.
func envGetter() func(string) string {
	return func(key string) string {
		values := runtimecfg.GetAll()
		entry, ok := values[key]
		if !ok {
			return ""
		}
		return entry.Value
	}
}

func envValue(get func(string) string, key string) string {
	if get == nil {
		return ""
	}
	return strings.TrimSpace(get(key))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// normalizeBase trims whitespace and trailing slashes and defaults the scheme.
func normalizeBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	return strings.TrimSuffix(trimmed, "/")
}

func hostLooksLikeGitHub(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return lower == "" || strings.Contains(lower, "github.com")
}

func hostOnly(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed != nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return ""
}

func hostMatches(candidate, base string) bool {
	candidate = strings.ToLower(strings.TrimSpace(candidate))
	base = strings.ToLower(strings.TrimSpace(base))
	if host := hostOnly(base); host != "" {
		base = host
	}
	return base != "" && candidate == base
}

// ResolveWithEnv is the test seam: it resolves a forge from an explicit getter
// (eg a map-backed one) instead of the live runtime configuration.
func ResolveWithEnv(get func(string) string, extraHosts ...string) Forge {
	return resolveWith(get, extraHosts...)
}
