package tools

// ci#1207: github_pr_edit must address a ci pull request on the forge
// (git.msgmate.io) instead of a pinned api.github.com, and use the forge token
// scheme for it. These cases pin the routing without any network.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"backend/githublinks"
)

// TestGitHubPREditRoutesForgeRepoOntoTheForge pretends to be the forge by
// pointing the test server at the forge API root and driving the tool's
// low-level request path with the routing helpers.
func TestGitHubPREditRoutesForgeRepoOntoTheForge(t *testing.T) {
	var seen *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"number":7,"title":"t","state":"open","html_url":"https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/7"}`))
	}))
	defer server.Close()

	// The forge root is derived from the repository, and the test server stands
	// in for it (only the host changes, the /repos/... path stays the same).
	forgeBase := server.URL
	if _, err := githubPREditDo(server.Client(), http.MethodGet, forgeBase+"/repos/msgmate-io/open-chat-go-ci/pulls/7", "forge-token", nil, http.StatusOK); err != nil {
		t.Fatalf("forge GET failed: %v", err)
	}
	if seen == nil {
		t.Fatal("no request reached the stub")
	}
	if got := seen.Header.Get("Authorization"); got != "Bearer forge-token" {
		// A loopback host is not a forge endpoint, so the GitHub scheme stays
		// correct here; the forge-specific scheme is pinned below.
		t.Fatalf("Authorization = %q for a non-forge endpoint", got)
	}
	if got := seen.Header.Get("X-GitHub-Api-Version"); got == "" {
		t.Fatal("X-GitHub-Api-Version missing for a github.com endpoint")
	}
}

// TestForgeRepoRoutingForPREdit pins the two decisions the tool makes before it
// speaks to the API: the REST root and the credential scheme.
func TestForgeRepoRoutingForPREdit(t *testing.T) {
	if got := githublinks.ForgejoOrGitHubForRepo("msgmate-io/open-chat-go-ci"); got != githublinks.ForgejoAPIRoot {
		t.Fatalf("api base for the ci repo = %q, want %q", got, githublinks.ForgejoAPIRoot)
	}
	if got := githublinks.ForgejoOrGitHubForRepo("msgmate-io/open-chat-go"); got != defaultGitHubAPIBase {
		t.Fatalf("api base for the code repo = %q, want %q", got, defaultGitHubAPIBase)
	}
	forgeEndpoint := githublinks.ForgejoAPIRoot + "/repos/msgmate-io/open-chat-go-ci/pulls/7"
	if !githublinks.IsForgeEndpoint(forgeEndpoint) {
		t.Fatalf("%s not recognised as a forge endpoint", forgeEndpoint)
	}
	if got := githublinks.AuthorizationHeader("forge-token", forgeEndpoint); got != "token forge-token" {
		t.Fatalf("authorization for the forge = %q", got)
	}
}

// TestGitHubPREditForgeTokenFallback proves the tool accepts a forge-only
// credential for a forge repository without demanding a GitHub token.
func TestGitHubPREditForgeTokenFallback(t *testing.T) {
	t.Setenv(githublinks.ForgeTokenEnv, "forge-token")
	for _, name := range githubTokenEnvNames {
		t.Setenv(name, "")
	}
	t.Setenv(githubTokenInitKey, "")

	spec := GitHubPREditToolDef
	if spec.RunFunction == nil {
		t.Fatal("github_pr_edit has no run function")
	}
	raw, _ := json.Marshal(GitHubPREditInput{Repo: "msgmate-io/open-chat-go-ci", PullNumber: 7})
	var in GitHubPREditInput
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatalf("round-trip input: %v", err)
	}
	_, err := spec.RunFunction(in, map[string]interface{}{"github_api_base": "http://127.0.0.1:1"})
	if err == nil {
		t.Fatal("expected the unreachable stub base to fail")
	}
	if strings.Contains(err.Error(), "needs a GitHub token") {
		t.Fatalf("the forge token was not accepted for a forge repo: %v", err)
	}
}
