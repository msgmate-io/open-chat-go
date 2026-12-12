package obs

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeLatencySink is the "fake recorder" the ci#1274 test plan asks for: the
// middleware must be testable without the process-wide registry.
type fakeLatencySink struct {
	routes   []string
	elapsed  []time.Duration
	statuses []int
}

func (f *fakeLatencySink) Observe(route string, elapsed time.Duration, status int) {
	f.routes = append(f.routes, route)
	f.elapsed = append(f.elapsed, elapsed)
	f.statuses = append(f.statuses, status)
}

func TestTrackLatencyRecordsRouteElapsedAndStatus(t *testing.T) {
	sink := &fakeLatencySink{}
	clock := []time.Time{
		time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2025, 1, 1, 0, 0, 0, 42*int(time.Millisecond), time.UTC),
	}
	var calls int
	now := func() time.Time {
		v := clock[calls]
		if calls < len(clock)-1 {
			calls++
		}
		return v
	}

	handler := TrackLatency(sink, now, RouteActionTasks, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("x"))
	})
	handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/chats/action-tasks", nil))

	if len(sink.routes) != 1 || sink.routes[0] != RouteActionTasks {
		t.Fatalf("expected one observation for %q, got %+v", RouteActionTasks, sink.routes)
	}
	if got := sink.elapsed[0]; got != 42*time.Millisecond {
		t.Fatalf("expected 42ms elapsed, got %v", got)
	}
	if sink.statuses[0] != http.StatusTeapot {
		t.Fatalf("expected status 418, got %d", sink.statuses[0])
	}
}

func TestTrackLatencyFlushesStreamingResponses(t *testing.T) {
	sink := &fakeLatencySink{}
	rec := httptest.NewRecorder()
	handler := TrackLatency(sink, nil, RouteStreamingMessage, func(w http.ResponseWriter, r *http.Request) {
		// /messages/streaming flushes progressively; the wrapper must forward it.
		if f, ok := any(w).(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("chunk"))
	})
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/chats/x/messages/streaming", nil))

	if len(sink.statuses) != 1 || sink.statuses[0] != http.StatusOK {
		t.Fatalf("expected an implicit 200 observation, got %+v", sink.statuses)
	}
	if rec.Body.String() != "chunk" {
		t.Fatalf("body was not forwarded, got %q", rec.Body.String())
	}
}

func TestRecordedPercentilesAndErrors(t *testing.T) {
	r := NewRecorder()
	for i := 0; i < 100; i++ {
		// 99 fast samples plus one very slow one, matching the 4-9 s poll that
		// motivated the ticket.
		if i == 99 {
			r.Observe(RouteActionTasks, 4*time.Second, http.StatusOK)
			continue
		}
		r.Observe(RouteActionTasks, 20*time.Millisecond, http.StatusOK)
	}
	r.Observe(RouteActionTasks, 10*time.Millisecond, http.StatusInternalServerError)

	snapshot := r.Snapshot()
	if len(snapshot) != 1 {
		t.Fatalf("expected one recorded route, got %d", len(snapshot))
	}
	entry := snapshot[0]
	if entry.Route != RouteActionTasks || entry.Count != 101 {
		t.Fatalf("unexpected snapshot: %+v", entry)
	}
	if entry.Errors != 1 {
		t.Fatalf("expected 1 error sample, got %d", entry.Errors)
	}
	if entry.P50Ms > 21 || entry.P50Ms < 10 {
		t.Fatalf("p50 out of expected range: %v", entry.P50Ms)
	}
	if entry.P95Ms > BudgetActionTasksP95Ms {
		t.Fatalf("p95 should still be fast at 95%% of the samples, got %v", entry.P95Ms)
	}
	if entry.MaxMs < 4000 {
		t.Fatalf("expected the slow outlier in max, got %v", entry.MaxMs)
	}
}

func TestSnapshotIsSortedAndEmptyRecorderIsSafe(t *testing.T) {
	if got := NewRecorder().Snapshot(); len(got) != 0 {
		t.Fatalf("empty recorder should report nothing, got %+v", got)
	}
	if got := NewRecorder().PrometheusText(); !strings.Contains(got, "# TYPE openchat_route_latency_milliseconds histogram") {
		t.Fatalf("exposition header missing: %q", got)
	}

	r := NewRecorder()
	r.Observe(RouteChatStatus, time.Millisecond, http.StatusOK)
	r.Observe(RouteActionTasks, time.Millisecond, http.StatusOK)
	snapshot := r.Snapshot()
	if snapshot[0].Route != RouteActionTasks || snapshot[1].Route != RouteChatStatus {
		t.Fatalf("snapshot must be sorted by route: %+v", snapshot)
	}
}

func TestPrometheusTextCarriesRouteLabelsAndBuckets(t *testing.T) {
	r := NewRecorder()
	r.Observe(RouteMessagesList, 205*time.Millisecond, http.StatusOK)
	text := r.PrometheusText()

	for _, want := range []string{
		`openchat_route_latency_milliseconds_bucket{route="GET /chats/{chat_uuid}/messages/list",le="200"} 0`,
		`openchat_route_latency_milliseconds_bucket{route="GET /chats/{chat_uuid}/messages/list",le="300"} 1`,
		`openchat_route_latency_milliseconds_bucket{route="GET /chats/{chat_uuid}/messages/list",le="+Inf"} 1`,
		`openchat_route_latency_milliseconds_count{route="GET /chats/{chat_uuid}/messages/list"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("exposition missing %q in:\n%s", want, text)
		}
	}
}

func TestHotRoutesAreRegisteredLabels(t *testing.T) {
	r := NewRecorder()
	for _, route := range HotRoutes() {
		if route == "" || !strings.HasPrefix(route, "GET /chats") {
			t.Fatalf("unexpected route label %q", route)
		}
		r.Observe(route, time.Millisecond, http.StatusOK)
	}
	if got := len(r.Snapshot()); got != len(HotRoutes()) {
		t.Fatalf("expected %d instrumented routes, got %d", len(HotRoutes()), got)
	}
}
