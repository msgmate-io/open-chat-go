// Package gitforge derives provider-aware API endpoints from repository URLs,
// so the automatic development loop works on the self-hosted Forgejo instance
// (git.msgmate.io) as well as on the GitHub mirror (ci#1207).
//
// The bot post-actions (issue comment, pull request review, issue title lookup)
// used to assume GitHub everywhere: they appended `/comments` to whatever URL
// they were given and only ever knew `https://api.github.com`. On Forgejo an
// issue URL is `https://git.msgmate.io/{owner}/{repo}/issues/{n}` and the REST
// collection is `https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}/comments`,
// so the composed endpoint silently 404ed and the agent's report never reached
// the ticket. This package is the single place that knows the difference; it is
// pure (no network, no credentials) and safe to call unconditionally.
package gitforge

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Providers a repository URL can belong to.
const (
	ProviderGitHub  = "github"
	ProviderForgejo = "forgejo"
)

// Kinds of an issue-ish resource. GitHub and Forgejo both number pull requests
// in the same space as issues.
const (
	KindIssue = "issue"
	KindPull  = "pull"
)

// DefaultForgejoHost is the self-hosted Forgejo instance the development loop
// of ci.msgmate.io runs on.
const DefaultForgejoHost = "git.msgmate.io"

// EnvForgejoHosts adds comma-separated Forgejo hosts (a bare host name, eg
// `git.example.com`) to the ones recognised as Forgejo.
const EnvForgejoHosts = "OPEN_CHAT_FORGEJO_HOSTS"

// Accept media types of the two REST surfaces.
const (
	// AcceptGitHubJSON is GitHub's versioned media type.
	AcceptGitHubJSON = "application/vnd.github+json"
	// AcceptJSON is the plain JSON media type Forgejo answers.
	AcceptJSON = "application/json"
)

// Ref is a classified repository URL. It carries no credential material and
// never any part of the query string.
type Ref struct {
	// Provider is ProviderGitHub or ProviderForgejo.
	Provider string
	// Host is the web host (the API host is folded back onto it).
	Host string
	// Owner and Repo are the repository identity, eg msgmate-io / open-chat-go.
	Owner string
	Repo  string
	// Kind is KindIssue, KindPull or empty for a plain repository URL.
	Kind string
	// Number is the issue/pull request number, 0 when the URL names none.
	Number int
	// API reports whether the URL pointed at the provider's REST surface.
	API bool
}

// Repo renders the owner/repo identity.
func (r Ref) RepoSlug() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

