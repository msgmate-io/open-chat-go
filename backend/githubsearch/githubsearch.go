// Package githubsearch hosts the shared planning/classification logic of the
// typed GitHub search tools (`github_search_code`, `github_search_issues`).
//
// Like backend/gittooling, backend/githublinks and backend/githubpr, the tool
// handlers themselves live in the coder integration module (it imports this
// module's `backend` package); the decisions those handlers must make are
// described, validated and pinned here so that every profile emits the same
// envelope and so that the two ci#1220 defects cannot regress.
//
// ci#1220 fixed two defects that made the typed tools unusable and sent agents
// back to `coder_bash` + `gh`:
//
//   - (a) `github_search_code` reported `count:0` for content that provably
//     exists in a private repository. GitHub code search is not indexed/
//     authorised for every repo+auth pair and `gh search code` degrades that to
//     an empty result set, so the tool reported "no matches" for code that is
//     right there. ClassifyCodeSearch turns an empty *repo-scoped* result into
//     an explicit "search unavailable for this repo/auth" with an actionable
//     reason, and CodeSearchPayload carries `search_available:false` next to
//     `count:0` so a caller can never mistake one for the other.
//
//   - (b) `github_search_issues` silently substituted the workspace `origin`
//     repo for the caller's scope: the handler fell back to the workspace
//     origin whenever the `repo` argument was empty and then passed it as
//     `--repo`, so a query for `repo:msgmate-io/open-chat-go-ci` returned rows
//     from `msgmate-io/native-coder-fixture`. PlanSearch pins the precedence -
//     explicit `repo` argument, then a `repo:` qualifier already present in the
//     query, then the workspace origin as a fallback - and RepoArgs only emits
//     `--repo` when the scope was not already expressed by the query, so a
//     second, conflicting scope is never injected.
package githubsearch

import (
	"fmt"
	"regexp"
	"strings"
)

// Tool actions, mirroring the `action` field the handlers report.
const (
	ActionSearchCode   = "search_code"
	ActionSearchIssues = "search_issues"
)

const (
	// codeSearchUnavailableHint is the actionable tail of an unavailable code
	// search classification: it names the ways to get a real answer instead of
	// echoing `count:0` back at a caller that then assumes the code is absent.
	codeSearchUnavailableHint = "an empty repo-scoped code-search result does not mean the code is absent: GitHub code search is only indexed for some repositories and authorisations, so verify the concrete path with github_file_read/coder_read, or re-run the search against a repo that is indexed"
	// repoQualifierPattern matches a `repo:` qualifier anywhere in a query.
	repoQualifierPattern = `(?i)(^|[\s(])repo:(\S+)`
	// scopeQualifierPattern matches any repository-scoping qualifier (`repo:`,
	// `org:`, `user:`) so no second scope is injected next to one the caller
	// already wrote.
	scopeQualifierPattern = `(?i)(^|[\s(])(repo|org|user):\S+`
)

var (
	repoQualifierRegexp  = regexp.MustCompile(repoQualifierPattern)
	scopeQualifierRegexp = regexp.MustCompile(scopeQualifierPattern)
)

// SearchPlan is the resolved search request: the query that is really sent
// (including an injected scope qualifier when there is one), the repository the
// search runs against, and where that scope came from.
type SearchPlan struct {
	// Action is the tool action, ActionSearchCode or ActionSearchIssues.
	Action string
	// Query is the final query string handed to the search.
	Query string
	// Repo is the "owner/name" the search is scoped to; empty means the search
	// is global (or scoped by an org:/user: qualifier the caller wrote).
	Repo string
	// RepoFrom describes the precedence winner: RepoSourceArgument,
	// RepoSourceQuery, RepoSourceWorkspace or "" (global).
	RepoFrom string
	// InjectedRepoQualifier reports whether Repo was appended to Query as a
	// `repo:` qualifier because the caller's query carried no scope.
	InjectedRepoQualifier bool
	// QueryCarriesScope reports whether the caller's own query already carried
	// a repo:/org:/user: qualifier.
	QueryCarriesScope bool
}

// Scope sources reported in SearchPlan.RepoFrom, in precedence order.
const (
	RepoSourceArgument  = "repo_argument"
	RepoSourceQuery     = "query_qualifier"
	RepoSourceWorkspace = "workspace_origin"
)

