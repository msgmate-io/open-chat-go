// Package obs holds the dependency-free observability primitives for the hot
// chat path (msgmate-io/open-chat-go-ci#1274).
//
// The package exists because the regressions that cost us hours (a 4-9 s
// action-tasks poll, an un-paginated transcript fetch, full-transcript
// re-renders) were only ever visible by reading logs after the fact. It records
// a latency histogram per *route label* for the five endpoints the chat client
// polls, exposes the p50/p95/p99 percentiles on `/metrics` and lets the
// nightly perf workflow assert p95 budgets (`budget.go`).
//
// Design rules:
//   - stdlib only. The recorder is compiled into the server binary, so it must
//     not pull in a metrics client or the integration modules: that keeps the
//     package unit-testable on its own (`go test ./obs/`).
//   - Labels are the static route patterns, never a resolved path. A chat UUID
//     in a label would blow up cardinality; the four `/chats/{chat_uuid}/...`
//     routes therefore share one label each and stay aggregate.
//   - Everything is bounded: a fixed bucket set per route, no per-request
//     sample retention, no allocation on the observe path beyond a map lookup.
package obs

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Route labels for the hot chat path (ci#1274 item 1). The values are the
// `METHOD /pattern` pairs the router registers, so a label can be traced back
// to routing.go without a lookup table.
const (
	RouteActionTasks      = "GET /chats/action-tasks"
	RouteChatStates       = "GET /chats/states"
	RouteMessagesList     = "GET /chats/{chat_uuid}/messages/list"
	RouteChatStatus       = "GET /chats/{chat_uuid}/status"
	RouteStreamingMessage = "GET /chats/{chat_uuid}/messages/streaming"
)

// HotRoutes returns the instrumented route labels in a stable order.
func HotRoutes() []string {
	return []string{
		RouteActionTasks,
		RouteChatStates,
		RouteMessagesList,
		RouteChatStatus,
		RouteStreamingMessage,
	}
}

// latencyBucketsMs is the histogram bucket upper-bound set in milliseconds.
// It is deliberately dense in the range the budgets live in (100-200 ms) so a
// p95 breach is visible at a useful resolution, and coarse above 1 s where the
// only interesting fact is "this went very wrong".
var latencyBucketsMs = []float64{1, 2, 5, 10, 20, 25, 50, 75, 100, 150, 200, 300, 500, 750, 1000, 2000, 5000}

// LatencySink is the recording surface the middleware needs. The interface
// exists so a test can inject a fake recorder instead of the process-wide one.
type LatencySink interface {
	Observe(route string, elapsed time.Duration, status int)
}

// RouteLatency is one route's percentile snapshot, both the `/metrics` JSON
// shape (ci#1274) and the input the budget evaluator consumes.
type RouteLatency struct {
	Route  string  `json:"route"`
	Count  uint64  `json:"count"`
	Errors uint64  `json:"errors"`
	P50Ms  float64 `json:"p50_ms"`
	P95Ms  float64 `json:"p95_ms"`
	P99Ms  float64 `json:"p99_ms"`
	MaxMs  float64 `json:"max_ms"`
}

// Snapshot is the `/metrics` payload fragment that carries the histograms.
type Snapshot struct {
	RouteLatency []RouteLatency `json:"route_latency"`
}

// routeHistogram is the fixed-bucket histogram of one route label.
type routeHistogram struct {
	buckets []uint64 // len(latencyBucketsMs)+1; the last bucket is +Inf
	count   uint64
	errors  uint64
	sumMs   float64
	maxMs   float64
}

func newRouteHistogram() *routeHistogram {
	return &routeHistogram{buckets: make([]uint64, len(latencyBucketsMs)+1)}
}

func (h *routeHistogram) observe(ms float64, status int) {
	if ms < 0 || math.IsNaN(ms) {
		ms = 0
	}
	idx := len(latencyBucketsMs)
	for i, bound := range latencyBucketsMs {
		if ms <= bound {
			idx = i
			break
		}
	}
	h.buckets[idx]++
	h.count++
	h.sumMs += ms
	if ms > h.maxMs {
		h.maxMs = ms
	}
	if status >= 500 {
		h.errors++
	}
}

// percentile returns the p-th percentile in milliseconds, interpolated inside
// the bucket that contains the rank. The +Inf bucket is interpolated against
// the observed maximum, so a single slow outlier does not silently disappear.
func (h *routeHistogram) percentile(p float64) float64 {
	if h.count == 0 {
		return 0
	}
	if p <= 0 {
		return 0
	}
	if p >= 100 {
		return h.maxMs
	}
	rank := (p / 100) * float64(h.count)
	var cumulative uint64
	for i, bound := range latencyBucketsMs {
		cumulative += h.buckets[i]
		if float64(cumulative) >= rank {
			lower := 0.0
			if i > 0 {
				lower = latencyBucketsMs[i-1]
			}
			inBucket := float64(h.buckets[i])
			if inBucket <= 0 {
				return bound
			}
			frac := (rank - float64(cumulative-h.buckets[i])) / inBucket
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			return lower + frac*(bound-lower)
		}
	}
	// Callee is in the +Inf bucket: interpolate between the last finite bound
	// and the observed maximum.
	lower := latencyBucketsMs[len(latencyBucketsMs)-1]
	inBucket := float64(h.buckets[len(h.buckets)-1])
	if inBucket <= 0 || h.maxMs <= lower {
		return h.maxMs
	}
	frac := (rank - float64(cumulative)) / inBucket
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	return lower + frac*(h.maxMs-lower)
}

// Recorder is the process-wide (or test-local) per-route latency registry.
type Recorder struct {
	mu     sync.Mutex
	routes map[string]*routeHistogram
}

// NewRecorder returns an empty recorder. Tests use this; production code uses
// Default() so every handler in the process reports into the same histograms.
func NewRecorder() *Recorder {
	return &Recorder{routes: make(map[string]*routeHistogram, len(HotRoutes()))}
}

var (
	defaultRecorder     = NewRecorder()
	defaultRecorderOnce sync.Once
)

// Default returns the process-wide recorder.
func Default() *Recorder {
	defaultRecorderOnce.Do(func() {
		if defaultRecorder == nil {
			defaultRecorder = NewRecorder()
		}
	})
	return defaultRecorder
}

// Observe records one completed request. Routes that are not registered are
// still recorded (the registry grows by one small histogram), so a route added
// to routing.go is never silently dropped.
func (r *Recorder) Observe(route string, elapsed time.Duration, status int) {
	if r == nil {
		return
	}
	label := strings.TrimSpace(route)
	if label == "" {
		label = "unknown"
	}
	ms := float64(elapsed) / float64(time.Millisecond)
	r.mu.Lock()
	h, ok := r.routes[label]
	if !ok {
		h = newRouteHistogram()
		r.routes[label] = h
	}
	h.observe(ms, status)
	r.mu.Unlock()
}

// Reset drops every recorded sample (tests only).
func (r *Recorder) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.routes = make(map[string]*routeHistogram, len(HotRoutes()))
	r.mu.Unlock()
}

