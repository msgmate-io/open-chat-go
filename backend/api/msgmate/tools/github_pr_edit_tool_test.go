package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// stubGitHubPR is a tiny stateful GitHub stub: it serves GET on the pull
// resource and accepts the PATCH/label writes, mutating the served state so the
// tool's read-back sees the effect.
type stubGitHubPR struct {
	mu        sync.Mutex
	pull      map[string]interface{}
	patchSeen map[string]interface{}
	addLabels []string
	removed   []string
	// patchCalls counts the PATCH requests the tool actually issued, so a
	// refused edit can be pinned as "no write at all" (ci#1232).
	patchCalls int
	// requests records "METHOD /path" for every call the stub served, which
	// lets a test pin that no branch/ref deletion endpoint is ever touched.
	requests []string
	// ignoreWrites makes the stub pretend the write succeeded while never
	// applying it - the "verified:false" read-back path.
	ignoreWrites bool
	// comments records the bodies POSTed to the issue-comments endpoint, in
	// order, so a test can pin the ci#1232 close receipt (and its absence).
	comments []string
	// rejectComments makes the comments endpoint fail, pinning that a close
	// which cannot leave a receipt is refused instead of closing silently.
	rejectComments bool
}

func newStubGitHubPR() *stubGitHubPR {
	return &stubGitHubPR{
		pull: map[string]interface{}{
			"title":    "old title",
			"body":     "old body",
			"state":    "open",
			"html_url": "https://example.test/pull/42",
			"base":     map[string]interface{}{"ref": "dev"},
			"labels":   []interface{}{map[string]interface{}{"name": "keep"}},
		},
	}
}

func (s *stubGitHubPR) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"bad credentials"}`))
			return
		}
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(s.pull)
		case http.MethodPatch:
			decoded := map[string]interface{}{}
			_ = json.NewDecoder(r.Body).Decode(&decoded)
			s.patchCalls++
			s.patchSeen = decoded
			if !s.ignoreWrites {
				for key, value := range decoded {
					if key == "base" {
						s.pull["base"] = map[string]interface{}{"ref": value}
						continue
					}
					s.pull[key] = value
				}
			}
			_ = json.NewEncoder(w).Encode(s.pull)
		case http.MethodPost:
			decoded := map[string]interface{}{}
			_ = json.NewDecoder(r.Body).Decode(&decoded)
			if strings.HasSuffix(r.URL.Path, "/comments") {
				if s.rejectComments {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"message":"comments are not permitted"}`))
					return
				}
				body, _ := decoded["body"].(string)
				s.comments = append(s.comments, body)
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":1}`))
				return
			}
			labels, _ := decoded["labels"].([]interface{})
			for _, label := range labels {
				name, _ := label.(string)
				s.addLabels = append(s.addLabels, name)
				if !s.ignoreWrites {
					s.addLabel(name)
				}
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
		case http.MethodDelete:
			name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			s.removed = append(s.removed, name)
			if !s.ignoreWrites {
				s.removeLabel(name)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

func (s *stubGitHubPR) addLabel(name string) {
	labels, _ := s.pull["labels"].([]interface{})
	for _, label := range labels {
		if existing, ok := label.(map[string]interface{}); ok && existing["name"] == name {
			return
		}
	}
	s.pull["labels"] = append(labels, map[string]interface{}{"name": name})
}

func (s *stubGitHubPR) removeLabel(name string) {
	labels, _ := s.pull["labels"].([]interface{})
	kept := make([]interface{}, 0, len(labels))
	for _, label := range labels {
		if existing, ok := label.(map[string]interface{}); ok && existing["name"] == name {
			continue
		}
		kept = append(kept, label)
	}
	s.pull["labels"] = kept
}

func newStubPREditServer(t *testing.T, stub *stubGitHubPR) string {
	t.Helper()
	server := httptest.NewServer(stub.handler())
	t.Cleanup(server.Close)
	return server.URL
}

// TestGitHubPREditVerifiesTitleAndLabels is the happy path: the edit is applied
// and the read-back confirms it, so the report is verified:true.
func TestGitHubPREditVerifiesTitleAndLabels(t *testing.T) {
	stub := newStubGitHubPR()
	base := newStubPREditServer(t, stub)

	result, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:         "msgmate-io/open-chat-go",
		PullNumber:   42,
		Title:        "new title",
		AddLabels:    []string{"test", "test"},
		RemoveLabels: []string{"keep"},
	})
	if err != nil {
		t.Fatalf("runGitHubPREdit returned an error: %v", err)
	}
	if result["verified"] != true {
		t.Fatalf("expected verified:true, got %v (problems: %v)", result["verified"], result["verification_problems"])
	}
	if stub.patchSeen["title"] != "new title" {
		t.Fatalf("expected the PATCH to carry the new title, got %v", stub.patchSeen)
	}
	if len(stub.addLabels) != 1 || stub.addLabels[0] != "test" {
		t.Fatalf("expected the de-duplicated label add, got %v", stub.addLabels)
	}
	if result["weblink"] != "https://example.test/pull/42" {
		t.Fatalf("expected the pull weblink in the report, got %v", result["weblink"])
	}
}

