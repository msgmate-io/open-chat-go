package ticketlease

import (
	"sync"
	"testing"
	"time"
)

func TestParseTicket(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want Ticket
		ok   bool
	}{
		{
			name: "self-hosted forge issue url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207},
			ok:   true,
		},
		{
			name: "self-hosted forge pull url",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/234",
			want: Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go", Number: 234},
			ok:   true,
		},
		{
			name: "self-hosted forge api url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207},
			ok:   true,
		},
		{
			name: "url embedded in prose with trailing bracket",
			in:   "please drive (https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207)",
			want: Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207},
			ok:   false, // surrounded by prose: not a bare reference
		},
		{
			name: "url with trailing full stop",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207.",
			want: Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207},
			ok:   true,
		},
		{
			name: "github issue url",
			in:   "https://github.com/msgmate-io/open-chat-go-ci/issues/833",
			want: Ticket{Host: "github.com", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 833},
			ok:   true,
		},
		{
			name: "host prefixed reference without scheme",
			in:   "git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207},
			ok:   true,
		},
		{
			name: "owner repo shorthand",
			in:   "msgmate-io/open-chat-go-ci#1207",
			want: Ticket{Host: "github.com", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207},
			ok:   true,
		},
		{
			name: "case is normalized in the key but kept in the ticket",
			in:   "https://Git.Msgmate.io/Msgmate-IO/open-chat-go-ci/issues/1207",
			want: Ticket{Host: "git.msgmate.io", Owner: "Msgmate-IO", Repo: "open-chat-go-ci", Number: 1207},
			ok:   true,
		},
		{name: "empty", in: "   ", ok: false},
		{name: "unrelated url", in: "https://example.com/docs/readme", ok: false},
		{name: "issue without number", in: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/", ok: false},
		{name: "shorthand without number", in: "msgmate-io/open-chat-go-ci#", ok: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseTicket(tc.in)
			if ok != tc.ok {
				t.Fatalf("ParseTicket(%q) ok = %v, want %v (ticket %+v)", tc.in, ok, tc.ok, got)
			}
			if !tc.ok {
				return
			}
			if got.Number != tc.want.Number || got.Owner != tc.want.Owner ||
				got.Repo != tc.want.Repo || got.Host != tc.want.Host {
				t.Fatalf("ParseTicket(%q) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestTicketKeyIsCaseInsensitive(t *testing.T) {
	upper := Ticket{Host: "Git.Msgmate.io", Owner: "Msgmate-IO", Repo: "Open-Chat-Go-CI", Number: 1207}
	lower := Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207}
	if upper.Key() != lower.Key() {
		t.Fatalf("keys differ: %q vs %q", upper.Key(), lower.Key())
	}
	want := "git.msgmate.io/msgmate-io/open-chat-go-ci#1207"
	if got := lower.Key(); got != want {
		t.Fatalf("Key() = %q, want %q", got, want)
	}
}

func TestRegistryDispatchesOncePerTicket(t *testing.T) {
	now := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	registry := NewRegistry(time.Hour).WithClock(func() time.Time { return now })

	ticket, ok := ParseTicket("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207")
	if !ok {
		t.Fatal("expected the ticket to parse")
	}

	lease, decision := registry.Claim(ticket, "msgmate-coder")
	if decision != Dispatch {
		t.Fatalf("first claim decision = %v, want dispatch", decision)
	}
	if lease.Agent != "msgmate-coder" || !lease.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("unexpected lease: %+v", lease)
	}

	// A second scan of the same tracker must not start another agent.
	if _, decision := registry.Claim(ticket, "msgmate-coder"); decision != Resume {
		t.Fatalf("second claim by the same agent = %v, want resume", decision)
	}
	if _, decision := registry.Claim(ticket, "issue-repl-bot"); decision != Skip {
		t.Fatalf("claim by another agent = %v, want skip", decision)
	}
}

func TestRegistryReclaimsAfterExpiry(t *testing.T) {
	now := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	registry := NewRegistry(time.Minute).WithClock(func() time.Time { return now })

	ticket := Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207}
	if _, decision := registry.Claim(ticket, "msgmate-coder"); decision != Dispatch {
		t.Fatalf("first claim = %v, want dispatch", decision)
	}

	now = now.Add(2 * time.Minute)
	if _, decision := registry.Claim(ticket, "issue-repl-bot"); decision != Dispatch {
		t.Fatalf("claim after expiry = %v, want dispatch", decision)
	}
	lease, ok := registry.Lookup(ticket)
	if !ok || lease.Agent != "issue-repl-bot" {
		t.Fatalf("lease not taken over: %+v (ok=%v)", lease, ok)
	}
}

