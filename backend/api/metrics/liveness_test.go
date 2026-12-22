package metrics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ci#1771: the liveness probe must keep its historical shape while also
// reporting the build provenance stamped into the binary, so a deployment can
// be verified against the intended source revision instead of VERSION alone.
func TestLivenessReportsVersion(t *testing.T) {
	handler := &MetricsHandler{}
	recorder := httptest.NewRecorder()
	handler.Liveness(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/metrics/health", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("liveness status = %d, want %d", recorder.Code, http.StatusOK)
	}

	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("liveness body is not JSON: %v (%s)", err, recorder.Body.String())
	}
	if body["status"] != "ok" {
		t.Fatalf("liveness status field = %v, want ok", body["status"])
	}
	if body["version"] != VERSION {
		t.Fatalf("liveness version = %v, want %s", body["version"], VERSION)
	}
	if _, ok := body["source_sha"]; ok {
		t.Fatalf("unexpected source_sha without provenance: %v", body["source_sha"])
	}
}

func TestLivenessReportsProvenance(t *testing.T) {
	previousSHA, previousTree := SOURCE_SHA, SOURCE_TREE
	SOURCE_SHA, SOURCE_TREE = "b38ef30d2f1683e2f0b2b570f2c4599d3a468908", "15d415f636c2"
	defer func() { SOURCE_SHA, SOURCE_TREE = previousSHA, previousTree }()

	handler := &MetricsHandler{}
	recorder := httptest.NewRecorder()
	handler.Liveness(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/metrics/health", nil))

	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("liveness body is not JSON: %v (%s)", err, recorder.Body.String())
	}
	if body["source_sha"] != SOURCE_SHA {
		t.Fatalf("liveness source_sha = %v, want %s", body["source_sha"], SOURCE_SHA)
	}
	if body["source_tree"] != SOURCE_TREE {
		t.Fatalf("liveness source_tree = %v, want %s", body["source_tree"], SOURCE_TREE)
	}
	if body["version"] != VERSION {
		t.Fatalf("liveness version = %v, want %s", body["version"], VERSION)
	}
}
