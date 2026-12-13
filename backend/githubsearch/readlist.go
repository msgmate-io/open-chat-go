package githubsearch

// Read/list planning for the typed GitHub read tools (ci#1220, evidence 1/3/4).
//
// Three defects made the read half of the typed surface unusable and sent agents
// back to `coder_bash` + `gh`:
//
//   - `github_issue_list` hard-failed with "returned more output than a tool
//     result can carry; narrow it" and lowering `limit` did not help, because the
//     payload was dominated by issue *bodies and comment threads*, not row count,
//     and no parameter omitted them. PlanList makes the field selection explicit
//     (lean by default), supports `page`, and ClassifyListResult turns an
//     over-budget result into an actionable hint that names the working
//     `gh api ...` escape instead of a dead-end 400.
//   - `gh search issues` mangles a query handed over as one argv token when that
//     token carries a `repo:` qualifier plus spaces (`Invalid search query
//     repo:"owner/name is:issue is:open"`), and next to `--repo` it returns rows
//     of the *flag's* repository. SearchTermArgs splits the query into terms and
//     PlanSearch now rejects a query qualifier that contradicts the resolved repo
//     instead of letting another repository's rows through.
//   - `gh api search/issues -f q=...` without `-X GET` is a POST, which GitHub
//     answers with `404 Not Found`. PlanAPIRequest plans search/* endpoints as an
//     explicit GET with query parameters, or rejects them with a clear message.

import (
	"fmt"
	"strconv"
	"strings"
)

// Typed list tool names.
const (
	ToolIssueList = "github_issue_list"
	ToolPRList    = "github_pr_list"
)

// List defaults/limits. MaxListLimit is GitHub's issues/PRs page ceiling.
const (
	DefaultListLimit = 30
	MaxListLimit     = 100
	// leanListFields is the default `--json` selection: enough to page a tracker
	// and pick a row, without bodies or comment threads.
	leanListFields = "number,title,state,labels,updatedAt,url"
	// leanListJQ is the REST equivalent of leanListFields for the `gh api` path
	// (and for the escape command the overflow hint names).
	leanListJQ = "[.[]|{number,title,state,labels:[.labels[].name],updated_at,html_url}]"
)

// ListRequest is one resolved `github_issue_list` / `github_pr_list` call.
type ListRequest struct {
	Tool            string
	Repo            string
	State           string
	Limit           int
	Page            int
	IncludeBody     bool
	IncludeComments bool
}

// PlanList resolves and validates a list call (ci#1220 evidence 1). Comment
// bodies and issue bodies are opt-in: they are the reason a `limit 3` request
// already exceeded a tool result budget.
func PlanList(tool, repo, state string, limit, page int, includeBody, includeComments bool) (ListRequest, error) {
	if tool != ToolIssueList && tool != ToolPRList {
		tool = ToolIssueList
	}
	validated, err := ValidateRepo(repo)
	if err != nil {
		return ListRequest{}, err
	}
	st := strings.ToLower(strings.TrimSpace(state))
	if st == "" {
		st = "open"
	}
	switch st {
	case "open", "closed", "all":
	default:
		return ListRequest{}, fmt.Errorf("state must be one of open, closed, all (got %q)", state)
	}
	if limit == 0 {
		limit = DefaultListLimit
	}
	if limit < 1 || limit > MaxListLimit {
		return ListRequest{}, fmt.Errorf("limit must be between 1 and %d (got %d); use page to walk a longer list", MaxListLimit, limit)
	}
	if page == 0 {
		page = 1
	}
	if page < 1 {
		return ListRequest{}, fmt.Errorf("page must be >= 1 (got %d)", page)
	}
	return ListRequest{
		Tool: tool, Repo: validated, State: st, Limit: limit, Page: page,
		IncludeBody: includeBody, IncludeComments: includeComments,
	}, nil
}

// JSONFields returns the `--json` field selection: the lean set by default, with
// body/comments only when the caller asked for them.
func (r ListRequest) JSONFields() string {
	fields := []string{leanListFields}
	if r.IncludeBody {
		fields = append(fields, "body")
	}
	if r.IncludeComments {
		fields = append(fields, "comments")
	}
	return strings.Join(fields, ",")
}

