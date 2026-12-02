// Package githubpr (supersede.go) implements the *guard* the superseded-PR
// sweeper must pass before it is allowed to close a bot pull request
// (ci#1215).
//
// The pre-existing sweeper treated a single signal as sufficient grounds to
// close a PR: "another open PR carries the same `Closes msgmate-io/open-chat-go-ci#<n>`
// line, therefore this one is superseded". That is not evidence of
// supersession at all - right now ~32 open PRs against `dev` all carry
// `Closes ...#1207`, and closing on the Closes line alone destroys reviewed
// work (five one-file PRs lost in one batch, plus their head branches).
//
// This file makes the escape hatch explicit and fail-safe:
//
//   - a Closes-line match alone is NEVER sufficient: the candidate must be
//     *covered* by a surviving PR, i.e. every file the candidate touches is
//     also touched by the newer, surviving PR with the same Closes target;
//   - an unknown file set (error, 404, capped/truncated pagination, empty set)
//     is never treated as covered - the PR stays open;
//   - an explicit hold wins over every signal: a PR comment saying "do not
//     close as superseded", "not superseded", "keep open" or the
//     `<!-- no-supersede -->` marker suppresses the automatic close for good,
//     and the PR is tagged `supersede-hold` so later passes skip it;
//   - the automatic close path only ever PATCHes `state=closed` and posts an
//     auditable comment first; it never deletes a head branch (that silent
//     branch deletion is what made the damage unrecoverable).
//
// The pure decision functions (Decide/DecideBatch/IsHoldComment) hold no I/O
// so the behaviour above is unit-tested without a network.
package githubpr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// SupersedeHoldLabel marks a PR whose automatic close was suppressed by an
	// explicit comment hold, so later passes skip it without re-reading the
	// comment thread.
	SupersedeHoldLabel = "supersede-hold"

	// maxPullFiles is GitHub's hard cap on the files endpoint; a listing that
	// reaches it is treated as incomplete (unknown) rather than as a set.
	maxPullFiles = 3000

	filesPerPage    = 100
	commentsPerPage = 100
)

// holdMarkers are matched case-insensitively against a comment body. Any hit
// suppresses the automatic close - including a maintainer comment that arrives
// seconds before the sweep (ci#1214).
var holdMarkers = []string{
	"do not close as superseded",
	"don't close as superseded",
	"not superseded",
	"keep open",
	"<!-- no-supersede -->",
}

// closesLineRe extracts the `Closes <owner>/<repo>#<n>` targets from a body.
var closesLineRe = regexp.MustCompile(`(?i)\bcloses\s+([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#(\d+)\b`)

// SupersedeCandidate is one open bot PR as the guard sees it.
type SupersedeCandidate struct {
	Number   int
	Title    string
	Body     string
	Author   string
	OpenedAt int64 // unix seconds; 0 = unknown (never "newer")
	Files    []string
	// FilesKnown is false when the file set could not be determined
	// completely (error, 404, capped pagination, empty). Unknown is never
	// covered.
	FilesKnown bool
	// HoldReason is set when a comment hold was found for this PR.
	HoldReason   string
	HasHoldLabel bool
}

// SupersedeDecision is the machine-readable verdict for one candidate.
type SupersedeDecision struct {
	Number int `json:"number"`
	// Close is true only when every guard passed.
	Close bool `json:"close"`
	// CoveredBy is the surviving PR number that covers this one (when Close).
	CoveredBy int `json:"covered_by,omitempty"`
	// Reason is one of the SupersedeReason* constants.
	Reason string `json:"reason"`
	// Detail is a human-readable sentence for the audit comment / log line.
	Detail string `json:"detail,omitempty"`
}

