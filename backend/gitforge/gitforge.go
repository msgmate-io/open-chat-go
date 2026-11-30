// Package gitforge resolves which git forge (git.msgmate.io / Forgejo or
// github.com / GitHub) the automatic development loop has to talk to for a
// given repository or ticket reference (ci#1207).
//
// The loop used to hard-code `https://api.github.com` in the post-interaction
// path - the plan comment, the issue-title lookup and the dispatched
// implementation prompt. On the Forgejo CI backend (ci.msgmate.io, tickets in
// git.msgmate.io/msgmate-io/open-chat-go-ci) that silently pointed every write
// back at the GitHub mirror, so the agent's work never landed on the ticket it
// was serving.
//
// Resolution is explicit, in this order:
//
//  1. a full URL is routed by its host (git.msgmate.io -> forgejo,
//     github.com/api.github.com -> github);
//  2. otherwise OPEN_CHAT_GIT_FORGEJO_OWNERS decides: a bare `owner/name` whose
//     owner is listed (comma separated, case-insensitive, default `open-chat`)
//     resolves to Forgejo, everything else to GitHub. The ci.msgmate.io
//     deployment lists the tracker owner (`msgmate-io`) here, because a bare
//     `owner/name` alone cannot tell the GitHub mirror and the Forgejo tracker
//     apart; an explicit `provider` on the action always wins;
//  3. the legacy per-host overrides (OPEN_CHAT_GIT_FORGEJO_BASE_URL,
//     OPEN_CHAT_GIT_FORGEJO_API_BASE, OPEN_CHAT_GITHUB_API_BASE) still win over
//     the built-in defaults, so a single-forge deployment is unchanged.
//
// The package is deliberately pure: it performs no network call and returns the
// credential *variable name* to use, never a credential.
package gitforge

import (
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	// ProviderForgejo marks the self-hosted Forgejo instance at git.msgmate.io.
	ProviderForgejo = "forgejo"
	// ProviderGitHub marks github.com.
	ProviderGitHub = "github"

	defaultForgejoWebBase = "https://git.msgmate.io"
	defaultForgejoAPIBase = "https://git.msgmate.io/api/v1"
	defaultGitHubWebBase  = "https://github.com"
	defaultGitHubAPIBase  = "https://api.github.com"
	defaultForgejoOwners  = "open-chat"

	// EnvForgejoBaseURL overrides the browsable Forgejo base (default
	// https://git.msgmate.io).
	EnvForgejoBaseURL = "OPEN_CHAT_GIT_FORGEJO_BASE_URL"
	// EnvForgejoAPIBase overrides the Forgejo REST base (default
	// https://git.msgmate.io/api/v1).
	EnvForgejoAPIBase = "OPEN_CHAT_GIT_FORGEJO_API_BASE"
	// EnvGitHubAPIBase overrides the GitHub REST base (default
	// https://api.github.com); tests point it at a local server.
	EnvGitHubAPIBase = "OPEN_CHAT_GITHUB_API_BASE"
	// EnvForgejoOwners is the comma separated owner list routed to Forgejo when
	// a bare `owner/name` reference is resolved (default `open-chat`); the
	// ci.msgmate.io deployment sets it to `msgmate-io` for the ci tracker.
	EnvForgejoOwners = "OPEN_CHAT_GIT_FORGEJO_OWNERS"
	// EnvForgejoToken is the credential variable used for Forgejo writes.
	EnvForgejoToken = "OPEN_CHAT_GIT_FORGEJO_TOKEN"
	// EnvGitHubToken is the credential variable used for github.com writes.
	// OPEN_CHAT_GITHUB_POST_TOKEN is the loop's historical name and stays
	// accepted so an existing deployment keeps working unchanged.
	EnvGitHubToken     = "OPEN_CHAT_GITHUB_TOKEN"
	EnvGitHubPostToken = "OPEN_CHAT_GITHUB_POST_TOKEN"
)

