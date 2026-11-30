// Package githublinks maps between the REST API and the human-browsable web
// URLs of the git forges this project talks to.
//
// The automatic development loop (ci#1207) drives two forges:
//
//   - github.com / api.github.com, which use different hosts for the API and
//     the web UI, and
//   - git.msgmate.io, a Forgejo instance that serves both the web UI and the
//     REST API from one host under the /api/v1 prefix.
//
// Both directions are handled here so callers can emit clickable human links and
// derive correct REST endpoints without special-casing the forge.
package githublinks

import (
	"net/url"
	"os"
	"strings"
)

const (
	gitHubAPIHost   = "api.github.com"
	gitHubWebHost   = "github.com"
	gitHubReposPath = "/repos/"

	// forgejoAPISegment marks a Forgejo/Gitea REST path and
	// forgejoReposPrefix is its repository collection prefix.
	forgejoAPISegment  = "/api/v1/"
	forgejoReposPrefix = "/api/v1/repos/"
	// forgejoAPIBaseSuffix is appended to a bare Forgejo web base.
	forgejoAPIBaseSuffix = "/api/v1"

	// ProviderGitHub and ProviderForgejo are the accepted values of
	// OPEN_CHAT_GIT_PROVIDER. GitHub is the default so existing deployments keep
	// their behaviour unchanged.
	ProviderGitHub  = "github"
	ProviderForgejo = "forgejo"
)

// ProviderForgejoFor normalizes a provider name and reports whether it selects
// the Forgejo/Gitea flavour. An unknown or empty name falls back to GitHub.
func ProviderForgejoFor(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderForgejo, "gitea":
		return true
	default:
		return false
	}
}

// HumanURL converts a REST API URL into the equivalent human-browsable web URL,
// so links relayed inside chat messages, coding-agent trigger messages and
// notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	=> https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not API URLs (already human URLs, empty strings, unrelated
// URLs) are returned trimmed and otherwise unchanged, so the helper is safe to
// apply unconditionally.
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
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		if !strings.HasPrefix(path, gitHubReposPath) {
			return trimmed
		}
		rest := strings.Trim(strings.TrimPrefix(path, gitHubReposPath), "/")
		if rest == "" {
			return trimmed
		}
		return "https://" + gitHubWebHost + "/" + rest
	}
	// Forgejo/Gitea serves the API and the web UI from the same host, so the
	// REST path is simply rebased onto the host root.
	if !strings.HasPrefix(path, forgejoReposPrefix) {
		return trimmed
	}
	rest := strings.Trim(strings.TrimPrefix(path, forgejoReposPrefix), "/")
	if rest == "" {
		return trimmed
	}
	return parsed.Scheme + "://" + parsed.Host + "/" + rest
}

// APIBaseFor translates a configured web base into the REST base of the given
// provider (ci#1207). A GitHub web host becomes the GitHub API host and a
// Forgejo web base gains the /api/v1 suffix; a base that already carries the
// REST path, or a non-forge host (a test server, a proxy), is returned
// unchanged so callers keep full control.
func APIBaseFor(webBase, provider string) string {
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	if base == "" {
		return ""
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed == nil || parsed.Host == "" {
		return base
	}
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	if path != "" {
		// Already a REST base (or a proxy with a path prefix): use as-is.
		return base
	}
	if ProviderForgejoFor(provider) {
		return base + forgejoAPIBaseSuffix
	}
	if strings.EqualFold(parsed.Hostname(), gitHubWebHost) || strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return "https://" + gitHubAPIHost
	}
	return base
}

// WebBaseFor is the inverse of APIBaseFor: it maps a REST base back onto the
// human-browsable host so a configured forge API base can be used to render
// clickable links.
func WebBaseFor(apiBase string) string {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		return ""
	}
	if strings.HasSuffix(base, forgejoAPIBaseSuffix) {
		return strings.TrimSuffix(base, forgejoAPIBaseSuffix)
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed == nil || parsed.Host == "" {
		return base
	}
	if strings.EqualFold(parsed.Hostname(), gitHubAPIHost) {
		return "https://" + gitHubWebHost
	}
	return base
}

