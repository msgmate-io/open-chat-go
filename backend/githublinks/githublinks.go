// Package githublinks normalizes forge URLs that are relayed to humans.
//
// The helpers used to know only api.github.com. The ci tickets of this project
// live on the self-hosted forge at git.msgmate.io, so the normalisation now
// delegates to package forgehost, which resolves the forge of a link (GitHub or
// Forgejo/Gitea) and renders its browsable spelling (ci#1207). The GitHub
// behaviour is unchanged, so every existing caller keeps its previous output.
package githublinks

import "backend/forgehost"

// HumanURL converts a forge REST API URL into the equivalent human-browsable web
// URL, so links relayed inside chat messages, coding-agent trigger messages and
// notifications are clickable in the chat UI.
//
//	https://api.github.com/repos/{owner}/{repo}/issues/{n}
//	  => https://github.com/{owner}/{repo}/issues/{n}
//	https://git.msgmate.io/api/v1/repos/{owner}/{repo}/issues/{n}
//	  => https://git.msgmate.io/{owner}/{repo}/issues/{n}
//
// Values that are not forge API URLs (already human URLs, empty strings,
// unrelated URLs) are returned trimmed and otherwise unchanged, so the helper is
// safe to apply unconditionally.
func HumanURL(raw string) string { return forgehost.HumanURL(raw) }

// IssueAPIURL maps an issue reference (REST API URL or web URL of either forge)
// onto the REST endpoint of the issue itself. The boolean is false when the
// value does not identify a single issue.
func IssueAPIURL(raw string) (string, bool) { return forgehost.IssueAPIURL(raw) }

// PullAPIURL maps a pull request reference (REST API URL or web URL of either
// forge) onto the REST endpoint of the pull request itself.
func PullAPIURL(raw string) (string, bool) { return forgehost.PullAPIURL(raw) }

// RepoFromURL extracts the "owner/name" repository slug from a forge URL.
func RepoFromURL(raw string) string { return forgehost.RepoFromURL(raw) }
