package githublinks

// Forge-aware routing (ci#1207).
//
// The authoritative repository and the CI issue tracker moved to the Forgejo
// instance at git.msgmate.io (msgmate-io/open-chat-go-ci exists *only* there;
// github.com carries a mirror of the open-chat-go branches and nothing else).
// Every helper that used to hardcode `https://api.github.com` therefore has to
// answer with the forge REST root for a forge-hosted repository, otherwise an
// automatic development loop on a ci ticket posts its plan/review into a
// repository that does not exist on the host it talks to - the loop silently
// stalls. The routing rules live here, once, stdlib-only, so the bot executor
// (backend/api/bots) and the link normalizer share them.

import (
	"net/url"
	"os"
	"strings"
)

const (
	// ForgejoHost is the Forgejo instance hosting the authoritative
	// repositories and the ci issue tracker.
	ForgejoHost = "git.msgmate.io"
	// ForgejoAPIRoot is the Forgejo REST API root.
	ForgejoAPIRoot = "https://" + ForgejoHost + "/api/v1"
	// ForgejoReposPath is the API path prefix of the repository collection.
	ForgejoReposPath = "/api/v1/repos/"
	// GitHubAPIBase is the fallback REST root for github.com repositories.
	GitHubAPIBase = "https://api.github.com"

	// ForgeReposEnv optionally replaces the list of forge-only repositories
	// (comma separated owner/repo slugs).
	ForgeReposEnv = "OPEN_CHAT_FORGE_REPOS"
	// ForgeTokenEnv holds the forge credential used against Forgejo API
	// endpoints; the GitHub token env is the fallback.
	ForgeTokenEnv = "OPEN_CHAT_FORGE_TOKEN"
	// githubTokenEnv is the GitHub PAT the post-interaction executor uses.
	githubTokenEnv = "OPEN_CHAT_GITHUB_POST_TOKEN"
)

// defaultForgeRepos are the repositories that only exist on the forge, so a
// post action or issue lookup targeting them must be answered by
// git.msgmate.io even when the caller pins no host.
var defaultForgeRepos = []string{
	"msgmate-io/open-chat-go-ci",
	"open-chat/open-chat-go-ci",
}

// NormalizeRepo trims a slug or URL down to a bare `owner/repo` slug.
//
//	msgmate-io/open-chat-go-ci                     => msgmate-io/open-chat-go-ci
//	https://git.msgmate.io/msgmate-io/x.git        => msgmate-io/x
//	https://api.github.com/repos/owner/repo        => owner/repo
func NormalizeRepo(raw string) string {
	slug := strings.TrimSpace(raw)
	if slug == "" {
		return ""
	}
	if strings.Contains(slug, "/") && (strings.Contains(slug, "://") || strings.HasPrefix(slug, "git@")) {
		if parsed, err := url.Parse(slug); err == nil && parsed != nil && parsed.Hostname() != "" {
			slug = parsed.Path
		} else if at := strings.Index(slug, ":"); at >= 0 {
			// scp-like remote: git@host:owner/repo.git
			slug = slug[at+1:]
		}
	}
	slug = strings.Trim(slug, "/")
	slug = strings.TrimPrefix(slug, "repos/")
	slug = strings.TrimSuffix(slug, ".git")
	parts := strings.Split(slug, "/")
	if len(parts) < 2 {
		return slug
	}
	return strings.Trim(parts[0], "/") + "/" + strings.Trim(parts[1], "/")
}

// forgeRepos returns the configured (or default) forge-only repository set.
func forgeRepos() []string {
	raw := strings.TrimSpace(os.Getenv(ForgeReposEnv))
	if raw == "" {
		return defaultForgeRepos
	}
	list := []string{}
	for _, item := range strings.Split(raw, ",") {
		if slug := NormalizeRepo(item); slug != "" {
			list = append(list, strings.ToLower(slug))
		}
	}
	return list
}

// IsForgeRepo reports whether `repo` (a slug or any URL naming it) lives on the
// forge only, so its issues, comments and reviews have to be addressed through
// the Forgejo API.
func IsForgeRepo(repo string) bool {
	slug := strings.ToLower(NormalizeRepo(repo))
	if slug == "" {
		return false
	}
	for _, candidate := range forgeRepos() {
		if slug == candidate {
			return true
		}
	}
	return false
}

// ForgeAPIBaseForRepo returns the forge REST root for a forge-hosted
// repository and an empty string otherwise.
func ForgeAPIBaseForRepo(repo string) string {
	if IsForgeRepo(repo) {
		return ForgejoAPIRoot
	}
	return ""
}

// ForgeAPIBase returns the Forgejo REST root when rawURL is a forge URL (web,
// API or git remote shape), and an empty string otherwise.
func ForgeAPIBase(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	host := ""
	if parsed, err := url.Parse(trimmed); err == nil && parsed != nil {
		host = parsed.Hostname()
	}
	if host == "" && strings.HasPrefix(trimmed, "git@") {
		if colon := strings.Index(trimmed, ":"); colon >= 0 {
			host = strings.TrimPrefix(trimmed[len("git@"):colon], "@")
		}
	}
	if strings.EqualFold(host, ForgejoHost) {
		return ForgejoAPIRoot
	}
	return ""
}

// APIBaseFor resolves the REST root for one target: an explicit base wins, then
// the forge (for a forge-hosted repository or a forge URL), then GitHub.
func APIBaseFor(base, repo string) string {
	if trimmed := strings.TrimRight(strings.TrimSpace(base), "/"); trimmed != "" {
		return trimmed
	}
	if forge := ForgeAPIBase(repo); forge != "" {
		return forge
	}
	return ForgejoOrGitHubForRepo(repo)
}

// ForgejoOrGitHubForRepo is APIBaseFor without an explicit base.
func ForgejoOrGitHubForRepo(repo string) string {
	if forge := ForgeAPIBaseForRepo(repo); forge != "" {
		return forge
	}
	return GitHubAPIBase
}

// IsForgeEndpoint reports whether an API endpoint is served by the forge.
func IsForgeEndpoint(endpoint string) bool {
	return ForgeAPIBase(endpoint) != ""
}

// AuthorizationHeader renders the credential header for an endpoint. Forgejo
// expects the `token <value>` scheme for application tokens; GitHub expects
// `Bearer`.
func AuthorizationHeader(token, endpoint string) string {
	if IsForgeEndpoint(endpoint) {
		return "token " + token
	}
	return "Bearer " + token
}

// TokenForEndpoint picks the credential for a target (URL or slug): the forge
// token for forge targets, falling back to the GitHub token env. The reason the
// two are separate is that the ci tracker sits on the forge while the mirror
// sits on github.com.
func TokenForEndpoint(defaultEnv, target string) string {
	if IsForgeRepo(target) || IsForgeEndpoint(target) {
		if token := strings.TrimSpace(os.Getenv(ForgeTokenEnv)); token != "" {
			return token
		}
	}
	if token := strings.TrimSpace(os.Getenv(defaultEnv)); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv(ForgeTokenEnv))
}
