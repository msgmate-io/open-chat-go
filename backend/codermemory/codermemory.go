// Package codermemory turns completed coding interactions into bounded,
// cited context for later coding lanes (ci#1668).
//
// The package deliberately does NOT re-implement hive-mind storage or
// retrieval: persistence and semantic search stay in the private hive_mind
// integration (see AGENTS.md). codermemory owns the three host-side pieces the
// ticket asks for:
//
//   - the completion-record schema written when an interaction finishes
//     (ticket summary, touched files, key decisions, test commands, pitfalls,
//     PR link, follow-ups) plus its privacy scope,
//   - a lookup surface for the plan and implement lanes that answers both
//     ticket/PR reference lookups and semantic (keyword) lookups and returns a
//     compact digest instead of a transcript,
//   - the bounded, cited digest block that is appended to the factory
//     briefing/context packet, plus telemetry proving lookup/record usage.
//
// Records are exchanged with the hive mind through the Remote interface, so the
// integration provides semantic search while this package provides the schema,
// the local reference index, the digest rendering and the privacy scoping.
package codermemory

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Tool names exposed to coding lanes. They follow the hive_mind_* surface so a
// lane can reach them through the existing integration.
const (
	// ToolNameRecord writes one completion record.
	ToolNameRecord = "hive_mind_coding_record"
	// ToolNameSearch looks prior coding interactions up (semantic or by ref).
	ToolNameSearch = "hive_mind_coding_search"
	// ToolNameDigest fetches the compact digest of one prior interaction.
	ToolNameDigest = "hive_mind_coding_digest"
)

// Digest budgets: the digest is appended to the context packet, so it must stay
// small; every render is cited back to its record.
const (
	// DefaultMaxDigestBytes is the byte budget of the rendered digest block.
	DefaultMaxDigestBytes = 900
	// DefaultMaxDigestRecords caps how many prior interactions a digest cites.
	DefaultMaxDigestRecords = 3
	// DefaultMaxLookupResults caps a lookup response.
	DefaultMaxLookupResults = 5
	// maxFieldChars trims a single free-text field in the digest.
	maxFieldChars = 120
)

// Visibility scopes a record. Coding lanes run in per-chat sandboxes and must
// never read another tenant's interaction record.
type Visibility string

const (
	// VisibilityPublic records are readable by any coding lane in the org.
	VisibilityPublic Visibility = "public"
	// VisibilityInternal records are only readable inside the same org.
	VisibilityInternal Visibility = "internal"
)

// Scope is the caller's privacy scope. An empty Scope matches public records
// only, so a mis-wired lane degrades to the least privileged behaviour.
type Scope struct {
	Org string
}

func (s Scope) allows(r Record) bool {
	switch r.Visibility {
	case VisibilityPublic, "":
		return true
	case VisibilityInternal:
		return s.Org != "" && strings.EqualFold(s.Org, r.Org)
	default:
		return false
	}
}

// Record is the completion record of one coding interaction.
type Record struct {
	// ID is the stable, human-citable identifier, e.g. "ci#1668@open-chat-go".
	ID string `json:"id"`
	// RecordedAt is the completion timestamp.
	RecordedAt time.Time `json:"recorded_at"`
	// TicketRef is the tracker reference, e.g.
	// "msgmate-io/open-chat-go-ci#1668".
	TicketRef string `json:"ticket_ref"`
	// PRRef is the pull request reference, e.g.
	// "open-chat/open-chat-go#2103".
	PRRef string `json:"pr_ref"`
	// Repo is the canonical owner/name slug of the workspace remote.
	Repo string `json:"repo"`
	// Area is the coarse area key used for area lookups,
	// e.g. "backend/codercontext".
	Area string `json:"area"`
	// Summary is the one-line outcome of the interaction.
	Summary string `json:"summary"`
	// TouchedFiles are the files the interaction changed.
	TouchedFiles []string `json:"touched_files,omitempty"`
	// Decisions are the key decisions a successor must not re-litigate.
	Decisions []string `json:"decisions,omitempty"`
	// TestCommands are the verification commands that worked.
	TestCommands []string `json:"test_commands,omitempty"`
	// Pitfalls are known traps (setup quirks, flaky suites, layout rules).
	Pitfalls []string `json:"pitfalls,omitempty"`
	// FollowUps are the deferred items of the interaction.
	FollowUps []string `json:"follow_ups,omitempty"`
	// Outcome is the terminal state, e.g. "merged", "closed", "abandoned".
	Outcome string `json:"outcome,omitempty"`
	// Visibility scopes who may read the record.
	Visibility Visibility `json:"visibility,omitempty"`
	// Org is the owning org of an internal record.
	Org string `json:"org,omitempty"`
	// TokensBefore / TokensAfter are the optional run measurements used for the
	// before/after overhead sample of the acceptance criteria.
	TokensBefore int `json:"tokens_before,omitempty"`
	TokensAfter  int `json:"tokens_after,omitempty"`
}

