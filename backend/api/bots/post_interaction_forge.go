package bots

import (
	"os"
	"strings"

	"backend/githublinks"
)

// This file makes the post-interaction executor forge-aware (ci#1207).
//
// The automatic development loop of the CI forge talks to git.msgmate.io (a
// Forgejo instance) while the public mirror lives on github.com. The executor
// historically hardcoded the GitHub API host and the `Bearer` auth scheme, so a
// deployment whose tickets live on the Forgejo instance derived no target
// endpoint at all ("no github target endpoint could be derived from the post
// action") and the loop's reports, plans and reviews were never posted. Every
// endpoint and header now resolves through the forge (githublinks.ForgeFromEnv):
//
//	github  - api.github.com,   Authorization: Bearer <pat>
//	forgejo - <base>/api/v1,    Authorization: token <pat>
//
// The historic `OPEN_CHAT_GITHUB_POST_TOKEN` keeps priority so existing GitHub
// deployments are unchanged; a Forgejo CI deployment pins `OPEN_CHAT_GIT_TOKEN`
// instead.

const (
	// postForgeTokenEnv holds the tracker token of the git integration (the
	// Forgejo CI forge). It is only consulted when the GitHub post token is
	// unset.
	postForgeTokenEnv = "OPEN_CHAT_GIT_TOKEN"
)

// postInteractionForge resolves the forge the post actions must talk to.
func postInteractionForge() githublinks.Forge { return githublinks.ForgeFromEnv() }

// postInteractionToken resolves the tracker token from the environment: the
// historic GitHub post token first, then the forge token of the git integration.
func postInteractionToken() string {
	for _, key := range []string{postGithubTokenEnv, postForgeTokenEnv} {
		if token := strings.TrimSpace(os.Getenv(key)); token != "" {
			return token
		}
	}
	return ""
}

// postInteractionAuthHeader renders the Authorization header value the resolved
// forge expects for the token (`Bearer` on GitHub, `token` on Forgejo).
func postInteractionAuthHeader(token string) string {
	return postInteractionForge().AuthorizationHeader(token)
}

// postInteractionAPIBase is the API base used to derive an endpoint when the
// caller passed none: the configured forge's REST base.
func postInteractionAPIBase() string { return postInteractionForge().APIBase }
