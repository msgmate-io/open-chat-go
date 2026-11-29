package githubpr

// Tests for the git-host default of the typed PR client (ci#1207). The
// automatic development loop drives a self-hosted Forgejo instance
// (git.msgmate.io) as well as public GitHub, so the default base URL is
// resolved from the environment instead of being hardcoded.

import (
	"testing"

	"backend/githublinks"
)

func TestClientBaseURLDefaultsToGitHub(t *testing.T) {
	t.Setenv(githublinks.EnvAPIBase, "")
	t.Setenv(githublinks.EnvWebBase, "")

	if got, want := (&Client{}).baseURL(), DefaultBaseURL; got != want {
		t.Fatalf("default base URL = %q, want %q", got, want)
	}
	if got, want := DefaultBaseURL, "https://api.github.com"; got != want {
		t.Fatalf("DefaultBaseURL = %q, want %q", got, want)
	}
}

func TestClientBaseURLHonoursForgejoHost(t *testing.T) {
	t.Setenv(githublinks.EnvAPIBase, "https://git.msgmate.io/api/v1/")
	t.Setenv(githublinks.EnvWebBase, "https://git.msgmate.io")

	if got, want := (&Client{}).baseURL(), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("base URL = %q, want %q", got, want)
	}
}

func TestClientBaseURLExplicitWins(t *testing.T) {
	t.Setenv(githublinks.EnvAPIBase, "https://git.msgmate.io/api/v1")

	client := &Client{BaseURL: "https://api.github.com/"}
	if got, want := client.baseURL(), "https://api.github.com"; got != want {
		t.Fatalf("explicit base URL = %q, want %q", got, want)
	}
}
