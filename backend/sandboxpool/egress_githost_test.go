package sandboxpool

// ci#1207: the automatic development loop now runs against the self-hosted
// Forgejo instance git.msgmate.io, so the sandbox pool must reach that host
// exactly like github.com. These tests pin that the configured git host is
// added to the egress targets, that it is not duplicated, and that the default
// GitHub configuration is left untouched.

import (
	"testing"

	"backend/githublinks"
)

func TestGitHostEgressTargets(t *testing.T) {
	clearGitHostEnv(t)

	t.Run("github defaults add nothing", func(t *testing.T) {
		t.Setenv(githublinks.EnvAPIBase, "")
		t.Setenv(githublinks.EnvWebBase, "")
		if got := GitHostEgressTargets(); len(got) != 0 {
			t.Fatalf("GitHostEgressTargets() = %#v, want none for github.com", got)
		}
		t.Setenv(githublinks.EnvAPIBase, "https://api.github.com")
		if got := GitHostEgressTargets(); len(got) != 0 {
			t.Fatalf("GitHostEgressTargets() = %#v, want none for api.github.com", got)
		}
	})

	t.Run("forgejo host is added once on port 443", func(t *testing.T) {
		t.Setenv(githublinks.EnvAPIBase, "https://git.msgmate.io/api/v1")
		t.Setenv(githublinks.EnvWebBase, "https://git.msgmate.io")
		got := GitHostEgressTargets()
		if len(got) != 1 {
			t.Fatalf("GitHostEgressTargets() = %#v, want exactly one target", got)
		}
		if got[0].Kind != KindTCP || got[0].Host != "git.msgmate.io" || got[0].Port != 443 {
			t.Fatalf("target = %#v, want tcp git.msgmate.io:443", got[0])
		}
	})

	t.Run("ip literal hosts are ignored", func(t *testing.T) {
		t.Setenv(githublinks.EnvAPIBase, "https://10.0.0.5/api/v1")
		t.Setenv(githublinks.EnvWebBase, "")
		if got := GitHostEgressTargets(); len(got) != 0 {
			t.Fatalf("GitHostEgressTargets() = %#v, want none for an IP literal", got)
		}
	})
}

func TestNewGateIncludesConfiguredGitHost(t *testing.T) {
	clearGitHostEnv(t)
	t.Setenv(githublinks.EnvAPIBase, "https://git.msgmate.io/api/v1")
	t.Setenv(githublinks.EnvWebBase, "https://git.msgmate.io")

	gate := NewGate(nil)
	found := 0
	for _, target := range gate.targets {
		if target.Host == "git.msgmate.io" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("gate targets contain git.msgmate.io %d times, want 1: %#v", found, gate.targets)
	}
	// The public GitHub defaults must stay in place.
	hosts := map[string]bool{}
	for _, target := range gate.targets {
		hosts[target.Host] = true
	}
	for _, want := range []string{"github.com", "api.github.com"} {
		if !hosts[want] {
			t.Fatalf("gate targets lost %q: %#v", want, gate.targets)
		}
	}
}

func TestAppendEgressTargetsDeduplicates(t *testing.T) {
	targets := appendEgressTargets(DefaultEgressTargets,
		Target{Name: "dup", Kind: KindTCP, Host: "github.com", Port: 443},
		Target{Name: "new", Kind: KindTCP, Host: "git.msgmate.io", Port: 443},
		Target{Name: "new-dup", Kind: KindTCP, Host: "git.msgmate.io", Port: 443},
	)
	counts := map[string]int{}
	for _, target := range targets {
		counts[target.Host]++
	}
	if counts["github.com"] != 1 {
		t.Fatalf("github.com appears %d times, want 1", counts["github.com"])
	}
	if counts["git.msgmate.io"] != 1 {
		t.Fatalf("git.msgmate.io appears %d times, want 1", counts["git.msgmate.io"])
	}
}

// clearGitHostEnv isolates the process environment so a developer's own git
// host setting never leaks into these assertions.
func clearGitHostEnv(t *testing.T) {
	t.Helper()
	t.Setenv(githublinks.EnvAPIBase, "")
	t.Setenv(githublinks.EnvWebBase, "")
}