// TestGitHubPREditReportsUnverifiedReadBack covers the ci#514 criterion 4
// failure path: the write "succeeds" but the read-back does not show it, so the
// tool must report verified:false with the concrete mismatch instead of
// claiming the edit landed.
func TestGitHubPREditReportsUnverifiedReadBack(t *testing.T) {
	stub := newStubGitHubPR()
	stub.ignoreWrites = true
	base := newStubPREditServer(t, stub)

	result, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:       "msgmate-io/open-chat-go",
		PullNumber: 42,
		Title:      "new title",
	})
	if err != nil {
		t.Fatalf("a drifted read-back must not fail the call: %v", err)
	}
	if result["verified"] != false {
		t.Fatalf("expected verified:false, got %v", result["verified"])
	}
	problems, _ := result["verification_problems"].([]string)
	if len(problems) == 0 || !strings.Contains(problems[0], "new title") {
		t.Fatalf("expected the title mismatch in the problems, got %v", result["verification_problems"])
	}
	if note, _ := result["note"].(string); !strings.Contains(note, "do not report the change as done") {
		t.Fatalf("expected the verified:false note, got %q", note)
	}
}

// TestGitHubPREditRefusesRetargetOffTrunk is the trunk guard: a base away from
// `dev` needs an explicit opt-in.
func TestGitHubPREditRefusesRetargetOffTrunk(t *testing.T) {
	stub := newStubGitHubPR()
	base := newStubPREditServer(t, stub)

	_, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:       "msgmate-io/open-chat-go",
		PullNumber: 42,
		Base:       "main",
	})
	if err == nil || !strings.Contains(err.Error(), "allow_base_retarget") {
		t.Fatalf("expected the trunk guard to refuse a retarget off dev, got %v", err)
	}

	// The explicit opt-in goes through.
	result, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:              "msgmate-io/open-chat-go",
		PullNumber:        42,
		Base:              "main",
		AllowBaseRetarget: true,
	})
	if err != nil {
		t.Fatalf("allow_base_retarget must permit the retarget: %v", err)
	}
	if result["verified"] != true {
		t.Fatalf("expected verified:true for the opted-in retarget, got %v", result["verified"])
	}
}

// TestGitHubPREditSkipsRedundantBase pins that a retarget onto the branch the
// PR already targets is not re-applied (no pointless write).
func TestGitHubPREditSkipsRedundantBase(t *testing.T) {
	stub := newStubGitHubPR()
	base := newStubPREditServer(t, stub)

	_, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:              "msgmate-io/open-chat-go",
		PullNumber:        42,
		Base:              "dev",
		AllowBaseRetarget: false,
	})
	if err == nil || !strings.Contains(err.Error(), "nothing to change") {
		t.Fatalf("expected the redundant base to leave nothing to change, got %v", err)
	}
}

