package githubpr

// Tests for the forge-aware REST base / auth scheme of the typed update-branch
// route (ci#1207). The CI deployment's tickets live on the Forgejo instance
// (git.msgmate.io), so a client without an explicit base must address
// `<base>/api/v1` with the `token` auth scheme instead of silently falling back
// to api.github.com + `Bearer`.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestBaseURLFollowsConfiguredForge pins the base fallback: forgejo resolves the
// forge API base, github keeps the public host.
func TestBaseURLFollowsConfiguredForge(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_BASE_URL", "https://git.msgmate.io")
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_API_BASE", "")
	t.Setenv("OPEN_CHAT_GITHUB_API_BASE", "")

	if got := (&Client{}).baseURL(); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("forgejo baseURL = %q, want the forge API base", got)
	}

	// An explicit client base still wins over the configured forge.
	if got := (&Client{BaseURL: "https://stub.example/"}).baseURL(); got != "https://stub.example" {
		t.Fatalf("explicit baseURL = %q, want the trimmed explicit base", got)
	}

	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "github")
	t.Setenv("OPEN_CHAT_GIT_BASE_URL", "https://github.com")
	if got := (&Client{}).baseURL(); got != DefaultBaseURL {
		t.Fatalf("github baseURL = %q, want %q", got, DefaultBaseURL)
	}
}

// TestAuthHeaderFollowsConfiguredForge pins the scheme: Forgejo expects
// `token <pat>`, GitHub `Bearer <pat>`, and an empty token sets no header.
func TestAuthHeaderFollowsConfiguredForge(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	if got := (&Client{}).authHeader("pat"); got != "token pat" {
		t.Fatalf("forgejo auth header = %q, want the token scheme", got)
	}

	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "github")
	if got := (&Client{}).authHeader("pat"); got != "Bearer pat" {
		t.Fatalf("github auth header = %q, want the bearer scheme", got)
	}
	if got := (&Client{}).authHeader(""); got != "" {
		t.Fatalf("empty token auth header = %q, want empty", got)
	}
}

// TestUpdateBranchUsesForgeTokenScheme drives the whole call through a stub on a
// forgejo-configured deployment: the request must carry the `token` scheme.
func TestUpdateBranchUsesForgeTokenScheme(t *testing.T) {
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")

	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPut:
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"message":"Updating pull request branch."}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(pullPayload("new-head", "clean")))
		}
	}))
	t.Cleanup(server.Close)

	client := &Client{
		HTTPClient:  server.Client(),
		BaseURL:     server.URL,
		Token:       "forge-pat",
		DefaultRepo: "msgmate-io/open-chat-go",
	}
	result, err := client.UpdateBranch(context.Background(), UpdateBranchRequest{Number: 1207})
	if err != nil {
		t.Fatalf("UpdateBranch: %v", err)
	}
	if !result.Verified {
		t.Fatalf("result not verified: %+v", result)
	}
	if gotAuth != "token forge-pat" {
		t.Fatalf("Authorization = %q, want the forgejo token scheme", gotAuth)
	}
}
