package bots

import (
	"os"
	"strings"

	"backend/gitprovider"
)

// gitAPIBaseEnv overrides the REST base the post-interaction helpers talk to
// (ci#1207). The automatic development loop now runs against the Forgejo
// instance at git.msgmate.io, whose REST API lives under `/api/v1` on the same
// host as the web UI, while the historical GitHub default stays in place so
// nothing changes for GitHub-driven chats.
const gitAPIBaseEnv = "OPEN_CHAT_GIT_API_BASE"

// legacyGitAPIBaseEnv is the pre-ci#1207 GitHub-only override, still honoured.
const legacyGitAPIBaseEnv = "OPEN_CHAT_GITHUB_API_BASE"

// defaultGitAPIBase resolves the REST base for a repository target when the
// action did not carry an explicit API URL.
//
// Precedence: OPEN_CHAT_GIT_API_BASE, the legacy GitHub-only override, the base
// implied by a host-qualified target (eg
// `git.msgmate.io/msgmate-io/open-chat-go-ci`, which is what the Forgejo tracker
// produces), then the GitHub API host.
func defaultGitAPIBase(target string) string {
	for _, env := range []string{gitAPIBaseEnv, legacyGitAPIBaseEnv} {
		if base := strings.TrimRight(strings.TrimSpace(os.Getenv(env)), "/"); base != "" {
			return base
		}
	}
	ref := gitprovider.Resolve(target)
	if ref.Provider == "" && strings.Contains(target, "/") {
		// Not a URL: treat a host-qualified `host/owner/repo` target as Forgejo.
		ref = gitprovider.Resolve("https://" + strings.Trim(strings.TrimSpace(target), "/"))
	}
	if root := ref.APIRoot(); root != "" {
		return root
	}
	return gitprovider.APIRoot(gitprovider.ProviderGitHub, "")
}

// normalizeRepoTarget strips an optional leading host from a repository target so
// REST paths are always built from exactly two segments. It returns the bare
// `owner/repo` slug plus the host the target lives on ("" when the target was not
// host-qualified).
func normalizeRepoTarget(target string) (repo string, host string) {
	ref := gitprovider.Resolve(target)
	if ref.Slug() == "" {
		ref = gitprovider.Resolve("https://" + strings.Trim(strings.TrimSpace(target), "/"))
	}
	if ref.Slug() != "" {
		if ref.Provider == gitprovider.ProviderGitHub {
			return ref.Slug(), ""
		}
		return ref.Slug(), ref.Host
	}
	parts := strings.Split(strings.Trim(strings.TrimSpace(target), "/"), "/")
	return strings.Join(parts, "/"), ""
}

// isGitAPIURL reports whether rawURL already points at a REST endpoint of a
// supported provider (GitHub's `/repos/...`, GitHub Enterprise's
// `/api/v3/repos/...` or Forgejo's `/api/v1/repos/...`). Such URLs are used
// verbatim instead of being rebuilt from their parts.
func isGitAPIURL(rawURL string) bool {
	lowered := strings.ToLower(strings.TrimSpace(rawURL))
	for _, marker := range []string{"/repos/", "/api/v3/repos/", "/api/v1/repos/"} {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}