// Forge describes one git forge.
type Forge struct {
	// Provider is ProviderForgejo or ProviderGitHub.
	Provider string
	// WebBase is the browsable base, without a trailing slash.
	WebBase string
	// APIBase is the REST base (Forgejo: `<host>/api/v1`, GitHub:
	// `https://api.github.com`), without a trailing slash.
	APIBase string
	// AuthScheme is the value prefixed to the token in the Authorization
	// header. Forgejo accepts `token`, GitHub requires `Bearer`.
	AuthScheme string
	// Accept is the Accept header the API expects.
	Accept string
	// TokenEnv is the variable that carries the credential for this forge.
	TokenEnv string
}

// Reference is a resolved repository/ticket reference.
type Reference struct {
	// Provider is the forge the reference resolves to.
	Provider string
	// Owner and Repo identify the repository (`owner/name`).
	Owner string
	Repo  string
	// Number is the ticket number, 0 when the reference carries none.
	Number int
	// Forge is the forge for Provider.
	Forge Forge
}

// Slug returns `owner/name`, or the bare repository when no owner is known.
func (r Reference) Slug() string {
	if r.Owner == "" {
		return r.Repo
	}
	if r.Repo == "" {
		return r.Owner
	}
	return r.Owner + "/" + r.Repo
}

// IssueURL is the browsable ticket URL.
func (r Reference) IssueURL() string {
	if r.Repo == "" || r.Number <= 0 {
		return ""
	}
	return r.Forge.WebBase + "/" + r.Slug() + "/issues/" + strconv.Itoa(r.Number)
}

// IssueAPIEndpoint is the REST endpoint of the ticket.
func (r Reference) IssueAPIEndpoint() string {
	if r.Repo == "" || r.Number <= 0 {
		return ""
	}
	return r.Forge.APIBase + "/repos/" + r.Slug() + "/issues/" + strconv.Itoa(r.Number)
}

// IssueCommentEndpoint is the REST endpoint that accepts a ticket comment.
func (r Reference) IssueCommentEndpoint() string {
	if endpoint := r.IssueAPIEndpoint(); endpoint != "" {
		return endpoint + "/comments"
	}
	return ""
}

// For resolves the forge for a provider name (`forgejo`/`github`, anything else
// falls back to GitHub).
func For(provider string) Forge {
	if strings.EqualFold(strings.TrimSpace(provider), ProviderForgejo) {
		return Forgejo()
	}
	return GitHub()
}

// Forgejo is the git.msgmate.io forge description, honouring the overrides.
func Forgejo() Forge {
	web := envBase(EnvForgejoBaseURL, defaultForgejoWebBase)
	api := envBase(EnvForgejoAPIBase, defaultForgejoAPIBase)
	return Forge{
		Provider:   ProviderForgejo,
		WebBase:    web,
		APIBase:    api,
		AuthScheme: "token",
		Accept:     "application/json",
		TokenEnv:   EnvForgejoToken,
	}
}

// GitHub is the github.com forge description, honouring the overrides.
func GitHub() Forge {
	return Forge{
		Provider:   ProviderGitHub,
		WebBase:    defaultGitHubWebBase,
		APIBase:    envBase(EnvGitHubAPIBase, defaultGitHubAPIBase),
		AuthScheme: "Bearer",
		Accept:     "application/vnd.github+json",
		TokenEnv:   EnvGitHubToken,
	}
}

// TokenEnvVars lists the credential variables to try for a forge, in order. The
// historical GitHub post-token name is kept as the last fallback so a
// deployment that only sets it behaves exactly as before.
func TokenEnvVars(provider string) []string {
	if strings.EqualFold(strings.TrimSpace(provider), ProviderForgejo) {
		return []string{EnvForgejoToken}
	}
	return []string{EnvGitHubToken, EnvGitHubPostToken}
}

