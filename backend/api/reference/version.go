package reference

import (
	"backend/api/metrics"
	"encoding/json"
	"net/http"
)

// VersionResponse is the payload of GET /api/version.
//
// ci#1771: `version` is a release number and not proof of the deployed source
// tree (backend/full_build.sh bumps VERSION inside its build workspace, so a
// full-profile image built straight from a source tree can report a version
// with no published release behind it). `source_sha` / `source_tree` are the
// provenance stamped at link time and are omitted when the binary was built
// without them.
type VersionResponse struct {
	Version    string `json:"version"`
	SourceSHA  string `json:"source_sha,omitempty"`
	SourceTree string `json:"source_tree,omitempty"`
}

func VersionHandler(w http.ResponseWriter, r *http.Request) {
	version := VersionResponse{
		Version:    metrics.VERSION,
		SourceSHA:  metrics.SOURCE_SHA,
		SourceTree: metrics.SOURCE_TREE,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(version)
}
