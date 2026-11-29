package tools

// Tests for the forge-aware base/auth of the typed github_pr_edit write
// (ci#1207). A CI deployment whose tickets live on the Forgejo instance
// (git.msgmate.io) must address `<base>/api/v1` with the `token` auth scheme
// instead of hardcoded api.github.com + `Bearer`, and must accept the git
// integration's tracker token as a credential.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestGitHubPREditUsesForgeBaseAndTokenScheme drives the tool through a stub
// pinned as the configured forge's API base: the tool must derive the endpoint
// from the forge and send the forgejo `token` scheme.
func TestGitHubPREditUsesForgeBaseAndTokenScheme(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPatch:
			_, _ = w.Write([]byte(`{"title":"new title","body":"b","state":"open","html_url":"https://git.msgmate.io/o/r/pulls/7","base":{"ref":"dev"},"labels":[]}`))
		default:
			_, _ = w.Write([]byte(`{"title":"new title","body":"b","state":"open","html_url":"https://git.msgmate.io/o/r/pulls/7","base":{"ref":"dev"},"labels":[]}`))
		}
	}))
	t.Cleanup(server.Close)

	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_BASE_URL", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", server.URL)
	t.Setenv("OPEN_CHAT_GIT_TOKEN", "forge-token")

	out, err := GitHubPREditToolDef.RunFunction(GitHubPREditInput{
		Repo:       "msgmate-io/open-chat-go-ci",
		PullNumber: 7,
		Title:      "new title",
	}, map[string]interface{}{})
	if err != nil {
		t.Fatalf("RunFunction returned an error: %v", err)
	}
	result := map[string]interface{}{}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("could not decode the tool output: %v", err)
	}
	if verified, _ := result["verified"].(bool); !verified {
		t.Fatalf("edit not verified against the forge stub: %s", out)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotAuth != "token forge-token" {
		t.Fatalf("Authorization = %q, want the forgejo token scheme with the tracker token", gotAuth)
	}
	if want := "/repos/msgmate-io/open-chat-go-ci/pulls/7"; gotPath != want {
		t.Fatalf("request path = %q, want %q", gotPath, want)
	}
}

// TestGitHubAPIBaseResolvesFromForge pins the base resolution helper directly:
// an init override wins, otherwise the configured forge's API base is used.
func TestGitHubAPIBaseResolvesFromForge(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_BASE_URL", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")

	if got := githubAPIBase(nil); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("githubAPIBase(nil) = %q, want the forge API base", got)
	}
	if got := githubAPIBase(map[string]interface{}{"github_api_base": "https://stub.example"}); got != "https://stub.example" {
		t.Fatalf("githubAPIBase with override = %q, want the override", got)
	}

	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "github")
	t.Setenv("OPEN_CHAT_GIT_BASE_URL", "")
	if got := githubAPIBase(nil); got != defaultGitHubAPIBase {
		t.Fatalf("githubAPIBase(nil) on github = %q, want %q", got, defaultGitHubAPIBase)
	}
}
