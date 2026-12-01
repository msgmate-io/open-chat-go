// Preflight: the operator-facing "can the automatic development loop work for
// this repository and this ticket?" answer.
//
// ci#1207 shipped the per-forge routing itself (credential, Authorization
// scheme, Accept header, REST base, tracker line, forge playbook), but nothing
// evaluated the *combination* - so a deployment could look routed while a single
// wrong variable (a github.com PAT on a split-forge host, an
// OPEN_CHAT_GIT_API_BASE pinned to the other forge, an owner missing from
// OPEN_CHAT_GIT_FORGEJO_OWNERS) silently produced 401/404 write-backs that the
// loop recorded as done. This file turns that into checks.
//
// Everything here is pure: it reads the deployment environment and the pure
// resolvers of backend/githublinks and backend/ticketcontinuity, and never
// performs a network call, so the report can run inside the server, in CI and in
// a scratch sandbox. The optional `--probe` of the CLI is the only network
// caller. No check ever renders a credential value - only the name of the
// environment variable that carries it.
package devloop

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"backend/githublinks"
	"backend/ticketcontinuity"
)

// PreflightCheck is one row of a preflight report.
type PreflightCheck struct {
	// Name is the short, stable label of the check.
	Name string
	// OK reports whether the loop can rely on this step.
	OK bool
	// Detail describes what was resolved; it never contains a credential.
	Detail string
	// Fix names the configuration change that resolves a failing check.
	Fix string
}

// PreflightReport is the resolved loop configuration for one repository and one
// tracker ticket, together with the checks that decide whether the loop can run.
type PreflightReport struct {
	Repo     string
	Ticket   string
	Provider string
	WebBase  string
	APIBase  string

	// CredentialEnv lists the environment variable *names* that are candidates
	// for this forge, most specific first. CredentialEnvSet names the variable
	// that actually carried a value; both are names, never values.
	CredentialEnv    []string
	CredentialEnvSet string
	AuthScheme       string
	AcceptHeader     string

	TrackerLine string
	// TicketHost is the host of the ticket reference when the dispatch carried a
	// URL form; a compact `owner/repo#123` reference has no host to route by.
	TicketHost            string
	ContinuityInstruction bool
	ForgePlaybook         bool
	// TicketWriteBack reports whether the dispatch still tells the agent how to
	// close the turn on the tracker ticket instead of only in its own chat.
	TicketWriteBack bool

	Checks []PreflightCheck
}

// Defects returns the failing checks.
func (r PreflightReport) Defects() []PreflightCheck {
	failed := make([]PreflightCheck, 0, len(r.Checks))
	for _, check := range r.Checks {
		if !check.OK {
			failed = append(failed, check)
		}
	}
	return failed
}

// OK reports whether every check passed.
func (r PreflightReport) OK() bool {
	return len(r.Defects()) == 0
}

