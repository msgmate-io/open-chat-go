package bots

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ci#1207: the automatic development loop of the CI forge talks to the Forgejo
// instance git.msgmate.io while the public mirror lives on github.com. The
// post-interaction executor must therefore derive its endpoints and its auth
// scheme from the configured forge instead of hardcoding api.github.com and
// `Bearer`, otherwise a Forgejo deployment derived no target endpoint at all and
// the loop could never post its reports, plans or reviews.

// withForgeEnv pins the forge environment for the duration of a test.
func withForgeEnv(t *testing.T, values map[string]string) {
	t.Helper()
	for key, value := range values {
		t.Setenv(key, value)
	}
}

func forgejoEnv() map[string]string {
	return map[string]string{
		"OPEN_CHAT_GIT_PROVIDER": "forgejo",
		"OPEN_CHAT_GIT_BASE_URL": "https://git.msgmate.io",
	}
}

func TestCommentTargetEndpointSupportsForgejoIssueURL(t *testing.T) {
	withForgeEnv(t, forgejoEnv())
	issue := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	action := postActionGithubComment{Issue: &issue}
	want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"
	if got := commentTargetEndpoint(action, ""); got != want {
		t.Fatalf("comment target endpoint = %q, want %q", got, want)
	}

	// An explicit api base still wins (used by tests and by API-URL callers).
	if got := commentTargetEndpoint(action, "http://127.0.0.1:9999"); got != issue+"/comments" {
		t.Fatalf("explicit issue URL must be used as-is, got %q", got)
	}
}

func TestCommentTargetEndpointRepoNumberUsesForgeAPIBase(t *testing.T) {
	withForgeEnv(t, forgejoEnv())
	action := postActionGithubComment{Repo: "msgmate-io/open-chat-go-ci", Number: 1207}
	want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"
	if got := commentTargetEndpoint(action, ""); got != want {
		t.Fatalf("comment target endpoint = %q, want %q", got, want)
	}
}

func TestCommentTargetEndpointStaysGitHubByDefault(t *testing.T) {
	withForgeEnv(t, map[string]string{"OPEN_CHAT_GIT_PROVIDER": "github"})
	issue := "https://github.com/msgmate-io/open-chat-go/issues/7"
	if got := commentTargetEndpoint(postActionGithubComment{Issue: &issue}, ""); got != issue+"/comments" {
		t.Fatalf("unexpected github issue endpoint %q", got)
	}
	action := postActionGithubComment{Repo: "msgmate-io/open-chat-go", Number: 7}
	want := "https://api.github.com/repos/msgmate-io/open-chat-go/issues/7/comments"
	if got := commentTargetEndpoint(action, ""); got != want {
		t.Fatalf("comment target endpoint = %q, want %q", got, want)
	}
}

func TestReviewTargetEndpointSupportsForgejoPullURL(t *testing.T) {
	withForgeEnv(t, forgejoEnv())
	pull := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/42"
	action := postActionPullRequestReview{Repo: "msgmate-io/open-chat-go-ci", Pull: &pull}
	want := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/42/reviews"
	if got := reviewTargetEndpoint(action, ""); got != want {
		t.Fatalf("review target endpoint = %q, want %q", got, want)
	}
}

func TestFetchIssueTitleToUsesForgeAuthScheme(t *testing.T) {
	withForgeEnv(t, forgejoEnv())
	var auth, path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		path = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]string{"title": "Drive CI ticket #1207"})
	}))
	defer server.Close()

	title, err := fetchIssueTitleTo(server.URL, "pat-123", "msgmate-io/open-chat-go-ci", 1207)
	if err != nil {
		t.Fatalf("fetchIssueTitleTo failed: %v", err)
	}
	if title != "Drive CI ticket #1207" {
		t.Fatalf("unexpected title %q", title)
	}
	if path != "/repos/msgmate-io/open-chat-go-ci/issues/1207" {
		t.Fatalf("unexpected path %q", path)
	}
	if auth != "token pat-123" {
		t.Fatalf("forgejo expects the `token` auth scheme, got %q", auth)
	}
}

func TestPostInteractionAuthHeaderFollowsTheForge(t *testing.T) {
	withForgeEnv(t, map[string]string{"OPEN_CHAT_GIT_PROVIDER": "github"})
	if got := postInteractionAuthHeader("pat"); got != "Bearer pat" {
		t.Fatalf("github auth header = %q, want %q", got, "Bearer pat")
	}
	withForgeEnv(t, forgejoEnv())
	if got := postInteractionAuthHeader("pat"); got != "token pat" {
		t.Fatalf("forgejo auth header = %q, want %q", got, "token pat")
	}
}

func TestPostInteractionTokenFallsBackToTheForgeToken(t *testing.T) {
	withForgeEnv(t, forgejoEnv())
	t.Setenv(postGithubTokenEnv, "")
	t.Setenv(postForgeTokenEnv, "forge-token")
	if got := postInteractionToken(); got != "forge-token" {
		t.Fatalf("token = %q, want the forge token", got)
	}
	// The historic GitHub post token keeps priority.
	t.Setenv(postGithubTokenEnv, "github-token")
	if got := postInteractionToken(); got != "github-token" {
		t.Fatalf("token = %q, want the github post token", got)
	}
}

func TestPostGithubIssueCommentPostsToTheForgejoAPI(t *testing.T) {
	withForgeEnv(t, forgejoEnv())
	var auth, path string
	var body map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	issue := server.URL + "/repos/msgmate-io/open-chat-go-ci/issues/1207"
	action := postActionGithubComment{Issue: &issue}
	if err := postGithubIssueComment("pat", action, "report"); err != nil {
		t.Fatalf("postGithubIssueComment failed: %v", err)
	}
	if path != "/repos/msgmate-io/open-chat-go-ci/issues/1207/comments" {
		t.Fatalf("unexpected path %q", path)
	}
	if auth != "token pat" {
		t.Fatalf("unexpected auth header %q", auth)
	}
	if body["body"] != "report" {
		t.Fatalf("unexpected body %#v", body)
	}
}
