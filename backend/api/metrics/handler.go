package metrics

type MetricsHandler struct{}

var VERSION = "0.0.915"

// Build provenance (ci#1771).
//
// VERSION is a human-facing release number and is *not* proof of which source
// tree is running: backend/full_build.sh bumps VERSION inside its build
// workspace, so a full-profile image built straight from a source tree can
// report a version that has no published release behind it. These two values
// are stamped at link time from the checkout that produced the binary, so a
// deployment can be verified against the intended source revision instead of
// against VERSION alone.
//
//   - SOURCE_SHA  full git commit the binary was built from
//   - SOURCE_TREE git tree object of that commit
//
// They are injected with -ldflags "-X backend/api/metrics.SOURCE_SHA=..."
// and stay empty when a binary is built outside the project build scripts;
// every consumer must therefore treat them as optional.
var (
	SOURCE_SHA  = ""
	SOURCE_TREE = ""
)