// SupersedeReason* are the closed set of verdict reasons.
const (
	// ReasonCovered: stricter superset with the same Closes target and a newer
	// surviving PR exists - the only reason that closes.
	ReasonCovered = "covered"
	// ReasonNoClosesTarget: no `Closes owner/repo#n` line in the body.
	ReasonNoClosesTarget = "no_closes_target"
	// ReasonNoOtherTarget: no other open PR shares the Closes target.
	ReasonNoOtherTarget = "no_shared_closes_target"
	// ReasonFilesUnknown: the candidate's file set is unknown/incomplete.
	ReasonFilesUnknown = "files_unknown"
	// ReasonThisPRHasNoFiles: the candidate touches no files.
	ReasonThisPRHasNoFiles = "no_files"
	// ReasonNotCovered: a shared-target PR exists but does not touch all of
	// the candidate's files.
	ReasonNotCovered = "not_covered"
	// ReasonCoveringOlder: the only covering PR is older than the candidate.
	ReasonCoveringOlder = "covering_older"
	// ReasonHold: an explicit comment hold / hold label suppresses the close.
	ReasonHold = "hold"
)

// IsHoldComment reports whether a comment body contains an explicit
// do-not-supersede-close instruction. Bot comments are deliberately NOT
// exempt: a maintainer instruction must win.
func IsHoldComment(body string) (bool, string) {
	lower := strings.ToLower(body)
	for _, marker := range holdMarkers {
		if strings.Contains(lower, marker) {
			return true, marker
		}
	}
	return false, ""
}

// ClosesTargets returns the normalized `owner/repo#n` targets in a body.
func ClosesTargets(body string) []string {
	seen := map[string]struct{}{}
	for _, match := range closesLineRe.FindAllStringSubmatch(body, -1) {
		target := fmt.Sprintf("%s/%s#%s", strings.ToLower(match[1]), strings.ToLower(match[2]), match[3])
		seen[target] = struct{}{}
	}
	targets := make([]string, 0, len(seen))
	for target := range seen {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	return targets
}

// NormalizePullFiles flattens a files listing into the set the guard compares:
// the current filename, plus the previous filename for a rename (so a renamer
// is never accidentally mistaken for a superset). Duplicates are dropped.
func NormalizePullFiles(files []PullFile) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(files))
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, file := range files {
		add(file.Filename)
		if strings.EqualFold(strings.TrimSpace(file.Status), "renamed") {
			add(file.PreviousFilename)
		}
	}
	sort.Strings(out)
	return out
}

// Covers reports whether every file in inner is also touched by outer. An empty
// inner set is never covered: a PR that touches nothing is not evidence that
// another PR supersedes it.
func Covers(outer, inner []string) bool {
	if len(inner) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(outer))
	for _, name := range outer {
		set[name] = struct{}{}
	}
	for _, name := range inner {
		if _, ok := set[name]; !ok {
			return false
		}
	}
	return true
}

// Decide is the pure verdict for one candidate given the other open candidates.
// It is the whole point of ci#1215: only ReasonCovered sets Close.
func Decide(this SupersedeCandidate, others []SupersedeCandidate) SupersedeDecision {
	decision := SupersedeDecision{Number: this.Number, Reason: ReasonHold}
	if !this.FilesKnown {
		decision.Reason = ReasonFilesUnknown
		decision.Detail = fmt.Sprintf("#%d: file set unknown; leaving it open", this.Number)
		return decision
	}
	if len(this.Files) == 0 {
		decision.Reason = ReasonThisPRHasNoFiles
		decision.Detail = fmt.Sprintf("#%d touches no files; leaving it open", this.Number)
		return decision
	}
	if this.HasHoldLabel {
		decision.Detail = fmt.Sprintf("#%d carries the %s label; leaving it open", this.Number, SupersedeHoldLabel)
		return decision
	}
	if this.HoldReason != "" {
		decision.Detail = fmt.Sprintf("#%d holds an explicit comment hold (%q); leaving it open", this.Number, this.HoldReason)
		return decision
	}

	targets := ClosesTargets(this.Body)
	if len(targets) == 0 {
		decision.Reason = ReasonNoClosesTarget
		decision.Detail = fmt.Sprintf("#%d has no Closes line; leaving it open", this.Number)
		return decision
	}

	covering := 0
	var coveringOpenedAt int64
	sawSharedTarget := false
	sawOlderCovering := false
	for _, other := range others {
		if other.Number == this.Number || !other.FilesKnown {
			continue
		}
		if !shareClosesTarget(targets, ClosesTargets(other.Body)) {
			continue
		}
		sawSharedTarget = true
		if !Covers(other.Files, this.Files) {
			continue
		}
		// The surviving PR must be strictly newer than this one.
		if other.OpenedAt <= this.OpenedAt {
			sawOlderCovering = true
			continue
		}
		// Keep the newest covering PR as the named one.
		if covering == 0 || other.OpenedAt > coveringOpenedAt {
			covering = other.Number
			coveringOpenedAt = other.OpenedAt
		}
	}

	switch {
	case covering != 0:
		decision.Close = true
		decision.CoveredBy = covering
		decision.Reason = ReasonCovered
		decision.Detail = fmt.Sprintf("#%d is covered by #%d (%d file(s)); closing as superseded",
			this.Number, covering, len(this.Files))
	case sawOlderCovering:
		decision.Reason = ReasonCoveringOlder
		decision.Detail = fmt.Sprintf("#%d: the only covering PR is older; leaving it open", this.Number)
	case sawSharedTarget:
		decision.Reason = ReasonNotCovered
		decision.Detail = fmt.Sprintf("#%d: the shared-Closes PR does not cover its files; leaving it open", this.Number)
	default:
		decision.Reason = ReasonNoOtherTarget
		decision.Detail = fmt.Sprintf("#%d: no other open PR shares its Closes target; leaving it open", this.Number)
	}
	return decision
}

