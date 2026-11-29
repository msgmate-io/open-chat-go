package githubpr

// Tests for the self-hosted tracker support of the update-branch route
// (ci#1207). The ci.msgmate.io development loop opens its pull requests in the
// Forgejo at git.msgmate.io, so the same typed route has to resolve the Forgejo
// API base, the Forgejo token and the plain-json media type there, while the
// public-GitHub behaviour stays byte-for-byte unchanged.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrackerBaseFromEnv(t *testing.T) {
	t.Run("unset means github", func(t *testing.T) {
		t.Setenv(TrackerAPIBaseEnv, "")
		if got := (&Client{}).baseURL(); got != DefaultBaseURL {
			t.Fatalf("baseURL() = %q, want %q", got, DefaultBaseURL)
		}
	})

	t.Run("env selects the forgejo api root", func(t *testing.T) {
		t.Setenv(TrackerAPIBaseEnv, " https://git.msgmate.io/api/v1/ ")
		if got := (&Client{}).baseURL(); got != "https://git.msgmate.io/api/v1" {
			t.Fatalf("baseURL() = %q, want the trimmed tracker base", got)
		}
	})

	t.Run("explicit base still wins", func(t *testing.T) {
		t.Setenv(TrackerAPIBaseEnv, "https://git.msgmate.io/api/v1")
		if got := (&Client{BaseURL: "http://127.0.0.1:1/api/v3/"}).baseURL(); got != "http://127.0.0.1:1/api/v3" {
			t.Fatalf("explicit BaseURL ignored: %q", got)
		}
	})

	t.Run("host detection", func(t *testing.T) {
		cases := map[string]bool{
			"https://git.msgmate.io/api/v1": true,
			"http://127.0.0.1:1/api/v3":     true,
			"https://api.github.com":        false,
			"https://GitHub.com/api/v3":     false,
		}
		for base, want := range cases {
			if got := isSelfHostedTracker(base); got != want {
				t.Errorf("isSelfHostedTracker(%q) = %v, want %v", base, got, want)
			}
		}
	})
}

func TestTrackerTokenFromEnvPrefersTrackerIdentity(t *testing.T) {
	t.Setenv("OPEN_CHAT_GITHUB_POST_TOKEN", "github-token")
	t.Setenv("OPEN_CHAT_TRACKER_TOKEN", "forgejo-token")
	t.Setenv("FORGEJO_TOKEN", "")
	t.Setenv("GITEA_TOKEN", "")

	// A github-bound client keeps using the GitHub token.
	githubClient := &Client{BaseURL: "https://api.github.com"}
	if got := githubClient.token(); got != "github-token" {
		t.Fatalf("github token = %q, want the github identity", got)
	}

	// A tracker-bound client uses the Forgejo identity instead.
	trackerClient := &Client{BaseURL: "https://git.msgmate.io/api/v1"}
	if got := trackerClient.token(); got != "forgejo-token" {
		t.Fatalf("tracker token = %q, want the forgejo identity", got)
	}

	// Without a tracker token it falls back to the GitHub one, so a deployment
	// that reuses one identity keeps working.
	t.Setenv("OPEN_CHAT_TRACKER_TOKEN", "")
	if got := trackerClient.token(); got != "github-token" {
		t.Fatalf("fallback token = %q, want the github identity", got)
	}
}

// TestUpdateBranchSendsTrackerHeaders pins the media type: the GitHub media
// type and api-version header only go to GitHub, the Forgejo base gets plain
// application/json.
func TestUpdateBranchSendsTrackerHeaders(t *testing.T) {
	var accept, apiVersion string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept")
		apiVersion = r.Header.Get("X-GitHub-Api-Version")
		if r.Method == http.MethodPut {
			writeJSON(t, w, http.StatusAccepted, `{"message":"Updating pull request branch."}`)
			return
		}
		writeJSON(t, w, http.StatusOK, pullPayload("newsha1", "clean"))
	}))
	t.Cleanup(server.Close)

	client := &Client{
		HTTPClient:  server.Client(),
		BaseURL:     server.URL,
		Token:       "test-token",
		DefaultRepo: "msgmate-io/open-chat-go-ci",
	}
	if _, err := client.UpdateBranch(context.Background(), UpdateBranchRequest{Number: 1207}); err != nil {
		t.Fatalf("UpdateBranch returned error: %v", err)
	}
	if accept != "application/json" {
		t.Fatalf("tracker Accept = %q, want application/json", accept)
	}
	if apiVersion != "" {
		t.Fatalf("tracker request carried X-GitHub-Api-Version %q", apiVersion)
	}
}