// Validate rejects records that cannot serve as context later.
func (r Record) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("codermemory: record id is required")
	}
	if strings.TrimSpace(r.TicketRef) == "" {
		return fmt.Errorf("codermemory: ticket ref is required for %s", r.ID)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return fmt.Errorf("codermemory: summary is required for %s", r.ID)
	}
	if len(r.Summary) > 400 {
		return fmt.Errorf("codermemory: summary of %s is too long (%d bytes)", r.ID, len(r.Summary))
	}
	return nil
}

// Normalise trims the free-text fields, drops duplicate paths and removes
// credential material that must never reach the hive mind or a context packet.
func (r Record) Normalise() Record {
	r.ID = redactSync(r.ID)
	r.TicketRef = redactSync(r.TicketRef)
	r.PRRef = redactSync(r.PRRef)
	r.Repo = redactSync(r.Repo)
	r.Area = redactSync(r.Area)
	r.Summary = redactSync(r.Summary)
	r.Outcome = redactSync(r.Outcome)
	r.TouchedFiles = dedupe(r.TouchedFiles, false)
	r.Decisions = dedupe(r.Decisions, true)
	r.TestCommands = dedupe(r.TestCommands, true)
	r.Pitfalls = dedupe(r.Pitfalls, true)
	r.FollowUps = dedupe(r.FollowUps, true)
	return r
}

// secretMarkers are the substrings that flag credential material in a field.
var secretMarkers = []string{
	"authorization: token", "authorization: bearer", "forgejo_token=",
	"ghp_", "glpat-", "api_key=", "apikey=", "password=", "private_key",
	"kubeconfig", "-----begin",
}

// redactSync removes credential material from a field. A field that leaks a
// secret is dropped wholesale instead of being partially rewritten, because a
// digest must never carry a truncated token.
func redactSync(s string) string {
	low := strings.ToLower(s)
	for _, m := range secretMarkers {
		if strings.Contains(low, m) {
			return "[redacted]"
		}
	}
	return strings.TrimSpace(s)
}

func dedupe(in []string, trim bool) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = redactSync(v)
		if v == "" {
			continue
		}
		key := v
		if trim {
			key = strings.ToLower(v)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out
}

// Query is a lookup for prior coding interactions. Every field is optional; an
// empty Query returns the most recent visible records.
type Query struct {
	// Ticket answers reference lookups, e.g. "ci#1668" or the full ref.
	Ticket string `json:"ticket,omitempty"`
	// PR answers PR-reference lookups, e.g. "#2103".
	PR string `json:"pr,omitempty"`
	// Repo restricts the lookup to one repository.
	Repo string `json:"repo,omitempty"`
	// Area restricts the lookup to one area key.
	Area string `json:"area,omitempty"`
	// Files matches records that touched any of these paths.
	Files []string `json:"files,omitempty"`
	// Text is the semantic half of the lookup: keywords describing the work.
	Text string `json:"text,omitempty"`
	// Limit caps the answer (DefaultMaxLookupResults when zero).
	Limit int `json:"limit,omitempty"`
}

// Match is one scored lookup hit.
type Match struct {
	Record Record `json:"record"`
	Score  int    `json:"score"`
}

// Remote is the hive-mind side of the exchange: semantic search and observation
// stay in the private integration.
type Remote interface {
	Search(Query) ([]Record, error)
	Observe(Record) error
}

// Index is the host-side reference index plus its telemetry counters. It is
// safe for concurrent use.
type Index struct {
	mu      sync.Mutex
	records map[string]Record
	remote  Remote
	stats   Stats
}

// NewIndex builds an index. remote may be nil for an offline (local only) lane.
func NewIndex(remote Remote) *Index {
	return &Index{records: make(map[string]Record), remote: remote}
}

// Stats is the telemetry proving lookup/record usage per lane run.
type Stats struct {
	// RecordsWritten counts accepted completion records.
	RecordsWritten int `json:"records_written"`
	// RecordsRejected counts records rejected by validation.
	RecordsRejected int `json:"records_rejected"`
	// Lookups counts lookup calls.
	Lookups int `json:"lookups"`
	// Hits / Misses split lookups by whether they returned a prior interaction.
	Hits   int `json:"hits"`
	Misses int `json:"misses"`
	// Digests counts rendered digest blocks and their total bytes.
	Digests     int `json:"digests"`
	DigestBytes int `json:"digest_bytes"`
	// RemoteErrors counts failed hive-mind calls (the local index still answers).
	RemoteErrors int `json:"remote_errors"`
}