// LoopPreflight resolves the loop configuration for one repository and one
// tracker ticket and evaluates it. An empty ticket is allowed: the routing and
// credential checks still run, the ticket-specific ones are skipped instead of
// reported as failures.
func LoopPreflight(repo, ticket string) PreflightReport {
	slug := normalizeRepoSlug(repo)
	report := PreflightReport{Repo: slug, Ticket: strings.TrimSpace(ticket)}

	// Routing.
	report.Provider = githublinks.ProviderForRepo(slug)
	report.WebBase = strings.TrimRight(strings.TrimSpace(githublinks.WebBaseForRepo(slug)), "/")
	report.APIBase = strings.TrimRight(strings.TrimSpace(githublinks.APIBaseForRepo(slug)), "/")
	report.AuthScheme = githublinks.AuthSchemeForRepo(slug)
	report.AcceptHeader = githublinks.AcceptHeaderForRepo(slug)
	report.CredentialEnv = githublinks.TokenEnvForRepo(slug)

	onForgejo := githublinks.RepoOnForgejo(slug)

	// Credential: only the variable name is recorded.
	token, envName := githublinks.TokenForRepo(slug)
	report.CredentialEnvSet = envName
	_ = token // deliberately unused: a credential value must never be reported

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "repository reference",
		OK:     repoOwnerAndName(slug),
		Detail: slug,
		Fix:    "pass owner/name (for example open-chat/open-chat-go) or a full repository URL",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "forge routing",
		OK:     report.Provider != "" && report.APIBase != "" && report.WebBase != "",
		Detail: fmt.Sprintf("provider=%s web=%s rest=%s", report.Provider, report.WebBase, report.APIBase),
		Fix:    "set OPEN_CHAT_GIT_PROVIDER (github|forgejo) and OPEN_CHAT_GIT_WEB_BASE / OPEN_CHAT_GIT_API_BASE",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "rest base matches forge",
		OK:     restBaseMatchesForge(report.APIBase, onForgejo),
		Detail: fmt.Sprintf("%s -> %s", report.Provider, report.APIBase),
		Fix:    restBaseFix(onForgejo),
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "credential configured",
		OK:     report.CredentialEnvSet != "",
		Detail: credentialDetail(report.CredentialEnvSet, report.CredentialEnv),
		Fix:    fmt.Sprintf("set one of %s in the deployment environment", strings.Join(report.CredentialEnv, ", ")),
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "authorization scheme",
		OK:     report.AuthScheme == expectedAuthScheme(onForgejo),
		Detail: fmt.Sprintf("Authorization: %s <token>", report.AuthScheme),
		Fix:    "resolve the header with githublinks.AuthorizationHeader(ForEndpoint) instead of hardcoding Bearer",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "accept header",
		OK:     report.AcceptHeader == expectedAcceptHeader(onForgejo),
		Detail: report.AcceptHeader,
		Fix:    "resolve the header with githublinks.AcceptHeaderForEndpoint instead of hardcoding the GitHub media type",
	})

	// Ticket continuity: the second half of ci#1207.
	ref, hasRef, ticketHost := parseTicketRef(report.Ticket)
	report.TicketHost = ticketHost
	if ref.Valid() {
		report.TrackerLine = ticketcontinuity.TrackerLine(ref)
		instruction := ticketcontinuity.Instruction(ref)
		report.ContinuityInstruction = instruction != ""
		// The turn must also end on the tracker ticket, not in the agent's own
		// chat: without the write-back the ticket looks untouched even when the
		// loop is working, which reads exactly like a stalled loop (ci#1207).
		report.TicketWriteBack = strings.Contains(instruction, ticketcontinuity.StatusWriteBackFlag)
	}
	report.ForgePlaybook = ForgePlaybook(slug, report.TrackerLine) != ""
	if report.ForgePlaybook {
		report.TicketWriteBack = report.TicketWriteBack ||
			strings.Contains(ForgePlaybook(slug, report.TrackerLine), ticketcontinuity.StatusWriteBackFlag)
	}

	if strings.TrimSpace(report.Ticket) == "" {
		report.Checks = append(report.Checks, PreflightCheck{
			Name:   "ticket reference",
			OK:     false,
			Detail: "no tracker ticket given",
			Fix:    "pass the ticket the dispatch serves (owner/repo#123 or an issue URL) to check the continuity half",
		})
		return report
	}

	ticketOK := hasRef && ref.Valid()
	detail := report.Ticket
	if ticketOK {
		detail = ref.String()
	}
	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "ticket reference",
		OK:     ticketOK,
		Detail: detail,
		Fix:    "use owner/repo#123 or an issue URL on either forge",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name: "ticket host matches forge",
		// ci#1207: the tracker lives on git.msgmate.io while the repository may
		// still be routed to github.com (no split-forge owner configured). The
		// ticket reference then parses fine, every reachable check passes, and
		// the loop only fails later as a nameless 404 on the write-back. Compare
		// the two hosts here instead. Passes when nothing is routable: an
		// unusable reference is reported by the ticket-reference check and a
		// compact `owner/repo#123` reference carries no host.
		OK:     !ticketOK || report.TicketHost == "" || ticketHostMatchesForge(report.TicketHost, report.WebBase),
		Detail: ticketHostDetail(report.TicketHost, report.WebBase),
		Fix:    "route the code repository to the forge that serves the ticket (set OPEN_CHAT_GIT_PROVIDER=forgejo, OPEN_CHAT_GIT_WEB_BASE and put the owner into OPEN_CHAT_GIT_FORGEJO_OWNERS), or dispatch a ticket on the forge the repository is routed to",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "tracker line",
		OK:     report.TrackerLine != "",
		Detail: report.TrackerLine,
		Fix:    "the ci#813 merge gate needs the standalone `Closes <owner>/<repo>#<n>` line at column 0 in the PR body",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "continuity instruction",
		OK:     report.ContinuityInstruction,
		Detail: fmt.Sprintf("plan_auto_implement prompt carries it: %t", report.ContinuityInstruction),
		Fix:    "the dispatch must resolve its ticket (issue URL or repo+number) or the loop stacks sibling PRs",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name: "dispatch prompt forge block",
		// A github.com repository intentionally gets no block, so the check
		// passes when the block is absent *and* the repo is not on Forgejo.
		OK:     report.ForgePlaybook || !onForgejo,
		Detail: fmt.Sprintf("forgejo repo=%t block=%t", onForgejo, report.ForgePlaybook),
		Fix:    "a git.msgmate.io repository must carry the forge routing block, otherwise the agent retries gh",
	})

	report.Checks = append(report.Checks, PreflightCheck{
		Name: "ticket status write-back",
		// ci#1207: the tracker ticket lives on another repository than the
		// code, so a turn that stops at the pull request leaves the ticket
		// untouched - the loop can fail every time and the tracker still shows
		// nothing wrong. Passes when the ticket is unknown (nothing to write to).
		OK:     report.TicketWriteBack || !ticketOK,
		Detail: fmt.Sprintf("prompt documents `%s`: %t", ticketcontinuity.StatusWriteBackFlag, report.TicketWriteBack),
		Fix:    "the dispatch must write the turn's status back onto the tracker ticket (" + ticketcontinuity.StatusWriteBackFlag + "), or the loop's progress is invisible on the issue",
	})

	return report
}

