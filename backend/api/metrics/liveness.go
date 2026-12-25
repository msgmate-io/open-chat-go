package metrics

import (
	"encoding/json"
	"net/http"
)

// Liveness is the *public*, unauthenticated liveness probe of the backend.
//
// ci#739: the native-coder crash watchdog and the ci2 profile's `health_http`
// probe poll https://<host>/api/v1/metrics/health every five minutes
// (backend/nativecoder/recoverydeployment.go:CI2HealthPath), but no such route
// existed: `/api/v1/` is mounted behind AuthMiddleware, so every unauthenticated
// poll of the undefined path answered 403 — indistinguishable from a real crash
// to a "not 200" check. A healthy host therefore looked dead and the restricted
// recovery agent was dispatched with trigger=monitoring_crash (up to 288 needless
// runs/day).
//
// ci#1771: the document also carries the build provenance stamped into the
// binary (source_sha / source_tree) next to VERSION. The version number alone
// is not proof of what is deployed: backend/full_build.sh bumps VERSION inside
// its build workspace, so a full-profile image built straight from a source
// tree can report a version that has no published release behind it. The
// provenance keys let a deployment acceptance check compare the running image
// with the intended source revision; they are omitted when the binary was built
// without them, so the payload stays a strict superset of the historical
// {"status":"ok","version":"x.y.z"} shape.
//
// This handler is deliberately trivial: it must stay reachable even when the
// database, the provider or the integrations are unhealthy, otherwise a liveness
// probe turns a partial outage into a self-inflicted restart loop. It reports
// nothing about the caller and touches no dependency.
func (h *MetricsHandler) Liveness(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(livenessPayload())
}

// livenessPayload renders the liveness document. It touches no dependency and
// cannot fail: the payload is a fixed struct marshalled from package
// variables.
func livenessPayload() []byte {
	payload := struct {
		Status     string `json:"status"`
		Version    string `json:"version"`
		SourceSHA  string `json:"source_sha,omitempty"`
		SourceTree string `json:"source_tree,omitempty"`
	}{
		Status:     "ok",
		Version:    VERSION,
		SourceSHA:  SOURCE_SHA,
		SourceTree: SOURCE_TREE,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		// Unreachable for this struct, but the probe must answer regardless.
		return []byte(`{"status":"ok","version":"` + VERSION + `"}`)
	}
	return body
}
