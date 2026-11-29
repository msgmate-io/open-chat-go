package sandboxsession

// ci#1207: the namespace egress probe has to cover the self-hosted Forgejo host
// the automatic development loop pushes to, otherwise a healthy namespace that
// can reach git.msgmate.io would be reported as a broken boundary (or a broken
// one would pass). With the default GitHub configuration nothing changes.

import (
	"testing"

	"backend/githublinks"
)

func TestNetnsEgressHostsDefaults(t *testing.T) {
	t.Setenv(githublinks.EnvAPIBase, "")
	t.Setenv(githublinks.EnvWebBase, "")

	got := NetnsEgressHosts()
	if len(got) != len(DefaultNetnsEgressHosts) {
		t.Fatalf("NetnsEgressHosts() = %v, want the GitHub defaults %v", got, DefaultNetnsEgressHosts)
	}
	for i, host := range DefaultNetnsEgressHosts {
		if got[i] != host {
			t.Fatalf("NetnsEgressHosts()[%d] = %q, want %q", i, got[i], host)
		}
	}
	// The exported default slice must not be mutated by the helper.
	if len(DefaultNetnsEgressHosts) != 3 {
		t.Fatalf("DefaultNetnsEgressHosts was mutated: %v", DefaultNetnsEgressHosts)
	}
}

func TestNetnsEgressHostsIncludesGitHost(t *testing.T) {
	t.Setenv(githublinks.EnvAPIBase, "https://git.msgmate.io/api/v1")
	t.Setenv(githublinks.EnvWebBase, "https://git.msgmate.io")

	hosts := map[string]int{}
	for _, host := range NetnsEgressHosts() {
		hosts[host]++
	}
	if hosts["git.msgmate.io"] != 1 {
		t.Fatalf("NetnsEgressHosts() = %v, want git.msgmate.io exactly once", hosts)
	}
	for _, host := range DefaultNetnsEgressHosts {
		if hosts[host] != 1 {
			t.Fatalf("NetnsEgressHosts() dropped %q: %v", host, hosts)
		}
	}
}

func TestDefaultPlanUsesGitHostEgressHosts(t *testing.T) {
	t.Setenv(githublinks.EnvAPIBase, "https://git.msgmate.io/api/v1")
	t.Setenv(githublinks.EnvWebBase, "https://git.msgmate.io")

	plan, err := NewNetnsPlan(WorkspaceIdentity{
		WorkspaceUUID: "11111111-2222-3333-4444-555555555555",
		OwnerUUID:     "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		OSUser:        "agent1",
		Home:          "/home/agent1",
	})
	if err != nil {
		t.Fatalf("NewNetnsPlan: %v", err)
	}
	found := false
	for _, host := range plan.EgressHosts {
		if host == "git.msgmate.io" {
			found = true
		}
	}
	if !found {
		t.Fatalf("plan.EgressHosts = %v, want git.msgmate.io", plan.EgressHosts)
	}
}