// ValidateRepo accepts "owner/name" (a trailing ".git" is tolerated because the
// workspace origin URL carries it) and returns the trimmed "owner/name" form.
func ValidateRepo(repo string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(repo), ".git")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("repo must be \"owner/name\" (for example msgmate-io/open-chat-go-ci), got %q", repo)
	}
	return trimmed, nil
}

// PlanSearch resolves one search call (ci#1220(b)).
//
// Precedence, highest first:
//
//  1. explicit - the caller's `repo` argument. It is always honoured, and it is
//     the only case where the scope may be injected into a query that has none.
//  2. a `repo:` qualifier the caller already wrote into the query. The workspace
//     origin must not override it: that substitution is exactly the defect.
//  3. derived - the workspace `origin`. It is only a default for a query that
//     carries no scope at all; a query scoped by `org:`/`user:` is left alone
//     rather than narrowed to one workspace repo.
//  4. nothing - a genuinely global search.
//
// The plan's Query is the query actually sent: when the scope was derived (or
// given as an argument) and the query carries no scope, `repo:<scope>` is
// appended once - never a second `repo:` next to one the caller wrote.
func PlanSearch(action, query, explicit, derived string) (SearchPlan, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return SearchPlan{}, fmt.Errorf("query is required")
	}
	plan := SearchPlan{Action: action, Query: trimmed}
	plan.QueryCarriesScope = scopeQualifierRegexp.MatchString(trimmed)

	if arg := strings.TrimSpace(explicit); arg != "" {
		validated, err := ValidateRepo(arg)
		if err != nil {
			return SearchPlan{}, err
		}
		plan.Repo, plan.RepoFrom = validated, RepoSourceArgument
	} else if found := repoQualifierRepo(trimmed); found != "" {
		// The caller scoped the search themselves; honour it verbatim instead
		// of substituting the workspace origin (ci#1220(b)).
		plan.Repo, plan.RepoFrom = found, RepoSourceQuery
	} else if plan.QueryCarriesScope {
		// org:/user: scope: leave it as written, inject nothing.
		plan.Repo, plan.RepoFrom = "", ""
	} else if fallback := strings.TrimSpace(derived); fallback != "" {
		validated, err := ValidateRepo(fallback)
		if err != nil {
			return SearchPlan{}, err
		}
		plan.Repo, plan.RepoFrom = validated, RepoSourceWorkspace
	}

	// A `repo:` qualifier the caller wrote must never be silently overruled by
	// the `repo` argument, in either direction: gh searches the *qualifier* and
	// would return another repository's rows while the payload echoed the flag's
	// repo (ci#1220 evidence 2). Contradiction is an error, never a substitution.
	if found := repoQualifierRepo(trimmed); found != "" && plan.Repo != "" && plan.RepoFrom != RepoSourceQuery {
		if !sameRepo(found, plan.Repo) {
			return SearchPlan{}, fmt.Errorf("query scopes the search to %q but repo is %q: they contradict each other, so drop one; a query qualifier is never replaced by the repo argument (ci#1220)", found, plan.Repo)
		}
		// Same repository given twice: keep the query as written.
		plan.Repo, plan.RepoFrom = found, RepoSourceQuery
	}

	if plan.Repo != "" && !plan.QueryCarriesScope && plan.RepoFrom != RepoSourceQuery {
		plan.Query = trimmed + " repo:" + plan.Repo
		plan.InjectedRepoQualifier = true
	}
	return plan, nil
}

// RepoArgs returns the `--repo <owner/name>` pair to append to the search
// command, or nil when no scope flag belongs there: either the search is global
// or the caller already expressed the scope as a query qualifier (appending
// `--repo` next to a `repo:` qualifier is what made the tool return rows from
// the wrong repository, ci#1220(b)).
func RepoArgs(plan SearchPlan) []string {
	if plan.Repo == "" || !plan.InjectedRepoQualifier {
		return nil
	}
	return []string{"--repo", plan.Repo}
}

// CodeSearchOutcome is the classification of one code-search result.
type CodeSearchOutcome struct {
	// Available reports whether code search really ran for the scope. When it is
	// false the (empty) result carries no information about the code and must be
	// reported as unavailable, never as "no matches".
	Available bool
	// Count is the number of matches the search returned.
	Count int
	// Reason explains an unavailable classification (empty otherwise).
	Reason string
}

