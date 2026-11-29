package githublinks

import (
	"net/url"
	"strconv"
	"strings"
)

// This file adds the forge registry the automatic development loop needs once the
// tracker of open-chat-go-ci moved to the self-hosted Forgejo at git.msgmate.io
// (ci#1207). The loop is tracker-driven: issues, plan comments, implementation
// dispatches and review verdicts travel over the tracker's REST API, and every
// relayed link must be clickable in the chat UI. Before this, only the public
// GitHub hosts were known, so a Forgejo issue link stayed an `api/v1` URL and a
// Forgejo pull request URL yielded no owner/repo (so a review could never be
// posted and the review agent could not close its turn).

// Forge describes one code-hosting backend the platform talks to.
type Forge struct {
	// Name is the short backend id ("github", "forgejo").
	Name string
	// WebHost is the host of the browsable web UI.
	WebHost string
	// APIHost is the host of the REST API (equal to WebHost on Forgejo).
	APIHost string
	// APIPath is the path root of the REST API on APIHost ("" for GitHub).
	APIPath string
}

// APIBase renders the forge's REST API base URL.
func (f Forge) APIBase() string {
	return "https://" + f.APIHost + f.APIPath
}

// knownForges is the registry of backends the loop can be pointed at.
var knownForges = []Forge{
	{Name: "github", WebHost: gitHubWebHost, APIHost: gitHubAPIHost},
	{Name: "forgejo", WebHost: forgejoAPIHost, APIHost: forgejoAPIHost, APIPath: forgejoAPIPrefix},
}

// Forges returns the known forge registry (read-only copy for callers that render
// configuration hints).
func Forges() []Forge {
	out := make([]Forge, len(knownForges))
	copy(out, knownForges)
	return out
}

// ForgeForHost resolves a host name (web or API) to its forge.
func ForgeForHost(host string) (Forge, bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return Forge{}, false
	}
	for _, forge := range knownForges {
		if strings.EqualFold(host, forge.WebHost) || strings.EqualFold(host, forge.APIHost) {
			return forge, true
		}
	}
	return Forge{}, false
}

// APIBaseForURL derives the REST API base that owns a web or API URL, so a
// dispatch only has to carry the human link (which it already does) for the
// post-interaction actions to reach the right backend:
//
//	https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207
//	=> https://git.msgmate.io/api/v1
//	https://api.github.com/repos/msgmate-io/open-chat-go/pulls/9
//	=> https://api.github.com
//
// Unrelated or unparsable URLs yield "" so the caller keeps its default.
func APIBaseForURL(raw string) string {
	parsed, ok := parseURL(raw)
	if !ok {
		return ""
	}
	forge, ok := ForgeForHost(parsed.Hostname())
	if !ok {
		return ""
	}
	return forge.APIBase()
}

// IsAPIURL reports whether raw points at a forge's REST API rather than its web
// UI. It is what the review/comment path uses to decide between "already an
// endpoint, just append the sub-resource" and "web link, rebase onto the API".
func IsAPIURL(raw string) bool {
	parsed, ok := parseURL(raw)
	if !ok {
		return false
	}
	forge, ok := ForgeForHost(parsed.Hostname())
	if !ok {
		return false
	}
	if forge.APIPath == "" {
		return strings.EqualFold(parsed.Hostname(), forge.APIHost) &&
			strings.HasPrefix(parsed.EscapedPath(), gitHubReposPath)
	}
	return strings.HasPrefix(parsed.EscapedPath(), forge.APIPath+"/")
}

// RepoFromURL extracts the owner/repo slug of a forge web or API URL:
//
//	https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/12
//	https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/12
//	=> msgmate-io/open-chat-go-ci
//
// It returns "" when the URL does not name a repository on a known forge.
func RepoFromURL(raw string) string {
	parsed, ok := parseURL(raw)
	if !ok {
		return ""
	}
	forge, ok := ForgeForHost(parsed.Hostname())
	if !ok {
		return ""
	}
	path := strings.Trim(parsed.EscapedPath(), "/")
	if forge.APIPath != "" {
		path = strings.Trim(strings.TrimPrefix("/"+path, forge.APIPath), "/")
	}
	path = strings.Trim(strings.TrimPrefix(path, strings.Trim(gitHubReposPath, "/")), "/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// TrailingNumber returns the trailing path segment of raw as a positive
// integer (an issue or pull request number), or 0 when it is not one. It lets a
// dispatch carry only a human issue/pull link and still derive the API target.
func TrailingNumber(raw string) int {
	parsed, ok := parseURL(raw)
	if !ok {
		return 0
	}
	path := strings.Trim(parsed.EscapedPath(), "/")
	if path == "" {
		return 0
	}
	segment := path[strings.LastIndex(path, "/")+1:]
	number, err := strconv.Atoi(segment)
	if err != nil || number <= 0 {
		return 0
	}
	return number
}

// parseURL is the shared lenient URL parse of this package.
func parseURL(raw string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return nil, false
	}
	return parsed, true
}
