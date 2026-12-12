package githubsearch

import (
	"strings"
	"testing"
)

const (
	fixtureRepo  = "msgmate-io/native-coder-fixture"
	trackerRepo  = "msgmate-io/open-chat-go-ci"
	workspaceOgn = fixtureRepo
)

// TestResolveSearchPlanRepoArgumentBeatsWorkspaceOrigin pins ci#1220(b): the
// explicit `repo` argument is honoured and the workspace origin never replaces
// it.
func TestResolveSearchPlanRepoArgumentBeatsWorkspaceOrigin(t *testing.T) {
	plan, err := PlanSearch(ActionSearchIssues, "state:open typed github tools", trackerRepo, fixtureRepo)
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if plan.Repo != trackerRepo {
		t.Fatalf("repo = %q, want %q (the caller's repo argument must win over the workspace origin)", plan.Repo, trackerRepo)
	}
	if plan.RepoFrom != RepoSourceArgument {
		t.Fatalf("repo_source = %q, want %q", plan.RepoFrom, RepoSourceArgument)
	}
	if !plan.InjectedRepoQualifier {
		t.Fatal("expected the resolved scope to be injected as a repo: qualifier")
	}
	if !strings.Contains(plan.Query, "repo:"+trackerRepo) {
		t.Fatalf("query = %q, want a repo:%s qualifier", plan.Query, trackerRepo)
	}
	if strings.Contains(plan.Query, fixtureRepo) {
		t.Fatalf("query = %q must not mention the workspace origin %q", plan.Query, fixtureRepo)
	}
	if got := RepoArgs(plan); len(got) != 2 || got[0] != "--repo" || got[1] != trackerRepo {
		t.Fatalf("RepoArgs = %v, want [--repo %s]", got, trackerRepo)
	}
}

// TestResolveSearchPlanHonoursQueryRepoQualifier pins the qualifier half of
// ci#1220(b): a query that already carries `repo:` keeps that scope, and no
// second scope (and no --repo flag) is injected next to it.
func TestResolveSearchPlanHonoursQueryRepoQualifier(t *testing.T) {
	query := "repo:msgmate-io/open-chat-go-ci typed github tools"
	plan, err := PlanSearch(ActionSearchIssues, query, "", fixtureRepo)
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if plan.Query != query {
		t.Fatalf("query = %q, want the caller's query unchanged (%q)", plan.Query, query)
	}
	if plan.Repo != trackerRepo {
		t.Fatalf("repo = %q, want the query qualifier %q", plan.Repo, trackerRepo)
	}
	if plan.RepoFrom != RepoSourceQuery {
		t.Fatalf("repo_source = %q, want %q", plan.RepoFrom, RepoSourceQuery)
	}
	if plan.InjectedRepoQualifier {
		t.Fatal("no scope may be injected into a query that already carries one")
	}
	if strings.Count(strings.ToLower(plan.Query), "repo:") != 1 {
		t.Fatalf("query = %q, want exactly one repo: qualifier", plan.Query)
	}
	if strings.Contains(plan.Query, fixtureRepo) {
		t.Fatalf("query = %q must not be widened to the workspace origin", plan.Query)
	}
	if got := RepoArgs(plan); got != nil {
		t.Fatalf("RepoArgs = %v, want nil: --repo next to a repo: qualifier is the ci#1220(b) substitution", got)
	}
}

// TestResolveSearchPlanQueryQualifierBeatsRepoArgument documents the one case
// where the caller's own query wins over the argument: passing both is a
// contradictory input, so the query is sent untouched (never two scopes).
func TestResolveSearchPlanQueryQualifierBeatsRepoArgument(t *testing.T) {
	query := "org:msgmate-io typed github tools"
	plan, err := PlanSearch(ActionSearchIssues, query, trackerRepo, "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if plan.Query != query {
		t.Fatalf("query = %q, want %q", plan.Query, query)
	}
	if plan.Repo != trackerRepo {
		t.Fatalf("repo = %q, want the resolved argument %q", plan.Repo, trackerRepo)
	}
	if got := RepoArgs(plan); got != nil {
		t.Fatalf("RepoArgs = %v, want nil: the query carries its own org: scope", got)
	}
}

