package bots

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"backend/githublinks"
)

// This file makes the tracker-facing HTTP calls of the post-interaction hooks
// work against every tracker the fleet uses (ci#1207): the public GitHub API and
// the self-hosted Forgejo instance at git.msgmate.io that carries the
// open-chat-go-ci tracker. Only the derived endpoint, the accepted media type
// and the credential differ between the two; everything else is shared, so the
// automatic development loop keeps working when a ticket lives on the
// self-hosted tracker instead of on GitHub.

const (
	// postForgejoTokenEnv optionally carries a dedicated credential for the
	// self-hosted tracker. When it is unset the GitHub post token is reused,
	// which is what a fleet whose single bot token is scoped to both forges
	// needs, so the loop keeps working without any new secret.
	postForgejoTokenEnv = "OPEN_CHAT_FORGEJO_POST_TOKEN"
	// gitHubAcceptHeader is the GitHub REST media type.
	gitHubAcceptHeader = "application/vnd.github+json"
	// forgejoAcceptHeader is the plain media type the Forgejo/Gitea REST API
	// documents for its JSON reads.
	forgejoAcceptHeader = "application/json"
)

// trackerAPIBaseOfReference returns the REST base of the tracker that owns an
// issue/pull reference, falling back to fallback (and then to the public GitHub
// API) when the reference carries no recognizable host.
func trackerAPIBaseOfReference(reference, fallback string) string {
	if base := githublinks.APIBase(strings.TrimSpace(reference)); base != "" {
		return base
	}
	if base := strings.TrimSuffix(strings.TrimSpace(fallback), "/"); base != "" {
		return base
	}
	return githublinks.DefaultAPIBase
}

// trackerAPIBaseOfCommentAction is the REST base of the tracker a
// github_issue_comment action targets: the host of its `issue_url` wins, then
// the configured GitHub API override, then the public GitHub API.
func trackerAPIBaseOfCommentAction(action postActionGithubComment) string {
	if action.Issue != nil {
		return trackerAPIBaseOfReference(*action.Issue, planImplementationGitHubAPIBase())
	}
	return trackerAPIBaseOfReference("", planImplementationGitHubAPIBase())
}

// trackerAPIBaseOfPlanAction is the REST base of the tracker a
// plan_auto_implement action targets.
func trackerAPIBaseOfPlanAction(action postActionPlanAutoImplement) string {
	if action.Issue != nil {
		return trackerAPIBaseOfReference(*action.Issue, planImplementationGitHubAPIBase())
	}
	return trackerAPIBaseOfReference("", planImplementationGitHubAPIBase())
}

// trackerAPIBaseOfReviewAction is the REST base of the tracker a
// github_pull_request_review action targets.
func trackerAPIBaseOfReviewAction(action postActionPullRequestReview) string {
	if action.Pull != nil {
		return trackerAPIBaseOfReference(*action.Pull, planImplementationGitHubAPIBase())
	}
	return trackerAPIBaseOfReference("", planImplementationGitHubAPIBase())
}

// trackerAcceptHeader is the media type the tracker behind apiBase answers with:
// the vendor type for GitHub, plain JSON for Forgejo/Gitea.
func trackerAcceptHeader(apiBase string) string {
	if githublinks.IsGitHubAPIBase(apiBase) {
		return gitHubAcceptHeader
	}
	return forgejoAcceptHeader
}

// trackerPostToken resolves the credential used to talk to the tracker behind
// apiBase. The self-hosted tracker prefers its own `OPEN_CHAT_FORGEJO_POST_TOKEN`
// and falls back to the GitHub post token.
func trackerPostToken(apiBase string) string {
	if !githublinks.IsGitHubAPIBase(apiBase) {
		if token := strings.TrimSpace(os.Getenv(postForgejoTokenEnv)); token != "" {
			return token
		}
	}
	return strings.TrimSpace(os.Getenv(postGithubTokenEnv))
}

// trackerTokenMissingError reports the credential that a tracker call needs, so
// an operator sees which variable to set for the tracker the action targets.
func trackerTokenMissingError(apiBase string) error {
	if githublinks.IsGitHubAPIBase(apiBase) {
		return fmt.Errorf("%s is not configured; skipping the tracker post action", postGithubTokenEnv)
	}
	return fmt.Errorf("%s (or %s) is not configured; skipping the tracker post action",
		postForgejoTokenEnv, postGithubTokenEnv)
}

// applyTrackerRequestHeaders sets the credential and content-negotiation headers
// of a tracker REST request. `withBody` adds the JSON content type. The tracker
// is derived from the request URL, so callers only pass what they already know.
func applyTrackerRequestHeaders(req *http.Request, token string, withBody bool) {
	if req == nil {
		return
	}
	apiBase := ""
	if req.URL != nil {
		apiBase = req.URL.String()
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", trackerAcceptHeader(apiBase))
	if withBody {
		req.Header.Set("Content-Type", "application/json")
	}
}