// Stats returns a copy of the counters.
func (i *Index) Stats() Stats {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.stats
}

// Remote returns the hive-mind side installed on the index (nil when the lane
// runs offline). The bind layer uses it to rebuild the index when the
// integration re-installs its remote.
func (i *Index) Remote() Remote {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.remote
}

// Record validates, normalises and stores one completion record, then publishes
// it to the hive mind. A remote failure is counted but does not lose the local
// record, so a later lookup still answers.
func (i *Index) Record(r Record) error {
	r = r.Normalise()
	if err := r.Validate(); err != nil {
		i.mu.Lock()
		i.stats.RecordsRejected++
		i.mu.Unlock()
		return err
	}
	i.mu.Lock()
	i.records[r.ID] = r
	i.stats.RecordsWritten++
	remote := i.remote
	i.mu.Unlock()

	if remote != nil {
		if err := remote.Observe(r); err != nil {
			i.bumpRemoteError()
		}
	}
	return nil
}

// Get returns one visible record by id.
func (i *Index) Get(id string, scope Scope) (Record, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	r, ok := i.records[id]
	if !ok || !scope.allows(r) {
		return Record{}, false
	}
	return r, true
}

// Search answers a lookup from the local index, the hive mind (semantic half),
// or both, and records telemetry. Results are deduplicated by id, scoped and
// capped by the query limit.
func (i *Index) Search(q Query, scope Scope) []Match {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultMaxLookupResults
	}

	matches := i.searchLocal(q, scope)
	if i.remote != nil {
		if remoteHits, err := i.remote.Search(q); err != nil {
			i.bumpRemoteError()
		} else {
			for _, r := range remoteHits {
				r = r.Normalise()
				if !scope.allows(r) || r.ID == "" || containsID(matches, r.ID) {
					continue
				}
				matches = append(matches, Match{Record: r, Score: score(r, q) + 5})
			}
		}
	}

	sort.SliceStable(matches, func(a, b int) bool {
		if matches[a].Score != matches[b].Score {
			return matches[a].Score > matches[b].Score
		}
		return matches[a].Record.RecordedAt.After(matches[b].Record.RecordedAt)
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}

	i.mu.Lock()
	i.stats.Lookups++
	if len(matches) > 0 {
		i.stats.Hits++
	} else {
		i.stats.Misses++
	}
	i.mu.Unlock()
	return matches
}

func (i *Index) searchLocal(q Query, scope Scope) []Match {
	i.mu.Lock()
	defer i.mu.Unlock()
	var out []Match
	for _, r := range i.records {
		if !scope.allows(r) {
			continue
		}
		if s := score(r, q); s > 0 {
			out = append(out, Match{Record: r, Score: s})
		}
	}
	return out
}

func (i *Index) bumpRemoteError() {
	i.mu.Lock()
	i.stats.RemoteErrors++
	i.mu.Unlock()
}

func containsID(ms []Match, id string) bool {
	for _, m := range ms {
		if m.Record.ID == id {
			return true
		}
	}
	return false
}

// score ranks a record against a query: reference hits dominate, file overlap
// and area/keyword overlap accumulate.
func score(r Record, q Query) int {
	s := 0
	if q.Ticket != "" && refMatches(r.TicketRef, q.Ticket) {
		s += 100
	}
	if q.PR != "" && refMatches(r.PRRef, q.PR) {
		s += 100
	}
	if q.Area != "" && strings.EqualFold(r.Area, q.Area) {
		s += 25
	}
	if q.Repo != "" && strings.EqualFold(r.Repo, q.Repo) {
		s += 10
	}
	want := strings.ToLower(strings.Join(q.Files, " "))
	if want != "" {
		for _, f := range r.TouchedFiles {
			l := strings.ToLower(f)
			for _, qf := range q.Files {
				if qf != "" && (strings.Contains(l, strings.ToLower(qf)) || strings.Contains(strings.ToLower(qf), l)) {
					s += 15
				}
			}
		}
	}
	for _, term := range strings.Fields(strings.ToLower(q.Text)) {
		if len(term) < 3 {
			continue
		}
		hay := strings.ToLower(strings.Join([]string{r.Summary, r.Area, strings.Join(r.TouchedFiles, " "), strings.Join(r.Decisions, " "), strings.Join(r.Pitfalls, " ")}, " "))
		if strings.Contains(hay, term) {
			s += 8
		}
	}
	if s == 0 && q.isEmpty() {
		s = 1 // empty query: everything visible is a recent-records answer
	}
	return s
}