// Resolve maps a repository reference (`owner/name` or a full URL) plus an
// optional ticket number to a Reference. hostHint is used for split-forge
// deployments: pass the server host (for example from `github.server_url`) when
// it is known, empty otherwise.
func Resolve(repo string, number int, hostHint string) Reference {
	owner, name, host, parsedNumber := splitRepoRef(repo)
	if number <= 0 {
		number = parsedNumber
	}
	forge := forgeForHost(host)
	if forge == nil {
		forge = forgeForOwner(owner)
	}
	if forge == nil && hostHint != "" {
		if h := forgeForHost(hostHint); h != nil {
			forge = h
		}
	}
	if forge == nil {
		forge = forgeForOwner(owner)
	}
	if forge == nil {
		g := GitHub()
		forge = &g
	}
	return Reference{
		Provider: forge.Provider,
		Owner:    owner,
		Repo:     name,
		Number:   number,
		Forge:    *forge,
	}
}

// ResolveURL resolves a full repository or ticket URL to a Reference.
func ResolveURL(raw string) Reference {
	return Resolve(raw, 0, "")
}

func forgeForHost(host string) *Forge {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return nil
	}
	if i := strings.Index(host, ":"); i >= 0 {
		host = host[:i]
	}
	forgejoHost := hostOf(envBase(EnvForgejoBaseURL, defaultForgejoWebBase))
	apiForgejoHost := hostOf(envBase(EnvForgejoAPIBase, defaultForgejoAPIBase))
	switch host {
	case forgejoHost, apiForgejoHost:
		f := Forgejo()
		return &f
	case "github.com", "api.github.com", "www.github.com":
		f := GitHub()
		return &f
	}
	return nil
}

func forgeForOwner(owner string) *Forge {
	owners := envBase(EnvForgejoOwners, defaultForgejoOwners)
	owner = strings.TrimSpace(owner)
	if owner == "" {
		g := GitHub()
		return &g
	}
	for _, candidate := range strings.Split(owners, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if strings.EqualFold(candidate, owner) {
			f := Forgejo()
			return &f
		}
	}
	return nil
}

// splitRepoRef extracts owner, repository, host and ticket number from
// `owner/name`, a repository/ticket URL or the Forgejo (`/api/v1/repos/...`)
// and GitHub (`/repos/...`) REST shapes of both.
func splitRepoRef(raw string) (owner, name, host string, number int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", 0
	}
	if !strings.Contains(trimmed, "://") {
		// Bare `owner/name`, `owner/name/issues/1` or `name` forms.
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		switch len(parts) {
		case 1:
			return "", parts[0], "", 0
		case 2:
			return parts[0], parts[1], "", 0
		default:
			return parts[0], parts[1], "", issueNumberFromPath(parts[2:])
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return "", "", "", 0
	}
	host = parsed.Hostname()
	path := strings.Trim(parsed.EscapedPath(), "/")
	// Forgejo REST: /api/v1/repos/{owner}/{repo}[/issues/{n}]
	path = strings.TrimPrefix(path, "api/v1/")
	// GitHub REST: /repos/{owner}/{repo}[/issues/{n}]
	path = strings.TrimPrefix(path, "repos/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return "", "", host, 0
	}
	return parts[0], parts[1], host, issueNumberFromPath(parts[2:])
}

// issueNumberFromPath returns the ticket number of the `/issues/{n}` (or
// `/pulls/{n}`) tail of a path, 0 when the path carries none.
func issueNumberFromPath(rest []string) int {
	for i := 0; i+1 < len(rest); i++ {
		if rest[i] != "issues" && rest[i] != "pulls" {
			continue
		}
		n, err := strconv.Atoi(rest[i+1])
		if err != nil || n <= 0 {
			return 0
		}
		return n
	}
	return 0
}

func hostOf(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

func envLookup(key string) string { return os.Getenv(key) }

func envBase(key, fallback string) string {
	if value := strings.TrimRight(strings.TrimSpace(envLookup(key)), "/"); value != "" {
		return value
	}
	return fallback
}
