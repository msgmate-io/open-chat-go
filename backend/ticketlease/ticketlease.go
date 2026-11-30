// Package ticketlease holds the in-process lease registry used by the
// automatic development loop to keep exactly one agent per tracker ticket.
//
// The loop repeatedly scans the tracker (git.msgmate.io / GitHub) for open
// tickets and dispatches a coding agent for every ticket it finds. Without a
// lease a single scan, a retried scan or two overlapping scans dispatch
// several agents for the same ticket and the loop produces duplicate branches
// and duplicate pull requests for one issue. The registry below gives the
// dispatcher a cheap, dependency-free "one ticket, one in-flight agent" guard:
// the first agent claims the ticket, every later agent is told to skip it
// until the lease expires or is released.
//
// The registry is provider agnostic: it keys on a parsed Ticket, so the same
// guard works for the self-hosted forge and for GitHub.
package ticketlease

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ticket identifies one tracker issue the development loop works on.
type Ticket struct {
	// Host is the lower-cased tracker host, eg git.msgmate.io or github.com.
	Host string
	// Owner is the user or organisation that owns the repository.
	Owner string
	// Repo is the repository name.
	Repo string
	// Number is the issue (or pull request) number.
	Number int
}

// Valid reports whether the ticket carries enough information to be worked on.
func (t Ticket) Valid() bool {
	return t.Host != "" && t.Owner != "" && t.Repo != "" && t.Number > 0
}

// Key is the stable registry key for the ticket.
func (t Ticket) Key() string {
	return strings.ToLower(t.Host) + "/" + strings.ToLower(t.Owner) + "/" +
		strings.ToLower(t.Repo) + "#" + strconv.Itoa(t.Number)
}

// String renders the ticket the way it is written in a tracker reference.
func (t Ticket) String() string { return t.Key() }

// ParseTicket parses the ticket references the loop sees in practice:
//
//	https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207
//	https://github.com/msgmate-io/open-chat-go/pull/234
//	https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207
//	git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207
//	msgmate-io/open-chat-go-ci#1207
//
// Trailing punctuation (a closing bracket or a full stop picked up from
// surrounding prose) is ignored so a reference embedded in a sentence still
// parses.
func ParseTicket(raw string) (Ticket, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, ").,;:!?\"'>")
	if s == "" {
		return Ticket{}, false
	}

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return Ticket{}, false
		}
		return ticketFromPath(strings.ToLower(u.Host), u.Path)
	}

	// A scheme-less reference: host/owner/repo/(issues|pulls)/12.
	if !strings.Contains(s, "#") {
		segments := strings.Split(strings.Trim(s, "/"), "/")
		if len(segments) == 5 && (segments[3] == "issues" || segments[3] == "pulls" || segments[3] == "pull") {
			if number, err := strconv.Atoi(segments[4]); err == nil && number > 0 {
				ticket := Ticket{
					Host:   strings.ToLower(segments[0]),
					Owner:  segments[1],
					Repo:   segments[2],
					Number: number,
				}
				if ticket.Valid() {
					return ticket, true
				}
			}
		}
	}

	// Shorthand: owner/repo#12 or host/owner/repo#12.
	hash := strings.LastIndex(s, "#")
	if hash <= 0 || hash == len(s)-1 {
		return Ticket{}, false
	}
	number, err := strconv.Atoi(strings.TrimSpace(s[hash+1:]))
	if err != nil || number <= 0 {
		return Ticket{}, false
	}
	parts := strings.Split(strings.Trim(s[:hash], "/"), "/")
	switch len(parts) {
	case 2:
		return Ticket{Host: "github.com", Owner: parts[0], Repo: parts[1], Number: number}, true
	case 3:
		return Ticket{Host: strings.ToLower(parts[0]), Owner: parts[1], Repo: parts[2], Number: number}, true
	default:
		return Ticket{}, false
	}
}

