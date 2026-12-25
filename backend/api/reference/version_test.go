package reference

import (
	"backend/api/metrics"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ci#1870: /api/version must keep the historical semver `version` field while
// surfacing the build provenance stamped into the binary, so a deployment can
// be verified against the intended source revision without cluster access.
func TestVersionHandlerReportsVersion(t *testing.T) {
	previousSHA, previousTree := metrics.SOURCE_SHA, metrics.SOURCE_TREE
	metrics.SOURCE_SHA, metrics.SOURCE_TREE = "", ""
	defer func() { metrics.SOURCE_SHA, metrics.SOURCE_TREE = previousSHA, previousTree }()

	recorder := httptest.NewRecorder()
	VersionHandler(recorder, httptest.NewRequest(http.MethodGet, "/api/version", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("version status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("version Content-Type = %q, want application/json", got)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("version body is not JSON: %v (%s)", err, recorder.Body.String())
	}
	if body["version"] != metrics.VERSION {
		t.Fatalf("version field = %v, want %s", body["version"], metrics.VERSION)
	}
	if _, ok := body["source_sha"]; ok {
		t.Fatalf("unexpected source_sha without provenance: %v", body["source_sha"])
	}
	if _, ok := body["source_tree"]; ok {
		t.Fatalf("unexpected source_tree without provenance: %v", body["source_tree"])
	}
}

func TestVersionHandlerReportsProvenance(t *testing.T) {
	previousSHA, previousTree := metrics.SOURCE_SHA, metrics.SOURCE_TREE
	metrics.SOURCE_SHA, metrics.SOURCE_TREE = "b38ef30d2f1683e2f0b2b570f2c4599d3a468908", "15d415f636c2"
	defer func() { metrics.SOURCE_SHA, metrics.SOURCE_TREE = previousSHA, previousTree }()

	recorder := httptest.NewRecorder()
	VersionHandler(recorder, httptest.NewRequest(http.MethodGet, "/api/version", nil))

	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("version body is not JSON: %v (%s)", err, recorder.Body.String())
	}
	if body["source_sha"] != metrics.SOURCE_SHA {
		t.Fatalf("version source_sha = %v, want %s", body["source_sha"], metrics.SOURCE_SHA)
	}
	if body["source_tree"] != metrics.SOURCE_TREE {
		t.Fatalf("version source_tree = %v, want %s", body["source_tree"], metrics.SOURCE_TREE)
	}
	if body["version"] != metrics.VERSION {
		t.Fatalf("version field = %v, want %s", body["version"], metrics.VERSION)
	}
}

// ci#1890: on a `main <- dev` promotion the image is built from the promotion
// merge commit, but /api/version must report the promoted dev tip SHA so the
// development loop can verify the deployment without cluster access. The
// workflow stamps the dev parent into SOURCE_SHA; this pins the response shape
// and values for the ci#1890 promotion (161b5175 -> dev f4b9c678).
func TestVersionHandlerReportsPromotedDevSHAForPromotionMerge(t *testing.T) {
	const (
		promotionMergeSHA = "161b5175becc3b9ff979b4d487698b0797106169"
		promotedDevSHA    = "f4b9c67843fb6a68a270b7d588baa6cb54f5dabe"
		promotedTree      = "6eabfe81f5b705732339203421415dff8e3f4be0"
	)
	previousSHA, previousTree := metrics.SOURCE_SHA, metrics.SOURCE_TREE
	metrics.SOURCE_SHA, metrics.SOURCE_TREE = promotedDevSHA, promotedTree
	defer func() { metrics.SOURCE_SHA, metrics.SOURCE_TREE = previousSHA, previousTree }()

	recorder := httptest.NewRecorder()
	VersionHandler(recorder, httptest.NewRequest(http.MethodGet, "/api/version", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("version status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("version Content-Type = %q, want application/json", got)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("version body is not JSON: %v (%s)", err, recorder.Body.String())
	}
	if body["source_sha"] != promotedDevSHA {
		t.Fatalf("version source_sha = %v, want promoted dev tip %s", body["source_sha"], promotedDevSHA)
	}
	if body["source_sha"] == promotionMergeSHA {
		t.Fatalf("version source_sha must not report the promotion merge commit %s", promotionMergeSHA)
	}
	if body["source_tree"] != promotedTree {
		t.Fatalf("version source_tree = %v, want %s", body["source_tree"], promotedTree)
	}
	if body["version"] != metrics.VERSION {
		t.Fatalf("version field = %v, want %s", body["version"], metrics.VERSION)
	}
}
