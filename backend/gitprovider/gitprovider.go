// Package gitprovider resolves the tracker/REST endpoints the automatic
// development loop needs from a tracker URL (ci#1207).
//
// The loop historically assumed GitHub: `api.github.com` plus the
// `/repos/{owner}/{repo}` REST prefix. ci.msgmate.io now drives development
// against a Forgejo instance (git.msgmate.io, the `msgmate-io/open-chat-go-ci`
// repository), whose REST API lives under `/api/v1` on the *same* host as the
// web UI and whose issue/PR numbering, comment and review routes mirror GitHub's
// shape. This package centralises that mapping so call sites stop hardcoding
// `https://api.github.com` and a host-specific prefix.
package gitprovider

import (
	"net/url"
	"strings"
)

// Provider identifies the REST dialect of a tracker host.
type Provider string

const (
	// ProviderGitHub is github.com / GitHub Enterprise (api.github.com).
	ProviderGitHub Provider = "github"
	// ProviderForgejo is Forgejo/Gitea (git.msgmate.io), REST under /api/v1.
	ProviderForgejo Provider = "forgejo"
)

const (
	gitHubAPIHost = "api.github.com"
	gitHubWebHost = "github.com"
	// forgejoAPIPrefix is the Forgejo/Gitea REST root, relative to the web host.
	forgejoAPIPrefix = "/api/v1"
	// gitHubAPIRoot is the REST root used for github.com.
	gitHubAPIRoot = "https://" + gitHubAPIHost
)

// Ref is a resolved reference to one tracker item (issue or pull request).
type Ref struct {
	// Provider is the REST dialect to speak.
	Provider Provider
	// Host is the web host the reference lives on (no scheme), eg
	// "git.msgmate.io" or "github.com".
	Host string
	// Owner and Repo are the repository coordinates.
	Owner string
	Repo  string
	// Number is the issue/PR number.
	Number int
	// Pull reports whether the reference names a pull request.
	Pull bool
}

// Slug renders the `owner/repo` coordinates.
func (r Ref) Slug() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

// APIRoot is the REST root for the reference's provider. GitHub keeps its
// dedicated api host; Forgejo serves its REST API from the web host under
// /api/v1.
func (r Ref) APIRoot() string {
	return APIRoot(r.Provider, r.Host)
}

// APIRoot returns the REST root for a provider on a host.
func APIRoot(provider Provider, host string) string {
	host = strings.TrimSpace(host)
	switch provider {
	case ProviderForgejo:
		if host == "" {
			return ""
		}
		return "https://" + host + forgejoAPIPrefix
	case ProviderGitHub:
		if host == "" || strings.EqualFold(host, gitHubWebHost) {
			return gitHubAPIRoot
		}
		// GitHub Enterprise serves the API from its own host.
		return "https://" + host + "/api/v3"
	default:
		return ""
	}
}

// RepoEndpoint renders `<apiRoot>/repos/{owner}/{repo}`.
func (r Ref) RepoEndpoint() string {
	root := r.APIRoot()
	slug := r.Slug()
	if root == "" || slug == "" {
		return ""
	}
	return root + "/repos/" + slug
}

// IssueEndpoint renders the issue resource for the reference.
func (r Ref) IssueEndpoint() string {
	if r.Number <= 0 {
		return ""
	}
	if base := r.RepoEndpoint(); base != "" {
		return base + "/issues/" + itoa(r.Number)
	}
	return ""
}

// PullEndpoint renders the pull request resource for the reference.
func (r Ref) PullEndpoint() string {
	if r.Number <= 0 {
		return ""
	}
	if base := r.RepoEndpoint(); base != "" {
		return base + "/pulls/" + itoa(r.Number)
	}
	return ""
}

// CommentsEndpoint is where a plain (non-review) comment is posted. Both
// dialects accept issue comments for pull requests too, so the loop can always
// fall back to it.
func (r Ref) CommentsEndpoint() string {
	if ep := r.IssueEndpoint(); ep != "" {
		return ep + "/comments"
	}
	return ""
}

// ReviewsEndpoint is where a pull-request review is submitted. GitHub and
// Forgejo both expose it under the pull resource.
func (r Ref) ReviewsEndpoint() string {
	if !r.Pull {
		return ""
	}
	if ep := r.PullEndpoint(); ep != "" {
		return ep + "/reviews"
	}
	return ""
}

// HumanURL renders the browsable URL of the reference.
func (r Ref) HumanURL() string {
	if r.Host == "" || r.Slug() == "" || r.Number <= 0 {
		return ""
	}
	segment := "issues"
	if r.Pull {
		segment = "pull"
	}
	return "https://" + r.Host + "/" + r.Slug() + "/" + segment + "/" + itoa(r.Number)
}

// Resolve derives a Ref from a tracker URL. It accepts human URLs
// (`https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207`,
// `https://github.com/o/r/pull/42`) and REST URLs
// (`https://api.github.com/repos/o/r/issues/1`,
// `https://git.msgmate.io/api/v1/repos/o/r/pulls/2`). It returns a zero Ref for
// anything it cannot classify, so callers can treat it as "no tracker".
func Resolve(raw string) Ref {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Ref{}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return Ref{}
	}
	host := parsed.Hostname()
	path := strings.Trim(parsed.EscapedPath(), "/")
	if path == "" {
		return Ref{}
	}
	// Strip a REST prefix so both dialects reduce to the same segment list.
	path = stripRESTPrefix(path)
	segments := strings.Split(path, "/")
	if len(segments) < 2 {
		return Ref{}
	}
	ref := Ref{Owner: segments[0], Repo: segments[1]}
	ref.Host = host
	if strings.EqualFold(host, gitHubAPIHost) {
		ref.Host = gitHubWebHost
	}
	if isGitHubHost(host) || strings.EqualFold(host, gitHubAPIHost) {
		ref.Provider = ProviderGitHub
	} else {
		ref.Provider = ProviderForgejo
	}
	// A pull request may be addressed as /pull(s)/<n>; issue comments and
	// review routes may be nested below it, so scan rather than index.
	for i := 2; i+1 < len(segments); i++ {
		switch segments[i] {
		case "pull", "pulls":
			ref.Pull = true
			ref.Number = atoi(segments[i+1])
		case "issue", "issues":
			if ref.Number == 0 {
				ref.Number = atoi(segments[i+1])
			}
		}
		if ref.Number != 0 {
			break
		}
	}

	return ref
}

func isGitHubHost(host string) bool {
	return strings.EqualFold(host, gitHubWebHost)
}

// stripRESTPrefix removes a `/repos/` or `/api/v1/repos/` REST prefix so a REST
// URL and a human URL reduce to the same `owner/repo/...` segment list.
func stripRESTPrefix(path string) string {
	for _, prefix := range []string{strings.TrimPrefix(forgejoAPIPrefix, "/") + "/repos/", "repos/"} {
		if strings.HasPrefix(path, prefix) {
			return strings.TrimPrefix(path, prefix)
		}
	}
	return path
}

// itoa avoids pulling strconv into the hot path callers of this file.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// atoi parses a leading decimal number, returning 0 for anything unparseable.
func atoi(s string) int {
	value, digits := 0, 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		value = value*10 + int(r-'0')
		digits++
		if digits > 9 {
			return 0
		}
	}
	return value
}
