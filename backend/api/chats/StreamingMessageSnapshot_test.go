package chats

import (
	"encoding/json"
	"testing"
	"time"
)

// TestStreamingSnapshotIsStale covers the "a stale snapshot (>5 min, no
// update) must not render as live" acceptance criterion of ci#1272.
func TestStreamingSnapshotIsStale(t *testing.T) {
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name      string
		updatedAt time.Time
		wantStale bool
	}{
		{name: "zero timestamp is never live", updatedAt: time.Time{}, wantStale: true},
		{name: "just updated", updatedAt: now.Add(-time.Second), wantStale: false},
		{name: "within threshold", updatedAt: now.Add(-4*time.Minute - 59*time.Second), wantStale: false},
		{name: "exactly at threshold", updatedAt: now.Add(-streamingSnapshotStaleAfter), wantStale: false},
		{name: "past threshold", updatedAt: now.Add(-streamingSnapshotStaleAfter - time.Second), wantStale: true},
		{name: "far past threshold", updatedAt: now.Add(-time.Hour), wantStale: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := streamingSnapshotIsStale(test.updatedAt, now); got != test.wantStale {
				t.Fatalf("streamingSnapshotIsStale(%s) = %v, want %v", test.updatedAt, got, test.wantStale)
			}
		})
	}
}

// TestParseStreamingToolCalls covers "malformed tool-call JSON must not drop
// the rest of the snapshot" (ci#1272).
func TestParseStreamingToolCalls(t *testing.T) {
	tests := []struct {
		name string
		raw  []json.RawMessage
		want int
	}{
		{name: "empty", raw: nil, want: 0},
		{
			name: "well formed round-trip",
			raw: []json.RawMessage{
				json.RawMessage(`{"id":"call_1","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}`),
				json.RawMessage(`{"id":"call_2","function":{"name":"list_dir","arguments":"{}"}}`),
			},
			want: 2,
		},
		{
			name: "malformed entry is skipped, the rest survives",
			raw: []json.RawMessage{
				json.RawMessage(`{"id":"call_1","function":{"name":"read_file","arguments":"{}"}}`),
				json.RawMessage(`{"id":"call_broken",`),
				json.RawMessage(`{"id":"call_3","function":{"name":"list_dir","arguments":"{}"}}`),
			},
			want: 2,
		},
		{
			name: "null and empty entries are skipped",
			raw: []json.RawMessage{
				json.RawMessage(`null`),
				json.RawMessage(``),
				json.RawMessage(`{"id":"call_1"}`),
			},
			want: 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := parseStreamingToolCalls(test.raw)
			if len(got) != test.want {
				t.Fatalf("parseStreamingToolCalls() returned %d entries, want %d (%v)", len(got), test.want, got)
			}
			if got == nil {
				t.Fatalf("parseStreamingToolCalls() must return an empty slice, not nil")
			}
			for index, toolCall := range got {
				if toolCall == nil {
					t.Fatalf("entry %d is nil, malformed/empty entries must be skipped instead", index)
				}
			}
		})
	}
}

// TestParseStreamingToolCallsPreservesContent asserts the decoded payload is
// passed through unchanged so tool-call rendering keeps working after a reload.
func TestParseStreamingToolCallsPreservesContent(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"id":"call_1","function":{"name":"read_file","arguments":"{}"}}`),
		json.RawMessage(`{"id":"call_broken",`),
	}

	got := parseStreamingToolCalls(raw)
	if len(got) != 1 {
		t.Fatalf("expected exactly one decoded tool call, got %d", len(got))
	}

	decoded, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected a decoded object, got %T", got[0])
	}
	if decoded["id"] != "call_1" {
		t.Fatalf("expected id call_1, got %v", decoded["id"])
	}
}

// TestStreamingSnapshotIsStaleRejectsFuture guards against clock skew making a
// snapshot look eternally fresh in the negative direction.
func TestStreamingSnapshotIsStaleRejectsFuture(t *testing.T) {
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if streamingSnapshotIsStale(now.Add(time.Hour), now) {
		t.Fatalf("a snapshot updated in the future must not be reported as stale")
	}
}