// TestGitHubPREditRejectsEmptyEdit pins the input validation.
func TestGitHubPREditRejectsEmptyEdit(t *testing.T) {
	cases := []struct {
		name string
		in   GitHubPREditInput
		want string
	}{
		{name: "bad repo", in: GitHubPREditInput{Repo: "no-slash", PullNumber: 1, Title: "x"}, want: "owner/name"},
		{name: "bad number", in: GitHubPREditInput{Repo: "a/b", PullNumber: 0, Title: "x"}, want: "pull_number"},
		{name: "bad state", in: GitHubPREditInput{Repo: "a/b", PullNumber: 1, State: "merged"}, want: "state must be"},
		{name: "no change", in: GitHubPREditInput{Repo: "a/b", PullNumber: 1}, want: "nothing to change"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runGitHubPREdit(nil, "http://127.0.0.1:1", "test-token", tc.in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q in the error, got %v", tc.want, err)
			}
		})
	}
}

// TestGitHubPREditAcceptsForgivingRepoArgs (ci#1948): agents pass full clone
// URLs and .git suffixed repo names; the tool should resolve them to
// owner/name instead of rejecting the edit.
func TestGitHubPREditAcceptsForgivingRepoArgs(t *testing.T) {
	cases := []string{
		"https://git.msgmate.io/msgmate-io/open-chat-go",
		"https://git.msgmate.io/msgmate-io/open-chat-go.git",
		"git@git.msgmate.io:msgmate-io/open-chat-go.git",
		"msgmate-io/open-chat-go/",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			stub := newStubGitHubPR()
			base := newStubPREditServer(t, stub)

			result, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
				Repo:       raw,
				PullNumber: 42,
				Title:      "new title",
			})
			if err != nil {
				t.Fatalf("expected %q to resolve to owner/name, got error: %v", raw, err)
			}
			if result["verified"] != true {
				t.Fatalf("expected verified:true, got %v", result["verified"])
			}
		})
	}
}

// TestGitHubPREditRunFunctionIsRegistered checks the definition wiring end to
// end: a JSON payload parses into the input type and the token comes from init.
func TestGitHubPREditRunFunctionIsRegistered(t *testing.T) {
	stub := newStubGitHubPR()
	base := newStubPREditServer(t, stub)

	if GitHubPREditToolDef.Name != "github_pr_edit" {
		t.Fatalf("unexpected tool name %q", GitHubPREditToolDef.Name)
	}
	if !GitHubPREditToolDef.RequiresInit {
		t.Fatal("github_pr_edit must require init data to reach the token")
	}

	payload := `{"repo":"msgmate-io/open-chat-go","pull_number":42,"body":"new body"}`
	var in GitHubPREditInput
	if err := json.Unmarshal([]byte(payload), &in); err != nil {
		t.Fatalf("the tool input type does not accept the documented payload: %v", err)
	}
	out, err := GitHubPREditToolDef.RunFunction(in, map[string]interface{}{
		"github_token":    "test-token",
		"github_api_base": base,
	})
	if err != nil {
		t.Fatalf("RunFunction returned an error: %v", err)
	}
	var report map[string]interface{}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("the tool output is not JSON: %v", err)
	}
	if report["verified"] != true {
		t.Fatalf("expected a verified report, got %v", out)
	}
}

// TestGitHubPREditNeedsToken pins the missing-token error and that the token is
// never echoed back.
func TestGitHubPREditNeedsToken(t *testing.T) {
	for _, name := range githubTokenEnvNames {
		t.Setenv(name, "")
	}
	_, err := GitHubPREditToolDef.RunFunction(GitHubPREditInput{
		Repo:       "msgmate-io/open-chat-go",
		PullNumber: 42,
		Title:      "x",
	}, map[string]interface{}{})
	if err == nil || !strings.Contains(err.Error(), "needs a GitHub token") {
		t.Fatalf("expected the missing-token error, got %v", err)
	}
}

