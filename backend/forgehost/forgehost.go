// Package forgehost resolves which git forge the automatic development loop
// talks to: public GitHub by default, or a self-hosted Gitea/Forgejo such as
// git.msgmate.io (ci#1207).
//
// The monorepo itself already lives on Forgejo and mirrors to GitHub, so the
// agents (plan bot, coder, review bot, development lead) have to be able to
// read tickets, post comments, open pull requests and reach the forge from
// inside a sandbox. Everything that hardcoded `github.com` / `api.github.com`
// asks this package instead, so one deployment config moves the whole loop.
package forgehost

import (
	"net/url"
	"os"
	"strings"
)

const (
	// GitHubHost and GitHubAPIHost are the public GitHub endpoints. They stay the
	// default so a stock deployment behaves exactly as before.
	GitHubHost = "github.com"
	// GitHubAPIHost is the public GitHub REST API host.
	GitHubAPIHost = "api.github.com"
	// GitHubAPIBase is the public GitHub REST API base URL.
	GitHubAPIBase = "https://api.github.com"

	// APIBaseEnv points the loop at a self-hosted forge REST API, eg
	// `https://git.msgmate.io/api/v1` for Forgejo.
	APIBaseEnv = "OPEN_CHAT_FORGE_API_BASE"
	// WebHostEnv pins the human web host of the forge when it cannot be derived
	// from APIBaseEnv (an API served from a different host, eg `api.` prefix).
	WebHostEnv = "OPEN_CHAT_FORGE_WEB_HOST"
	// legacyAPIBaseEnv is the pre-ci#1207 knob the post-interaction and plan
	// flows already honoured; it keeps those deployments working.
	legacyAPIBaseEnv = "OPEN_CHAT_GITHUB_API_BASE"
)

// TokenEnvNames is the fallback order for a forge token: the coder's post-action
// PAT first (public GitHub and, on git.msgmate.io, the same deployment secret),
// then the sandbox-exported GitHub tokens, then the self-hosted Gitea/Forgejo
// names so a Forgejo-only deployment needs no GitHub PAT (ci#1207).
var TokenEnvNames = []string{
	"OPEN_CHAT_GITHUB_POST_TOKEN",
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"OPEN_CHAT_FORGE_TOKEN",
	"GITEA_TOKEN",
}

// TokenFromEnv returns the first non-empty forge token from TokenEnvNames.
func TokenFromEnv() string {
	for _, key := range TokenEnvNames {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

// CLIHostEnv returns the vipers a `gh`/`tea` CLI inside a sandbox needs so it
// talks to the configured forge instead of public GitHub: GH_HOST for gh and
// GITEA_HOST for tea. It is empty for the public GitHub default.
func CLIHostEnv() map[string]string {
	if !SelfHosted() {
		return nil
	}
	host := WebHost()
	if host == "" {
		return nil
	}
	return map[string]string{"GH_HOST": host, "GITEA_HOST": host}
}

// APIBase returns the REST API base URL of the configured forge, without a
// trailing slash. An unset configuration resolves to public GitHub.
func APIBase() string {
	for _, key := range []string{APIBaseEnv, legacyAPIBaseEnv} {
		if value := strings.TrimRight(strings.TrimSpace(os.Getenv(key)), "/"); value != "" {
			return value
		}
	}
	return GitHubAPIBase
}

// APIHost returns the hostname of APIBase() (never empty).
func APIHost() string {
	if host := hostOf(APIBase()); host != "" {
		return host
	}
	return GitHubAPIHost
}

// WebHost returns the hostname of the forge web UI. It follows WebHostEnv when
// set, otherwise it is derived from APIBase() by dropping a leading `api.`
// label (Gitea/Forgejo serve the API on the web host, GitHub on a subdomain).
func WebHost() string {
	if host := hostOf(strings.TrimSpace(os.Getenv(WebHostEnv))); host != "" {
		return host
	}
	host := APIHost()
	if strings.EqualFold(host, GitHubAPIHost) {
		return GitHubHost
	}
	if trimmed := strings.TrimPrefix(host, "api."); trimmed != "" {
		return trimmed
	}
	return host
}

// SelfHosted reports whether the configuration points away from public GitHub.
func SelfHosted() bool {
	return !strings.EqualFold(APIHost(), GitHubAPIHost) || !strings.EqualFold(WebHost(), GitHubHost)
}

// Hosts returns the forge hostnames a sandbox must be able to reach, API host
// first. It is empty for the public GitHub default, whose hosts every sandbox
// already allows.
func Hosts() []string {
	if !SelfHosted() {
		return nil
	}
	hosts := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, host := range []string{APIHost(), WebHost()} {
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		hosts = append(hosts, host)
	}
	return hosts
}

// AppendHosts returns existing plus every configured forge host that is not
// already present, preserving order and never mutating existing. It is the hook
// the sandbox egress allowlists use, so a self-hosted forge is reachable without
// dropping the GitHub defaults (the mirror still needs them).
func AppendHosts(existing []string, forgeHosts ...string) []string {
	out := append([]string(nil), existing...)
	seen := make(map[string]struct{}, len(out)+len(forgeHosts))
	for _, host := range out {
		seen[strings.ToLower(strings.TrimSpace(host))] = struct{}{}
	}
	for _, host := range append(append([]string(nil), forgeHosts...), Hosts()...) {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	return out
}

// hostOf extracts the hostname of a URL, returning "" when raw carries none.
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}
