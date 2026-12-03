// The forge target (ci#1207): an agent dispatched on a ticket has to know *which
// forge* it acts on before it opens a pull request, links a tracker ticket or
// asks whether the change is green.
//
// The ci.msgmate.io development loop runs on the Forgejo instance at
// git.msgmate.io and its tickets live in `msgmate-io/open-chat-go-ci` there.
// github.com only carries a mirror of the branches
// (.forgejo/workflows/mirror-main-dev-to-github.yaml), so `gh pr create`-shaped
// instructions silently address the wrong host. This file is the single place
// that derives host, tracker and CLI from a repository URL, so prompts, scripts
// and the merge signal (mergesignal.go) cannot disagree.
//
// Deliberately stdlib-only, like mergesignal.go: it has to compile in any
// checkout and must not depend on the forge client that lands separately.
package devloop

import (
	"os"
	"strings"
)

const (
	// TrackerRepo is the repository that carries the development tickets.
	TrackerRepo = "msgmate-io/open-chat-go-ci"
	// TrackerBasePath is the path prefix of that repository on any forge host.
	TrackerBasePath = "/" + TrackerRepo
	// ForgeRepoURLEnv names the repository remote the loop works on. A dispatch
	// (or a test) can point the loop at another checkout without touching code.
	ForgeRepoURLEnv = "FORGE_REPO_URL"
	// DefaultForgeRepo is the `owner/name` of DefaultForgeRepoURL, as the forge
	// API and the pull request helper spell it.
	DefaultForgeRepo = "open-chat/open-chat-go"
	// DefaultForgeRepoURL is the development repository on the forge.
	DefaultForgeRepoURL = "https://git.msgmate.io/" + DefaultForgeRepo + ".git"
)

// ForgeTarget is the resolved forge an agent has to act on.
type ForgeTarget struct {
	// Host is the forge hostname, e.g. "git.msgmate.io" or "github.com".
	Host string
	// CLIName is the command-line client that talks to this host. `gh` only
	// understands github.com; the forge is driven by `tea`.
	CLIName string
	// Signal is the merge signal for the host (which rollup decides "green").
	Signal MergeSignal
}

// DefaultTarget is the forge target of the loop's own repository.
func DefaultTarget() ForgeTarget {
	repoURL := strings.TrimSpace(os.Getenv(ForgeRepoURLEnv))
	if repoURL == "" {
		repoURL = DefaultForgeRepoURL
	}
	return TargetFor(repoURL)
}

// TargetFor resolves the forge target of a git remote URL. An unrecognised host
// keeps an empty CLIName so a caller fails closed instead of driving the wrong
// client.
func TargetFor(repoURL string) ForgeTarget {
	signal := SignalFor(repoURL)
	host := signal.Host
	cli := ""
	switch host {
	case GitHubHost:
		cli = "gh"
	case ForgejoHost:
		cli = "tea"
	}
	return ForgeTarget{Host: host, CLIName: cli, Signal: signal}
}

// known reports whether the target's host is one the loop actually runs on. Any
// other host yields empty URLs and no CLI, so nothing is invented for it.
func (t ForgeTarget) known() bool {
	return t.Host == ForgejoHost || t.Host == GitHubHost
}

// WebBase is the scheme+host prefix, empty for an unknown host so callers can
// fail closed instead of inventing a URL.
func (t ForgeTarget) WebBase() string {
	if !t.known() {
		return ""
	}
	return "https://" + t.Host
}

// TrackerIssuesURL lists the open development tickets on this target's host.
func (t ForgeTarget) TrackerIssuesURL() string {
	base := t.WebBase()
	if base == "" {
		return ""
	}
	return base + TrackerBasePath + "/issues"
}

// IssueURL is the human URL of one tracker ticket.
func (t ForgeTarget) IssueURL(number string) string {
	number = strings.TrimPrefix(strings.TrimSpace(number), "#")
	if number == "" || !isDigits(number) {
		return ""
	}
	issues := t.TrackerIssuesURL()
	if issues == "" {
		return ""
	}
	return issues + "/" + number
}

// ClosesLine is the exact line a pull request into `dev` needs for the ci#813
// tracker-link gate. It is anchored, so nothing may be prepended or appended.
func (t ForgeTarget) ClosesLine(number string) string {
	number = strings.TrimPrefix(strings.TrimSpace(number), "#")
	if number == "" || !isDigits(number) {
		return ""
	}
	return "Closes " + TrackerRepo + "#" + number
}

// HasClosesLine reports whether a pull request body carries the derived gate
// line exactly: on its own line, with no bullet, bold marker, backtick span,
// trailing text or other repository. It mirrors the `grep -Ex` match of
// development/scripts/pr-gate-tracker-link.sh, so "accepted here" and "accepted
// by the ci#813 gate" cannot drift apart.
func (t ForgeTarget) HasClosesLine(body, number string) bool {
	line := t.ClosesLine(number)
	if line == "" {
		return false
	}
	for _, got := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if got == line {
			return true
		}
	}
	return false
}