// Environment variables that describe the git forge of the deployment. They are
// read (not cached) so tests and per-tenant overrides can set them freely.
const (
	// EnvGitProvider selects the forge flavour: "github" (default) or "forgejo".
	EnvGitProvider = "OPEN_CHAT_GIT_PROVIDER"
	// EnvGitWebBase is the human-browsable forge base, e.g.
	// "https://git.msgmate.io". When set it is authoritative for links.
	EnvGitWebBase = "OPEN_CHAT_GIT_WEB_BASE"
	// EnvGitAPIBase overrides the REST base directly. When unset it is derived
	// from EnvGitWebBase and EnvGitProvider.
	EnvGitAPIBase = "OPEN_CHAT_GIT_API_BASE"
	// EnvGitHubAPIBase is the legacy GitHub-only override; it stays supported so
	// existing deployments (and the existing tests) keep working.
	EnvGitHubAPIBase = "OPEN_CHAT_GITHUB_API_BASE"
	// EnvGitForgejoOwners lists the owners (orgs/users) that live on the Forgejo
	// instance when it only hosts part of the projects. ci#1207: the deployment
	// keeps its ticket tracker on github.com (msgmate-io/open-chat-go-ci) while
	// the code lives on git.msgmate.io under open-chat/*, so a globally selected
	// forge would send one half of the loop to the wrong host. Unset means "the
	// Forgejo host owns every repo", which keeps single-forge deployments simple.
	EnvGitForgejoOwners = "OPEN_CHAT_GIT_FORGEJO_OWNERS"
	// defaultForgejoOwners is the split-forge default of this deployment.
	defaultForgejoOwners = "open-chat"
)

// ForgejoOwners reports the owners (organizations/users) whose repositories are
// hosted on the Forgejo instance. A nil result means "no split": the configured
// provider applies to every owner, which is the single-forge case.
//
// ci#1207: this deployment keeps its ticket tracker on github.com
// (msgmate-io/open-chat-go-ci) and its code on git.msgmate.io (open-chat/*), so
// routing by owner is what lets the automatic development loop read a ticket on
// one forge and open the pull request on the other.
func ForgejoOwners() []string {
	if !ProviderForgejoFor(Provider()) {
		return nil
	}
	// An empty value means "not configured" (compose/Kubernetes often inject an
	// empty string for an unset variable), so the deployment default applies.
	raw := strings.TrimSpace(os.Getenv(EnvGitForgejoOwners))
	if raw == "" {
		raw = defaultForgejoOwners
	}
	if raw == "" || strings.EqualFold(raw, "all") || raw == "*" {
		return nil
	}
	owners := make([]string, 0, 4)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	}) {
		if owner := strings.Trim(strings.TrimSpace(part), "/"); owner != "" {
			owners = append(owners, owner)
		}
	}
	if len(owners) == 0 {
		return nil
	}
	return owners
}

// ownerOf extracts the "owner" part of an "owner/name" repository reference. A
// full URL is accepted as well, so callers can pass whatever they hold.
func ownerOf(repo string) string {
	ref := strings.TrimSpace(repo)
	if ref == "" {
		return ""
	}
	if parsed, err := url.Parse(ref); err == nil && parsed.Host != "" {
		ref = strings.Trim(parsed.EscapedPath(), "/")
	}
	ref = strings.Trim(ref, "/")
	if idx := strings.Index(ref, "/"); idx > 0 {
		return ref[:idx]
	}
	return ""
}

