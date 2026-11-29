package githubpr

// Tests for the Forgejo half of github_pr_update_branch (ci#1207). The automatic
// development loop of ci.msgmate.io runs on git.msgmate.io, whose swagger spec
// defines the same write as POST /repos/{o}/{r}/pulls/{n}/update (200 on
// success, 409 on a conflict, no request body). These cases pin the route, the
// method, the absent body, the plain-JSON accept header, the 409 mapping and the
// Forgejo credential routing, all against an httptest stub (no network).

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newForgejoStub wires a Client onto a test server that does not assert a fixed
// token, so a case can check the credential routing itself.
func newForgejoStub(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, call stubCall)) (*Client, *[]stubCall) {
	t.Helper()
	calls := &[]stubCall{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		call := stubCall{
			Method: r.Method,
			Path:   r.URL.Path,
			Body:   string(raw),
		}
		*calls = append(*calls, call)
		handler(w, r, call)
	}))
	t.Cleanup(server.Close)
	return &Client{
		HTTPClient:  server.Client(),
		BaseURL:     server.URL,
		DefaultRepo: "msgmate-io/open-chat-go-ci",
		Forge:       "forgejo",
	}, calls
}

// TestUpdateBranchForgejoPostsUpdateRoute is the happy path on the self-hosted
// instance: POST .../pulls/{n}/update with no body, plain-JSON accept, then the
// re-read proves the head moved.
func TestUpdateBranchForgejoPostsUpdateRoute(t *testing.T) {
	var accept, apiVersion string
	client, calls := newForgejoStub(t, func(w http.ResponseWriter, r *http.Request, call stubCall) {
		accept = r.Header.Get("Accept")
		apiVersion = r.Header.Get("X-GitHub-Api-Version")
		switch {
		case call.Method == http.MethodPost && call.Path == "/repos/msgmate-io/open-chat-go-ci/pulls/1207/update":
			// Forgejo answers 200 with an empty body.
			w.WriteHeader(http.StatusOK)
		case call.Method == http.MethodGet && call.Path == "/repos/msgmate-io/open-chat-go-ci/pulls/1207":
			// Forgejo's PullRequest has no mergeable_state; mergeable carries it.
			writeJSON(t, w, http.StatusOK, `{"number":1207,"mergeable":true,"head":{"sha":"forgejonew777"}}`)
		default:
			t.Errorf("unexpected request %s %s", call.Method, call.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	result, err := client.UpdateBranch(context.Background(), UpdateBranchRequest{
		Number:          1207,
		ExpectedHeadSHA: "forgejoold111",
	})
	if err != nil {
		t.Fatalf("UpdateBranch returned error: %v", err)
	}
	if result.State != StateUpdated {
		t.Fatalf("state = %q, want %q", result.State, StateUpdated)
	}
	if !result.Verified {
		t.Fatalf("verified = false (%s), want true", result.VerificationError)
	}
	if result.HeadSHA != "forgejonew777" {
		t.Errorf("head sha = %q, want forgejonew777", result.HeadSHA)
	}
	if result.MergeStateStatus != "CLEAN" {
		t.Errorf("merge_state_status = %q, want CLEAN (derived from mergeable)", result.MergeStateStatus)
	}
	if accept != "application/json" {
		t.Errorf("Accept = %q, want the plain JSON media type Forgejo answers", accept)
	}
	if apiVersion != "" {
		t.Errorf("X-GitHub-Api-Version = %q, want it absent on the Forgejo surface", apiVersion)
	}
	if len(*calls) != 2 {
		t.Fatalf("made %d calls, want 2 (POST then GET)", len(*calls))
	}
	if (*calls)[0].Body != "" {
		t.Errorf("POST body = %q, want no body (Forgejo's update endpoint takes none)", (*calls)[0].Body)
	}
}

// TestUpdateBranchForgejoConflictIsStructured pins Forgejo's 409 as the same
// non-error merge-conflict answer GitHub reports as 422.
func TestUpdateBranchForgejoConflictIsStructured(t *testing.T) {
	client, _ := newForgejoStub(t, func(w http.ResponseWriter, r *http.Request, call stubCall) {
		switch {
		case call.Method == http.MethodPost:
			writeJSON(t, w, http.StatusConflict, `{"message":"merge conflict between base and head"}`)
		case call.Method == http.MethodGet:
			writeJSON(t, w, http.StatusOK, `{"number":1207,"mergeable":false,"head":{"sha":"samehead222"}}`)
		default:
			t.Errorf("unexpected request %s %s", call.Method, call.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	result, err := client.UpdateBranch(context.Background(), UpdateBranchRequest{Number: 1207})
	if err != nil {
		t.Fatalf("a 409 conflict must not be an error, got %v", err)
	}
	if result.State != StateMergeConflict {
		t.Fatalf("state = %q, want %q", result.State, StateMergeConflict)
	}
	if result.Verified {
		t.Errorf("verified = true for a merge conflict, want false")
	}
	if result.MergeStateStatus != "DIRTY" {
		t.Errorf("merge_state_status = %q, want DIRTY", result.MergeStateStatus)
	}
}

// TestUpdateBranchForgejoAlreadyUpToDate covers a 409 whose message says the
// branch is already current: that stays a normal answer, not a conflict.
func TestUpdateBranchForgejoAlreadyUpToDate(t *testing.T) {
	client, _ := newForgejoStub(t, func(w http.ResponseWriter, r *http.Request, call stubCall) {
		switch {
		case call.Method == http.MethodPost:
			writeJSON(t, w, http.StatusConflict, `{"message":"pull request is already up to date"}`)
		case call.Method == http.MethodGet:
			writeJSON(t, w, http.StatusOK, `{"number":1207,"mergeable":true,"head":{"sha":"samehead333"}}`)
		default:
			t.Errorf("unexpected request %s %s", call.Method, call.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	result, err := client.UpdateBranch(context.Background(), UpdateBranchRequest{Number: 1207})
	if err != nil {
		t.Fatalf("UpdateBranch returned error: %v", err)
	}
	if result.State != StateAlreadyUpToDate {
		t.Fatalf("state = %q, want %q", result.State, StateAlreadyUpToDate)
	}
	if !result.Verified {
		t.Errorf("verified = false (%s), want true", result.VerificationError)
	}
}

// TestForgeSelectionAndRouting pins how the surface is chosen and what each one
// renders, without any HTTP call.
func TestForgeSelectionAndRouting(t *testing.T) {
	cases := []struct {
		name       string
		client     *Client
		wantForge  string
		wantPath   string
		wantMethod string
	}{
		{
			name:       "github default",
			client:     &Client{},
			wantForge:  "github",
			wantPath:   "/repos/msgmate-io/open-chat-go/pulls/7/update-branch",
			wantMethod: http.MethodPut,
		},
		{
			name:       "github api base",
			client:     &Client{BaseURL: "https://api.github.com"},
			wantForge:  "github",
			wantPath:   "/repos/msgmate-io/open-chat-go/pulls/7/update-branch",
			wantMethod: http.MethodPut,
		},
		{
			name:       "self-hosted base url is forgejo",
			client:     &Client{BaseURL: "https://git.msgmate.io/api/v1"},
			wantForge:  "forgejo",
			wantPath:   "/repos/msgmate-io/open-chat-go/pulls/7/update",
			wantMethod: http.MethodPost,
		},
		{
			name:       "explicit forge wins over the base url",
			client:     &Client{BaseURL: "https://api.github.com", Forge: "forgejo"},
			wantForge:  "forgejo",
			wantPath:   "/repos/msgmate-io/open-chat-go/pulls/7/update",
			wantMethod: http.MethodPost,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.client.forge(); got != tc.wantForge {
				t.Fatalf("forge() = %q, want %q", got, tc.wantForge)
			}
			path, method := tc.client.updateBranchRoute("msgmate-io/open-chat-go", 7)
			if path != tc.wantPath {
				t.Errorf("path = %q, want %q", path, tc.wantPath)
			}
			if method != tc.wantMethod {
				t.Errorf("method = %q, want %q", method, tc.wantMethod)
			}
		})
	}
}

// TestUpdateBranchBodyPerSurface pins the body: GitHub carries the optional
// expected_head_sha guard, Forgejo takes none.
func TestUpdateBranchBodyPerSurface(t *testing.T) {
	github := &Client{}
	body, err := github.updateBranchBody("abc123")
	if err != nil {
		t.Fatalf("updateBranchBody(github) error: %v", err)
	}
	if got := string(body); got != `{"expected_head_sha":"abc123"}` {
		t.Errorf("github body = %q, want the expected_head_sha guard", got)
	}

	forgejo := &Client{Forge: "forgejo"}
	body, err = forgejo.updateBranchBody("abc123")
	if err != nil {
		t.Fatalf("updateBranchBody(forgejo) error: %v", err)
	}
	if body != nil {
		t.Errorf("forgejo body = %q, want none", string(body))
	}
}

// TestUpdateBranchForgejoUsesForgejoToken pins the credential routing: the
// self-hosted surface takes OPEN_CHAT_FORGEJO_POST_TOKEN, not the GitHub one.
func TestUpdateBranchForgejoUsesForgejoToken(t *testing.T) {
	t.Setenv("OPEN_CHAT_GITHUB_POST_TOKEN", "github-token")
	t.Setenv("OPEN_CHAT_FORGEJO_POST_TOKEN", "forgejo-token")

	var seen string
	client, _ := newForgejoStub(t, func(w http.ResponseWriter, r *http.Request, call stubCall) {
		seen = r.Header.Get("Authorization")
		switch {
		case call.Method == http.MethodPost:
			w.WriteHeader(http.StatusOK)
		case call.Method == http.MethodGet:
			writeJSON(t, w, http.StatusOK, `{"number":1207,"mergeable":true,"head":{"sha":"newsha444"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	// No explicit Client.Token: the routing must pick the Forgejo credential.
	if _, err := client.UpdateBranch(context.Background(), UpdateBranchRequest{Number: 1207}); err != nil {
		t.Fatalf("UpdateBranch returned error: %v", err)
	}
	if seen != "Bearer forgejo-token" {
		t.Errorf("Authorization = %q, want the Forgejo post token", seen)
	}
}
