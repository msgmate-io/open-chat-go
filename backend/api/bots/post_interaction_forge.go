package bots

import (
	"net/http"
	"os"
	"strings"

	"backend/gitforge"
)

// This file makes the post-interaction loop forge-agnostic (ci#1207). The loop
// has to drive the automatic development on the Forgejo tracker at
// git.msgmate.io/msgmate-io/open-chat-go-ci exactly the way it drives the GitHub
// mirror: the same plan comment, issue-title lookup and implementation dispatch,
// just against the forge the ticket actually lives on. backend/gitforge decides
// which forge that is; this file only applies the decision (endpoints, auth
// scheme and the credential variable to read).

// postActionForge resolves the forge of a post action. An explicit `provider`
// on the action wins; otherwise the issue URL / repository slug decides, so the
// ci.msgmate.io deployment routes `msgmate-io/open-chat-go-ci` to Forgejo and a
// GitHub mirror reference to github.com.
func postActionForge(provider, repo string, issue *string, number int) gitforge.Forge {
	if explicit := strings.TrimSpace(provider); explicit != "" {
		return gitforge.For(explicit)
	}
	ref := ""
	if issue != nil {
		ref = strings.TrimSpace(*issue)
	}
	if ref == "" {
		ref = strings.TrimSpace(repo)
	}
	return gitforge.Resolve(ref, number, "").Forge
}

// forgeToken resolves the credential for a forge from the process environment.
// It returns the token and the variable name it came from so a missing
// credential names exactly what an operator has to set. Forgejo and GitHub
// credentials are never crossed: a Forgejo action only ever reads
// OPEN_CHAT_GIT_FORGEJO_TOKEN, a GitHub action keeps the historical
// OPEN_CHAT_GITHUB_POST_TOKEN fallback.
func forgeToken(forge gitforge.Forge) (string, string) {
	candidates := gitforge.TokenEnvVars(forge.Provider)
	for _, name := range candidates {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token, name
		}
	}
	return "", candidates[0]
}

// applyForgeAuth sets the forge's authentication and content headers on req.
func applyForgeAuth(req *http.Request, forge gitforge.Forge, token string) {
	if scheme := forge.AuthScheme; scheme != "" {
		req.Header.Set("Authorization", scheme+" "+token)
	} else {
		req.Header.Set("Authorization", token)
	}
	accept := forge.Accept
	if accept == "" {
		accept = "application/json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Content-Type", "application/json")
}

// postActionIssueURL is the browsable ticket URL of a post action: the explicit
// `issue_url` when the dispatching integration carries one, otherwise the URL
// derived from the repository slug and number on the action's own forge.
func postActionIssueURL(provider, repo string, issue *string, number int) string {
	if issue != nil {
		if explicit := strings.TrimSpace(*issue); explicit != "" {
			if human := humanIssueURL(explicit); human != "" {
				return human
			}
		}
	}
	forge := postActionForge(provider, repo, nil, number)
	ref := gitforge.Resolve(strings.TrimSpace(repo), number, "")
	ref.Forge = forge
	return ref.IssueURL()
}

// humanIssueURL renders the browsable form of an API ticket URL, keeping a URL
// that already is browsable untouched.
func humanIssueURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	ref := gitforge.ResolveURL(raw)
	if ref.Repo != "" && ref.Number > 0 {
		return ref.IssueURL()
	}
	return raw
}