// Args returns the argv tail for the list call. `gh issue list`/`gh pr list`
// have no page parameter, so a page beyond the first is fetched over REST - the
// same escape the overflow hint names - instead of a `--search page:N` that
// GitHub does not understand.
func (r ListRequest) Args() []string {
	sub := "issue"
	kind := "issues"
	if r.Tool == ToolPRList {
		sub, kind = "pr", "pulls"
	}
	if r.Page > 1 {
		return []string{"api", "-X", "GET", fmt.Sprintf("repos/%s/%s?state=%s&per_page=%d&page=%d", r.Repo, kind, r.State, r.Limit, r.Page), "--jq", leanListJQ}
	}
	return []string{sub, "list", "--repo", r.Repo, "--state", r.State, "--limit", strconv.Itoa(r.Limit), "--json", r.JSONFields()}
}

// APIQuery is the equivalent REST path (the same scope, minus gh's argv quirks).
func (r ListRequest) APIQuery() string {
	kind := "issues"
	if r.Tool == ToolPRList {
		kind = "pulls"
	}
	return fmt.Sprintf("repos/%s/%s?state=%s&per_page=%d&page=%d", r.Repo, kind, r.State, r.Limit, r.Page)
}

// EscapeCommand is the *working* fallback a caller can run in coder_bash: it is
// the command the overflow hint names, so the suggested escape is never prose
// that rots away from a real invocation.
func (r ListRequest) EscapeCommand() string {
	return fmt.Sprintf("gh api -X GET '%s' --jq '%s'", r.APIQuery(), leanListJQ)
}

// ListResult is the classification of one list payload against the tool result
// budget.
type ListResult struct {
	Rows int
	// Bytes is the size of the payload that was about to be returned.
	Bytes int
	// Overflow reports that the payload cannot be carried by a tool result.
	Overflow bool
	// Hint is the actionable message for an overflowing payload: it names the
	// cost centre (bodies/comments), a lean retry, and the gh api escape.
	Hint string
	// LeanRetry is the request to re-issue when bodies/comments caused the
	// overflow (zero value when they were already omitted).
	LeanRetry ListRequest
}