// TestResolveSearchPlanWorkspaceFallbackIsExplicit covers the remaining
// precedence rungs: workspace origin only when nothing else scoped the search,
// and a genuine global search when even that is missing.
func TestResolveSearchPlanWorkspaceFallbackIsExplicit(t *testing.T) {
	plan, err := PlanSearch(ActionSearchCode, "resolveGithubRepo", "", workspaceOgn)
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if plan.Repo != fixtureRepo || plan.RepoFrom != RepoSourceWorkspace {
		t.Fatalf("plan = %+v, want repo %q from %q", plan, fixtureRepo, RepoSourceWorkspace)
	}
	if !plan.InjectedRepoQualifier {
		t.Fatal("the workspace fallback must be labelled as injected so the caller can see it")
	}

	global, err := PlanSearch(ActionSearchCode, "resolveGithubRepo", "", "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if global.Repo != "" || global.InjectedRepoQualifier || global.RepoFrom != "" {
		t.Fatalf("plan = %+v, want an unscoped global search", global)
	}
}

// TestResolveSearchPlanValidatesInputs keeps the argument contract honest.
func TestResolveSearchPlanValidatesInputs(t *testing.T) {
	if _, err := PlanSearch(ActionSearchIssues, "   ", trackerRepo, ""); err == nil {
		t.Fatal("an empty query must be rejected")
	}
	if _, err := PlanSearch(ActionSearchIssues, "x", "not-a-repo", ""); err == nil {
		t.Fatal("a repo argument without owner/name must be rejected")
	}
	if _, err := PlanSearch(ActionSearchCode, "x", "", "also-not-a-repo"); err == nil {
		t.Fatal("a malformed workspace origin must be rejected instead of being searched against")
	}
	plan, err := PlanSearch(ActionSearchCode, "x", trackerRepo+".git", "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if plan.Repo != trackerRepo {
		t.Fatalf("repo = %q, want the .git suffix stripped (%q)", plan.Repo, trackerRepo)
	}
}