// ticketFromPath extracts owner, repo and number from a tracker URL path.
func ticketFromPath(host, path string) (Ticket, bool) {
	segments := make([]string, 0, 8)
	for _, segment := range strings.Split(path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	// Self-hosted forges expose the REST API below /api/v1/repos.
	if len(segments) >= 2 && segments[0] == "api" && segments[1] == "v1" {
		segments = segments[2:]
		if len(segments) > 0 && segments[0] == "repos" {
			segments = segments[1:]
		}
	}
	// owner/repo/(issues|pulls)/number
	if len(segments) < 4 {
		return Ticket{}, false
	}
	kind := segments[2]
	if kind != "issues" && kind != "pulls" && kind != "pull" {
		return Ticket{}, false
	}
	number, err := strconv.Atoi(segments[3])
	if err != nil || number <= 0 {
		return Ticket{}, false
	}
	t := Ticket{Host: host, Owner: segments[0], Repo: segments[1], Number: number}
	if !t.Valid() {
		return Ticket{}, false
	}
	return t, true
}

// Lease is the claim one agent holds on one ticket.
type Lease struct {
	Ticket Ticket
	// Agent is the bot or agent name that holds the lease.
	Agent string
	// Branch is the feature branch the agent works on, when known.
	Branch string
	// PullURL is the pull request the agent opened, when known.
	PullURL string
	// Acquired and ExpiresAt bound the lease in time.
	Acquired  time.Time
	ExpiresAt time.Time
}

// Expired reports whether the lease has run out at now.
func (l Lease) Expired(now time.Time) bool {
	return !now.Before(l.ExpiresAt)
}

// Decision is what the development loop should do with a ticket.
type Decision int

const (
	// Dispatch means no agent holds the ticket: start one.
	Dispatch Decision = iota
	// Skip means another agent holds an unexpired lease: leave the ticket alone.
	Skip
	// Resume means the same agent already holds the lease: keep going, do not
	// dispatch a second agent for it.
	Resume
)

// String implements fmt.Stringer so the decision can be logged.
func (d Decision) String() string {
	switch d {
	case Dispatch:
		return "dispatch"
	case Skip:
		return "skip"
	case Resume:
		return "resume"
	default:
		return "unknown"
	}
}

// Registry is a concurrency-safe lease registry. The zero value is not usable;
// call NewRegistry.
type Registry struct {
	mu     sync.Mutex
	ttl    time.Duration
	now    func() time.Time
	leases map[string]Lease
}

// NewRegistry returns a registry whose leases live for ttl. A non-positive ttl
// falls back to DefaultTTL.
func NewRegistry(ttl time.Duration) *Registry {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Registry{ttl: ttl, now: time.Now, leases: map[string]Lease{}}
}

// DefaultTTL is how long a lease survives without being renewed.
const DefaultTTL = 6 * time.Hour

// WithClock overrides the registry clock. It is meant for tests.
func (r *Registry) WithClock(now func() time.Time) *Registry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now != nil {
		r.now = now
	}
	return r
}

// TTL reports the lease lifetime.
func (r *Registry) TTL() time.Duration { return r.ttl }

// Claim asks for the ticket on behalf of agent and reports what the loop should
// do. Claim is idempotent for the holding agent: a repeated claim by the same
// agent returns Resume and the existing lease instead of a second dispatch.
func (r *Registry) Claim(t Ticket, agent string) (Lease, Decision) {
	if !t.Valid() || agent == "" {
		return Lease{}, Skip
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	key := t.Key()
	if existing, ok := r.leases[key]; ok {
		if !existing.Expired(now) {
			if existing.Agent == agent {
				existing.ExpiresAt = now.Add(r.ttl)
				r.leases[key] = existing
				return existing, Resume
			}
			return existing, Skip
		}
		// The previous holder ran out of time: take the ticket over.
	}
	lease := Lease{Ticket: t, Agent: agent, Acquired: now, ExpiresAt: now.Add(r.ttl)}
	r.leases[key] = lease
	return lease, Dispatch
}

// Renew extends the lease of agent on the ticket. It reports false when the
// agent does not hold the ticket any more.
func (r *Registry) Renew(t Ticket, agent string) (Lease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := t.Key()
	existing, ok := r.leases[key]
	if !ok || existing.Agent != agent {
		return Lease{}, false
	}
	now := r.now()
	if existing.Expired(now) {
		delete(r.leases, key)
		return Lease{}, false
	}
	existing.ExpiresAt = now.Add(r.ttl)
	r.leases[key] = existing
	return existing, true
}

// AttachPull records the branch and pull request an agent produced for its
// ticket, so the loop can report on the ticket instead of dispatching again.
func (r *Registry) AttachPull(t Ticket, agent, branch, pullURL string) (Lease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := t.Key()
	existing, ok := r.leases[key]
	if !ok || existing.Agent != agent {
		return Lease{}, false
	}
	if branch != "" {
		existing.Branch = branch
	}
	if pullURL != "" {
		existing.PullURL = pullURL
	}
	r.leases[key] = existing
	return existing, true
}

// Release drops the lease of agent on the ticket. Releasing a ticket the agent
// does not hold is a no-op that reports false.
func (r *Registry) Release(t Ticket, agent string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := t.Key()
	existing, ok := r.leases[key]
	if !ok || existing.Agent != agent {
		return false
	}
	delete(r.leases, key)
	return true
}

// Lookup reports the lease currently held on the ticket, expired or not.
func (r *Registry) Lookup(t Ticket) (Lease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	lease, ok := r.leases[t.Key()]
	return lease, ok
}

// Active returns the unexpired leases, sorted by ticket key.
func (r *Registry) Active() []Lease {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	out := make([]Lease, 0, len(r.leases))
	for _, lease := range r.leases {
		if !lease.Expired(now) {
			out = append(out, lease)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ticket.Key() < out[j].Ticket.Key() })
	return out
}

// Prune drops the expired leases and returns them, sorted by ticket key.
func (r *Registry) Prune() []Lease {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	var expired []Lease
	for key, lease := range r.leases {
		if lease.Expired(now) {
			expired = append(expired, lease)
			delete(r.leases, key)
		}
	}
	sort.Slice(expired, func(i, j int) bool { return expired[i].Ticket.Key() < expired[j].Ticket.Key() })
	return expired
}
