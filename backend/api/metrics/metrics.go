package metrics

import (
	"backend/obs"
	"backend/server/util"
	"encoding/json"
	"net/http"
)

type Metrics struct {
	NodeVersion string `json:"node_version"`
	// RouteLatency carries the per-route p50/p95/p99 histograms of the hot chat
	// path (ci#1274). It is populated by real request traffic: routing.go wraps
	// the five polled endpoints with obs.HotRoute, so the numbers here are the
	// ones a regression moves first.
	RouteLatency []obs.RouteLatency `json:"route_latency"`
}

func (h *MetricsHandler) Metrics(w http.ResponseWriter, r *http.Request) {
	_, user, err := util.GetDBAndUser(r)

	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	if !user.IsAdmin {
		http.Error(w, "User is not an admin", http.StatusForbidden)
		return
	}

	metrics := Metrics{
		NodeVersion:  VERSION,
		RouteLatency: obs.Default().Snapshot(),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(metrics)
}

// RouteLatencyPrometheus exposes the same histograms in the Prometheus text
// exposition format (ci#1274 item 1/4). The scrape path needs a representation a
// dashboard can chart and a 15-minute p95 alert can evaluate, which the admin
// JSON blob above cannot provide; the payload is the raw exposition text so no
// metrics client is compiled into the server.
func (h *MetricsHandler) RouteLatencyPrometheus(w http.ResponseWriter, r *http.Request) {
	_, user, err := util.GetDBAndUser(r)

	if err != nil {
		http.Error(w, "Unable to get database or user", http.StatusBadRequest)
		return
	}

	if !user.IsAdmin {
		http.Error(w, "User is not an admin", http.StatusForbidden)
		return
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(obs.Default().PrometheusText()))
}
