package forge

import "testing"

// TestCI1207ResolveForgeFromURLs pins the URL/host forms the automatic
// development loop hands to the resolver: web issue/pull URLs, API URLs, git
// remotes (https and scp style) and bare hosts. The ci tracker lives on
// git.msgmate.io since the Forgejo migration, while the code repos stay on
// github.com, so a wrong resolution silently posts to the wrong host.
func TestCI1207ResolveForgeFromURLs(t *testing.T) {
	cases := []struct {
		in       string
		wantKind Kind
		wantAPI  string
		wantWeb  string
		ok       bool
	}{
		{
			in:       "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			wantKind: KindForgejo,
			wantAPI:  "https://git.msgmate.io/api/v1",
			wantWeb:  "https://git.msgmate.io",
			ok:       true,
		},
		{
			in:       "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/833",
			wantKind: KindForgejo,
			wantAPI:  "https://git.msgmate.io/api/v1",
			wantWeb:  "https://git.msgmate.io",
			ok:       true,
		},
		{
			in:       "git@git.msgmate.io:msgmate-io/open-chat-go-ci.git",
			wantKind: KindForgejo,
			wantAPI:  "https://git.msgmate.io/api/v1",
			wantWeb:  "https://git.msgmate.io",
			ok:       true,
		},
		{
			in:       "git.msgmate.io",
			wantKind: KindForgejo,
			wantAPI:  "https://git.msgmate.io/api/v1",
			wantWeb:  "https://git.msgmate.io",
			ok:       true,
		},
		{
			in:       "https://github.com/msgmate-io/open-chat-go/issues/1207",
			wantKind: KindGitHub,
			wantAPI:  "https://api.github.com",
			wantWeb:  "https://github.com",
			ok:       true,
		},
		{
			in:       "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1",
			wantKind: KindGitHub,
			wantAPI:  "https://api.github.com",
			wantWeb:  "https://github.com",
			ok:       true,
		},
		{in: "https://example.com/foo/bar/issues/1", ok: false},
		{in: "   ", ok: false},
	}
	for _, tc := range cases {
		target, ok := Resolve(tc.in)
		if ok != tc.ok {
			t.Fatalf("Resolve(%q) ok = %v, want %v", tc.in, ok, tc.ok)
		}
		if !tc.ok {
			continue
		}
		if target.Kind != tc.wantKind || target.APIBase != tc.wantAPI || target.WebBase != tc.wantWeb {
			t.Fatalf("Resolve(%q) = %+v, want kind=%s api=%s web=%s", tc.in, target, tc.wantKind, tc.wantAPI, tc.wantWeb)
		}
		if !target.Known() {
			t.Fatalf("Resolve(%q) returned an unknown target", tc.in)
		}
	}
}

// TestCI1207ResolveTargetPrefersConfigThenURL pins the resolution order the
// executor uses: explicit forge kind first, then the URL hint, and only then
// the GitHub default that keeps existing GitHub dispatches working.
func TestCI1207ResolveTargetPrefersConfigThenURL(t *testing.T) {
	if got := ResolveTarget("forgejo", "https://github.com/o/r/issues/1"); got.Kind != KindForgejo {
		t.Fatalf("an explicit forge kind must win, got %+v", got)
	}
	if got := ResolveTarget("", "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"); got.Kind != KindForgejo {
		t.Fatalf("a forgejo URL hint must select forgejo, got %+v", got)
	}
	if got := ResolveTarget("", ""); got.Kind != KindGitHub || got.APIBase != gitHubAPIBase {
		t.Fatalf("the default target must stay public GitHub, got %+v", got)
	}
	if got := ResolveTarget("nonsense", "nonsense"); got.Kind != KindGitHub {
		t.Fatalf("an unresolvable config must fall back to github, got %+v", got)
	}
	for _, kind := range []string{"github", "GitHub", " gh "} {
		if got, ok := FromKind(kind); !ok || got.Kind != KindGitHub {
			t.Fatalf("FromKind(%q) = %+v, %v", kind, got, ok)
		}
	}
	for _, kind := range []string{"forgejo", "Forgejo", "gitea"} {
		if got, ok := FromKind(kind); !ok || got.Kind != KindForgejo {
			t.Fatalf("FromKind(%q) = %+v, %v", kind, got, ok)
		}
	}
	if _, ok := FromKind("bitbucket"); ok {
		t.Fatal("an unsupported forge must not resolve")
	}
}