func TestRegistryRenewAttachPullAndRelease(t *testing.T) {
	now := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	registry := NewRegistry(time.Hour).WithClock(func() time.Time { return now })

	ticket := Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207}
	registry.Claim(ticket, "msgmate-coder")

	if _, ok := registry.Renew(ticket, "other-agent"); ok {
		t.Fatal("renew by a non-holder must fail")
	}
	now = now.Add(50 * time.Minute)
	renewed, ok := registry.Renew(ticket, "msgmate-coder")
	if !ok {
		t.Fatal("renew by the holder must succeed")
	}
	if !renewed.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("renew did not extend the lease: %+v", renewed)
	}

	lease, ok := registry.AttachPull(ticket, "msgmate-coder",
		"feat/ci1207-forgejo-dev-loop", "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/234")
	if !ok {
		t.Fatal("attach pull by the holder must succeed")
	}
	if lease.Branch != "feat/ci1207-forgejo-dev-loop" || lease.PullURL == "" {
		t.Fatalf("attach pull did not record the pull: %+v", lease)
	}

	if registry.Release(ticket, "other-agent") {
		t.Fatal("release by a non-holder must not drop the lease")
	}
	if !registry.Release(ticket, "msgmate-coder") {
		t.Fatal("release by the holder must drop the lease")
	}
	if _, ok := registry.Lookup(ticket); ok {
		t.Fatal("lease still present after release")
	}
	if _, decision := registry.Claim(ticket, "issue-repl-bot"); decision != Dispatch {
		t.Fatalf("claim after release = %v, want dispatch", decision)
	}
}

func TestRegistryActiveAndPrune(t *testing.T) {
	now := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	registry := NewRegistry(30 * time.Minute).WithClock(func() time.Time { return now })

	fresh := Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207}
	stale := Ticket{Host: "github.com", Owner: "msgmate-io", Repo: "open-chat-go", Number: 234}
	registry.Claim(fresh, "msgmate-coder")
	registry.Claim(stale, "msgmate-coder")

	now = now.Add(45 * time.Minute)
	active := registry.Active()
	if len(active) != 0 {
		t.Fatalf("expected no active leases, got %+v", active)
	}
	expired := registry.Prune()
	if len(expired) != 2 {
		t.Fatalf("expected both leases pruned, got %+v", expired)
	}
	if expired[0].Ticket.Key() > expired[1].Ticket.Key() {
		t.Fatalf("pruned leases are not sorted: %+v", expired)
	}
	if _, ok := registry.Lookup(fresh); ok {
		t.Fatal("pruned lease still present")
	}
}

func TestRegistryRejectsIncompleteTickets(t *testing.T) {
	registry := NewRegistry(time.Hour)
	if _, decision := registry.Claim(Ticket{Owner: "msgmate-io"}, "msgmate-coder"); decision != Skip {
		t.Fatalf("incomplete ticket decision = %v, want skip", decision)
	}
	ticket := Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1}
	if _, decision := registry.Claim(ticket, ""); decision != Skip {
		t.Fatalf("claim without an agent decision = %v, want skip", decision)
	}
}

func TestRegistryConcurrentClaimsDispatchOnce(t *testing.T) {
	registry := NewRegistry(time.Hour)
	ticket := Ticket{Host: "git.msgmate.io", Owner: "msgmate-io", Repo: "open-chat-go-ci", Number: 1207}

	var wg sync.WaitGroup
	decisions := make(chan Decision, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, decision := registry.Claim(ticket, "msgmate-coder")
			decisions <- decision
		}()
	}
	wg.Wait()
	close(decisions)

	dispatched := 0
	for decision := range decisions {
		if decision == Dispatch {
			dispatched++
		}
	}
	if dispatched != 1 {
		t.Fatalf("dispatched %d times, want exactly 1", dispatched)
	}
}

func TestNewRegistryFallsBackToDefaultTTL(t *testing.T) {
	if got := NewRegistry(0).TTL(); got != DefaultTTL {
		t.Fatalf("TTL = %v, want %v", got, DefaultTTL)
	}
	if got := NewRegistry(-time.Minute).TTL(); got != DefaultTTL {
		t.Fatalf("TTL = %v, want %v", got, DefaultTTL)
	}
}