// TestNormalizeGitHubLabels pins the trim/dedupe/sort behaviour.
func TestNormalizeGitHubLabels(t *testing.T) {
	got := normalizeGitHubLabels([]string{" test ", "", "Test", "ci"})
	want := []string{"ci", "test"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("expected %v, got %v", want, got)
	}
}

// TestGitHubPREditCloseGuard is the ci#1232 fail-closed table: a close of a
// pull request that carries the standalone merge-gate link must be refused
// unless a force_close + reason is supplied, a close of a pull request in the
// tracker repository itself is refused the same way (ci#1231 was closed there
// and carried no link line at all), an unlinked open-chat-go PR may be closed
// with a reason, and every close must carry state_reason. A refused close must
// issue ZERO PATCH requests, and the tool must never touch a branch/ref
// endpoint.
func TestGitHubPREditCloseGuard(t *testing.T) {
	linkedBody := "## Summary\n\nsome work\n\nCloses msgmate-io/open-chat-go-ci#1231\n"
	unlinkedBody := "## Summary\n\nsome work without a link\n"
	// A line that merely *mentions* the link (bullet, bold, inline) is not the
	// standalone merge-gate line, so it must not trigger the refusal.
	quotedButNotStandalone := "- Closes msgmate-io/open-chat-go-ci#1231\n\n**Closes msgmate-io/open-chat-go-ci#1231**\n"
	// ci#1231 verbatim: a PR in the tracker repository, closed unlinked.
	trackerBody := "A second job-level `if:` made the workflow YAML invalid, so every dispatch was rejected with HTTP 500 and no private run was created. Fold the sandbox toggle into the existing condition.\n"

	cases := []struct {
		name string
		// repo defaults to the code repo when empty.
		repo string
		body string
		in   GitHubPREditInput
		// wantRefused means the call returns an error and issues no PATCH.
		wantRefused bool
		// wantErrContains is a substring of the refusal error.
		wantErrContains string
		// wantStateReason is the state_reason the PATCH must carry.
		wantStateReason string
		// wantState is the state the PATCH must carry; defaults to "closed".
		wantState string
	}{
		{
			name:            "linked PR without close_reason is refused",
			body:            linkedBody,
			in:              GitHubPREditInput{State: "closed"},
			wantRefused:     true,
			wantErrContains: "close_reason",
		},
		{
			name:            "linked PR with close_reason but no force_close is refused",
			body:            linkedBody,
			in:              GitHubPREditInput{State: "closed", CloseReason: "superseded"},
			wantRefused:     true,
			wantErrContains: "merge-gate link",
		},
		{
			name:            "linked PR with force_close but no reason is refused",
			body:            linkedBody,
			in:              GitHubPREditInput{State: "closed", ForceClose: true},
			wantRefused:     true,
			wantErrContains: "close_reason",
		},
		{
			name:            "linked PR with force_close and reason is allowed",
			body:            linkedBody,
			in:              GitHubPREditInput{State: "closed", ForceClose: true, CloseReason: "duplicate of #7"},
			wantStateReason: "not_planned",
		},
		{
			name:            "unlinked PR with close_reason is allowed",
			body:            unlinkedBody,
			in:              GitHubPREditInput{State: "closed", CloseReason: "superseded by #8"},
			wantStateReason: "not_planned",
		},
		{
			name:            "unlinked PR with a non-standalone mention is allowed",
			body:            quotedButNotStandalone,
			in:              GitHubPREditInput{State: "closed", CloseReason: "superseded by #9"},
			wantStateReason: "not_planned",
		},
		{
			// The ci#1231 path: an *unlinked* PR in the tracker repository.
			// Before the S1 fix the guard saw nothing here and closed it.
			name:            "tracker repo unlinked PR without close_reason is refused",
			repo:            "msgmate-io/open-chat-go-ci",
			body:            trackerBody,
			in:              GitHubPREditInput{State: "closed"},
			wantRefused:     true,
			wantErrContains: "close_reason",
		},
		{
			name:            "tracker repo unlinked PR with close_reason but no force_close is refused",
			repo:            "msgmate-io/open-chat-go-ci",
			body:            trackerBody,
			in:              GitHubPREditInput{State: "closed", CloseReason: "superseded"},
			wantRefused:     true,
			wantErrContains: "tracker repository",
		},
		{
			name:            "tracker repo PR is refused even when the repo name is cased differently",
			repo:            "MsgMate-IO/Open-Chat-Go-CI",
			body:            trackerBody,
			in:              GitHubPREditInput{State: "closed", CloseReason: "superseded"},
			wantRefused:     true,
			wantErrContains: "tracker repository",
		},
		{
			name:            "tracker repo PR with force_close and reason is allowed",
			repo:            "msgmate-io/open-chat-go-ci",
			body:            trackerBody,
			in:              GitHubPREditInput{State: "closed", ForceClose: true, CloseReason: "replaced by #1244"},
			wantStateReason: "not_planned",
		},
		{
			// Reopening a tracker PR is not a destructive write: still allowed.
			name:      "tracker repo PR can be reopened",
			repo:      "msgmate-io/open-chat-go-ci",
			body:      trackerBody,
			in:        GitHubPREditInput{State: "open"},
			wantState: "open",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newStubGitHubPR()
			stub.pull["body"] = tc.body
			base := newStubPREditServer(t, stub)

			in := tc.in
			in.Repo = "msgmate-io/open-chat-go"
			if tc.repo != "" {
				in.Repo = tc.repo
			}
			in.PullNumber = 42

			result, err := runGitHubPREdit(nil, base, "test-token", in)
			if tc.wantRefused {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrContains) {
					t.Fatalf("expected a refusal containing %q, got err=%v result=%v", tc.wantErrContains, err, result)
				}
				if stub.patchCalls != 0 {
					t.Fatalf("a refused close must issue zero PATCH requests, saw %d (last patch %v)", stub.patchCalls, stub.patchSeen)
				}
				if stub.pull["state"] != "open" {
					t.Fatalf("a refused close must leave the PR open, stub state is %v", stub.pull["state"])
				}
				// ci#1232: a refused close never reaches the receipt either.
				if len(stub.comments) != 0 {
					t.Fatalf("a refused close must post no receipt comment, saw %v", stub.comments)
				}
			} else {
				if err != nil {
					t.Fatalf("expected the edit to go through: %v", err)
				}
				if stub.patchCalls != 1 {
					t.Fatalf("expected exactly one PATCH, saw %d", stub.patchCalls)
				}
				wantState := tc.wantState
				if wantState == "" {
					wantState = "closed"
				}
				if stub.patchSeen["state"] != wantState {
					t.Fatalf("expected the PATCH to carry state=%s, got %v", wantState, stub.patchSeen)
				}
				if wantState == "closed" {
					if stub.patchSeen["state_reason"] != tc.wantStateReason {
						t.Fatalf("expected the PATCH to carry state_reason=%q, got %v", tc.wantStateReason, stub.patchSeen["state_reason"])
					}
				} else if _, ok := stub.patchSeen["state_reason"]; ok {
					t.Fatalf("a reopen must not carry state_reason, got %v", stub.patchSeen["state_reason"])
				}
				if result["verified"] != true {
					t.Fatalf("expected verified:true, got %v (problems %v)", result["verified"], result["verification_problems"])
				}
				// ci#1232: a sanctioned close leaves exactly one receipt
				// comment carrying the machine-readable marker; a reopen
				// leaves none.
				if wantState != "closed" {
					if len(stub.comments) != 0 {
						t.Fatalf("a reopen must post no receipt comment, saw %v", stub.comments)
					}
					return
				}
				if len(stub.comments) != 1 {
					t.Fatalf("a sanctioned close must post exactly one receipt comment, saw %d (%v)", len(stub.comments), stub.comments)
				}
				if !strings.Contains(stub.comments[0], githubPRCloseReceiptMarker) {
					t.Fatalf("the receipt comment must carry the %q marker, got %q", githubPRCloseReceiptMarker, stub.comments[0])
				}
			}

			// No head-ref / branch deletion call may ever be issued.
			for _, call := range stub.requests {
				if strings.Contains(call, "/git/refs") || strings.Contains(call, "/branches") || strings.Contains(call, "git/ref") {
					t.Fatalf("github_pr_edit must never touch a branch/ref endpoint, saw %q", call)
				}
			}
		})
	}
}

