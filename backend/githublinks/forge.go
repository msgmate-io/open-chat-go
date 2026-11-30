package githublinks

import (
	"net/url"
	"os"
	"strings"
)

// ci#1207: the development loop now runs against a self-hosted Forgejo
// (git.msgmate.io) as well as the GitHub mirror, so the link/URL helpers must
// know *which* forge an API URL belongs to instead of assuming api.github.com.
//
// A Forge is described by exactly two coordinates:
//
//	APIBase  the REST API root, eg https://api.github.com or
//	         https://git.msgmate.io/api/v1
//	WebBase  the human-browsable root, eg https://github.com or
//	         https://git.msgmate.io
//
// Both come from the environment (ForgeAPIBaseEnv / ForgeWebBaseEnv) and default
// to github.com, so a stock GitHub deployment keeps the exact behaviour it had
// before this file existed. A development agent (or a CI job) that is pointed at
// git.msgmate.io only has to export the two values once: every link relayed to a
// human, and every issue/PR URL the typed tools build, then names the forge the
// work actually happens on.
//
// Contract for agent-facing code:
//
//   - never hardcode "https://github.com" or "https://api.github.com"; resolve
//     ForgeFromEnv() and use its APIURL/WebURL/IssueURL/PullURL helpers;
//   - normalize any API URL that is relayed to a human with HumanURLEnv, so a
//     Forgejo `.../api/v1/repos/{owner}/{repo}/issues/{n}` becomes the clickable
//     `{web}/{owner}/{repo}/issues/{n}` (the same rule HumanURL applies to
//     GitHub API URLs).

const (
	// ForgeAPIBaseEnv names the forge REST API base, eg
	// https://git.msgmate.io/api/v1 (Forgejo) or https://api.github.com.
	ForgeAPIBaseEnv = "OPEN_CHAT_FORGE_API_BASE"
	// ForgeWebBaseEnv names the matching human-browsable base, eg
	// https://git.msgmate.io.
	ForgeWebBaseEnv = "OPEN_CHAT_FORGE_WEB_BASE"
	// ForgejoAPIPathSuffix is the API prefix a Forgejo/Gitea web base serves
	// its REST API under.
	ForgejoAPIPathSuffix = "/api/v1"

	githubAPIBase = "https://api.github.com"
	githubWebBase = "https://github.com"
	// apiReposPath is the resource root every forge exposes under its API base.
	apiReposPath = "repos/"
)

// Forge is one forge instance: its REST API base and its web base.
type Forge struct {
	APIBase string `json:"api_base"`
	WebBase string `json:"web_base"`
}

// GitHubForge is the default forge (github.com).
func GitHubForge() Forge {
	return Forge{APIBase: githubAPIBase, WebBase: githubWebBase}
}

// ForgeFromEnv resolves the configured forge. With neither environment variable
// set the GitHub defaults apply. A single value set derives the other one, so an
// API base of https://git.msgmate.io/api/v1 yields the web base
// https://git.msgmate.io and vice versa.
func ForgeFromEnv() Forge {
	api := strings.TrimRight(strings.TrimSpace(os.Getenv(ForgeAPIBaseEnv)), "/")
	web := strings.TrimRight(strings.TrimSpace(os.Getenv(ForgeWebBaseEnv)), "/")
	if api == "" && web == "" {
		return GitHubForge()
	}
	if api == "" {
		api = web + ForgejoAPIPathSuffix
	}
	if web == "" {
		web = strings.TrimSuffix(api, ForgejoAPIPathSuffix)
	}
	return Forge{APIBase: api, WebBase: web}
}

func (f Forge) apiBase() string {
	if base := strings.TrimRight(strings.TrimSpace(f.APIBase), "/"); base != "" {
		return base
	}
	return githubAPIBase
}

func (f Forge) webBase() string {
	if base := strings.TrimRight(strings.TrimSpace(f.WebBase), "/"); base != "" {
		return base
	}
	return strings.TrimSuffix(f.apiBase(), ForgejoAPIPathSuffix)
}