// TestCI1207EndpointsPerForge pins the concrete REST endpoints for the ticket
// the loop is driven from: a comment on ci#1207 and a review on a ci pull
// request, on git.msgmate.io, plus the GitHub equivalent that must stay
// byte-identical.
func TestCI1207EndpointsPerForge(t *testing.T) {
	forgejo := Forgejo()
	if got, want := forgejo.IssueCommentURL("msgmate-io/open-chat-go-ci", 1207), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("forgejo comment endpoint = %q, want %q", got, want)
	}
	if got, want := forgejo.PullReviewURL("msgmate-io/open-chat-go-ci", 833), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/833/reviews"; got != want {
		t.Fatalf("forgejo review endpoint = %q, want %q", got, want)
	}
	if got, want := forgejo.IssueURL("/msgmate-io/open-chat-go-ci/", 1207), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("forgejo issue endpoint = %q, want %q", got, want)
	}

	github := GitHub()
	if got, want := github.IssueCommentURL("msgmate-io/open-chat-go", 1207), "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207/comments"; got != want {
		t.Fatalf("github comment endpoint = %q, want %q", got, want)
	}
	if got, want := github.PullReviewURL("msgmate-io/open-chat-go", 927), "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/927/reviews"; got != want {
		t.Fatalf("github review endpoint = %q, want %q", got, want)
	}

	// Invalid inputs must not produce half-built endpoints.
	var unknown Target
	if unknown.IssueCommentURL("o/r", 1) != "" || unknown.PullReviewURL("o/r", 1) != "" {
		t.Fatal("an unknown target must not render endpoints")
	}
	if github.IssueCommentURL("", 1) != "" || github.IssueCommentURL("o/r", 0) != "" {
		t.Fatal("a missing repo or number must not render an endpoint")
	}
}

// TestCI1207EndpointsFromDispatchURLs pins that the URLs carried by a dispatch
// (web or API form, GitHub or Forgejo) are rebased onto the target forge's API
// root - the exact hop that broke when the ci tracker moved to git.msgmate.io
// and a `pull_url` still had to be posted to Forgejo's API.
func TestCI1207EndpointsFromDispatchURLs(t *testing.T) {
	forgejo := Forgejo()
	if got, want := forgejo.CommentEndpointForIssueURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("web issue url -> %q, want %q", got, want)
	}
	if got, want := forgejo.CommentEndpointForIssueURL("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("api issue url -> %q, want %q", got, want)
	}
	if got, want := forgejo.ReviewEndpointForPullURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/833"), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/833/reviews"; got != want {
		t.Fatalf("web pull url -> %q, want %q", got, want)
	}
	if got, want := forgejo.ReviewEndpointForPullURL("https://github.com/msgmate-io/open-chat-go/pull/927"), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/927/reviews"; got != want {
		t.Fatalf("cross-forge pull url -> %q, want %q", got, want)
	}
	if got := forgejo.CommentEndpointForIssueURL("https://github.com/msgmate-io/open-chat-go/issues/7"); got != "" {
		// github.com resolves, so the slug+number are known: it rebases onto the
		// forgejo API root - that is intended, the target decides the host.
		if got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/issues/7/comments" {
			t.Fatalf("unexpected cross-forge comment endpoint %q", got)
		}
	}
	for _, bad := range []string{"", "https://example.com/o/r/issues/1", "https://github.com/o/r"} {
		if got := forgejo.CommentEndpointForIssueURL(bad); got != "" {
			t.Fatalf("CommentEndpointForIssueURL(%q) = %q, want empty", bad, got)
		}
	}
	if got := IssueNumberFromURL("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207#issuecomment-5"); got != 1207 {
		t.Fatalf("IssueNumberFromURL = %d, want 1207", got)
	}
	if got := IssueNumberFromURL("https://example.com/o/r/pulls/not-a-number"); got != 0 {
		t.Fatalf("IssueNumberFromURL(no number) = %d, want 0", got)
	}
}