// Markdown renders the report as an operator table plus the failing checks.
func (r PreflightReport) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Automatic development loop preflight\n\n")
	fmt.Fprintf(&b, "- repository: `%s`\n", r.Repo)
	if r.Ticket != "" {
		fmt.Fprintf(&b, "- tracker ticket: `%s`\n", r.Ticket)
	}
	fmt.Fprintf(&b, "- provider: `%s` (web `%s`, rest `%s`)\n", r.Provider, r.WebBase, r.APIBase)
	fmt.Fprintf(&b, "- credential: %s\n", credentialDetail(r.CredentialEnvSet, r.CredentialEnv))
	fmt.Fprintf(&b, "- request headers: `Authorization: %s <token>`, `Accept: %s`\n", r.AuthScheme, r.AcceptHeader)
	if r.TrackerLine != "" {
		fmt.Fprintf(&b, "- tracker line: `%s`\n", r.TrackerLine)
	}
	fmt.Fprintf(&b, "\n| check | result | detail |\n| --- | --- | --- |\n")
	for _, check := range r.Checks {
		result := "ok"
		if !check.OK {
			result = "FAIL"
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", check.Name, result, escapeCell(check.Detail))
	}
	if defects := r.Defects(); len(defects) > 0 {
		fmt.Fprintf(&b, "\n### Blocking the loop (%d)\n\n", len(defects))
		for _, defect := range defects {
			fmt.Fprintf(&b, "- **%s**: %s\n  fix: %s\n", defect.Name, defect.Detail, defect.Fix)
		}
		return b.String()
	}
	b.WriteString("\nEvery check passed: the loop can read the ticket and write the pull request\nback on the forge that serves this repository.\n")
	return b.String()
}

// normalizeRepoSlug reduces a repository reference to `owner/name` by dropping a
// surrounding URL, a trailing slash, a `.git` suffix and any REST path around it.
func normalizeRepoSlug(repo string) string {
	trimmed := strings.TrimSpace(repo)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return ""
		}
		trimmed = parsed.EscapedPath()
		if decoded, err := url.PathUnescape(trimmed); err == nil {
			trimmed = decoded
		}
		// Strip the Forgejo REST prefix (`/api/v1/repos/...`) so an API URL and
		// its browsable form resolve to the same slug.
		if index := strings.Index(trimmed, "/repos/"); strings.Contains(trimmed, "/api/") && index >= 0 {
			trimmed = trimmed[index+len("/repos/"):]
		}
	}
	trimmed = strings.Trim(trimmed, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if parts := strings.Split(trimmed, "/"); len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return trimmed
}

// repoOwnerAndName reports whether the slug carries both halves of owner/name.
func repoOwnerAndName(slug string) bool {
	owner, name, found := strings.Cut(slug, "/")
	return found && strings.TrimSpace(owner) != "" && strings.TrimSpace(name) != ""
}

// restBaseMatchesForge checks that the resolved REST base belongs to the forge
// that owns the repository: GitHub keeps the api.github.com host, Forgejo serves
// its API v1 under the configured host.
func restBaseMatchesForge(apiBase string, onForgejo bool) bool {
	base := strings.ToLower(strings.TrimSpace(apiBase))
	if base == "" {
		return false
	}
	if onForgejo {
		return strings.Contains(base, "/api/v1")
	}
	return !strings.Contains(base, "/api/v1")
}

