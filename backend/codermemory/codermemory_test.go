package codermemory

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func rec(id string, mut func(*Record)) Record {
	r := Record{
		ID:           id,
		RecordedAt:   time.Unix(1700000000, 0).UTC(),
		TicketRef:    "msgmate-io/open-chat-go-ci#1668",
		PRRef:        "open-chat/open-chat-go#2103",
		Repo:         "open-chat/open-chat-go",
		Area:         "backend/codercontext",
		Summary:      "materialised prior coding digests into the coder context packet",
		TouchedFiles: []string{"backend/codercontext/context.go", "backend/codermemory/codermemory.go"},
		Decisions:    []string{"keep hive storage in the private integration"},
		TestCommands: []string{"go test ./codercontext/... ./codermemory/..."},
		Pitfalls:     []string{"clients/integrations is not tracked by the host repo"},
		Outcome:      "merged",
		Visibility:   VisibilityInternal,
		Org:          "msgmate-io",
	}
	if mut != nil {
		mut(&r)
	}
	return r
}

func TestRecordAndLookupByTicketReference(t *testing.T) {
	idx := NewIndex(nil)
	if err := idx.Record(rec("ci#1668", nil)); err != nil {
		t.Fatalf("record: %v", err)
	}

	// A second ticket touching the same area must be able to retrieve the
	// prior digest (acceptance criterion 1).
	for _, q := range []Query{
		{Ticket: "msgmate-io/open-chat-go-ci#1668"},
		{Ticket: "ci#1668"},
		{Ticket: "#1668"},
		{Ticket: "1668"},
		{PR: "#2103"},
		{Area: "backend/codercontext"},
		{Text: "context packet"},
	} {
		hits := idx.Search(q, Scope{Org: "msgmate-io"})
		if len(hits) == 0 {
			t.Fatalf("query %+v returned no prior interaction", q)
		}
	}

	digest := idx.Digest(idx.Search(Query{Area: "backend/codercontext"}, Scope{Org: "msgmate-io"}))
	for _, want := range []string{"[ci#1668]", "files:", "tests:"} {
		if !strings.Contains(digest, want) {
			t.Fatalf("digest missing %q:\n%s", want, digest)
		}
	}
	if !strings.Contains(digest, "PR open-chat/open-chat-go#2103") {
		t.Fatalf("digest does not cite the PR:\n%s", digest)
	}
}

func TestRecordValidation(t *testing.T) {
	idx := NewIndex(nil)
	cases := []Record{
		{ID: "", TicketRef: "ci#1", Summary: "x"},
		{ID: "a", TicketRef: "", Summary: "x"},
		{ID: "b", TicketRef: "ci#1", Summary: "  "},
		{ID: "c", TicketRef: "ci#1", Summary: strings.Repeat("x", 401)},
	}
	for _, c := range cases {
		if err := idx.Record(c); err == nil {
			t.Fatalf("expected validation error for %+v", c)
		}
	}
	if got := idx.Stats().RecordsRejected; got != len(cases) {
		t.Fatalf("rejected = %d, want %d", got, len(cases))
	}
	if got := idx.Stats().RecordsWritten; got != 0 {
		t.Fatalf("written = %d, want 0", got)
	}
}

func TestPrivacyScoping(t *testing.T) {
	idx := NewIndex(nil)
	if err := idx.Record(rec("internal", nil)); err != nil {
		t.Fatal(err)
	}
	if err := idx.Record(rec("public", func(r *Record) {
		r.Visibility = VisibilityPublic
		r.Org = ""
	})); err != nil {
		t.Fatal(err)
	}
	if err := idx.Record(rec("foreign", func(r *Record) {
		r.Org = "other-org"
	})); err != nil {
		t.Fatal(err)
	}

	// A lane without an org sees public records only.
	hits := idx.Search(Query{}, Scope{})
	if len(hits) != 1 || hits[0].Record.ID != "public" {
		t.Fatalf("unscoped search leaked records: %+v", hits)
	}
	// A foreign org cannot read this org's internal records.
	for _, h := range idx.Search(Query{}, Scope{Org: "other-org"}) {
		if h.Record.ID == "internal" {
			t.Fatal("cross-org internal record leaked")
		}
	}
	if _, ok := idx.Get("foreign", Scope{Org: "msgmate-io"}); ok {
		t.Fatal("Get leaked a foreign-org record")
	}
	if _, ok := idx.Get("internal", Scope{Org: "msgmate-io"}); !ok {
		t.Fatal("own internal record must be readable")
	}
}

