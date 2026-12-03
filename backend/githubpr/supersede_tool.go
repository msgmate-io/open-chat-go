// Package githubpr (supersede_tool.go) exposes the guarded supersede sweep as a
// typed tool, next to github_pr_update_branch and the other github_pr_* writes
// (ci#1215).
//
// The sweep is DRY RUN by default and only closes when *both* the caller asked
// for it explicitly (`apply: true`) *and* the operator flipped the
// OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE switch. That two-key design is
// deliberate: the earlier closer decided on the `Closes ...` line alone and
// destroyed reviewed work, so the default answer of this tool is a plan, not an
// action.
package githubpr

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// SweepSupersededToolName is the typed tool name of the guarded sweep.
const SweepSupersededToolName = "github_pr_sweep_superseded_pulls"

// SweepSupersededToolSpec is the typed definition of the sweep tool.
var SweepSupersededToolSpec = ToolSpec{
	Name: SweepSupersededToolName,
	Description: "Close superseded bot pull requests ONLY when a newer open PR with the same Closes target " +
		"covers every file they touch, and never when a PR comment asks to keep them open. A bare " +
		"`Closes owner/repo#n` match is not enough; an unknown file set or an unreadable comment thread " +
		"leaves the PR open. Runs as a dry run unless apply=true AND " +
		"OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE is on; the answer lists a per-PR reason for every verdict " +
		"and the audit comment that precedes a close. Never deletes a head branch.",
	Parameters: []Parameter{
		{Name: "repo", Type: "string", Description: "owner/name; defaults to OPEN_CHAT_GITHUB_REPO"},
		{Name: "base", Type: "string", Description: "only consider PRs against this base branch; defaults to dev"},
		{Name: "apply", Type: "bool", Description: "actually close the covered PRs; omit for a dry run"},
	},
}

// SweepSupersededRequest is one typed sweep call.
type SweepSupersededRequest struct {
	Repo string `json:"repo,omitempty"`
	// Base is the base branch the sweep considers; empty means the integration
	// trunk (`dev`).
	Base string `json:"base,omitempty"`
	// Apply must be set explicitly; anything else is a dry run.
	Apply bool `json:"apply,omitempty"`
}

// DefaultSweepBase is the integration trunk the sweep considers by default.
const DefaultSweepBase = "dev"

// ParseSweepSupersededArgs decodes and normalizes the typed tool arguments.
func ParseSweepSupersededArgs(raw []byte) (SweepSupersededRequest, error) {
	var req SweepSupersededRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return req, fmt.Errorf("invalid %s arguments: %w", SweepSupersededToolName, err)
		}
	}
	req.Repo = strings.TrimSpace(req.Repo)
	req.Base = strings.TrimSpace(req.Base)
	if req.Base == "" {
		req.Base = DefaultSweepBase
	}
	return req, nil
}

// ResolvedRepo returns the configured repo, falling back to the client default
// and then OPEN_CHAT_GITHUB_REPO.
func (r SweepSupersededRequest) ResolvedRepo(c *Client) string {
	if repo := strings.TrimSpace(r.Repo); repo != "" {
		return repo
	}
	return c.defaultRepo()
}

// DryRun reports whether the pass may only report its verdicts. Closing needs
// the explicit `apply` flag *and* the operator switch.
func (r SweepSupersededRequest) DryRun() bool {
	return !r.Apply || !SupersedeAutoCloseEnabled()
}

// RunSweepSupersededTool decodes the typed arguments and runs the guarded sweep.
func (c *Client) RunSweepSupersededTool(ctx context.Context, raw []byte) (*SupersedeSweepResult, error) {
	req, err := ParseSweepSupersededArgs(raw)
	if err != nil {
		return nil, err
	}
	repo := req.ResolvedRepo(c)
	if repo == "" {
		return nil, fmt.Errorf("%s requires a repo (owner/name) or OPEN_CHAT_GITHUB_REPO", SweepSupersededToolName)
	}
	return c.SweepSupersededPulls(ctx, repo, req.Base, req.DryRun())
}
