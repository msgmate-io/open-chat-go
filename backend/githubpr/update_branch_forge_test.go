package githubpr

// Forge coverage for the update-branch route (ci#1207): a client that is not
// handed an explicit BaseURL must talk to the forge the deployment develops
// against, so the same route keeps working on github.com and on the
// self-hosted git.msgmate.io tracker without a code change.
//
// The resolver reads the live runtime configuration (a deployment bootstrapped
// for git.msgmate.io), so these cases set it through runtimecfg and restore the
// previous map afterwards.

import (
	"testing"

	"backend/gitforges"
	"backend/runtimecfg"
)

// setRuntimeKeys replaces the runtime configuration with the given values and
// restores the previous map when the test ends.
func setRuntimeKeys(t *testing.T, values map[string]string) {
	t.Helper()
	previous := runtimecfg.GetAll()
	next := make(map[string]runtimecfg.Value, len(values))
	for key, value := range values {
		next[key] = runtimecfg.Value{Value: value}
	}
	runtimecfg.SetAll(next)
	t.Cleanup(func() { runtimecfg.SetAll(previous) })
}

// TestClientBaseURLFollowsConfiguredForge pins the fallback base of a client
// without an explicit BaseURL, which is what the typed route uses at runtime.
func TestClientBaseURLFollowsConfiguredForge(t *testing.T) {
	// A stock deployment resolves the public GitHub API, unchanged.
	setRuntimeKeys(t, nil)
	if got := (&Client{DefaultRepo: "msgmate-io/open-chat-go-ci"}).baseURL(); got != gitforges.GitHubAPIBase {
		t.Fatalf("stock baseURL() = %q, want %q", got, gitforges.GitHubAPIBase)
	}

	// A deployment developing against the self-hosted forge resolves the REST
	// base of the tracker that hosts the ci tickets.
	setRuntimeKeys(t, map[string]string{
		gitforges.EnvForge: string(gitforges.KindForgejo),
		gitforges.EnvHost:  gitforges.DefaultHost,
	})
	client := &Client{DefaultRepo: "msgmate-io/open-chat-go-ci"}
	if got := client.baseURL(); got != gitforges.ForgejoAPIBase {
		t.Fatalf("self-hosted baseURL() = %q, want %q", got, gitforges.ForgejoAPIBase)
	}

	// An explicitly configured client is never overridden by the forge.
	if got := (&Client{BaseURL: "http://127.0.0.1:1", DefaultRepo: "o/n"}).baseURL(); got != "http://127.0.0.1:1" {
		t.Fatalf("explicit baseURL() = %q, want the configured base", got)
	}
}