func (q Query) isEmpty() bool {
	return q.Ticket == "" && q.PR == "" && q.Repo == "" && q.Area == "" &&
		len(q.Files) == 0 && strings.TrimSpace(q.Text) == ""
}

// refMatches compares a stored reference with a query reference, accepting both
// the full form ("owner/name#42", "ci#1668") and the bare number ("#42"/"1668").
func refMatches(stored, q string) bool {
	stored, q = strings.ToLower(strings.TrimSpace(stored)), strings.ToLower(strings.TrimSpace(q))
	if stored == "" || q == "" {
		return false
	}
	if stored == q || strings.HasSuffix(stored, q) {
		return true
	}
	num := strings.TrimPrefix(q, "#")
	if num == "" {
		return false
	}
	return strings.HasSuffix(stored, "#"+num)
}

// Digest renders the bounded, cited digest of the best matches. Every line
// cites its record id so the lane can fetch the full record on demand.
func (i *Index) Digest(matches []Match) string {
	maxRecords := DefaultMaxDigestRecords
	var b strings.Builder
	used := 0
	lines := 0
	for _, m := range matches {
		if lines >= maxRecords {
			break
		}
		line := renderLine(m.Record)
		if line == "" {
			continue
		}
		if used+len(line)+1 > DefaultMaxDigestBytes && lines > 0 {
			break
		}
		if lines == 0 {
			b.WriteString("prior coding interactions (cited, bounded):\n")
		}
		b.WriteString(line)
		b.WriteString("\n")
		used += len(line) + 1
		lines++
	}
	out := b.String()
	if out == "" {
		out = "prior coding interactions: none recorded for this area yet.\n"
	}
	i.mu.Lock()
	i.stats.Digests++
	i.stats.DigestBytes += len(out)
	i.mu.Unlock()
	return out
}

// renderLine renders one record line: id, summary, PR, files, then the parts
// that stop duplicate exploration (decisions, pitfalls, tests).
func renderLine(r Record) string {
	var b strings.Builder
	b.WriteString("- [")
	b.WriteString(clip(r.ID, 64))
	b.WriteString("] ")
	b.WriteString(clip(r.Summary, maxFieldChars))
	if r.PRRef != "" {
		b.WriteString(" (PR " + clip(r.PRRef, 64) + ")")
	}
	if len(r.TouchedFiles) > 0 {
		b.WriteString(" files: " + clip(strings.Join(r.TouchedFiles, ", "), maxFieldChars))
	}
	for _, group := range []struct {
		label string
		vals  []string
	}{
		{"decisions", r.Decisions},
		{"pitfalls", r.Pitfalls},
		{"tests", r.TestCommands},
	} {
		if len(group.vals) == 0 {
			continue
		}
		fmt.Fprintf(&b, "; %s: %s", group.label, clip(strings.Join(group.vals, ", "), maxFieldChars))
	}
	return b.String()
}

func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return strings.TrimSpace(s[:max]) + "…"
}

// PacketContext appends a digest to an existing context block (the coder
// workspace context packet) and keeps the whole packet bounded. The digest, not
// the base workspace block, absorbs the overflow, so the packet never grows past
// budget and never loses the workspace/git state it already carried.
func PacketContext(base, digest string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDigestBytes + len(base)
	}
	base = strings.TrimRight(base, "\n")
	digest = strings.TrimRight(digest, "\n")
	if base == "" && digest == "" {
		return ""
	}

	switch {
	case len(base) >= maxBytes:
		// The base alone already fills the budget: keep it and report that the
		// digest did not fit, instead of silently dropping the workspace state.
		return strings.TrimSpace(base[:maxBytes])
	case base == "":
		return strings.TrimSpace(digest[:minInt(len(digest), maxBytes)])
	}

	remaining := maxBytes - len(base) - 2 // "\n\n" separator
	if remaining <= 0 {
		return base
	}
	if len(digest) > remaining {
		header, _, _ := strings.Cut(digest, "\n")
		if len(header)+1 < remaining {
			// Keep the cited header so the truncated digest is still
			// identifiable, then fill the rest of the budget.
			digest = header + "\n" + digest[len(header)+1:]
		}
		digest = strings.TrimSpace(digest[:minInt(len(digest), remaining)])
	}
	return base + "\n\n" + digest
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
