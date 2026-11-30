package forge

import (
	"strings"
)

// This file maps the issue/pull URLs carried by dispatch payloads onto the
// target forge's REST endpoints. The development loop's dispatches already
// carry a `pull_url`/`issue_url` (the URL a human clicked or a webhook
// delivered), and after the ci tracker moved to git.msgmate.io those URLs point
// at Forgejo, where the endpoint has to be rebased onto
// https://git.msgmate.io/api/v1 instead of the public GitHub API host.

// IssueNumberFromURL extracts the issue or pull request number of a forge web
// or API URL (/issues/{n}, /pulls/{n}, /pull/{n}). It returns 0 when the value
// does not identify a single issue or pull request.
func IssueNumberFromURL(raw string) int {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0
	}
	for _, marker := range []string{"/issues/", "/pulls/", "/pull/"} {
		idx := strings.Index(value, marker)
		if idx < 0 {
			continue
		}
		number := 0
		for _, r := range strings.TrimPrefix(value[idx+len(marker):], "/") {
			if r < '0' || r > '9' {
				break
			}
			number = number*10 + int(r-'0')
		}
		if number != 0 {
			return number
		}
	}
	return 0
}

// CommentEndpointForIssueURL maps an issue URL (web or API form, on any
// supported forge) onto this target's issue-comment endpoint
// (<api>/repos/{owner}/{repo}/issues/{n}/comments). It returns "" when the URL
// carries no repository or no issue number, so a caller can fall back to the
// legacy behaviour instead of posting to a guessed endpoint.
func (t Target) CommentEndpointForIssueURL(raw string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	return t.IssueCommentURL(RepoFromURL(trimmed), IssueNumberFromURL(trimmed))
}

// ReviewEndpointForPullURL maps a pull request URL (web or API form, on any
// supported forge) onto this target's pull-review endpoint
// (<api>/repos/{owner}/{repo}/pulls/{n}/reviews).
func (t Target) ReviewEndpointForPullURL(raw string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	return t.PullReviewURL(RepoFromURL(trimmed), IssueNumberFromURL(trimmed))
}

// AcceptHeader is the media type the forge's REST API expects. GitHub wants its
// versioned vendor type, Forgejo (Gitea-compatible) the plain JSON type; it
// answers the GitHub vendor type too, but the plain type is what its own
// clients send and it keeps the request readable in logs.
func (t Target) AcceptHeader() string {
	if t.Kind == KindForgejo {
		return "application/json"
	}
	return "application/vnd.github+json"
}