// Snapshot returns the per-route percentiles sorted by route label.
func (r *Recorder) Snapshot() []RouteLatency {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RouteLatency, 0, len(r.routes))
	for label, h := range r.routes {
		out = append(out, RouteLatency{
			Route:  label,
			Count:  h.count,
			Errors: h.errors,
			P50Ms:  roundMs(h.percentile(50)),
			P95Ms:  roundMs(h.percentile(95)),
			P99Ms:  roundMs(h.percentile(99)),
			MaxMs:  roundMs(h.maxMs),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Route < out[j].Route })
	return out
}

func roundMs(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

// PrometheusText renders the histograms in the Prometheus text exposition
// format, so the existing scrape/dashboard path can chart them without a JSON
// shim (ci#1274 item 1 and 4).
func (r *Recorder) PrometheusText() string {
	snapshot := r.Snapshot()
	var b strings.Builder
	b.WriteString("# HELP openchat_route_latency_milliseconds Latency of the hot chat-path routes in milliseconds (ci#1274).\n")
	b.WriteString("# TYPE openchat_route_latency_milliseconds histogram\n")
	if r == nil {
		return b.String()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range snapshot {
		h := r.routes[entry.Route]
		if h == nil {
			continue
		}
		label := escapeLabelValue(entry.Route)
		var cumulative uint64
		for i, bound := range latencyBucketsMs {
			cumulative += h.buckets[i]
			fmt.Fprintf(&b, "openchat_route_latency_milliseconds_bucket{route=\"%s\",le=\"%g\"} %d\n", label, bound, cumulative)
		}
		cumulative += h.buckets[len(h.buckets)-1]
		fmt.Fprintf(&b, "openchat_route_latency_milliseconds_bucket{route=\"%s\",le=\"+Inf\"} %d\n", label, cumulative)
		fmt.Fprintf(&b, "openchat_route_latency_milliseconds_sum{route=\"%s\"} %g\n", label, roundMs(h.sumMs))
		fmt.Fprintf(&b, "openchat_route_latency_milliseconds_count{route=\"%s\"} %d\n", label, h.count)
	}
	return b.String()
}

func escapeLabelValue(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return strings.ReplaceAll(v, `"`, `\"`)
}

// TrackLatency wraps next so every completed request is recorded under route.
// It is the injectable core the unit tests exercise with a fake sink.
func TrackLatency(sink LatencySink, now func() time.Time, route string, next http.HandlerFunc) http.HandlerFunc {
	if now == nil {
		now = time.Now
	}
	return func(w http.ResponseWriter, r *http.Request) {
		started := now()
		rec := &latencyResponseWriter{ResponseWriter: w}
		next(rec, r)
		if sink != nil {
			sink.Observe(route, now().Sub(started), rec.statusCode())
		}
	}
}

// HotRoute instruments one of the routes listed in HotRoutes() with the
// process-wide recorder. routing.go wraps exactly these five handlers.
func HotRoute(route string, next http.HandlerFunc) http.HandlerFunc {
	return TrackLatency(Default(), time.Now, route, next)
}

// latencyResponseWriter captures the status code without hiding the optional
// interfaces handlers rely on. `/messages/streaming` flushes, so Flush is
// forwarded and Unwrap lets http.ResponseController reach the real writer.
type latencyResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *latencyResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *latencyResponseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *latencyResponseWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (w *latencyResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *latencyResponseWriter) statusCode() int {
	if w.status == 0 {
		// A handler that returns without writing anything still answered.
		return http.StatusOK
	}
	return w.status
}
