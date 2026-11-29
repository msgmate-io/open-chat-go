// Package gitforge resolves the git forge a deployment operates against
// (ci#1207).
//
// The open-chat development loop is forge-agnostic in design but was
// hardcoded to public GitHub: every post-interaction write (issue comment, PR
// review), the issue-title lookup that gates the ci#1028 autonomous dispatch
// and the typed PR tools built their endpoints from `https://api.github.com`
// and authenticated with `Authorization: Bearer <token>`.
//
// The ci.msgmate.io deployment runs the same loop against the self-hosted
// Forgejo at git.msgmate.io, whose REST API lives under `/api/v1` and expects
// the `token` auth scheme. Without this indirection every automatic
// development turn on an open-chat-go-ci issue failed on the first write, so
// the loop could not continue.
//
// The package resolves a Forge from two explicit settings, so nothing here has
// to guess:
//
//	OPEN_CHAT_GIT_PROVIDER   github (default) | forgejo (alias gitea)
//	OPEN_CHAT_GIT_BASE_URL   web root, eg https://git.msgmate.io
package gitforge

import (
	"net/http"
	"os"
	"strings"
)

const (
	// ProviderGitHub is the public GitHub REST API.
	ProviderGitHub = "github"
	// ProviderForgejo is a self-hosted Forgejo (or Gitea) instance.
	ProviderForgejo = "forgejo"

	// EnvProvider selects the forge provider; empty means github.
	EnvProvider = "OPEN_CHAT_GIT_PROVIDER"
	// EnvBaseURL is the browser-facing root of a self-hosted forge, eg
	// https://git.msgmate.io. It is ignored for github.
	EnvBaseURL = "OPEN_CHAT_GIT_BASE_URL"

	// DefaultGitHubAPIBase is the public GitHub REST root.
	DefaultGitHubAPIBase = "https://api.github.com"
	// DefaultGitHubWebBase is the browser-facing GitHub root.
	DefaultGitHubWebBase = "https://github.com"
	// DefaultForgejoBaseURL is the deployment default for ProviderForgejo when
	// OPEN_CHAT_GIT_BASE_URL is unset: the instance the ci.msgmate.io
	// development loop runs against.
	DefaultForgejoBaseURL = "https://git.msgmate.io"

	// ForgejoAPIBasePath is appended to the Forgejo web root to reach its REST
	// API (GitHub has a separate api. host instead).
	ForgejoAPIBasePath = "/api/v1"
	// ForgejoAuthScheme is the Authorization scheme Forgejo expects
	// (`token <token>`); GitHub uses `Bearer`.
	ForgejoAuthScheme = "token"
	// githubAuthScheme is the Authorization scheme public GitHub expects.
	githubAuthScheme = "Bearer"
)

// Forge is one resolved git forge. The zero value is public GitHub, so callers
// that never set the environment keep working unchanged.
type Forge struct {
	// Provider is ProviderGitHub or ProviderForgejo.
	Provider string
	// BaseURL is the browser-facing root (empty for github, which uses
	// DefaultGitHubWebBase).
	BaseURL string
}

// Resolve normalizes an explicit provider/base URL pair into a Forge. Unknown
// providers fall back to github rather than failing, so a typo degrades to the
// previous behaviour instead of silently disabling the loop.
func Resolve(provider, baseURL string) Forge {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	switch normalized {
	case "", ProviderGitHub, "gh", "github.com":
		return Forge{Provider: ProviderGitHub}
	case ProviderForgejo, "gitea", "codeberg":
		base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if base == "" {
			base = DefaultForgejoBaseURL
		}
		// A base that already carries the API path is accepted as-is so an
		// operator who pasted the API URL is not punished for it.
		base = strings.TrimSuffix(base, ForgejoAPIBasePath)
		return Forge{Provider: ProviderForgejo, BaseURL: base}
	default:
		return Forge{Provider: ProviderGitHub}
	}
}

// Current resolves the forge from the process environment.
func Current() Forge {
	return Resolve(os.Getenv(EnvProvider), os.Getenv(EnvBaseURL))
}

// IsForgejo reports whether the forge is a self-hosted Forgejo instance.
func (f Forge) IsForgejo() bool {
	return f.Provider == ProviderForgejo
}

// WebBase is the browser-facing root of the forge (the host humans click).
func (f Forge) WebBase() string {
	if f.IsForgejo() {
		if base := strings.TrimRight(strings.TrimSpace(f.BaseURL), "/"); base != "" {
			return base
		}
		return DefaultForgejoBaseURL
	}
	if base := strings.TrimRight(strings.TrimSpace(f.BaseURL), "/"); base != "" {
		return base
	}
	return DefaultGitHubWebBase
}

// APIBase is the REST root of the forge. A non-empty override wins unchanged,
// which is how tests point the loop at a local stub server.
func (f Forge) APIBase(override string) string {
	if base := strings.TrimRight(strings.TrimSpace(override), "/"); base != "" {
		return base
	}
	if f.IsForgejo() {
		return f.WebBase() + ForgejoAPIBasePath
	}
	return DefaultGitHubAPIBase
}

// AuthScheme is the Authorization scheme the forge's REST API accepts.
func (f Forge) AuthScheme() string {
	if f.IsForgejo() {
		return ForgejoAuthScheme
	}
	return githubAuthScheme
}

// Authorize sets the forge-specific Authorization header on req. An empty token
// or a nil request is a no-op, so callers keep their own "no token" handling.
// The token value is never logged or echoed.
func (f Forge) Authorize(req *http.Request, token string) {
	token = strings.TrimSpace(token)
	if req == nil || token == "" {
		return
	}
	req.Header.Set("Authorization", f.AuthScheme()+" "+token)
}