// ClassifyListResult turns an over-budget list payload into an actionable
// classification instead of the historical dead end
// "returned more output than a tool result can carry; narrow it (lower limit,
// or ask for fewer fields)" - which was not actionable because no field or page
// parameter existed and the size came from comment threads.
func ClassifyListResult(req ListRequest, rows, bytes, maxChars int) ListResult {
	result := ListResult{Rows: rows, Bytes: bytes}
	if maxChars <= 0 || bytes <= maxChars {
		return result
	}
	result.Overflow = true
	lean := req
	lean.IncludeBody, lean.IncludeComments = false, false
	if lean.Limit > DefaultListLimit {
		lean.Limit = DefaultListLimit
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s for %s returned %d rows totalling %d chars, more than a tool result can carry (%d chars). ", req.Tool, req.Repo, rows, bytes, maxChars)
	b.WriteString("The size is dominated by issue bodies and comment threads, not the row count, so lowering limit alone does not fix it. ")
	if req.IncludeBody || req.IncludeComments {
		result.LeanRetry = lean
		fmt.Fprintf(&b, "Re-issue with include_body/include_comments off and limit=%d, page the list with page, or ", lean.Limit)
	} else {
		b.WriteString("Lower limit or page the list with page, or ")
	}
	fmt.Fprintf(&b, "read it in coder_bash: %s", req.EscapeCommand())
	result.Hint = b.String()
	return result
}

// SearchTermArgs splits a search query into argv terms. gh must receive each
// term separately: a single token that carries a `repo:` qualifier plus spaces
// is quoted into `repo:"owner/name is:issue is:open"` and rejected, and next to
// `--repo` it yields rows of the flag's repository (ci#1220 evidence 2).
func SearchTermArgs(query string) []string {
	terms := strings.Fields(strings.TrimSpace(query))
	if len(terms) == 0 {
		return nil
	}
	return terms
}

// SearchArgs builds the argv tail for `gh search issues` / `gh search code`.
func SearchArgs(plan SearchPlan, limit int, jsonFields string) []string {
	sub := "issues"
	if plan.Action == ActionSearchCode {
		sub = "code"
	}
	args := append([]string{"search", sub}, RepoArgs(plan)...)
	args = append(args, SearchTermArgs(plan.Query)...)
	if limit > 0 {
		args = append(args, "--limit", strconv.Itoa(limit))
	}
	if jsonFields != "" {
		args = append(args, "--json", jsonFields)
	}
	return args
}

// SearchEscapeCommand is the REST equivalent of a search: `-X GET` is required,
// because `gh api` sends POST as soon as a `-f` field is present and GitHub then
// answers `404 Not Found` for search endpoints (ci#1220 evidence 3).
func SearchEscapeCommand(plan SearchPlan, perPage int) string {
	if perPage <= 0 {
		perPage = 50
	}
	endpoint := "search/issues"
	if plan.Action == ActionSearchCode {
		endpoint = "search/code"
	}
	return fmt.Sprintf("gh api -X GET %s -f 'q=%s' -f per_page=%d --jq '.total_count, (.items[]|{title,html_url})'", endpoint, plan.Query, perPage)
}

// GitHub search endpoints. They are read-only and take their parameters as a
// query string; a POST to them is a 404, not an error with a reason.
var searchEndpoints = map[string]bool{
	"search/issues":       true,
	"search/repositories": true,
	"search/code":         true,
	"search/commits":      true,
	"search/users":        true,
	"search/topics":       true,
}

// IsSearchEndpoint reports whether endpoint is a GitHub search route.
func IsSearchEndpoint(endpoint string) bool {
	return searchEndpoints[normalizeEndpoint(endpoint)]
}

func normalizeEndpoint(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	trimmed = strings.TrimPrefix(trimmed, "/")
	if idx := strings.Index(trimmed, "?"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return strings.TrimSuffix(trimmed, "/")
}

// APIRequest is one resolved `github_api` call: the endpoint, the method and the
// ordered KEY=VALUE fields encoded as query parameters for reads.
type APIRequest struct {
	Endpoint string
	Method   string
	Fields   []string
}

// Params returns the fields as ordered "key=value" pairs.
func (r APIRequest) Params() []string { return r.Fields }

// Args builds the argv tail for `gh api`. `-X GET` is always explicit when any
// field is present: gh defaults to POST otherwise, which is the ci#1220 404.
func (r APIRequest) Args() []string {
	args := []string{"api", "-X", r.Method, r.Endpoint}
	for _, field := range r.Fields {
		args = append(args, "-f", field)
	}
	return args
}

// PlanAPIRequest resolves a `github_api` call (ci#1220 evidence 3).
//
// `endpoint` is a REST path such as `repos/owner/name/issues` or `search/issues`;
// a leading "/" and an inline query string are accepted. `fields` are `key=value`
// pairs. `method` may be empty (GET). Search endpoints are rejected for any
// method other than GET and require a `q` field, so the tool either works or
// fails with a message that says what to change - it must not emit the POST that
// GitHub answers with 404.
func PlanAPIRequest(endpoint, method string, fields []string) (APIRequest, error) {
	raw := strings.TrimSpace(endpoint)
	raw = strings.TrimPrefix(raw, "/")
	if raw == "" {
		return APIRequest{}, fmt.Errorf("endpoint is required (for example repos/owner/name/issues or search/issues)")
	}
	normalized := normalizeEndpoint(raw)
	req := APIRequest{Endpoint: normalized, Method: strings.ToUpper(strings.TrimSpace(method))}
	if req.Method == "" {
		req.Method = "GET"
	}
	params := []string{}
	if idx := strings.Index(raw, "?"); idx >= 0 {
		for _, pair := range strings.Split(raw[idx+1:], "&") {
			if strings.TrimSpace(pair) != "" {
				params = append(params, strings.TrimSpace(pair))
			}
		}
	}
	for _, field := range fields {
		trimmed := strings.TrimPrefix(strings.TrimSpace(field), "?")
		if trimmed == "" {
			continue
		}
		if !strings.Contains(trimmed, "=") {
			return APIRequest{}, fmt.Errorf("github_api field %q must be key=value (for example q=repo:owner/name is:issue is:open)", field)
		}
		params = append(params, trimmed)
	}
	req.Fields = params

	if IsSearchEndpoint(normalized) {
		if req.Method != "GET" {
			return APIRequest{}, fmt.Errorf("%s is a read-only GitHub search endpoint: use GET (method %s is rejected, GitHub answers a POST with 404)", normalized, req.Method)
		}
		if !hasParam(params, "q") {
			return APIRequest{}, fmt.Errorf("%s needs a q= field (for example q=repo:owner/name is:issue is:open); without it GitHub rejects the search", normalized)
		}
	}
	return req, nil
}

func hasParam(params []string, key string) bool {
	for _, param := range params {
		if strings.HasPrefix(param, key+"=") && len(param) > len(key)+1 {
			return true
		}
	}
	return false
}
