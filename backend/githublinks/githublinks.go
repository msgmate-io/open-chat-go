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
)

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