// forgeHostOf extracts the lower-cased host of a full repository URL. A bare
// "owner/name" reference has no host and returns "".
func forgeHostOf(repo string) string {
	ref := strings.TrimSpace(repo)
	if ref == "" || !strings.Contains(ref, "://") {
		return ""
	}
	parsed, err := url.Parse(ref)
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// hostOnForgejo reports whether a host belongs to the configured Forgejo
// instance. A deployment that has not configured a web/API base, and a host that
// is not named after the configured base, fall back to the GitHub hosts so
// nothing is routed to a forge that was never configured.
func hostOnForgejo(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, base := range []string{ForgeWebBase(), ForgeAPIBase()} {
		parsed, err := url.Parse(strings.TrimSpace(base))
		if err != nil || parsed == nil || parsed.Host == "" {
			continue
		}
		if forged := strings.ToLower(parsed.Hostname()); forged != "" && forged != gitHubWebHost && forged != gitHubAPIHost && forged == host {
			return true
		}
	}
	return false
}

// CloneBaseForRepo resolves the https clone base (`https://host/`) the automatic
// development loop must clone a repository reference from.
//
// Dispatch tags and workspace pins routinely carry a bare `owner/name` slug, and
// the workspace seeding path used to complete such a slug with github.com. On the
// split-forge deployment (ci#1207) the tracker/task repos live on
// https://git.msgmate.io, so completing the slug with github.com provisioned the
// agent with a checkout of the wrong host - or of nothing at all, because the
// private repository is not visible there. The base therefore follows the same
// per-repo routing as the REST client: Forgejo-owned repositories get the
// configured Forgejo web base, everything else stays on github.com.
func CloneBaseForRepo(repo string) string {
	if !RepoOnForgejo(repo) {
		return "https://" + gitHubWebHost + "/"
	}
	parsed, err := url.Parse(strings.TrimSpace(ForgeWebBase()))
	if err != nil || parsed == nil || parsed.Host == "" {
		return "https://" + gitHubWebHost + "/"
	}
	return "https://" + parsed.Host + "/"
}

// RepoOnForgejo reports whether repositories of that owner live on the Forgejo
// host. It is false for every owner when Forgejo is not the configured provider.
func RepoOnForgejo(repo string) bool {
	if !ProviderForgejoFor(Provider()) {
		return false
	}
	// A full URL names its forge explicitly, so a recognized host wins over the
	// owner split (ci#1207): the ticket tracker moved to
	// https://git.msgmate.io/msgmate-io/open-chat-go-ci, whose owner also exists
	// on github.com, so only the host can decide which forge serves the
	// reference. Unknown hosts fall through to the owner rule below so proxies
	// and test servers keep working.
	if owners := ForgejoOwners(); owners != nil {
		if host := forgeHostOf(repo); host != "" {
			if hostOnForgejo(host) {
				return true
			}
			if host == gitHubWebHost || host == gitHubAPIHost {
				return false
			}
		}
		return ownerInList(ownerOf(repo), owners)
	}
	return true
}

// ownerInList reports whether the owner appears in the configured owner list.
func ownerInList(owner string, owners []string) bool {
	if owner == "" {
		return true
	}
	for _, candidate := range owners {
		if strings.EqualFold(candidate, owner) {
			return true
		}
	}
	return false
}

// ProviderForRepo reports the forge flavour that owns a repository reference.
func ProviderForRepo(repo string) string {
	if RepoOnForgejo(repo) {
		return ProviderForgejo
	}
	return ProviderGitHub
}

// APIBaseForRepo resolves the REST base for one repository reference, so a
// single deployment can serve both forges at once (ci#1207). The configured
// EnvGitAPIBase override still wins globally.
func APIBaseForRepo(repo string) string {
	if RepoOnForgejo(repo) {
		return ForgeAPIBase()
	}
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitHubAPIBase)), "/"); base != "" {
		if parsed, err := url.Parse(base); err != nil || parsed.Host == "" || strings.Contains(parsed.EscapedPath(), "api/v1") {
			// An override that points at the Forgejo REST API cannot serve the
			// GitHub-hosted repositories of the split deployment.
			return "https://" + gitHubAPIHost
		}
		return base
	}
	return "https://" + gitHubAPIHost
}

// WebBaseForRepo resolves the human-browsable base for one repository reference.
func WebBaseForRepo(repo string) string {
	if RepoOnForgejo(repo) {
		return ForgeWebBase()
	}
	return "https://" + gitHubWebHost
}

func envOr(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

// Provider reports the configured forge flavour ("" means GitHub).
func Provider() string {
	return strings.ToLower(strings.TrimSpace(os.Getenv(EnvGitProvider)))
}

// ProviderForEndpoint derives the forge flavour from a REST base URL, so headers
// and error handling can adapt to the host actually being called even when the
// deployment serves both forges at once (ci#1207).
func ProviderForEndpoint(endpoint string) string {
	base := strings.ToLower(strings.TrimSpace(endpoint))
	if base == "" {
		return Provider()
	}
	if strings.Contains(base, "/api/v1") {
		return ProviderForgejo
	}
	if parsed, err := url.Parse(base); err == nil {
		host := strings.ToLower(parsed.Hostname())
		if !strings.Contains(host, "github.com") && ProviderForgejoFor(Provider()) && strings.Contains(host, "msgmate.io") {
			return ProviderForgejo
		}
	}
	return ProviderGitHub
}

// ForgeAPIBase resolves the REST base of the configured forge, falling back to
// GitHub's API host. An explicit EnvGitAPIBase wins; otherwise the REST base is
// derived from EnvGitWebBase, and the legacy EnvGitHubAPIBase override is
// honoured last before the GitHub default.
func ForgeAPIBase() string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitAPIBase)), "/"); base != "" {
		return base
	}
	if web := envOr(EnvGitWebBase); web != "" {
		if base := APIBaseFor(web, Provider()); base != "" {
			return base
		}
	}
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitHubAPIBase)), "/"); base != "" {
		return APIBaseFor(base, Provider())
	}
	return "https://" + gitHubAPIHost
}

// ForgeWebBase resolves the human-browsable forge base used to render links. It
// derives the base from EnvGitAPIBase when no explicit web base is configured,
// and defaults to https://github.com.
func ForgeWebBase() string {
	if web := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitWebBase)), "/"); web != "" {
		return web
	}
	if api := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitAPIBase)), "/"); api != "" {
		if web := WebBaseFor(api); web != "" {
			return web
		}
	}
	if legacy := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvGitHubAPIBase)), "/"); legacy != "" {
		if web := WebBaseFor(legacy); web != "" {
			return web
		}
	}
	return "https://" + gitHubWebHost
}