// ClassifyCodeSearch turns a raw `gh search code` result into the ci#1220(a)
// distinction:
//
//   - a failing exit code is a hard error - nothing was searched at all;
//   - a negative match count is an error (malformed result);
//   - matches mean an available, non-empty result;
//   - an empty result for a *scoped* search means code search is unavailable
//     for that repo/auth, and is reported as such with the fallback hint,
//     because GitHub degrades unauthorised/unindexed code search to an empty
//     list;
//   - an empty *global* search is a genuine "no matches" (no scope asserted,
//     so no scope-specific unavailability can be inferred).
func ClassifyCodeSearch(plan SearchPlan, count int, exitCode int, stderr string) (CodeSearchOutcome, error) {
	if exitCode != 0 {
		return CodeSearchOutcome{}, fmt.Errorf("gh search code failed (exit %d): %s", exitCode, strings.TrimSpace(stderr))
	}
	if count < 0 {
		return CodeSearchOutcome{}, fmt.Errorf("gh search code returned a negative match count %d", count)
	}
	if count > 0 {
		return CodeSearchOutcome{Available: true, Count: count}, nil
	}
	scope := plan.Repo
	if scope == "" {
		scope = repoQualifierRepo(plan.Query)
	}
	if scope == "" {
		return CodeSearchOutcome{Available: true, Count: 0}, nil
	}
	reason := fmt.Sprintf("code search unavailable for %s: %s", scope, codeSearchUnavailableHint)
	if detail := strings.TrimSpace(stderr); detail != "" {
		reason = fmt.Sprintf("code search unavailable for %s (%s): %s", scope, detail, codeSearchUnavailableHint)
	}
	return CodeSearchOutcome{Available: false, Count: 0, Reason: reason}, nil
}

// CodeSearchPayload builds the `github_search_code` tool payload. The historical
// keys (action/query/repo/matches/count/truncated) are kept so existing callers
// keep working; `search_available` plus `reason` carry the ci#1220(a)
// distinction, and `repo_source` says where the scope came from.
func CodeSearchPayload(plan SearchPlan, matches []interface{}, outcome CodeSearchOutcome, truncated bool) map[string]interface{} {
	if matches == nil || !outcome.Available {
		matches = []interface{}{}
	}
	payload := map[string]interface{}{
		"action":           ActionSearchCode,
		"query":            plan.Query,
		"repo":             plan.Repo,
		"repo_source":      plan.RepoFrom,
		"matches":          matches,
		"count":            len(matches),
		"truncated":        truncated,
		"search_available": outcome.Available,
	}
	if !outcome.Available {
		// The empty list is unknown, not empty: say so explicitly.
		payload["count"] = 0
		payload["reason"] = outcome.Reason
	}
	return payload
}

// IssueSearchPayload builds the `github_search_issues` tool payload. It always
// echoes the repository the search really ran against, where that scope came
// from, and whether it had to be injected, so a substituted scope can never
// pass unnoticed again (ci#1220(b)).
func IssueSearchPayload(plan SearchPlan, issues []interface{}, truncated bool) map[string]interface{} {
	if issues == nil {
		issues = []interface{}{}
	}
	return map[string]interface{}{
		"action":              ActionSearchIssues,
		"query":               plan.Query,
		"repo":                plan.Repo,
		"repo_source":         plan.RepoFrom,
		"repo_scope_injected": plan.InjectedRepoQualifier,
		"query_carries_scope": plan.QueryCarriesScope,
		"issues":              issues,
		"count":               len(issues),
		"truncated":           truncated,
	}
}

// sameRepo reports whether two "owner/name" references name the same repository,
// tolerating a `.git` suffix and the `github.com/` prefix a URL-shaped qualifier
// may carry.
func sameRepo(a, b string) bool {
	left, err := ValidateRepo(strings.TrimPrefix(normalizeRepoRef(a), "github.com/"))
	if err != nil {
		return false
	}
	right, err := ValidateRepo(strings.TrimPrefix(normalizeRepoRef(b), "github.com/"))
	if err != nil {
		return false
	}
	return strings.EqualFold(left, right)
}

func normalizeRepoRef(repo string) string {
	return strings.TrimSuffix(strings.TrimSpace(repo), "/")
}

// repoQualifierRepo extracts the value of the first `repo:` qualifier in a query
// ("" when the query carries none), so an unavailable code-search
// classification can name the repository the caller actually asked about.
func repoQualifierRepo(query string) string {
	for _, match := range repoQualifierRegexp.FindAllStringSubmatch(query, -1) {
		if len(match) == 3 && match[2] != "" {
			return match[2]
		}
	}
	return ""
}
