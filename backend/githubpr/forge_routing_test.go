package githubpr

// ci#1207: the development loop runs on ci tickets that live on the Forgejo
// instance at git.msgmate.io, so the typed pull-request routes must address a
// forge-hosted repository through the forge REST root (and the forge token
// scheme) instead of hardcoded api.github.com / Bearer.

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"backend/githublinks"
)

// roundTripFunc answers a request without a network listener.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestBaseURLFollowsTheForge pins the REST-root routing: a forge-only
// repository (the ci tracker) goes to git.msgmate.io/api/v1, a github.com
// repository keeps api.github.com, and an explicit BaseURL always wins.
func TestBaseURLFollowsTheForge(t *testing.T) {
	forgeClient := &Client{DefaultRepo: "msgmate-io/open-chat-go-ci"}
	if got := forgeClient.baseURL(); got != githublinks.ForgejoAPIRoot {
		t.Fatalf("baseURL for the ci tracker = %q, want %q", got, githublinks.ForgejoAPIRoot)
	}
	githubClient := &Client{DefaultRepo: "msgmate-io/open-chat-go"}
	if got := githubClient.baseURL(); got != DefaultBaseURL {
		t.Fatalf("baseURL for a github repo = %q, want %q", got, DefaultBaseURL)
	}
	pinned := &Client{BaseURL: "https://example.invalid/api/v1", DefaultRepo: "msgmate-io/open-chat-go-ci"}
	if got := pinned.baseURL(); got != "https://example.invalid/api/v1" {
		t.Fatalf("explicit BaseURL = %q, want it to win over forge routing", got)
	}
}

// TestTokenForEndpointIsForgeAware pins the credential split: the forge token
// for forge targets, the GitHub env vars otherwise.
func TestTokenForEndpointIsForgeAware(t *testing.T) {
	t.Setenv(githublinks.ForgeTokenEnv, "forge-token")
	t.Setenv("OPEN_CHAT_GITHUB_POST_TOKEN", "gh-token")

	client := &Client{}
	if got := client.tokenFor("msgmate-io/open-chat-go-ci"); got != "forge-token" {
		t.Fatalf("tokenFor(forge repo) = %q, want the forge token", got)
	}
	if got := client.tokenFor("msgmate-io/open-chat-go"); got != "gh-token" {
		t.Fatalf("tokenFor(github repo) = %q, want the github token", got)
	}
	// A forge-only repo with no forge token must not silently fall back to a
	// github credential that the forge would reject.
	t.Setenv(githublinks.ForgeTokenEnv, "")
	if got := client.tokenFor("msgmate-io/open-chat-go-ci"); got != "gh-token" {
		t.Fatalf("tokenFor(forge repo) without forge token = %q, want the documented fallback", got)
	}
}

// TestForgeRequestUsesTokenScheme drives one real call through the client with
// the forge as the endpoint and pins the wire shape: git.msgmate.io host, no
// GitHub media-type headers, and the Forgejo `token` authorization scheme.
func TestForgeRequestUsesTokenScheme(t *testing.T) {
	var seen *http.Request
	client := &Client{
		DefaultRepo: "msgmate-io/open-chat-go-ci",
		BaseURL:     githublinks.ForgejoAPIRoot,
		Token:       "forge-token",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = r
			body := `{"number":7,"mergeable":true,"mergeable_state":"clean","head":{"sha":"deadbeef"}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		})},
	}

	snapshot, err := client.PullSnapshot(context.Background(), "msgmate-io/open-chat-go-ci", 7)
	if err != nil {
		t.Fatalf("PullSnapshot through the forge returned %v", err)
	}
	if snapshot == nil || snapshot.HeadSHA != "deadbeef" {
		t.Fatalf("snapshot = %+v, want head sha deadbeef", snapshot)
	}
	if seen == nil {
		t.Fatal("no request reached the transport")
	}
	if got := seen.URL.Host; got != githublinks.ForgejoHost {
		t.Fatalf("request host = %q, want %q", got, githublinks.ForgejoHost)
	}
	wantPath := "/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/7"
	if got := seen.URL.Path; got != wantPath {
		t.Fatalf("request path = %q, want %q", got, wantPath)
	}
	if got := seen.Header.Get("Authorization"); got != "token forge-token" {
		t.Fatalf("Authorization = %q, want the forge token scheme", got)
	}
	if got := seen.Header.Get("X-GitHub-Api-Version"); got != "" {
		t.Fatalf("X-GitHub-Api-Version = %q, want it omitted for forge endpoints", got)
	}
	if got := seen.Header.Get("Accept"); got != "application/json" {
		t.Fatalf("Accept = %q, want application/json for forge endpoints", got)
	}
}
