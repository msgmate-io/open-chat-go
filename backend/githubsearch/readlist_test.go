package githubsearch

// Tests for the read/list half of ci#1220: the list field/page selection, the
// actionable overflow classification, the search-term argv split and the
// repo-qualifier contradiction, and the search/* endpoint planning.

import (
	"strings"
	"testing"
)

// ci#1220 evidence 1: `github_issue_list` overflowed on issue bodies and comment
// threads, so lowering `limit` to 3 changed nothing. The lean field set must
// therefore be the default, and body/comments must be opt-in.
func TestPlanListLeanByDefault(t *testing.T) {
	req, err := PlanList(ToolIssueList, "msgmate-io/open-chat-go-ci", "open", 100, 1, false, false)
	if err != nil {
		t.Fatalf("PlanList: %v", err)
	}
	if got := req.JSONFields(); strings.Contains(got, "body") || strings.Contains(got, "comments") {
		t.Fatalf("default list selection must omit body and comments, got %q", got)
	}
	args := strings.Join(req.Args(), " ")
	if strings.Contains(args, "body") || strings.Contains(args, "comments") {
		t.Fatalf("default list argv must omit body and comments, got %q", args)
	}
	if !strings.Contains(args, "--limit 100") || !strings.Contains(args, "--repo msgmate-io/open-chat-go-ci") {
		t.Fatalf("lease list argv lost repo/limit: %q", args)
	}
}

func TestPlanListOptInBodyAndComments(t *testing.T) {
	req, err := PlanList(ToolIssueList, "msgmate-io/open-chat-go-ci", "open", 3, 1, true, true)
	if err != nil {
		t.Fatalf("PlanList: %v", err)
	}
	fields := req.JSONFields()
	if !strings.Contains(fields, "body") || !strings.Contains(fields, "comments") {
		t.Fatalf("opted-in body/comments missing from %q", fields)
	}
}

