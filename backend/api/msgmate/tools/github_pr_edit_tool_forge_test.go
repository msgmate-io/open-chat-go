package tools

// github_pr_edit forge tests (ci#1207).
//
// The typed PR edit used to hardcode https://api.github.com plus GitHub's
// vendor Accept header, so on a Forgejo deployment (git.msgmate.io) the write
// went to the wrong host and the tracker could reject the media type. These
// tests pin the forge-aware resolution: the REST base comes from the configured
// forge and a Forgejo deployment sends plain JSON.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// forgeRecordingStub wraps the stateful PR stub and records the request paths
// and Accept headers the tool actually sent.
type forgeRecordingStub struct {
	mu      sync.Mutex
	paths   []string
	accepts []string
	inner   *stubGitHubPR
}

func (s *forgeRecordingStub) handler() http.Handler {
	inner := s.inner.handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.accepts = append(s.accepts, r.Header.Get("Accept"))
		s.mu.Unlock()
		inner.ServeHTTP(w, r)
	})
}

func newForgeRecordingServer(t *testing.T) (*forgeRecordingStub, string) {
	t.Helper()
	stub := &forgeRecordingStub{inner: newStubGitHubPR()}
	server := httptest.NewServer(stub.handler())
	t.Cleanup(server.Close)
	return stub, server.URL
}

// clearForgeEnv removes every forge variable so a test starts from the GitHub
// default (t.Setenv restores the previous values afterwards).
func clearForgeEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"OPEN_CHAT_GIT_PROVIDER",
		"OPEN_CHAT_GIT_WEB_BASE",
		"OPEN_CHAT_GIT_API_BASE",
		"OPEN_CHAT_GIT_FORGEJO_OWNERS",
		"OPEN_CHAT_GITHUB_API_BASE",
	} {
		t.Setenv(name, "")
	}
}

// TestGitHubPREditFollowsForgejoForge is the ci#1207 acceptance case: with
// OPEN_CHAT_GIT_PROVIDER=forgejo and OPEN_CHAT_GIT_WEB_BASE pointing at the
// deployment, the tool talks to <web-base>/api/v1 and sends plain JSON - no
// github.com host, no GitHub vendor media type.
func TestGitHubPREditFollowsForgejoForge(t *testing.T) {
	clearForgeEnv(t)
	stub, webBase := newForgeRecordingServer(t)
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", webBase)

	out, err := GitHubPREditToolDef.RunFunction(GitHubPREditInput{
		Repo:       "open-chat/open-chat-go",
		PullNumber: 42,
		Title:      "new title",
	}, map[string]interface{}{"github_token": "test-token"})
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
	if len(stub.paths) == 0 {
		t.Fatal("the tool never reached the configured forge")
	}
	if !strings.HasPrefix(stub.paths[0], "/api/v1/repos/open-chat/open-chat-go/pulls/42") {
		t.Fatalf("expected a Forgejo /api/v1 REST path, got %q", stub.paths[0])
	}
	for _, accept := range stub.accepts {
		if accept != "application/json" {
			t.Fatalf("a Forgejo deployment must get plain JSON, got Accept %q", accept)
		}
	}
	// Forgejo authenticates with `token`, not GitHub's `Bearer`; a Bearer header
	// makes every write-back 401 while the loop believes it succeeded.
	for _, auth := range stub.inner.auths {
		if auth != "token test-token" {
			t.Fatalf("a Forgejo deployment must get `token` auth, got %q", auth)
		}
	}
}

// TestGitHubPREditDefaultsToGitHub keeps the compatibility guarantee: with no
// forge configured the tool still resolves the GitHub REST base and vendor
// media type.
func TestGitHubPREditDefaultsToGitHub(t *testing.T) {
	clearForgeEnv(t)
	if got := resolvePREditAPIBase(nil, "msgmate-io/open-chat-go-ci"); got != defaultGitHubAPIBase {
		t.Fatalf("expected the GitHub default %q, got %q", defaultGitHubAPIBase, got)
	}
}

// TestGitHubPREditHonoursExplicitAPIBase keeps the init override in front of the
// forge resolution, so a caller/test can still pin an arbitrary base.
func TestGitHubPREditHonoursExplicitAPIBase(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")
	if got := resolvePREditAPIBase(map[string]interface{}{"github_api_base": "http://127.0.0.1:9999"}, "open-chat/open-chat-go"); got != "http://127.0.0.1:9999" {
		t.Fatalf("expected the explicit init base to win, got %q", got)
	}
}

// TestGitHubPREditRoutesPerOwner is the split-forge guarantee of ci#1207: the
// deployment serves several owners, and the REST base follows the owner. With
// the tracker now on the same Forgejo instance, both open-chat/* and the
// msgmate-io/open-chat-go-ci tracker resolve to the Forgejo base, while an owner
// outside the split keeps github.com - one deployment, two forges, no global
// switch.
func TestGitHubPREditRoutesPerOwner(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv("OPEN_CHAT_GIT_PROVIDER", "forgejo")
	t.Setenv("OPEN_CHAT_GIT_WEB_BASE", "https://git.msgmate.io")

	if got := resolvePREditAPIBase(nil, "open-chat/open-chat-go"); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("open-chat repo must resolve to the Forgejo REST base, got %q", got)
	}
	if got := resolvePREditAPIBase(nil, "msgmate-io/open-chat-go-ci"); got != "https://git.msgmate.io/api/v1" {
		t.Fatalf("the ci ticket tracker must resolve to the Forgejo REST base, got %q", got)
	}
	if got := resolvePREditAPIBase(nil, "someotherorg/other-repo"); got != defaultGitHubAPIBase {
		t.Fatalf("an owner outside the split must stay on GitHub, got %q", got)
	}
	// An explicit github.com URL keeps GitHub even inside the split.
	if got := resolvePREditAPIBase(nil, "https://github.com/msgmate-io/open-chat-go-ci"); got != defaultGitHubAPIBase {
		t.Fatalf("an explicit github.com URL must stay on GitHub, got %q", got)
	}
}