// TestGitHubPREditCloseReceipt carries, is machine readable and identifies the
// pull request, the actor and the reason (ci#1232): a later close *without* this
// comment is then provably not a typed close.
func TestGitHubPREditCloseReceipt(t *testing.T) {
	stub := newStubGitHubPR()
	stub.pull["body"] = "## Summary\n\nwork\n\nCloses msgmate-io/open-chat-go-ci#1231\n"
	base := newStubPREditServer(t, stub)

	_, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:        "msgmate-io/open-chat-go",
		PullNumber:  42,
		State:       "closed",
		CloseReason: "superseded by #43",
		ForceClose:  true,
		ClosedBy:    "tbscode",
	})
	if err != nil {
		t.Fatalf("expected the close to go through: %v", err)
	}
	if len(stub.comments) != 1 {
		t.Fatalf("expected exactly one receipt comment, saw %d (%v)", len(stub.comments), stub.comments)
	}
	receipt := stub.comments[0]
	for _, want := range []string{
		githubPRCloseReceiptMarker,
		"msgmate-io/open-chat-go#42",
		"tbscode",
		"superseded by #43",
		"Closes msgmate-io/open-chat-go-ci#1231",
	} {
		if !strings.Contains(receipt, want) {
			t.Fatalf("the receipt comment must mention %q, got:\n%s", want, receipt)
		}
	}
	// The receipt is posted *before* the state write, so a close can never land
	// without its trace.
	var postIdx, patchIdx = -1, -1
	for i, call := range stub.requests {
		switch {
		case call == "POST /repos/msgmate-io/open-chat-go/issues/42/comments":
			postIdx = i
		case call == "PATCH /repos/msgmate-io/open-chat-go/pulls/42":
			patchIdx = i
		}
	}
	if postIdx < 0 || patchIdx < 0 || postIdx > patchIdx {
		t.Fatalf("the receipt comment must be posted before the close PATCH, saw %v", stub.requests)
	}
}