// TestCI1207ReviewEventsPerForge pins the review verdict spelling. Forgejo
// rejects GitHub's APPROVE ("invalid event"), which silently lost every review
// verdict of the review role and stopped the loop's self-check from ever
// observing review_submitted.
func TestCI1207ReviewEventsPerForge(t *testing.T) {
	forgejo := Forgejo()
	github := GitHub()
	cases := []struct {
		in          string
		wantForgejo string
		wantGitHub  string
	}{
		{"APPROVE", "APPROVED", "APPROVE"},
		{"approved", "APPROVED", "APPROVE"},
		{"REQUEST_CHANGES", "REQUEST_CHANGES", "REQUEST_CHANGES"},
		{"request-changes", "REQUEST_CHANGES", "REQUEST_CHANGES"},
		{"COMMENT", "COMMENT", "COMMENT"},
		{"", "COMMENT", "COMMENT"},
		{"LGTM", "COMMENT", "COMMENT"},
	}
	for _, tc := range cases {
		if got := forgejo.ReviewEvent(tc.in); got != tc.wantForgejo {
			t.Fatalf("forgejo ReviewEvent(%q) = %q, want %q", tc.in, got, tc.wantForgejo)
		}
		if got := github.ReviewEvent(tc.in); got != tc.wantGitHub {
			t.Fatalf("github ReviewEvent(%q) = %q, want %q", tc.in, got, tc.wantGitHub)
		}
	}
}

// TestCI1207AuthAndAcceptHeaders pins the wire details that differ per forge:
// GitHub wants "Bearer", Forgejo wants "token"; sending the wrong scheme reads
// like a permissions problem (401) and stalls the loop.
func TestCI1207AuthAndAcceptHeaders(t *testing.T) {
	if got := GitHub().AuthHeader("abc"); got != "Bearer abc" {
		t.Fatalf("github auth header = %q", got)
	}
	if got := Forgejo().AuthHeader("abc"); got != "token abc" {
		t.Fatalf("forgejo auth header = %q", got)
	}
	if got := Forgejo().AuthHeader("   "); got != "" {
		t.Fatalf("an empty token must not render a header, got %q", got)
	}
	if got := GitHub().AcceptHeader(); got != "application/vnd.github+json" {
		t.Fatalf("github accept header = %q", got)
	}
	if got := Forgejo().AcceptHeader(); got != "application/json" {
		t.Fatalf("forgejo accept header = %q", got)
	}
}

// TestCI1207HumanURLs pins that the links relayed into chat messages and
// coding-agent triggers are browsable on both forges: the tracker link must
// point at git.msgmate.io, not at an api path, and an already-human GitHub link
// must stay untouched.
func TestCI1207HumanURLs(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/833",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/833",
		},
		{
			"https://api.github.com/repos/msgmate-io/open-chat-go/issues/1207",
			"https://github.com/msgmate-io/open-chat-go/issues/1207",
		},
		{
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			"https://github.com/msgmate-io/open-chat-go/pulls/927",
			"https://github.com/msgmate-io/open-chat-go/pulls/927",
		},
		{"  https://example.com/x  ", "https://example.com/x"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := HumanURL(tc.in); got != tc.want {
			t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got, want := Forgejo().HumanIssueURL("msgmate-io/open-chat-go-ci", 1207), "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("forgejo human issue url = %q, want %q", got, want)
	}
	if got, want := GitHub().HumanIssueURL("msgmate-io/open-chat-go", 1207), "https://github.com/msgmate-io/open-chat-go/issues/1207"; got != want {
		t.Fatalf("github human issue url = %q, want %q", got, want)
	}
}

// TestCI1207RepoFromURL pins the repository slug extraction the endpoint hop
// depends on.
func TestCI1207RepoFromURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/833", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci.git", "msgmate-io/open-chat-go-ci"},
		{"https://github.com/msgmate-io/open-chat-go/issues/1", "msgmate-io/open-chat-go"},
		{"https://example.com/o/r/issues/1", ""},
		{"https://git.msgmate.io/", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := RepoFromURL(tc.in); got != tc.want {
			t.Fatalf("RepoFromURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