// ForgejoHosts returns the recognized Forgejo hosts: the built-in
// git.msgmate.io plus whatever EnvForgejoHosts adds.
func ForgejoHosts() []string {
	hosts := []string{DefaultForgejoHost}
	for _, raw := range strings.Split(os.Getenv(EnvForgejoHosts), ",") {
		host := normalizeHost(raw)
		if host == "" {
			continue
		}
		duplicate := false
		for _, known := range hosts {
			if known == host {
				duplicate = true
				break
			}
		}
		if !duplicate {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// IsForgejoHost reports whether the host is a recognized Forgejo instance.
func IsForgejoHost(host string) bool {
	host = normalizeHost(host)
	if host == "" {
		return false
	}
	for _, known := range ForgejoHosts() {
		if known == host {
			return true
		}
	}
	return false
}

// normalizeHost lowercases a host and strips a scheme, a port and a path, so
// `https://Git.msgmate.io:3000/` and `git.msgmate.io` compare equal.
func normalizeHost(raw string) string {
	host := strings.TrimSpace(raw)
	if host == "" {
		return ""
	}
	if strings.Contains(host, "://") {
		if parsed, err := url.Parse(host); err == nil && parsed != nil {
			host = parsed.Host
		}
	}
	if idx := strings.Index(host, "/"); idx >= 0 {
		host = host[:idx]
	}
	if idx := strings.Index(host, ":"); idx >= 0 {
		host = host[:idx]
	}
	host = strings.ToLower(host)
	if host == "www.github.com" {
		return "github.com"
	}
	return host
}

// APIBase returns the REST base URL of a provider's web host.
func APIBase(provider, host string) string {
	host = normalizeHost(host)
	if host == "" {
		return ""
	}
	if provider == ProviderForgejo {
		return "https://" + host + "/api/v1"
	}
	if host == "github.com" {
		return "https://api.github.com"
	}
	// GitHub Enterprise serves its REST API under /api/v3.
	return "https://" + host + "/api/v3"
}

// Classify parses a repository, issue or pull request URL of either provider.
// It reports false for anything it does not recognize, so a caller can fall
// back to its previous behaviour.
func Classify(rawURL string) (Ref, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return Ref{}, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Host == "" {
		return Ref{}, false
	}
	host := normalizeHost(parsed.Host)
	webHost := host
	provider := ""
	api := false
	switch {
	case host == "api.github.com":
		provider, api, webHost = ProviderGitHub, true, "github.com"
	case host == "github.com":
		provider, webHost = ProviderGitHub, "github.com"
	case IsForgejoHost(host):
		provider = ProviderForgejo
	default:
		return Ref{}, false
	}

	path := strings.Trim(parsed.EscapedPath(), "/")
	segments := []string{}
	for _, segment := range strings.Split(path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	if provider == ProviderForgejo && len(segments) >= 2 && segments[0] == "api" && segments[1] == "v1" {
		api = true
		// Forgejo serves its REST surface under `/api/v1/repos/...`, so both
		// the version segment and the literal "repos" belong to the API path,
		// not to the repository identity.
		segments = segments[2:]
		if len(segments) > 0 && segments[0] == "repos" {
			segments = segments[1:]
		}
	}
	if provider == ProviderGitHub && api && len(segments) > 0 && segments[0] == "repos" {
		segments = segments[1:]
	}
	if len(segments) < 2 {
		return Ref{}, false
	}
	ref := Ref{Provider: provider, Host: webHost, Owner: segments[0], Repo: segments[1], API: api}
	if len(segments) >= 3 {
		switch segments[2] {
		case "issues":
			ref.Kind = KindIssue
		case "pull", "pulls":
			ref.Kind = KindPull
		}
		if ref.Kind != "" && len(segments) >= 4 {
			if number, convErr := strconv.Atoi(segments[3]); convErr == nil && number > 0 {
				ref.Number = number
			}
		}
	}
	return ref, true
}

// IssueComments returns the REST collection endpoint that posts a comment on
// the issue or pull request the URL names. An empty result means the URL is not
// a recognized single issue/pull request.
func IssueComments(rawURL string) string {
	ref, ok := Classify(rawURL)
	if !ok || ref.Number == 0 || ref.Kind == "" {
		return ""
	}
	base := APIBase(ref.Provider, ref.Host)
	if base == "" {
		return ""
	}
	// A pull request is an issue for commenting purposes on both providers.
	return fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", base, ref.Owner, ref.Repo, ref.Number)
}

// PullReviews returns the REST collection endpoint that submits a review on the
// pull request the URL names.
func PullReviews(rawURL string) string {
	ref, ok := Classify(rawURL)
	if !ok || ref.Number == 0 || ref.Kind != KindPull {
		return ""
	}
	base := APIBase(ref.Provider, ref.Host)
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews", base, ref.Owner, ref.Repo, ref.Number)
}

// IssueCommentsFor builds the comment endpoint from a repository slug and an
// issue number, for the case where the post action only carries repo+number.
// provider/host select the forge; an empty provider means GitHub.
func IssueCommentsFor(provider, host, repoSlug string, number int) string {
	repoSlug = strings.Trim(strings.TrimSpace(repoSlug), "/")
	if repoSlug == "" || number <= 0 {
		return ""
	}
	if provider == "" {
		provider = ProviderGitHub
	}
	if host == "" {
		if provider == ProviderForgejo {
			host = DefaultForgejoHost
		} else {
			host = "github.com"
		}
	}
	base := APIBase(provider, host)
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/repos/%s/issues/%d/comments", base, repoSlug, number)
}

// IssueTitle returns the REST endpoint that resolves an issue's title.
func IssueTitle(rawURL string) string {
	ref, ok := Classify(rawURL)
	if !ok || ref.Number == 0 || ref.Kind == "" {
		return ""
	}
	base := APIBase(ref.Provider, ref.Host)
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/repos/%s/%s/issues/%d", base, ref.Owner, ref.Repo, ref.Number)
}

// EnvGitHubToken and EnvForgejoToken name the environment variables that hold
// the API token of each provider. The GitHub name matches the post token the
// loop already uses; the Forgejo one lets the self-hosted instance carry its
// own credential.
const (
	EnvGitHubToken  = "OPEN_CHAT_GITHUB_POST_TOKEN"
	EnvForgejoToken = "OPEN_CHAT_FORGEJO_POST_TOKEN"
)

// IsForgejoURL reports whether a URL points at a recognized Forgejo instance.
func IsForgejoURL(rawURL string) bool {
	ref, ok := Classify(rawURL)
	return ok && ref.Provider == ProviderForgejo
}

// TokenEnv names the environment variable holding the API token that URL
// needs: the Forgejo token for a Forgejo host, the GitHub token otherwise. A
// caller that has only one credential configured can fall back from the Forgejo
// variable to the GitHub one.
func TokenEnv(rawURL string) string {
	if IsForgejoURL(rawURL) {
		return EnvForgejoToken
	}
	return EnvGitHubToken
}

// IsForgejoHostURL reports whether a host:port/base URL string names a Forgejo
// instance (used when only an API base is available).
func IsForgejoHostURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil {
		return false
	}
	return IsForgejoHost(parsed.Host)
}

// HumanURL converts an API URL of a recognized Forgejo instance into its
// human-browsable web URL:
//
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	=> https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// It returns "" for anything that is not a Forgejo API URL, so callers can chain
// it without special-casing.
func HumanURL(rawURL string) string {
	ref, ok := Classify(rawURL)
	if !ok || ref.Provider != ProviderForgejo || !ref.API {
		return ""
	}
	if ref.Owner == "" || ref.Repo == "" {
		return ""
	}
	web := "https://" + ref.Host + "/" + ref.Owner + "/" + ref.Repo
	if ref.Kind == "" || ref.Number == 0 {
		return web
	}
	return fmt.Sprintf("%s/%s/%d", web, kindPathSegment(ref.Kind), ref.Number)
}

// kindPathSegment renders a classified kind as the path segment the web UI uses:
// Forgejo and GitHub both serve /issues/{n} and /pulls/{n}, never /issue/{n}.
func kindPathSegment(kind string) string {
	switch kind {
	case KindIssue:
		return "issues"
	case KindPull:
		return "pulls"
	default:
		return kind
	}
}

// TokenForURL resolves the API token for a forge URL. It returns the trimmed
// token and the environment variable that was found (or the variable that was
// expected when no token is configured, so callers can name it in an error).
//
// The instance-specific variable wins; when it is empty the other configured
// credential is used as a fallback so an installation that only sets
// OPEN_CHAT_GITHUB_POST_TOKEN keeps working for a Forgejo host that accepts the
// same token, and vice versa.
func TokenForURL(rawURL string) (string, string) {
	primary := TokenEnv(rawURL)
	secondary := EnvGitHubToken
	if primary == EnvGitHubToken {
		secondary = EnvForgejoToken
	}
	if token := strings.TrimSpace(os.Getenv(primary)); token != "" {
		return token, primary
	}
	if token := strings.TrimSpace(os.Getenv(secondary)); token != "" {
		return token, secondary
	}
	return "", primary
}

// AcceptHeader is the media type a forge REST request should advertise.
// Forgejo answers the plain JSON media type; GitHub keeps its versioned one.
func AcceptHeader(rawURL string) string {
	if IsForgejoURL(rawURL) {
		return AcceptJSON
	}
	return AcceptGitHubJSON
}

// IsForgejoEndpoint reports whether a fully derived endpoint URL belongs to the
// Forgejo instance; used where only the endpoint (not the issue URL) is known.
func IsForgejoEndpoint(endpoint string) bool {
	return IsForgejoHostURL(endpoint)
}