func TestRecordsAreRedactedBeforeStorage(t *testing.T) {
	idx := NewIndex(nil)
	if err := idx.Record(rec("leaky", func(r *Record) {
		r.Pitfalls = []string{"export FORGEJO_TOKEN=abc123 before pushing"}
		r.Decisions = []string{"token header: Authorization: token <redacted>"}
	})); err != nil {
		t.Fatal(err)
	}
	got, ok := idx.Get("leaky", Scope{Org: "msgmate-io"})
	if !ok {
		t.Fatal("record lost")
	}
	digest := idx.Digest([]Match{{Record: got, Score: 1}})
	for _, leak := range []string{"abc123", "FORGEJO_TOKEN"} {
		if strings.Contains(digest, leak) {
			t.Fatalf("digest leaked %q:\n%s", leak, digest)
		}
	}
	if !strings.Contains(digest, "[redacted]") {
		t.Fatalf("expected redaction marker in %q", digest)
	}
}

func TestDigestIsBoundedAndCapped(t *testing.T) {
	idx := NewIndex(nil)
	long := strings.Repeat("pitfall ", 40)
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		if err := idx.Record(rec(id, func(r *Record) {
			r.TicketRef = "ci#" + id
			r.Summary = long
			r.Pitfalls = []string{strings.Repeat("pitfall ", 60)}
			r.RecordedAt = time.Unix(int64(1700000000+i), 0).UTC()
		})); err != nil {
			t.Fatal(err)
		}
	}
	digest := idx.Digest(idx.Search(Query{}, Scope{Org: "msgmate-io"}))
	if len(digest) > DefaultMaxDigestBytes+len("prior coding interactions (cited, bounded):\n")+1 {
		t.Fatalf("digest exceeded budget: %d bytes", len(digest))
	}
	if n := strings.Count(digest, "\n- ["); n > DefaultMaxDigestRecords {
		t.Fatalf("digest cited %d records, cap is %d", n, DefaultMaxDigestRecords)
	}
	if got := idx.Stats().Digests; got != 1 {
		t.Fatalf("digest telemetry = %d, want 1", got)
	}
	if got := idx.Stats().DigestBytes; got != len(digest) {
		t.Fatalf("digest bytes telemetry = %d, want %d", got, len(digest))
	}
}

func TestEmptyIndexDigestSaysNone(t *testing.T) {
	idx := NewIndex(nil)
	digest := idx.Digest(idx.Search(Query{Area: "backend/nothing"}, Scope{}))
	if !strings.Contains(digest, "none recorded") {
		t.Fatalf("unexpected empty digest %q", digest)
	}
	if got := idx.Stats().Misses; got != 1 {
		t.Fatalf("misses = %d, want 1", got)
	}
}

type fakeRemote struct {
	search []Record
	err    error
	seen   []Record
}

func (f *fakeRemote) Search(Query) ([]Record, error) { return f.search, f.err }
func (f *fakeRemote) Observe(r Record) error {
	f.seen = append(f.seen, r)
	return f.err
}

func TestRemoteSearchMergesAndObserves(t *testing.T) {
	remote := &fakeRemote{search: []Record{rec("from-hive", func(r *Record) {
		r.TicketRef = "ci#1668"
		r.Visibility = VisibilityPublic
		r.Org = ""
	})}}
	idx := NewIndex(remote)
	if err := idx.Record(rec("local", nil)); err != nil {
		t.Fatal(err)
	}
	if len(remote.seen) != 1 || remote.seen[0].ID != "local" {
		t.Fatalf("record was not observed to the hive mind: %+v", remote.seen)
	}

	hits := idx.Search(Query{Ticket: "ci#1668"}, Scope{Org: "msgmate-io"})
	if len(hits) != 2 {
		t.Fatalf("expected both local and hive hits, got %+v", hits)
	}
	if hits[0].Record.ID != "local" && hits[0].Record.ID != "from-hive" {
		t.Fatalf("unexpected ranking: %+v", hits)
	}
	if got := idx.Stats().Hits; got != 1 {
		t.Fatalf("hits = %d, want 1", got)
	}
}

func TestRemoteFailureKeepsLocalAnswer(t *testing.T) {
	remote := &fakeRemote{err: errors.New("hive unreachable")}
	idx := NewIndex(remote)
	if err := idx.Record(rec("local", nil)); err != nil {
		t.Fatal(err)
	}
	hits := idx.Search(Query{Ticket: "#1668"}, Scope{Org: "msgmate-io"})
	if len(hits) != 1 {
		t.Fatalf("local answer lost on remote failure: %+v", hits)
	}
	if got := idx.Stats().RemoteErrors; got < 2 {
		t.Fatalf("remote errors = %d, want >= 2", got)
	}
}

func TestPacketContextStaysBounded(t *testing.T) {
	base := "workspace: open-chat-go\nbranch: dev\n"
	digest := "prior coding interactions (cited, bounded):\n- [ci#1668] " + strings.Repeat("x", 400) + "\n"
	packet := PacketContext(base, digest, 200)
	if len(packet) > 200 {
		t.Fatalf("packet exceeded budget: %d", len(packet))
	}
	if !strings.HasPrefix(packet, "workspace:") {
		t.Fatalf("packet lost its base: %q", packet)
	}
	if !strings.Contains(packet, "prior coding interactions") {
		t.Fatalf("packet lost the digest: %q", packet)
	}
}
