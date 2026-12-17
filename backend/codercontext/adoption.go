package codercontext

import (
	"sort"
	"strings"
	"sync"
)

// AdoptionTracker records the tool-call sequence of every coder chat so the
// adoption of the automatic context tool becomes measurable (ci#1667). It is
// intentionally tiny: a per-chat bounded slice of tool names.
const adoptionTraceLimit = 64

// AdoptionTracker is a concurrency-safe per-chat tool-call ledger.
type AdoptionTracker struct {
	mu    sync.Mutex
	trace map[string][]string
}

// DefaultAdoption is the process-wide adoption tracker.
var DefaultAdoption = newAdoptionTracker()

func newAdoptionTracker() *AdoptionTracker {
	return &AdoptionTracker{trace: make(map[string][]string)}
}

// Record appends a tool call to the trace of chatKey.
func (t *AdoptionTracker) Record(chatKey, toolName string) {
	chatKey = strings.TrimSpace(chatKey)
	toolName = strings.TrimSpace(toolName)
	if chatKey == "" || toolName == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := append(t.trace[chatKey], toolName)
	if len(tr) > adoptionTraceLimit {
		tr = tr[len(tr)-adoptionTraceLimit:]
	}
	t.trace[chatKey] = tr
}

// Trace returns a copy of the recorded tool-call sequence of chatKey.
func (t *AdoptionTracker) Trace(chatKey string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.trace[strings.TrimSpace(chatKey)]...)
}

// Adoption summarises the context use of chatKey.
func (t *AdoptionTracker) Adoption(chatKey string) Adoption {
	return MeasureAdoption(t.Trace(chatKey))
}

// Reset drops the trace of chatKey (used when a workspace is re-bound).
func (t *AdoptionTracker) Reset(chatKey string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.trace, strings.TrimSpace(chatKey))
}

// AdoptionOfChat reports the adoption of the given chat from the default tracker.
func AdoptionOfChat(chatKey string) Adoption { return DefaultAdoption.Adoption(chatKey) }

// AdoptionSummary renders one telemetry line per chat of the ledger, sorted by
// chat key, so a trace audit is a single log line per interaction.
func (t *AdoptionTracker) AdoptionSummary() []string {
	t.mu.Lock()
	keys := make([]string, 0, len(t.trace))
	for k := range t.trace {
		keys = append(keys, k)
	}
	t.mu.Unlock()
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, "chat="+k+" "+t.Adoption(k).String())
	}
	return out
}
