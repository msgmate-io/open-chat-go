package githublinks

import (
	"os"
	"strings"
)

const (
	// EnvGitForgejoToken is the server-side credential used against the
	// self-hosted forge (git.msgmate.io). ci#1207: the automatic development
	// loop now reads/writes tickets on Forgejo, so it must not reuse the
	// GitHub PAT for that host - a github.com token is rejected there and,
	// worse, would leak a GitHub credential to another host.
	EnvGitForgejoToken = "OPEN_CHAT_GIT_FORGEJO_TOKEN"
	// EnvGitHubPostToken is the legacy GitHub-only credential. It stays the
	// first candidate for github.com repositories so existing deployments keep
	// working unchanged.
	EnvGitHubPostToken = "OPEN_CHAT_GITHUB_POST_TOKEN"
)

// forgejoTokenEnvs lists the candidates for repositories hosted on the
// self-hosted forge, most specific first. Deliberately no GitHub variable is a
// candidate here: the split-forge deployment must never send its github.com
// PAT to git.msgmate.io.
var forgejoTokenEnvs = []string{EnvGitForgejoToken, "FORGEJO_TOKEN", "GITEA_TOKEN"}

// githubTokenEnvs lists the candidates for github.com repositories.
var githubTokenEnvs = []string{EnvGitHubPostToken, "GITHUB_TOKEN", "GH_TOKEN"}

// TokenEnvForProvider returns the credential environment variables (most
// specific first) to try for a forge flavour, as reported by
// ProviderForRepo/Provider. The returned slice is a copy so callers cannot
// mutate the package defaults.
func TokenEnvForProvider(provider string) []string {
	if ProviderForgejoFor(provider) {
		return append([]string(nil), forgejoTokenEnvs...)
	}
	return append([]string(nil), githubTokenEnvs...)
}

// TokenEnvForRepo returns the credential environment variables to try for one
// repository reference such as "msgmate-io/open-chat-go-ci" or
// "open-chat/open-chat-go", resolved through the same owner/host routing that
// picks the REST base for that repository.
func TokenEnvForRepo(repo string) []string {
	return TokenEnvForProvider(ProviderForRepo(repo))
}

// AuthSchemeForProvider returns the Authorization scheme a forge expects in
// front of a personal access token. GitHub wants `Bearer`; Gitea/Forgejo wants
// the historical `token` prefix. Sending the wrong scheme does not fail loudly -
// the forge answers 401 and the development loop silently drops the comment - so
// the scheme is resolved next to the credential instead of being hardcoded per
// call site (ci#1207).
func AuthSchemeForProvider(provider string) string {
	if ProviderForgejoFor(provider) {
		return "token"
	}
	return "Bearer"
}

// AuthSchemeForRepo resolves the Authorization scheme for one repository
// reference, mirroring TokenForRepo: github.com keeps `Bearer`, a repository
// served by the self-hosted forge gets `token`.
func AuthSchemeForRepo(repo string) string {
	return AuthSchemeForProvider(ProviderForRepo(repo))
}

// AuthSchemeForEndpoint resolves the scheme for one REST endpoint, so a tracker
// call that only carries a URL (the post actions, review submission) still sends
// the header its host accepts.
func AuthSchemeForEndpoint(endpoint string) string {
	return AuthSchemeForProvider(ProviderForEndpoint(endpoint))
}

// AuthorizationHeader renders the complete header value for a token resolved
// through TokenForRepo, e.g. "Bearer <pat>" for github.com and "token <pat>" for
// git.msgmate.io. It returns "" when no token is configured, which callers treat
// as "post anonymously or skip".
func AuthorizationHeader(repo, token string) string {
	if strings.TrimSpace(token) == "" {
		return ""
	}
	return AuthSchemeForRepo(repo) + " " + strings.TrimSpace(token)
}

// AuthorizationHeaderForEndpoint renders the header value for one REST endpoint,
// so a call site that only knows the URL it is about to hit (the PR client, the
// PR edit tool) still sends the scheme its host accepts. Empty token renders "".
func AuthorizationHeaderForEndpoint(endpoint, token string) string {
	if strings.TrimSpace(token) == "" {
		return ""
	}
	return AuthSchemeForEndpoint(endpoint) + " " + strings.TrimSpace(token)
}

// TokenForRepo returns the first non-empty credential configured for the forge
// that hosts repo, together with the environment variable it came from. An
// empty token means "not configured"; callers must treat that as "post
// anonymously or skip", never as "try the other forge's token".
func TokenForRepo(repo string) (token string, envName string) {
	for _, key := range TokenEnvForRepo(repo) {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value, key
		}
	}
	return "", ""
}