func shareClosesTarget(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, target := range a {
		set[target] = struct{}{}
	}
	for _, target := range b {
		if _, ok := set[target]; ok {
			return true
		}
	}
	return false
}

// DecideBatch runs Decide for every candidate; the result is keyed by PR
// number. Only entries with Close=true may be closed.
func DecideBatch(candidates []SupersedeCandidate) map[int]SupersedeDecision {
	decisions := make(map[int]SupersedeDecision, len(candidates))
	for _, candidate := range candidates {
		decisions[candidate.Number] = Decide(candidate, candidates)
	}
	return decisions
}

// PullFile is one entry of the pull-request files listing.
type PullFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
}

// SupersedePull is the slice of a pull payload the guard needs.
type SupersedePull struct {
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	State    string `json:"state"`
	Draft    bool   `json:"draft"`
	OpenedAt string `json:"created_at"`
	User     struct {
		Login string `json:"login"`
	} `json:"user"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

// listPullFiles reads GET /repos/{o}/{r}/pulls/{n}/files with pagination and
// reports known=false whenever the listing cannot be trusted (error, 404,
// capped).
func (c *Client) listPullFiles(ctx context.Context, repo string, number int) ([]string, bool, error) {
	merged := make([]PullFile, 0, filesPerPage)
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=%d&page=%d", repo, number, filesPerPage, page)
		resp, err := c.do(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, false, err
		}
		if resp.StatusCode != http.StatusOK {
			message, status := drainAPIResponse(resp)
			return nil, false, fmt.Errorf("listing files of %s#%d returned status %d: %s", repo, number, status, truncate(message, 200))
		}
		pageFiles, next, err := readPullFilePage(resp)
		if err != nil {
			return nil, false, err
		}
		merged = append(merged, pageFiles...)
		if len(merged) >= maxPullFiles {
			// Capped: the set is unknowable, never "covered".
			return NormalizePullFiles(merged), false, nil
		}
		if !next {
			break
		}
	}
	files := NormalizePullFiles(merged)
	return files, true, nil
}

func readPullFilePage(resp *http.Response) ([]PullFile, bool, error) {
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, false, fmt.Errorf("reading files page: %w", err)
	}
	var files []PullFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return nil, false, fmt.Errorf("decoding files page: %w", err)
	}
	return files, hasNextLink(resp.Header.Values("Link")), nil
}

// hasNextLink reports whether a Link header carries rel="next".
func hasNextLink(headers []string) bool {
	for _, header := range headers {
		for _, part := range strings.Split(header, ",") {
			if strings.Contains(strings.ToLower(part), `rel="next"`) {
				return true
			}
		}
	}
	return false
}

// ListPullRequestComments reads GET /repos/{o}/{r}/issues/{n}/comments,
// following pagination, oldest first.
func (c *Client) ListPullRequestComments(ctx context.Context, repo string, number int) ([]string, error) {
	bodies := make([]string, 0, commentsPerPage)
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=%d&page=%d", repo, number, commentsPerPage, page)
		resp, err := c.do(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			message, status := drainAPIResponse(resp)
			return nil, fmt.Errorf("listing comments of %s#%d returned status %d: %s", repo, number, status, truncate(message, 200))
		}
		pageBodies, next, err := readCommentPage(resp)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, pageBodies...)
		if !next {
			break
		}
	}
	return bodies, nil
}

func readCommentPage(resp *http.Response) ([]string, bool, error) {
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, false, fmt.Errorf("reading comments page: %w", err)
	}
	var comments []struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(raw, &comments); err != nil {
		return nil, false, fmt.Errorf("decoding comments page: %w", err)
	}
	bodies := make([]string, 0, len(comments))
	for _, comment := range comments {
		bodies = append(bodies, comment.Body)
	}
	return bodies, hasNextLink(resp.Header.Values("Link")), nil
}

// LoadSupersedeCandidate fills a candidate: files, hold markers and (optionally)
// the open-pull metadata it does not already carry. Any failure leaves
// FilesKnown=false, i.e. "do not close".
func (c *Client) LoadSupersedeCandidate(ctx context.Context, repo string, pull SupersedePull) SupersedeCandidate {
	candidate := SupersedeCandidate{
		Number:   pull.Number,
		Title:    pull.Title,
		Body:     pull.Body,
		Author:   pull.User.Login,
		OpenedAt: parseUnix(pull.OpenedAt),
	}
	for _, label := range pull.Labels {
		if strings.EqualFold(strings.TrimSpace(label.Name), SupersedeHoldLabel) {
			candidate.HasHoldLabel = true
		}
	}
	files, known, err := c.listPullFiles(ctx, repo, pull.Number)
	if err != nil {
		return candidate
	}
	candidate.Files, candidate.FilesKnown = files, known
	if candidate.HasHoldLabel {
		return candidate
	}
	comments, err := c.ListPullRequestComments(ctx, repo, pull.Number)
	if err != nil {
		// Fail-safe: an unreadable comment thread is treated as a hold.
		candidate.HoldReason = "comments unreadable"
		return candidate
	}
	for _, body := range comments {
		if held, marker := IsHoldComment(body); held {
			candidate.HoldReason = marker
			return candidate
		}
	}
	return candidate
}

func parseUnix(value string) int64 {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
		return parsed
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.Unix()
	}
	return 0
}

// ClosePullRequest closes a PR with PATCH state=closed ONLY. It never deletes
// the head branch: silent ref deletion is what made earlier sweeps
// unrecoverable.
func (c *Client) ClosePullRequest(ctx context.Context, repo string, number int) error {
	body, err := json.Marshal(map[string]string{"state": "closed"})
	if err != nil {
		return fmt.Errorf("encoding close body: %w", err)
	}
	resp, err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return nil
	}
	message, status := drainAPIResponse(resp)
	return fmt.Errorf("closing %s#%d returned status %d: %s", repo, number, status, truncate(message, 200))
}

// CommentOnPullRequest posts an issue comment on a PR.
func (c *Client) CommentOnPullRequest(ctx context.Context, repo string, number int, comment string) error {
	body, err := json.Marshal(map[string]string{"body": comment})
	if err != nil {
		return fmt.Errorf("encoding comment body: %w", err)
	}
	resp, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return nil
	}
	message, status := drainAPIResponse(resp)
	return fmt.Errorf("commenting on %s#%d returned status %d: %s", repo, number, status, truncate(message, 200))
}

// AddPullLabels applies labels to a PR (used to make a hold sticky).
func (c *Client) AddPullLabels(ctx context.Context, repo string, number int, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	body, err := json.Marshal(map[string][]string{"labels": labels})
	if err != nil {
		return fmt.Errorf("encoding labels body: %w", err)
	}
	resp, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/labels", repo, number), body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return nil
	}
	message, status := drainAPIResponse(resp)
	return fmt.Errorf("labelling %s#%d returned status %d: %s", repo, number, status, truncate(message, 200))
}

// ListOpenPulls reads GET /repos/{o}/{r}/pulls?state=open (base filter optional)
// and returns the open pulls the guard needs.
func (c *Client) ListOpenPulls(ctx context.Context, repo, base string) ([]SupersedePull, error) {
	query := url.Values{}
	query.Set("state", "open")
	query.Set("per_page", "100")
	if strings.TrimSpace(base) != "" {
		query.Set("base", strings.TrimSpace(base))
	}
	pulls := make([]SupersedePull, 0, 100)
	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		resp, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls?%s", repo, query.Encode()), nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			message, status := drainAPIResponse(resp)
			return nil, fmt.Errorf("listing open pulls of %s returned status %d: %s", repo, status, truncate(message, 200))
		}
		pagePulls, next, err := readPullPage(resp)
		if err != nil {
			return nil, err
		}
		pulls = append(pulls, pagePulls...)
		if !next {
			break
		}
	}
	return pulls, nil
}

func readPullPage(resp *http.Response) ([]SupersedePull, bool, error) {
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, false, fmt.Errorf("reading pulls page: %w", err)
	}
	var pulls []SupersedePull
	if err := json.Unmarshal(raw, &pulls); err != nil {
		return nil, false, fmt.Errorf("decoding pulls page: %w", err)
	}
	return pulls, hasNextLink(resp.Header.Values("Link")), nil
}

// SupersedeAutoCloseEnabled reports whether the sweep may actually close. It
// defaults to OFF: the pass runs as a dry run that only logs
// "would close #N superseded by #M" until an operator flips it on after a day
// of clean logs.
func SupersedeAutoCloseEnabled() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE")))
	return value == "1" || value == "true" || value == "yes" || value == "on"
}

// SupersedeSweepResult is the audit trail of one sweep pass.
type SupersedeSweepResult struct {
	Repo      string                    `json:"repo"`
	DryRun    bool                      `json:"dry_run"`
	Decisions map[int]SupersedeDecision `json:"decisions"`
	Closed    []int                     `json:"closed,omitempty"`
	Failed    map[int]string            `json:"failed,omitempty"`
}

// SweepSupersededPulls is the guarded replacement for the Closes-line-only
// closer. It loads each open pull's file set and comment thread, runs the pure
// guard, and closes only the entries the guard marked covered - comment first,
// then PATCH state=closed, never a ref deletion. Failures are collected, never
// fatal.
func (c *Client) SweepSupersededPulls(ctx context.Context, repo, base string, dryRun bool) (*SupersedeSweepResult, error) {
	if strings.TrimSpace(repo) == "" {
		return nil, fmt.Errorf("sweep requires repo (owner/name)")
	}
	pulls, err := c.ListOpenPulls(ctx, repo, base)
	if err != nil {
		return nil, err
	}
	candidates := make([]SupersedeCandidate, 0, len(pulls))
	for _, pull := range pulls {
		candidates = append(candidates, c.LoadSupersedeCandidate(ctx, repo, pull))
	}
	decisions := DecideBatch(candidates)
	result := &SupersedeSweepResult{Repo: repo, DryRun: dryRun, Decisions: decisions, Failed: map[int]string{}}
	for _, candidate := range candidates {
		decision := decisions[candidate.Number]
		if decision.Close {
			if dryRun {
				continue
			}
			comment := fmt.Sprintf("Superseded by #%d, which covers every file this PR touches (%d file(s), same Closes target). "+
				"Closing automatically; the branch is kept. Comment `do not close as superseded` to keep a PR open.",
				decision.CoveredBy, len(candidate.Files))
			if err := c.CommentOnPullRequest(ctx, repo, candidate.Number, comment); err != nil {
				result.Failed[candidate.Number] = err.Error()
				continue
			}
			if err := c.ClosePullRequest(ctx, repo, candidate.Number); err != nil {
				result.Failed[candidate.Number] = err.Error()
				continue
			}
			result.Closed = append(result.Closed, candidate.Number)
			continue
		}
		if candidate.HoldReason != "" && !candidate.HasHoldLabel && !dryRun {
			// Make the hold sticky so later passes skip the comment read.
			_ = c.AddPullLabels(ctx, repo, candidate.Number, []string{SupersedeHoldLabel})
		}
	}
	return result, nil
}