// TestClassifyCodeSearchEmptyPrivateScopeIsUnavailable pins ci#1220(a): an empty
// result for a repo-scoped search is reported as unavailable, never as "no
// matches", so a caller cannot conclude that the code is absent.
func TestClassifyCodeSearchEmptyPrivateScopeIsUnavailable(t *testing.T) {
	plan, err := PlanSearch(ActionSearchCode, "resolveGithubRepo", trackerRepo, fixtureRepo)
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	outcome, err := ClassifyCodeSearch(plan, 0, 0, "")
	if err != nil {
		t.Fatalf("ClassifyCodeSearch: %v", err)
	}
	if outcome.Available {
		t.Fatal("an empty repo-scoped code search must be classified as unavailable")
	}
	if outcome.Count != 0 {
		t.Fatalf("count = %d, want 0", outcome.Count)
	}
	if !strings.Contains(outcome.Reason, trackerRepo) {
		t.Fatalf("reason = %q, want it to name the searched repo %q", outcome.Reason, trackerRepo)
	}
	if !strings.Contains(outcome.Reason, "github_file_read") {
		t.Fatalf("reason = %q, want an actionable fallback (github_file_read/coder_read)", outcome.Reason)
	}

	payload := CodeSearchPayload(plan, nil, outcome, false)
	if payload["search_available"] != false {
		t.Fatalf("search_available = %v, want false", payload["search_available"])
	}
	if payload["count"] != 0 {
		t.Fatalf("count = %v, want 0", payload["count"])
	}
	matches, ok := payload["matches"].([]interface{})
	if !ok || len(matches) != 0 {
		t.Fatalf("matches = %#v, want an empty list", payload["matches"])
	}
	if reason, _ := payload["reason"].(string); !strings.Contains(reason, "unavailable") {
		t.Fatalf("reason = %q, want an explicit unavailable explanation", reason)
	}
	if payload["repo"] != trackerRepo {
		t.Fatalf("repo = %v, want %q", payload["repo"], trackerRepo)
	}

	// The same empty result from a global search is a genuine no-match.
	global, err := PlanSearch(ActionSearchCode, "resolveGithubRepo", "", "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	globalOutcome, err := ClassifyCodeSearch(global, 0, 0, "")
	if err != nil {
		t.Fatalf("ClassifyCodeSearch: %v", err)
	}
	if !globalOutcome.Available || globalOutcome.Reason != "" {
		t.Fatalf("global outcome = %+v, want an available, empty result", globalOutcome)
	}
}

// TestClassifyCodeSearchWithMatches verifies a non-empty scoped result stays a
// normal, available result and that the payload reports the matches.
func TestClassifyCodeSearchWithMatches(t *testing.T) {
	plan, err := PlanSearch(ActionSearchCode, "resolveGithubRepo", trackerRepo, "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	outcome, err := ClassifyCodeSearch(plan, 3, 0, "")
	if err != nil {
		t.Fatalf("ClassifyCodeSearch: %v", err)
	}
	if !outcome.Available || outcome.Count != 3 || outcome.Reason != "" {
		t.Fatalf("outcome = %+v, want an available result with 3 matches", outcome)
	}
	payload := CodeSearchPayload(plan, []interface{}{"a", "b", "c"}, outcome, true)
	if payload["search_available"] != true {
		t.Fatalf("search_available = %v, want true", payload["search_available"])
	}
	if payload["count"] != 3 {
		t.Fatalf("count = %v, want 3", payload["count"])
	}
	if _, present := payload["reason"]; present {
		t.Fatal("an available search must not carry a reason")
	}
	if payload["truncated"] != true {
		t.Fatalf("truncated = %v, want true", payload["truncated"])
	}
}

// TestClassifyCodeSearchFailures keeps hard failures hard: a non-zero exit is an
// error (with the stderr detail), never an empty match list.
func TestClassifyCodeSearchFailures(t *testing.T) {
	plan, err := PlanSearch(ActionSearchCode, "resolveGithubRepo", trackerRepo, "")
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	if _, err := ClassifyCodeSearch(plan, 0, 1, "gh: HTTP 403: code search is not enabled for this repository"); err == nil {
		t.Fatal("a non-zero exit must surface as an error")
	} else if !strings.Contains(err.Error(), "403") {
		t.Fatalf("error = %v, want it to carry the stderr detail", err)
	}
	if _, err := ClassifyCodeSearch(plan, -1, 0, ""); err == nil {
		t.Fatal("a negative match count must surface as an error")
	}
}

// TestIssueSearchPayloadEchoesEffectiveScope pins the observability half of
// ci#1220(b): the payload always states which repo the search really ran
// against and where that scope came from.
func TestIssueSearchPayloadEchoesEffectiveScope(t *testing.T) {
	plan, err := PlanSearch(ActionSearchIssues, "repo:msgmate-io/open-chat-go-ci typed github tools", "", fixtureRepo)
	if err != nil {
		t.Fatalf("PlanSearch: %v", err)
	}
	payload := IssueSearchPayload(plan, []interface{}{map[string]interface{}{"number": float64(1220)}}, false)
	if payload["repo"] != trackerRepo {
		t.Fatalf("repo = %v, want %q", payload["repo"], trackerRepo)
	}
	if payload["repo_source"] != RepoSourceQuery {
		t.Fatalf("repo_source = %v, want %q", payload["repo_source"], RepoSourceQuery)
	}
	if payload["repo_scope_injected"] != false {
		t.Fatalf("repo_scope_injected = %v, want false", payload["repo_scope_injected"])
	}
	if payload["query_carries_scope"] != true {
		t.Fatalf("query_carries_scope = %v, want true", payload["query_carries_scope"])
	}
	if payload["count"] != 1 {
		t.Fatalf("count = %v, want 1", payload["count"])
	}
	if payload["query"] != plan.Query {
		t.Fatalf("query = %v, want the plan query %q", payload["query"], plan.Query)
	}
}
