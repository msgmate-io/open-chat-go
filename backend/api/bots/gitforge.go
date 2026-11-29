package bots

import (
	"fmt"
	"net/http"
	"strings"

	"backend/gitforge"
)

// This file routes every forge REST call of the post-interaction executor and
// of the plan implementation gate through the configured forge (ci#1207).
//
// Before ci#1207 those call sites hardcoded `https://api.github.com` and
// `Authorization: Bearer <token>`. The ci.msgmate.io development loop runs
// against the self-hosted Forgejo at git.msgmate.io, whose REST root is
// `<base>/api/v1` and which authenticates with `token <token>`, so every write
// of an automatic development turn (issue comment, plan comment, PR review,
// issue-title lookup) failed and the loop could not continue. The forge is
// selected once through gitforge (OPEN_CHAT_GIT_PROVIDER / OPEN_CHAT_GIT_BASE_URL)
// and defaults to public GitHub, so a deployment that does not set them keeps
// its previous behaviour byte for byte.

// gitForgeAPIBase is the REST root of the configured forge. A non-empty
// override wins unchanged (tests point it at a local stub server).
func gitForgeAPIBase(override string) string {
	return gitforge.Current().APIBase(override)
}

// applyGitForgeAuth sets the Authorization header of a forge REST request with
// the scheme the configured forge expects (`Bearer` on GitHub, `token` on
// Forgejo). The token value is never logged.
func applyGitForgeAuth(req *http.Request, token string) {
	gitforge.Current().Authorize(req, token)
}

// gitForgeAPIURLFromWebURL rebases a browser-facing pull request URL of the
// configured forge onto that forge's REST root, so a dispatch that pins
// `https://git.msgmate.io/msgmate-io/open-chat-go-ci/pull/1234` still resolves.
// A URL that already points at a REST endpoint is returned unchanged. An empty
// string means the URL does not belong to the configured forge.
func gitForgeAPIURLFromWebURL(rawURL, apiBase string) string {
	forge := gitforge.Current()
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ""
	}
	// Already a REST URL (GitHub `api.github.com/repos/.../pulls/N` or a
	// Forgejo `<base>/api/v1/repos/.../pulls/N`).
	if strings.Contains(trimmed, "/repos/") && strings.Contains(trimmed, "/pulls/") {
		return trimmed
	}
	marker := strings.TrimSuffix(forge.WebBase(), "/") + "/"
	idx := strings.Index(trimmed, marker)
	if idx < 0 {
		return ""
	}
	rest := trimmed[idx+len(marker):]
	// Forgejo web pull URLs carry the repo owner under an extra path segment
	// (`/{owner}/{repo}/pulls/N` vs GitHub's `/{owner}/{repo}/pull/N`); both
	// reduce to the same owner/repo + number pair.
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return ""
	}
	return fmt.Sprintf("%s/repos/%s/%s/pulls/%s", forge.APIBase(apiBase), parts[0], parts[1], lastPathSegment(rest))
}

// gitForgeRepoFromPath extracts owner/repo from a path or URL that belongs to
// the configured forge, so the review endpoint can be derived from a bare pull
// URL on a self-hosted instance as well.
func gitForgeRepoFromPath(raw string) string {
	marker := strings.TrimSuffix(gitforge.Current().WebBase(), "/") + "/"
	idx := strings.Index(raw, marker)
	if idx < 0 {
		// Accept the public GitHub host even when the deployment runs Forgejo:
		// a dispatch may still pin a github.com URL verbatim.
		if idx = strings.Index(raw, "github.com/"); idx < 0 {
			return ""
		}
		idx += len("github.com/")
	} else {
		idx += len(marker)
	}
	parts := strings.Split(strings.Trim(raw[idx:], "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// lastPathSegment returns the final non-empty segment of a slash-separated path.
func lastPathSegment(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

// gitForgeIssueAPIURL rebases a browser-facing issue URL of the configured
// forge (`<web>/{owner}/{repo}/issues/{n}`) onto that forge's REST root and
// returns the REST issue endpoint. It returns "" for any URL that does not
// match, so the caller can keep its own fallback.
func gitForgeIssueAPIURL(rawURL, apiBase string) string {
	repo, number := gitForgeRepoAndNumberFromWebURL(rawURL, "issues")
	if repo == "" || number == "" {
		return ""
	}
	return fmt.Sprintf("%s/repos/%s/issues/%s", gitforge.Current().APIBase(apiBase), repo, number)
}

// gitForgeRepoAndNumberFromWebURL splits a browser-facing
// `<web>/{owner}/{repo}/{marker}/{number}` URL into owner/repo and the trailing
// number. Both are empty when the URL does not belong to the configured forge.
func gitForgeRepoAndNumberFromWebURL(rawURL, marker string) (string, string) {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" || marker == "" {
		return "", ""
	}
	repo := gitForgeRepoFromPath(trimmed)
	if repo == "" {
		return "", ""
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 {
		return "", ""
	}
	number := parts[len(parts)-1]
	for _, r := range number {
		if r < '0' || r > '9' {
			return "", ""
		}
	}
	if parts[len(parts)-2] != marker {
		return "", ""
	}
	return repo, number
}
