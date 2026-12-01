// Package devloop renders the prompt fragments that keep the automatic
// development loop (ci.msgmate.io) working on the git forge the deployment is
// configured with.
package devloop

import (
	"fmt"
	"strings"

	"backend/githublinks"
)

// ForgePlaybook renders the forge routing block that a dispatched development
// agent needs when the task repository lives on the self-hosted Forgejo
// instance (git.msgmate.io). It returns "" for a repository that is served by
// github.com, which keeps those prompts byte-identical to before.
//
// ci#1207: the durable agent playbooks are written for github.com and its `gh`
// CLI, which only speaks the api.github.com REST API and therefore fails against
// Forgejo. A development agent dispatched onto git.msgmate.io kept retrying `gh
// pr create` and the automatic loop stalled, so the dispatch prompt names the
// forge that actually serves the repository, the push target, the REST base and
// the trunk the pull request has to target.
//
// ticketLine is the tracker ticket the agent serves (for example
// "msgmate-io/open-chat-go-ci#1207"); an empty string skips the tracker bullet.
func ForgePlaybook(repo, ticketLine string) string {
	slug := strings.Trim(strings.TrimSpace(repo), "/")
	if slug == "" || !githublinks.RepoOnForgejo(slug) {
		return ""
	}
	webBase := strings.TrimRight(strings.TrimSpace(githublinks.WebBaseForRepo(slug)), "/")
	apiBase := strings.TrimRight(strings.TrimSpace(githublinks.APIBaseForRepo(slug)), "/")
	host := webBase
	if host == "" {
		host = apiBase
	}

	var b strings.Builder
	b.WriteString("Forge (ci#1207):\n")
	if host != "" {
		fmt.Fprintf(&b, "- This repository is served by the self-hosted Forgejo at %s, not by github.com.\n", host)
	} else {
		b.WriteString("- This repository is served by a self-hosted Forgejo instance, not by github.com.\n")
	}
	b.WriteString("- Push the branch to this repository's own `origin` remote with plain git. Do not add\n")
	b.WriteString("  a remote, or a URL rewrite, that points at github.com.\n")
	b.WriteString("- The `gh` CLI only talks to the api.github.com REST API, so `gh pr create`,\n")
	b.WriteString("  `gh pr view` and friends fail here with an authentication or 404 error. Do not\n")
	b.WriteString("  retry them and do not give up on the pull request: `github_pr_edit` already\n")
	b.WriteString("  resolves the forge per repository, and a plain `curl` against the Forgejo REST\n")
	b.WriteString("  API below opens and updates the pull request. Keep using plain `git` for the\n")
	b.WriteString("  commits and the push.\n")
	b.WriteString("- Fastest path, from the repository root after the push:\n")
	b.WriteString("  `python3 development/scripts/forgejo_pr.py --repo <owner>/<name> --head <branch>\n")
	b.WriteString("  --title \"<title>\" --ticket <owner>/<name>#<n>` opens the pull request against\n")
	b.WriteString("  `dev`, reuses the open one for that head branch instead of opening a sibling,\n")
	b.WriteString("  and adds the standalone `Closes` line. It reads the REST base and the token\n")
	b.WriteString("  from the environment, so never pass the token on the command line.\n")
	b.WriteString("- Check for a serving pull request before you branch, so a re-dispatch continues the\n")
	b.WriteString("  branch that already carries the work instead of opening a sibling. `gh pr list`\n")
	b.WriteString("  cannot answer that here. Run the ticket preflight from the repository root:\n")
	if line := strings.TrimSpace(ticketLine); line != "" {
		fmt.Fprintf(&b, "  `development/scripts/devloop_pr_preflight.sh --ticket %s`\n", line)
	} else {
		b.WriteString("  `development/scripts/devloop_pr_preflight.sh --ticket <owner>/<repo>#<n>`\n")
	}
	b.WriteString("  It prints `ACTION=push-existing PR=<n> BRANCH=<head>` (check that branch out and\n")
	b.WriteString("  push there) or `ACTION=create-new` (open one); the last `ACTION=` line is the\n")
	b.WriteString("  decision. A preceding `ACTION=review-manual ... MERGE_INTO=<head> KEEP=#<n> ...`\n")
	b.WriteString("  block means those PRs carry files the canonical branch lacks: merge or rebase\n")
	b.WriteString("  them into that branch and push. It is not a reason to stop and wait.\n")
	b.WriteString("  For a quick lookup of just the head branch, `forgejo_pr.py`:\n")
	if line := strings.TrimSpace(ticketLine); line != "" {
		fmt.Fprintf(&b, "  `python3 development/scripts/forgejo_pr.py --repo <owner>/<name> --find %s`\n", line)
		b.WriteString("  prints the lowest matching open pull request and its branch, or exits 3 when none\n")
		b.WriteString("  serves the ticket.\n")
	} else {
		b.WriteString("  `python3 development/scripts/forgejo_pr.py --repo <owner>/<name> --find <owner>/<repo>#<n>`\n")
		b.WriteString("  prints the lowest matching open pull request and its branch, or exits 3 when none\n")
		b.WriteString("  serves the ticket.\n")
	}
	if apiBase != "" {
		fmt.Fprintf(&b, "- Forgejo REST base: %s (Gitea/Forgejo API v1, plain `application/json`).\n", apiBase)
		b.WriteString("  A pull request is `POST <base>/repos/<owner>/<name>/pulls` with `head`, `base`,\n")
		b.WriteString("  `title` and `body`; comments are `POST <base>/repos/<owner>/<name>/issues/<n>/comments`.\n")
		b.WriteString("  Send the API token as `Authorization: token $TOKEN`, read it from the environment\n")
		b.WriteString("  or the credential helper the sandbox already installed, and never echo it into\n")
		b.WriteString("  logs, files, commit messages or the chat.\n")
	}
	b.WriteString("- When no ticket was handed to you, pick the next one with\n")
	b.WriteString("  `python3 development/scripts/devloop_ticket_queue.py --live` from the code\n")
	b.WriteString("  repository root; it drops every ticket an open pull request already serves and\n")
	b.WriteString("  prints `NEXT=<owner>/<repo>#<n>` plus the preflight and pull-request commands\n")
	b.WriteString("  for that ticket. `NEXT=none` (exit 3) means the queue is empty: write that on\n")
	b.WriteString("  the tracker umbrella ticket and stop instead of inventing work.\n")
	b.WriteString("- Target trunk: `dev`. Open the pull request against `dev` (never `main`), carry only\n")
	b.WriteString("  the ordinary code-change label and never push to `dev` or `main` directly.\n")
	b.WriteString("- The pull request body needs the standalone line that closes the tracker ticket\n")
	b.WriteString("  (`Closes <owner>/<name>#<n>`), otherwise the merge gate rejects it.\n")
	b.WriteString("- Write the status back onto the ticket itself, once the pull request exists and\n")
	b.WriteString("  again whenever the state changes (pushed, waiting on CI, blocked). On this forge\n")
	b.WriteString("  the ticket usually lives in a *different* repository than the code, so append\n")
	b.WriteString("  `--comment-file <status.md>` (pass `-` as the file name to read stdin) and\n")
	b.WriteString("  `--comment-if-changed` to the `forgejo_pr.py` call above: the same status is never\n")
	b.WriteString("  repeated, and a ticket nobody updated is indistinguishable from a stalled loop.\n")
	if line := strings.TrimSpace(ticketLine); line != "" {
		fmt.Fprintf(&b, "- Tracker ticket: %s\n", line)
	}
	return b.String()
}