// APIURL joins a resource path onto the forge REST API base, so a caller never
// hardcodes a host:
//
//	f.APIURL("repos/msgmate-io/open-chat-go-ci/issues/1207")
//	=> https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207
func (f Forge) APIURL(path string) string {
	return f.apiBase() + "/" + strings.TrimLeft(strings.TrimSpace(path), "/")
}

// WebURL joins a resource path onto the human-browsable web base.
func (f Forge) WebURL(path string) string {
	return f.webBase() + "/" + strings.TrimLeft(strings.TrimSpace(path), "/")
}

// IssueURL is the human-browsable URL of one issue.
func (f Forge) IssueURL(repo string, number int) string {
	return f.WebURL(strings.Trim(repo, "/") + "/issues/" + itoa(number))
}

// PullURL is the human-browsable URL of one pull request.
func (f Forge) PullURL(repo string, number int) string {
	return f.WebURL(strings.Trim(repo, "/") + "/pulls/" + itoa(number))
}

// RepoFromURL extracts the `owner/name` slug from a web or API URL of the forge:
//
//	https://github.com/{owner}/{repo}/pull/42
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/7
//	=> {owner}/{repo}
//
// It returns "" when the value does not name a repository of that forge, so a
// caller can fall back to an explicit repo/number pair.
func (f Forge) RepoFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// The API base is checked before the web base: a Forgejo API base
	// (https://git.msgmate.io/api/v1) is a path extension of its web base, so the
	// shorter prefix would otherwise swallow the `api/v1` segment as owner/repo.
	// The GitHub bases stay accepted as a fallback, so a dispatch that still
	// carries a github.com URL keeps working on a git.msgmate.io deployment.
	for _, base := range []string{f.apiBase(), f.webBase(), githubAPIBase, githubWebBase} {
		marker := strings.TrimRight(base, "/") + "/"
		idx := strings.Index(trimmed, marker)
		if idx < 0 {
			continue
		}
		rest := strings.Trim(trimmed[idx+len(marker):], "/")
		rest = strings.TrimPrefix(rest, apiReposPath)
		parts := strings.Split(rest, "/")
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		return parts[0] + "/" + parts[1]
	}
	return ""
}

// HumanURLEnv normalizes an API URL for the forge configured in the
// environment. It is the helper call sites should use, so relaying a link never
// depends on which forge the deployment runs on.
func HumanURLEnv(raw string) string {
	return HumanURLFor(ForgeFromEnv(), raw)
}

// HumanURLFor converts an API URL of forge f into the equivalent
// human-browsable URL:
//
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
//	https://api.github.com/repos/{owner}/{repo}/pulls/{n}
//	=> https://github.com/{owner}/{repo}/pulls/{n}
//
// A value that is not an API URL of that forge (already a web URL, empty, a
// foreign host, or an API path outside the `repos/` resource root) is returned
// trimmed and otherwise unchanged, so the helper is safe to apply
// unconditionally.
func HumanURLFor(f Forge, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return trimmed
	}
	apiURL, err := url.Parse(f.apiBase())
	if err != nil || apiURL == nil {
		return HumanURL(trimmed)
	}
	if !strings.EqualFold(apiURL.Hostname(), parsed.Hostname()) || apiURL.Port() != parsed.Port() {
		// A GitHub API URL stays clickable even when a different forge is
		// configured (an older call may still have produced one).
		return HumanURL(trimmed)
	}
	path := parsed.EscapedPath()
	prefix := strings.TrimRight(apiURL.EscapedPath(), "/")
	rest := ""
	if prefix == "" {
		rest = strings.Trim(path, "/")
	} else if path == prefix || strings.HasPrefix(path, prefix+"/") {
		rest = strings.Trim(strings.TrimPrefix(path, prefix), "/")
	}
	if !strings.HasPrefix(rest, apiReposPath) {
		return HumanURL(trimmed)
	}
	rest = strings.TrimPrefix(rest, apiReposPath)
	if rest == "" {
		return HumanURL(trimmed)
	}
	return f.webBase() + "/" + rest
}

// itoa is a tiny strconv.Itoa shim so this file keeps a single string import
// group (numbers here are small, non-negative resource ids).
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		digits[i] = '-'
	}
	return string(digits[i:])
}