// PRBodyWithCloses derives the gate line from the ticket number instead of
// trusting hand-written prose, and appends it to a composed pull request body.
// Every hand-written variant of the line (bulleted, bolded, backticked, with
// trailing text, or naming another repository) is dropped first, so the body
// ends up with exactly one anchored `Closes <tracker>#<n>` line. An unusable
// ticket number leaves the body untouched.
func (t ForgeTarget) PRBodyWithCloses(body, number string) string {
	line := t.ClosesLine(number)
	if line == "" {
		return body
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines)+1)
	for _, l := range lines {
		if namesClosesLine(l) {
			continue
		}
		kept = append(kept, l)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	if len(kept) > 0 {
		kept = append(kept, "")
	}
	kept = append(kept, line)
	return strings.Join(kept, "\n") + "\n"
}

// namesClosesLine reports whether a body line spells a `Closes …` line in any
// hand-written form: as a bullet, wrapped in bold or backticks, with trailing
// text, or naming a repository other than the tracker.
func namesClosesLine(line string) bool {
	trimmed := strings.TrimLeft(line, " \t>*#_`-")
	trimmed = strings.TrimSpace(trimmed)
	if !strings.HasPrefix(trimmed, "Closes ") {
		return false
	}
	return strings.Contains(trimmed, "#") || strings.Contains(trimmed, "/")
}

// PRCreateCommand is the argv that opens a pull request against the integration
// trunk on this host. Returning argv keeps callers from shell-mangling it, and
// the forge form names the login explicitly so a dispatch cannot fall back to
// the github.com mirror. An unknown host yields nil.
func (t ForgeTarget) PRCreateCommand(repo, base, head string) []string {
	repo = strings.TrimSpace(repo)
	base = strings.TrimSpace(base)
	head = strings.TrimSpace(head)
	if t.CLIName == "" || base == "" || head == "" {
		return nil
	}
	switch t.CLIName {
	case "gh":
		args := []string{"gh", "pr", "create", "--base", base, "--head", head}
		if repo != "" {
			args = append(args, "--repo", repo)
		}
		return args
	default:
		args := []string{t.CLIName, "pr", "create", "--login", t.Host, "--base", base, "--head", head}
		if repo != "" {
			args = append(args, "--repo", repo)
		}
		return args
	}
}

// PromptNotes renders the forge facts a dispatched coding agent needs, so no
// prompt has to hard-code "GitHub" again. Empty for an unknown host.
func (t ForgeTarget) PromptNotes() string {
	if !t.known() {
		return ""
	}
	var b strings.Builder
	if t.Host == ForgejoHost {
		b.WriteString("- Forge: " + t.Host + " (authoritative: it runs .forgejo/workflows; github.com only mirrors the branches)\n")
		b.WriteString("- Open the pull request against `dev` ON THE FORGE; `gh pr create` would address the mirror.\n")
		b.WriteString("- A coding sandbox has no `tea` (readiness probe: `missing_cli: tea`), so open the pull request with `development/scripts/forge_pr_create.sh --repo " + DefaultForgeRepo + " --base dev --head <branch> --body-file <file> --closes " + TrackerRepo + "#<n>` (add `FORGE_PR_DRY_RUN=1` to render it offline).\n")
	} else {
		b.WriteString("- Forge: " + t.Host + " (authoritative: it runs the pull request checks)\n")
		b.WriteString("- Open the pull request against `dev` on " + t.Host + ".\n")
	}
	b.WriteString("- Tracker: " + TrackerRepo + " on " + t.Host + " (" + t.TrackerIssuesURL() + ")\n")
	b.WriteString("- A pull request into `dev` needs the standalone line `Closes " + TrackerRepo + "#<n>`.\n")
	b.WriteString("- Read the merge state on " + t.Host + "; an empty mirror rollup is neither passed nor failed.\n")
	return b.String()
}

// ParseTrackerIssue extracts the ticket number from a tracker ticket URL on any
// supported host, so a dispatch can accept the URL it is actually given
// (git.msgmate.io) as well as a historical github.com link. Only URLs whose path
// names the tracker repository are accepted, and only a bare number counts.
func ParseTrackerIssue(raw string) (string, bool) {
	path := pathOf(raw)
	if path == "" {
		return "", false
	}
	marker := TrackerBasePath + "/issues/"
	idx := strings.Index(path, marker)
	if idx < 0 {
		return "", false
	}
	number := path[idx+len(marker):]
	if !isDigits(number) {
		return "", false
	}
	return number, true
}

// pathOf reduces a URL (https, ssh://, scp-like, or bare `host/path`) to its
// path, with a trailing slash and `.git` suffix removed.
func pathOf(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	switch {
	case strings.Contains(u, "://"):
		rest := u[strings.Index(u, "://")+3:]
		slash := strings.Index(rest, "/")
		if slash < 0 {
			return ""
		}
		return trimPath(rest[slash:])
	case strings.Contains(u, "@"):
		// scp-like: git@host:owner/repo
		rest := u[strings.Index(u, "@")+1:]
		colon := strings.Index(rest, ":")
		if colon < 0 {
			return ""
		}
		return trimPath(rest[colon+1:])
	default:
		slash := strings.Index(u, "/")
		if slash < 0 {
			return ""
		}
		return trimPath(u[slash:])
	}
}

// trimPath drops the trailing slash and `.git` suffix of a path.
func trimPath(path string) string {
	return strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
}

// isDigits reports whether s is a non-empty run of ASCII digits (a ticket
// number, never "1207?ref=x").
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