// restBaseFix names the setting that brings the REST base back onto the right
// forge. The two directions have different causes: a repository routed to the
// self-hosted forge but still served by api.github.com was never given the forge
// web base, while a github.com repository that got the Forgejo REST base comes
// from a global OPEN_CHAT_GIT_API_BASE pin that cannot serve both forges.
func restBaseFix(onForgejo bool) string {
	if onForgejo {
		return "set OPEN_CHAT_GIT_WEB_BASE to the self-hosted forge URL (its /api/v1 REST base is derived from it)"
	}
	return "do not pin OPEN_CHAT_GIT_API_BASE to the self-hosted forge on a split-forge deployment; route with OPEN_CHAT_GIT_FORGEJO_OWNERS instead"
}

func expectedAuthScheme(onForgejo bool) string {
	if onForgejo {
		return "token"
	}
	return "Bearer"
}

func expectedAcceptHeader(onForgejo bool) string {
	if onForgejo {
		return "application/json"
	}
	return "application/vnd.github+json"
}

// credentialDetail names the credential variable without ever revealing a value.
func credentialDetail(envSet string, candidates []string) string {
	if envSet != "" {
		return fmt.Sprintf("`%s` is set", envSet)
	}
	if len(candidates) == 0 {
		return "no candidate variable for this forge"
	}
	return fmt.Sprintf("not set (candidates: `%s`)", strings.Join(candidates, "`, `"))
}

func escapeCell(value string) string {
	return strings.ReplaceAll(strings.TrimSpace(value), "|", "\\|")
}

// parseTicketRef accepts the two forms a dispatch can carry: a full issue URL on
// either forge, or the compact `owner/repo#123` reference. The host of the URL
// form is returned alongside the reference: it is what routes the ticket, so a
// URL on a forge the repository is not routed to has to be visible.
func parseTicketRef(ticket string) (ticketcontinuity.Ref, bool, string) {
	raw := strings.TrimSpace(ticket)
	if raw == "" {
		return ticketcontinuity.Ref{}, false, ""
	}
	if strings.Contains(raw, "://") {
		host := ""
		if parsed, err := url.Parse(raw); err == nil {
			host = strings.ToLower(parsed.Hostname())
		}
		ref, ok := ticketcontinuity.RefFromIssueURL(raw)
		return ref, ok, host
	}
	slug, number, found := strings.Cut(raw, "#")
	if !found {
		return ticketcontinuity.Ref{}, false, ""
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(number))
	if err != nil || parsed <= 0 {
		return ticketcontinuity.Ref{}, false, ""
	}
	owner, repo, found := strings.Cut(strings.Trim(strings.TrimSpace(slug), "/"), "/")
	if !found || owner == "" || repo == "" {
		return ticketcontinuity.Ref{}, false, ""
	}
	ref := ticketcontinuity.Ref{Owner: owner, Repo: repo, Number: parsed}
	return ref, ref.Valid(), ""
}

// ticketHostMatchesForge reports whether the ticket URL host is the forge the
// repository is routed to. It compares registrable hosts so a REST URL
// (`git.msgmate.io/api/v1/repos/...`) and a browsable one (`git.msgmate.io/...`)
// agree, and so `www.github.com` still matches `github.com`.
func ticketHostMatchesForge(ticketHost, webBase string) bool {
	forgeHost := ""
	if parsed, err := url.Parse(strings.TrimSpace(webBase)); err == nil {
		forgeHost = strings.ToLower(parsed.Hostname())
	}
	if ticketHost == "" || forgeHost == "" {
		return false
	}
	return trimWWW(ticketHost) == trimWWW(forgeHost)
}

// ticketHostDetail renders both hosts (never a credential) for the report row.
func ticketHostDetail(ticketHost, webBase string) string {
	switch {
	case ticketHost == "":
		return fmt.Sprintf("ticket carries no host; repository forge %s", webBase)
	case webBase == "":
		return fmt.Sprintf("ticket on %s; repository is not routed to a forge", ticketHost)
	default:
		return fmt.Sprintf("ticket on %s, repository routed to %s", ticketHost, webBase)
	}
}

func trimWWW(host string) string {
	return strings.TrimPrefix(host, "www.")
}