// TestGitHubPREditCloseRefusesWithoutReceipt pins the fail-closed half: if the
// receipt comment cannot be posted, the pull request stays open (ci#1232).
func TestGitHubPREditCloseRefusesWithoutReceipt(t *testing.T) {
	stub := newStubGitHubPR()
	stub.rejectComments = true
	base := newStubPREditServer(t, stub)

	result, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:        "msgmate-io/open-chat-go",
		PullNumber:  42,
		State:       "closed",
		CloseReason: "superseded by #43",
		ClosedBy:    "tbscode",
	})
	if err == nil || !strings.Contains(err.Error(), "close receipt comment") {
		t.Fatalf("expected a refusal mentioning the close receipt comment, got err=%v result=%v", err, result)
	}
	if stub.patchCalls != 0 {
		t.Fatalf("a close without a receipt must issue zero PATCH requests, saw %d", stub.patchCalls)
	}
	if stub.pull["state"] != "open" {
		t.Fatalf("the pull request must stay open, stub state is %v", stub.pull["state"])
	}
}

// TestGitHubPREditNoReceiptForNonClose pins that the receipt is scoped to
// closes: a label/title edit posts no comment at all (ci#1232).
func TestGitHubPREditNoReceiptForNonClose(t *testing.T) {
	stub := newStubGitHubPR()
	base := newStubPREditServer(t, stub)

	if _, err := runGitHubPREdit(nil, base, "test-token", GitHubPREditInput{
		Repo:       "msgmate-io/open-chat-go",
		PullNumber: 42,
		Title:      "a new title",
	}); err != nil {
		t.Fatalf("expected the edit to go through: %v", err)
	}
	if len(stub.comments) != 0 {
		t.Fatalf("a non-close edit must post no receipt comment, saw %v", stub.comments)
	}
}