func TestPlanListValidation(t *testing.T) {
	cases := []struct {
		name    string
		repo    string
		state   string
		limit   int
		page    int
		wantErr string
	}{
		{"bad repo", "not-a-repo", "open", 10, 1, "owner/name"},
		{"bad state", "o/n", "opened", 10, 1, "state must be"},
		{"limit too high", "o/n", "open", 101, 1, "limit must be"},
		{"limit negative", "o/n", "open", -1, 1, "limit must be"},
		{"page negative", "o/n", "open", 10, -1, "page must be"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PlanList(ToolIssueList, tc.repo, tc.state, tc.limit, tc.page, false, false)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// A page beyond the first goes over REST: `gh issue list` has no page parameter,
// so the old behaviour silently re-returned page 1.
func TestPlanListPageUsesREST(t *testing.T) {
	req, err := PlanList(ToolIssueList, "msgmate-io/open-chat-go-ci", "open", 50, 3, false, false)
	if err != nil {
		t.Fatalf("PlanList: %v", err)
	}
	args := strings.Join(req.Args(), " ")
	if !strings.Contains(args, "page=3") || !strings.Contains(args, "per_page=50") {
		t.Fatalf("paged list must carry page/per_page, got %q", args)
	}
	if strings.Contains(args, "--search") {
		t.Fatalf("paged list must not fake a page with --search, got %q", args)
	}
	if !strings.Contains(req.APIQuery(), "page=3") {
		t.Fatalf("APIQuery lost the page: %q", req.APIQuery())
	}
}

// ci#1220 evidence 1: the overflow error must name the working escape and the
// real cost centre instead of "narrow it (lower limit, or ask for fewer fields)".
func TestClassifyListResultOverflowNamesEscape(t *testing.T) {
	req, err := PlanList(ToolIssueList, "msgmate-io/open-chat-go-ci", "open", 3, 1, true, true)
	if err != nil {
		t.Fatalf("PlanList: %v", err)
	}
	got := ClassifyListResult(req, 3, 92631, 12000)
	if !got.Overflow {
		t.Fatalf("92631 chars over a 12000 budget must overflow")
	}
	for _, want := range []string{
		"comment threads",
		"gh api -X GET 'repos/msgmate-io/open-chat-go-ci/issues?state=open&per_page=3&page=1'",
		"include_body",
		"page",
	} {
		if !strings.Contains(got.Hint, want) {
			t.Fatalf("hint must contain %q, got:\n%s", want, got.Hint)
		}
	}
	if got.LeanRetry.IncludeBody || got.LeanRetry.IncludeComments {
		t.Fatalf("lean retry must drop body/comments: %+v", got.LeanRetry)
	}
	if strings.Contains(got.Hint, "fewer fields") {
		t.Fatalf("hint must not repeat the dead-end wording: %s", got.Hint)
	}
}

func TestClassifyListResultFits(t *testing.T) {
	req, err := PlanList(ToolIssueList, "msgmate-io/open-chat-go-ci", "open", 100, 1, false, false)
	if err != nil {
		t.Fatalf("PlanList: %v", err)
	}
	got := ClassifyListResult(req, 100, 4766, 12000)
	if got.Overflow || got.Hint != "" {
		t.Fatalf("a payload inside the budget must not be classified as overflow: %+v", got)
	}
}

// ci#1220 evidence 2: gh must receive the query as separate terms. Handed over as
// one token it quotes the repo: qualifier's spaces into
// `repo:"owner/name is:issue is:open"`; next to --repo it returns rows of the
// flag's repository.
func TestSearchTermArgsSplitsQualifier(t *testing.T) {
	terms := SearchTermArgs("repo:msgmate-io/open-chat-go-ci is:issue is:open")
	want := []string{"repo:msgmate-io/open-chat-go-ci", "is:issue", "is:open"}
	if len(terms) != len(want) {
		t.Fatalf("want %d terms, got %v", len(want), terms)
	}
	for i := range want {
		if terms[i] != want[i] {
			t.Fatalf("term %d: want %q, got %q", i, want[i], terms[i])
		}
	}
	if got := SearchTermArgs("   "); got != nil {
		t.Fatalf("empty query must have no terms, got %v", got)
	}
}

func TestSearchArgsNoSingleTokenQualifier(t *testing.T) {
	plan, err := PlanSearch(ActionSearchIssues, "repo:msgmate-io/open-chat-go-ci is:issue is:open", "", "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	args := SearchArgs(plan, 50, "number,title,url")
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "repo:\"") {
		t.Fatalf("a repo: qualifier must never be quoted into one token: %q", joined)
	}
	if strings.Contains(joined, "--repo") {
		t.Fatalf("no --repo may be injected next to a query qualifier: %q", joined)
	}
	for _, term := range []string{"repo:msgmate-io/open-chat-go-ci", "is:issue", "is:open"} {
		if !strings.Contains(joined, term) {
			t.Fatalf("search argv lost term %q: %q", term, joined)
		}
	}
}

// The defect that returned another repository's row: a repo: qualifier plus a
// contradicting repo argument. It must be refused, never silently substituted.
func TestPlanSearchRejectsContradictingQualifier(t *testing.T) {
	_, err := PlanSearch(ActionSearchIssues, "repo:msgmate-io/open-chat-go-ci is:issue is:open", "msgmate-io/native-coder-fixture", "")
	if err == nil {
		t.Fatalf("a query qualifier %q contradicting repo %q must be rejected", "msgmate-io/open-chat-go-ci", "msgmate-io/native-coder-fixture")
	}
	if !strings.Contains(err.Error(), "contradict") {
		t.Fatalf("error must explain the contradiction, got %v", err)
	}
}

func TestPlanSearchAcceptsMatchingQualifier(t *testing.T) {
	plan, err := PlanSearch(ActionSearchIssues, "repo:msgmate-io/open-chat-go-ci is:issue is:open", "Msgmate-IO/Open-Chat-Go-CI.git", "")
	if err != nil {
		t.Fatalf("matching qualifier and repo must be accepted: %v", err)
	}
	if plan.RepoFrom != RepoSourceQuery {
		t.Fatalf("the caller's own qualifier must win, got repo_source=%q", plan.RepoFrom)
	}
	if plan.InjectedRepoQualifier {
		t.Fatalf("no qualifier may be injected next to one the query carries: %q", plan.Query)
	}
	if strings.Count(strings.ToLower(plan.Query), "repo:") != 1 {
		t.Fatalf("query must carry exactly one repo: qualifier, got %q", plan.Query)
	}
}

// ci#1220 evidence 3: `gh api search/issues -f q=...` without -X GET is a POST,
// which GitHub answers with 404. The plan must be an explicit GET.
func TestPlanAPIRequestSearchIssuesIsGET(t *testing.T) {
	req, err := PlanAPIRequest("search/issues", "", []string{"q=repo:msgmate-io/open-chat-go-ci is:issue is:open", "per_page=50"})
	if err != nil {
		t.Fatalf("PlanAPIRequest: %v", err)
	}
	if req.Method != "GET" {
		t.Fatalf("search endpoints must be planned as GET, got %q", req.Method)
	}
	args := req.Args()
	if strings.Join(args[:3], " ") != "api -X GET" {
		t.Fatalf("argv must start with an explicit api -X GET, got %v", args[:3])
	}
	if len(req.Params()) != 2 || !strings.HasPrefix(req.Params()[0], "q=") {
		t.Fatalf("search params lost: %v", req.Params())
	}
}

func TestPlanAPIRequestAcceptsLeadingSlashAndInlineQuery(t *testing.T) {
	req, err := PlanAPIRequest("/repos/msgmate-io/open-chat-go-ci/issues?state=open&per_page=100", "", nil)
	if err != nil {
		t.Fatalf("PlanAPIRequest: %v", err)
	}
	if req.Endpoint != "repos/msgmate-io/open-chat-go-ci/issues" {
		t.Fatalf("endpoint not normalized: %q", req.Endpoint)
	}
	if len(req.Params()) != 2 {
		t.Fatalf("inline query parameters lost: %v", req.Params())
	}
}

// A search endpoint is either usable or rejected with a message naming the fix.
func TestPlanAPIRequestSearchRejections(t *testing.T) {
	if _, err := PlanAPIRequest("search/issues", "POST", []string{"q=repo:o/n"}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("POST to a search endpoint must be rejected with a read-only reason, got %v", err)
	}
	if _, err := PlanAPIRequest("search/issues", "", []string{"per_page=5"}); err == nil || !strings.Contains(err.Error(), "q=") {
		t.Fatalf("a search without q= must be rejected with a q= hint, got %v", err)
	}
	if _, err := PlanAPIRequest("search/issues", "", []string{"just-a-value"}); err == nil || !strings.Contains(err.Error(), "key=value") {
		t.Fatalf("a field without = must be rejected, got %v", err)
	}
	if _, err := PlanAPIRequest("  ", "", nil); err == nil || !strings.Contains(err.Error(), "endpoint is required") {
		t.Fatalf("empty endpoint must be rejected, got %v", err)
	}
}

func TestIsSearchEndpoint(t *testing.T) {
	for _, endpoint := range []string{"search/issues", "/search/code", "search/repositories?x=1"} {
		if !IsSearchEndpoint(endpoint) {
			t.Fatalf("%q must be a search endpoint", endpoint)
		}
	}
	if IsSearchEndpoint("repos/o/n/issues") {
		t.Fatalf("a repos/ route must not be a search endpoint")
	}
}

func TestSearchEscapeCommandIsGET(t *testing.T) {
	plan, err := PlanSearch(ActionSearchIssues, "repo:msgmate-io/open-chat-go-ci is:issue is:open", "", "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	escape := SearchEscapeCommand(plan, 50)
	if !strings.Contains(escape, "gh api -X GET search/issues") || !strings.Contains(escape, "per_page=50") {
		t.Fatalf("escape command must be an explicit GET search, got %q", escape)
	}
}
