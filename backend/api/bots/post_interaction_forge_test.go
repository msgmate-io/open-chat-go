package bots

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// ci#1207: the automatic development loop's tracker repo (msgmate-io/open-chat-go-ci)
// lives on the self-hosted Forgejo at git.msgmate.io, so post-interaction
// comments and issue-title lookups must be addressed through the forge REST API.
func TestForgeRepoSegmentFromIssueURL(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/12", "msgmate-io/open-chat-go-ci"},
		{"https://git.msgmate.io/msgmate-io", ""},
		{"not a url", ""},
	}
	for _, tc := range cases {
		if got := forgeRepoSegmentFromIssueURL(tc.raw); got != tc.want {
			t.Errorf("forgeRepoSegmentFromIssueURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestForgeCommentCollectionEndpoint(t *testing.T) {
	t.Setenv(forgeAPIBaseEnv, "")

	webURL := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	if got, ok := forgeCommentCollectionEndpoint(webURL, "", 0); !ok ||
		got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments" {
		t.Fatalf("web issue URL endpoint = %q (ok=%v)", got, ok)
	}

	apiURL := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/9"
	if got, ok := forgeCommentCollectionEndpoint(apiURL, "", 0); !ok ||
		got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/9/comments" {
		t.Fatalf("api issue URL endpoint = %q (ok=%v)", got, ok)
	}

	// The tracker repo is served by the forge even without an explicit URL.
	if got, ok := forgeCommentCollectionEndpoint("", "msgmate-io/open-chat-go-ci", 1207); !ok ||
		got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments" {
		t.Fatalf("tracker repo endpoint = %q (ok=%v)", got, ok)
	}

	// Everything else keeps its GitHub default.
	if got, ok := forgeCommentCollectionEndpoint("", "msgmate-io/open-chat-go", 42); ok {
		t.Fatalf("non-tracker repo must not resolve to the forge, got %q", got)
	}
	if got, ok := forgeCommentCollectionEndpoint("https://github.com/msgmate-io/open-chat-go-ci/issues/7", "", 0); ok {
		t.Fatalf("github URL must not resolve to the forge, got %q", got)
	}
	if got, ok := forgeCommentCollectionEndpoint("", "msgmate-io/open-chat-go-ci", 0); ok {
		t.Fatalf("missing issue number must not resolve to the forge, got %q", got)
	}

	// An explicit API base (tests/self-hosted overrides) wins for the URL form
	// and is not overridden by the forge derivation when the URL is not forge
	// served.
	t.Setenv(forgeAPIBaseEnv, "http://127.0.0.1:1")
	if got, ok := forgeCommentCollectionEndpoint(webURL, "", 0); !ok ||
		got != "http://127.0.0.1:1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments" {
		t.Fatalf("override base endpoint = %q (ok=%v)", got, ok)
	}
}

func TestForgeAPIHeaders(t *testing.T) {
	forge := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1"
	if got := apiAuthHeader(forge, "t"); got != "token t" {
		t.Errorf("forge auth header = %q", got)
	}
	if got := apiAcceptHeader(forge); got != "application/json" {
		t.Errorf("forge accept header = %q", got)
	}
	github := "https://api.github.com/repos/msgmate-io/open-chat-go/issues/1"
	if got := apiAuthHeader(github, "t"); got != "Bearer t" {
		t.Errorf("github auth header = %q", got)
	}
	if got := apiAcceptHeader(github); got != "application/vnd.github+json" {
		t.Errorf("github accept header = %q", got)
	}
}

func TestForgeCommentEndpointForGithubFallback(t *testing.T) {
	// commentTargetEndpoint keeps the GitHub shape for non-forge references and
	// uses the forge for the tracker repo.
	action := postActionGithubComment{Repo: "msgmate-io/open-chat-go", Number: 5}
	if got := commentTargetEndpoint(action, ""); got != "https://api.github.com/repos/msgmate-io/open-chat-go/issues/5/comments" {
		t.Fatalf("github endpoint = %q", got)
	}
	tracker := postActionGithubComment{Repo: "msgmate-io/open-chat-go-ci", Number: 1207}
	if got := commentTargetEndpoint(tracker, ""); got != "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments" {
		t.Fatalf("forge endpoint = %q", got)
	}
}

func TestCiDeploymentPassesForgeLoopCredentials(t *testing.T) {
	// ci#1207: the ci deployment profile is what the coder sandbox suite starts
	// the backend from. If the forge credential/endpoint are not forwarded
	// there, the automatic development loop silently falls back to the GitHub
	// PAT and cannot comment on the git.msgmate.io tracker.
	raw, err := os.ReadFile("../../../docker-compose.ci.yaml")
	if err != nil {
		t.Fatalf("read ci deployment profile: %v", err)
	}
	profile := string(raw)
	for _, key := range []string{forgeTokenEnv, forgeAPIBaseEnv} {
		if !strings.Contains(profile, "${"+key+":-}") {
			t.Errorf("docker-compose.ci.yaml must pass %s through to the backend service", key)
		}
		if !strings.Contains(profile, key) {
			t.Errorf("docker-compose.ci.yaml must mention %s", key)
		}
	}
}

func TestFetchPlanImplementationIssueTitle_ForgeTracker(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		// The auth/accept scheme follows the resolved host, so against an
		// override base the call is a plain bearer-authenticated JSON GET.
		if got := r.Header.Get("Authorization"); got != "Bearer forge-pat" {
			t.Errorf("authorization header = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("accept header = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"title": "Drive CI ticket #1207"})
	}))
	defer server.Close()

	t.Setenv(forgeAPIBaseEnv, server.URL)
	t.Setenv(forgeTokenEnv, "forge-pat")

	title, err := fetchPlanImplementationIssueTitle(postActionPlanAutoImplement{
		Repo:   "msgmate-io/open-chat-go-ci",
		Number: 1207,
	})
	if err != nil {
		t.Fatalf("fetchPlanImplementationIssueTitle: %v", err)
	}
	if title != "Drive CI ticket #1207" {
		t.Fatalf("title = %q", title)
	}
	if want := "/repos/msgmate-io/open-chat-go-ci/issues/1207"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
}
