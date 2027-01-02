package tools

// github_pr_edit (ci#1035): a typed edit of an *existing* pull request.
//
// The coder could open a PR (github_pr_create), review it and merge it, but a
// follow-up fix ("retitle it", "move it onto dev", "add the test label") had to
// go through coder_bash + `gh`, which the write-verification pass cannot see.
// This tool closes that gap: it PATCHes the pull request itself, applies label
// additions/removals through the issues labels endpoints, and - like every
// typed GitHub write (ci#514 criterion 4) - re-reads the pull request and
// reports whether the edit actually landed instead of claiming it did.
//
// Two deliberate guards:
//
//   - trunk guard: the repo develops on `dev`, so a retarget away from the
//     trunk (base = main/master/anything) is refused unless the caller
//     explicitly sets allow_base_retarget. A silent retarget of an open PR is
//     exactly the kind of write that should need a human/agent decision.
//   - verified, never claimed: when the read-back does not match the request
//     the tool returns verified:false plus the concrete mismatches (it does not
//     fail the call, so the caller can retry or report the drift).

import (
	"bytes"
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

	"backend/codercontext"
)

const (
	// defaultGitHubAPIBase is the public GitHub REST API. The stub tests point
	// the tool elsewhere through init["github_api_base"].
	defaultGitHubAPIBase = "https://api.github.com"
	// githubTrunkBranch is the branch this repo develops on; a retarget away
	// from it needs allow_base_retarget.
	githubTrunkBranch = "dev"
	// githubBodyExcerpt bounds how much of an error body is echoed back.
	githubBodyExcerpt = 400
	// githubTokenInitKey is the trusted init key carrying a GitHub token for
	// the turn; the env fallbacks are the same ones the bot post-actions use.
	githubTokenInitKey = "github_token"
	// githubLinkedClosesPattern pins the merge-gate link a pull request body
	// must carry (ci#813). Closing such a PR deletes the linked work silently,
	// so ci#1232 makes it fail closed. The line must be exactly that on its own
	// line - a bullet, a bold marker or any other prefix/suffix does not count.
	githubLinkedClosesPattern = `(?m)^Closes msgmate-io/open-chat-go-ci#\d+$`
	// githubPRCloseReceiptMarker is the machine-readable marker of the close
	// receipt comment ci#1232 requires. A pull request that is found closed
	// *without* this comment was not closed through this typed tool, which is
	// exactly the unsanctioned close ci#1231/ci#1232 recorded, and the reopen
	// gate can key on the marker to tell the two apart.
	githubPRCloseReceiptMarker = "<!-- open-chat:pr-close -->"
	// githubTrackerRepo is the tracker repository. Its own pull requests are
	// the work items themselves, and their bodies do not have to carry the
	// code-repo merge-gate link, so the link rule alone cannot see a close of
	// one of them (ci#1232 S1: the PR the automation closed, ci#1231, lived
	// here and carried no `Closes ...` line at all).
	githubTrackerRepo = "msgmate-io/open-chat-go-ci"
)

// gitHubPREditIsTrackerRepo reports whether the target repository is the
// tracker repository, whose own pull requests the close guard polices directly
// rather than through the merge-gate link line (ci#1232 S1).
func gitHubPREditIsTrackerRepo(repo string) bool {
	return strings.EqualFold(strings.TrimSpace(repo), githubTrackerRepo)
}

// githubLinkedClosesRegexp is the anchored matcher for a standalone merge-gate
// line. The line must be exactly that on its own line; any prefix or suffix
// makes the gate treat the PR as unlinked, so it is not matched here either.
var githubLinkedClosesRegexp = regexp.MustCompile(githubLinkedClosesPattern)

// gitHubPREditHasLinkedIssue reports whether the PR body carries a standalone
// `Closes msgmate-io/open-chat-go-ci#<n>` line.
func gitHubPREditHasLinkedIssue(body string) bool {
	return githubLinkedClosesRegexp.MatchString(body)
}

// guardGitHubPREditClose is the ci#1232 fail-closed close guard. It runs before
// any write is issued and refuses:
//
//   - a close without a non-empty close_reason (no more silent closes),
//   - a close of a pull request in the tracker repository itself
//     (msgmate-io/open-chat-go-ci), unless force_close is set: those pull
//     requests *are* the work items, and their bodies carry no merge-gate link
//     to key off, which is exactly the surface ci#1231 was closed on, and
//   - a close of a pull request whose body carries a standalone
//     `Closes msgmate-io/open-chat-go-ci#<n>` line, unless force_close is set.
//
// The guard never touches the head branch: this tool has no branch-delete path
// and must never grow one.
func guardGitHubPREditClose(repo string, before githubPREditPull, patch map[string]interface{}, in GitHubPREditInput) error {
	state, closing := patch["state"]
	if !closing || state != "closed" {
		return nil
	}
	reason := strings.TrimSpace(in.CloseReason)
	if reason == "" {
		return fmt.Errorf("refusing to close %s without a close_reason: pass a non-empty close_reason explaining why the pull request is being closed (ci#1232)", before.HTMLURL)
	}
	if in.ForceClose {
		return nil
	}
	if gitHubPREditIsTrackerRepo(repo) {
		return fmt.Errorf("refusing to close %s#%d: a pull request in the tracker repository %s is the work item itself, not a code change with a merge-gate link, so closing it drops the work silently; set force_close=true and say why in close_reason only if the close is genuinely intended (ci#1232)",
			githubTrackerRepo, in.PullNumber, githubTrackerRepo)
	}
	if line := gitHubPREditLatestLinkedIssueLine(before.Body); line != "" {
		return fmt.Errorf("refusing to close a pull request whose body carries the merge-gate link %q: a linked PR is mergeable work, closing it silently drops it; set force_close=true and say why in close_reason only if the close is genuinely intended (ci#1232)", line)
	}
	return nil
}

// gitHubPREditLatestLinkedIssueLine returns the last standalone link line in the
// body (empty when the PR is unlinked) so the refusal can quote it verbatim.
func gitHubPREditLatestLinkedIssueLine(body string) string {
	matches := githubLinkedClosesRegexp.FindAllString(body, -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

// githubPREditCloseReceiptBody renders the machine-readable receipt comment that
// a typed close posts *before* the state write (ci#1232). It records who closed
// the pull request, why, and which pull request/linked issue it was, so a later
// close without this comment is distinguishable from a sanctioned one.
func githubPREditCloseReceiptBody(repo string, pullNumber int, before githubPREditPull, in GitHubPREditInput) string {
	actor := strings.TrimSpace(in.ClosedBy)
	if actor == "" {
		actor = "unknown (no closed_by supplied)"
	}
	linked := gitHubPREditLatestLinkedIssueLine(before.Body)
	if linked == "" {
		linked = "none (the pull request carries no standalone merge-gate link)"
	}
	forced := "no"
	if in.ForceClose {
		forced = "yes"
	}
	return strings.Join([]string{
		githubPRCloseReceiptMarker,
		"### Sanctioned close receipt",
		"",
		"`github_pr_edit` closed this pull request with an explicit reason, so this close is attributable.",
		"",
		"| | |",
		"| --- | --- |",
		fmt.Sprintf("| Pull request | `%s#%d` (%s) |", repo, pullNumber, before.HTMLURL),
		fmt.Sprintf("| Closed by | %s |", actor),
		fmt.Sprintf("| Reason | %s |", strings.TrimSpace(in.CloseReason)),
		fmt.Sprintf("| Linked issue | %s |", linked),
		fmt.Sprintf("| force_close | %s |", forced),
		"",
		`A close **without** this comment was not issued through the typed tool and is unsanctioned (ci#1232).`,
	}, "\n")
}

// githubTokenEnvNames is the fallback order for a GitHub token: the coder's
// post-action PAT first, then the sandbox-exported tokens.
var githubTokenEnvNames = []string{
	"OPEN_CHAT_GITHUB_POST_TOKEN",
	"GITHUB_TOKEN",
	"GH_TOKEN",
}

// GitHubPREditInput is the tool input. Every optional field that is empty is
// left untouched; at least one change is required.
type GitHubPREditInput struct {
	// Repo is "owner/name".
	Repo string `json:"repo"`
	// PullNumber is the PR number.
	PullNumber int `json:"pull_number"`

	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	// State is "open" or "closed".
	State string `json:"state,omitempty"`
	// Base retargets the PR onto another base branch; refused away from
	// githubTrunkBranch unless AllowBaseRetarget is set.
	Base string `json:"base,omitempty"`
	// AllowBaseRetarget opts into a retarget off the trunk branch.
	AllowBaseRetarget bool `json:"allow_base_retarget,omitempty"`
	// CloseReason is the mandatory justification for state=closed (ci#1232).
	// A close without it is refused before any write is issued.
	CloseReason string `json:"close_reason,omitempty"`
	// ForceClose allows closing a pull request whose body carries a standalone
	// `Closes msgmate-io/open-chat-go-ci#<n>` line. Refused otherwise (ci#1232).
	ForceClose bool `json:"force_close,omitempty"`
	// ClosedBy is the actor recorded in the close receipt comment (ci#1232):
	// who asked for the close. It is attribution only, never a credential.
	ClosedBy string `json:"closed_by,omitempty"`

	AddLabels    []string `json:"add_labels,omitempty"`
	RemoveLabels []string `json:"remove_labels,omitempty"`
}

// GitHubPREditToolDef is the typed github_pr_edit tool definition.
var GitHubPREditToolDef = ToolDefinition{
	Name: "github_pr_edit",
	Description: "Edit an existing pull request: title, body, state (open/closed), base branch, and label additions/removals. " +
		"Use it instead of `gh pr edit` in coder_bash so the write is verified: the tool re-reads the pull request and reports verified:true/false with the concrete mismatches. " +
		"A base retarget away from the trunk branch `dev` is refused unless allow_base_retarget is set. " +
		"Closing is destructive: state=closed requires a non-empty close_reason and always sends state_reason; closing a pull request in the tracker repository `msgmate-io/open-chat-go-ci` itself, or one whose body carries a standalone `Closes msgmate-io/open-chat-go-ci#<n>` line, is refused unless force_close is true. It never deletes a head branch.",
	RequiresInit:   true,
	InputType:      GitHubPREditInput{},
	RequiredParams: []string{"repo", "pull_number"},
	Parameters: map[string]interface{}{
		"repo":                map[string]interface{}{"type": "string", "description": "Repository in owner/name form."},
		"pull_number":         map[string]interface{}{"type": "integer", "description": "Pull request number to edit."},
		"title":               map[string]interface{}{"type": "string", "description": "New title; omitted leaves it unchanged."},
		"body":                map[string]interface{}{"type": "string", "description": "New body; omitted leaves it unchanged."},
		"state":               map[string]interface{}{"type": "string", "enum": []string{"open", "closed"}, "description": "New state; omitted leaves it unchanged. `closed` requires close_reason."},
		"close_reason":        map[string]interface{}{"type": "string", "description": "Mandatory non-empty justification when state=closed; a close without it is refused before any write."},
		"force_close":         map[string]interface{}{"type": "boolean", "description": "Explicitly allow closing a pull request whose body carries a standalone `Closes msgmate-io/open-chat-go-ci#<n>` line. Default false refuses the close."},
		"base":                map[string]interface{}{"type": "string", "description": "New base branch. Away from `dev` this is refused unless allow_base_retarget is true."},
		"allow_base_retarget": map[string]interface{}{"type": "boolean", "description": "Explicitly allow a base retarget off the trunk branch `dev`."},
		"add_labels":          map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Labels to add."},
		"remove_labels":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Labels to remove."},
	},
	RunFunction: func(input interface{}, init map[string]interface{}) (string, error) {
		in, ok := input.(GitHubPREditInput)
		if !ok {
			return "", fmt.Errorf("github_pr_edit expects a GitHubPREditInput payload")
		}
		token := githubTokenFromInit(init)
		if token == "" {
			return "", fmt.Errorf("github_pr_edit needs a GitHub token: set %s in the tool init or export one of %s",
				githubTokenInitKey, strings.Join(githubTokenEnvNames, ", "))
		}
		apiBase := strings.TrimSpace(githubStringFromInit(init, "github_api_base"))
		if apiBase == "" {
			apiBase = defaultGitHubAPIBase
		}
		result, err := runGitHubPREdit(newAPIHTTPClient(), apiBase, token, in)
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	},
}

// githubPREditPull is the slice of the pull payload the tool reads and verifies.
type githubPREditPull struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	Merged  bool   `json:"merged"`
	HTMLURL string `json:"html_url"`
	Base    struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

// runGitHubPREdit performs the edit, then the read-back, and returns the
// machine-readable report. Errors are reserved for a failed request or invalid
// input; a read-back that disagrees is reported as verified:false.
func runGitHubPREdit(client *http.Client, apiBase, token string, in GitHubPREditInput) (map[string]interface{}, error) {
	// ci#1948: be forgiving about the repo shape agents pass (full https/api/scp
	// URLs, .git suffixes, trailing slashes) and still refuse anything that does
	// not resolve to owner/name.
	repo, err := codercontext.ForgivingRepoArg(in.Repo, nil)
	if err != nil {
		return nil, fmt.Errorf("repo must be in owner/name form, got %q: %w", in.Repo, err)
	}
	if in.PullNumber <= 0 {
		return nil, fmt.Errorf("pull_number must be a positive pull request number, got %d", in.PullNumber)
	}

	patch := map[string]interface{}{}
	if title := strings.TrimSpace(in.Title); title != "" {
		patch["title"] = title
	}
	if body := strings.TrimSpace(in.Body); body != "" {
		patch["body"] = body
	}
	if state := strings.ToLower(strings.TrimSpace(in.State)); state != "" {
		if state != "open" && state != "closed" {
			return nil, fmt.Errorf("state must be \"open\" or \"closed\", got %q", in.State)
		}
		if state == "closed" {
			reason := strings.TrimSpace(in.CloseReason)
			if reason == "" {
				return nil, fmt.Errorf("refusing to close %s#%d without a close_reason: a close is a destructive write, pass a non-empty close_reason (ci#1232)", repo, in.PullNumber)
			}
			patch["state"] = "closed"
			patch["state_reason"] = "not_planned"
		} else {
			patch["state"] = state
		}
	}
	if base := strings.TrimSpace(in.Base); base != "" {
		if base != githubTrunkBranch && !in.AllowBaseRetarget {
			return nil, fmt.Errorf("refusing to retarget %s#%d onto %q: this repo develops on %q; set allow_base_retarget=true only if a retarget off the trunk is really intended",
				repo, in.PullNumber, base, githubTrunkBranch)
		}
		patch["base"] = base
	}

	addLabels := normalizeGitHubLabels(in.AddLabels)
	removeLabels := normalizeGitHubLabels(in.RemoveLabels)
	if len(patch) == 0 && len(addLabels) == 0 && len(removeLabels) == 0 {
		return nil, fmt.Errorf("nothing to change: pass at least one of title, body, state, base, add_labels, remove_labels")
	}

	pullURL := fmt.Sprintf("%s/repos/%s/pulls/%d", strings.TrimRight(apiBase, "/"), repo, in.PullNumber)
	before, err := readGitHubPREditPull(client, pullURL, token)
	if err != nil {
		return nil, err
	}

	// A retarget onto the branch the PR already targets is not a change.
	if requestedBase, ok := patch["base"]; ok && requestedBase == before.Base.Ref {
		delete(patch, "base")
	}
	if len(patch) == 0 && len(addLabels) == 0 && len(removeLabels) == 0 {
		return nil, fmt.Errorf("nothing to change: %s#%d already targets %q", repo, in.PullNumber, before.Base.Ref)
	}

	// ci#1232: closing is a destructive write. Refuse a close without a reason,
	// a close of a pull request in the tracker repository itself (its PRs are
	// the work items, so there is no merge-gate link line to key off) and a
	// close of a pull request that carries the standalone merge-gate link
	// (fail closed, never delete a head branch).
	if err := guardGitHubPREditClose(repo, before, patch, in); err != nil {
		return nil, err
	}

	applied := make([]string, 0, len(patch)+2)
	if len(patch) > 0 {
		// ci#1232: a close is only sanctioned if it leaves a trace. Post the
		// machine-readable receipt comment *before* the state write, so a close
		// that lands without this comment is provably not a typed close and the
		// reopen gate has a marker to key on. A receipt that cannot be posted
		// aborts the close (fail closed) instead of closing silently.
		if state, closing := patch["state"]; closing && state == "closed" {
			commentsURL := fmt.Sprintf("%s/repos/%s/issues/%d/comments", strings.TrimRight(apiBase, "/"), repo, in.PullNumber)
			receipt := map[string]interface{}{"body": githubPREditCloseReceiptBody(repo, in.PullNumber, before, in)}
			if err := githubPREditRequest(client, http.MethodPost, commentsURL, token, receipt, http.StatusCreated, http.StatusOK); err != nil {
				return nil, fmt.Errorf("refusing to close %s#%d: the close receipt comment could not be posted (%w); a close must be attributable (ci#1232)", repo, in.PullNumber, err)
			}
			applied = append(applied, "close_receipt_comment")
		}
		if err := githubPREditRequest(client, http.MethodPatch, pullURL, token, patch, http.StatusOK); err != nil {
			return nil, err
		}
		applied = append(applied, sortedGitHubKeys(patch)...)
	}

	labelsURL := fmt.Sprintf("%s/repos/%s/issues/%d/labels", strings.TrimRight(apiBase, "/"), repo, in.PullNumber)
	if len(addLabels) > 0 {
		payload := map[string]interface{}{"labels": addLabels}
		if err := githubPREditRequest(client, http.MethodPost, labelsURL, token, payload, http.StatusOK); err != nil {
			return nil, err
		}
		applied = append(applied, "add_labels: "+strings.Join(addLabels, ","))
	}
	for _, label := range removeLabels {
		// GitHub answers 404 when the label is not on the PR; that is the
		// desired end state, so it is accepted.
		endpoint := labelsURL + "/" + url.PathEscape(label)
		if err := githubPREditRequest(client, http.MethodDelete, endpoint, token, nil, http.StatusOK, http.StatusNotFound); err != nil {
			return nil, err
		}
		applied = append(applied, "remove_labels: "+label)
	}

	after, err := readGitHubPREditPull(client, pullURL, token)
	if err != nil {
		return nil, err
	}
	verified, problems := verifyGitHubPREdit(patch, addLabels, removeLabels, after)

	requested := make([]string, 0, len(patch)+2)
	requested = append(requested, sortedGitHubKeys(patch)...)
	if len(addLabels) > 0 {
		requested = append(requested, "add_labels: "+strings.Join(addLabels, ","))
	}
	for _, label := range removeLabels {
		requested = append(requested, "remove_labels: "+label)
	}

	result := map[string]interface{}{
		"tool":         "github_pr_edit",
		"repo":         repo,
		"pull_number":  in.PullNumber,
		"requested":    requested,
		"applied":      applied,
		"verified":     verified,
		"weblink":      after.HTMLURL,
		"state_before": before.State,
		"read_back": map[string]interface{}{
			"title":  after.Title,
			"state":  after.State,
			"merged": after.Merged,
			"base":   after.Base.Ref,
			"labels": githubPREditLabelNames(after),
		},
	}
	if !verified {
		result["verification_problems"] = problems
		result["note"] = "the read-back does not show the requested edit; do not report the change as done - re-read the pull request or retry"
	}
	return result, nil
}

// verifyGitHubPREdit compares the requested patch/labels with the pull that was
// read back and returns the verdict plus a human-readable problem list.
func verifyGitHubPREdit(patch map[string]interface{}, addLabels, removeLabels []string, after githubPREditPull) (bool, []string) {
	problems := []string{}
	if want, ok := patch["title"]; ok && want != after.Title {
		problems = append(problems, fmt.Sprintf("title is %q, expected %q", after.Title, want))
	}
	if want, ok := patch["body"]; ok && want != strings.TrimSpace(after.Body) {
		problems = append(problems, "body does not match the requested body")
	}
	if want, ok := patch["state"]; ok && want != after.State {
		problems = append(problems, fmt.Sprintf("state is %q, expected %q", after.State, want))
	}
	if want, ok := patch["base"]; ok && want != after.Base.Ref {
		problems = append(problems, fmt.Sprintf("base is %q, expected %q", after.Base.Ref, want))
	}
	present := make(map[string]bool, len(after.Labels))
	for _, label := range after.Labels {
		present[strings.ToLower(strings.TrimSpace(label.Name))] = true
	}
	for _, label := range addLabels {
		if !present[strings.ToLower(label)] {
			problems = append(problems, fmt.Sprintf("label %q is missing after the edit", label))
		}
	}
	for _, label := range removeLabels {
		if present[strings.ToLower(label)] {
			problems = append(problems, fmt.Sprintf("label %q is still present after the edit", label))
		}
	}
	return len(problems) == 0, problems
}

// readGitHubPREditPull re-reads the pull request (the verification half).
func readGitHubPREditPull(client *http.Client, pullURL, token string) (githubPREditPull, error) {
	var pull githubPREditPull
	body, err := githubPREditDo(client, http.MethodGet, pullURL, token, nil, http.StatusOK)
	if err != nil {
		return pull, err
	}
	if err := json.Unmarshal(body, &pull); err != nil {
		return pull, fmt.Errorf("could not decode the pull request payload: %w", err)
	}
	return pull, nil
}

// githubPREditRequest sends one mutating request and discards the response.
func githubPREditRequest(client *http.Client, method, endpoint, token string, payload interface{}, okStatuses ...int) error {
	_, err := githubPREditDo(client, method, endpoint, token, payload, okStatuses...)
	return err
}

// githubPREditDo performs the HTTP call and returns the body for the accepted
// status codes.
func githubPREditDo(client *http.Client, method, endpoint, token string, payload interface{}, okStatuses ...int) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("could not encode the %s request body: %w", method, err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("could not build the %s request: %w", method, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github %s %s failed: %w", method, redactGitHubURL(endpoint), err)
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return nil, fmt.Errorf("github %s %s: could not read the response: %w", method, redactGitHubURL(endpoint), readErr)
	}
	for _, ok := range okStatuses {
		if resp.StatusCode == ok {
			return raw, nil
		}
	}
	return nil, fmt.Errorf("github %s %s failed: %d %s", method, redactGitHubURL(endpoint), resp.StatusCode, githubBodyExcerptOf(raw))
}

// redactGitHubURL keeps error messages readable without echoing a token (the
// token travels in a header, but a query string is trimmed defensively).
func redactGitHubURL(endpoint string) string {
	if idx := strings.IndexByte(endpoint, '?'); idx >= 0 {
		return endpoint[:idx]
	}
	return endpoint
}

func githubBodyExcerptOf(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "(empty response)"
	}
	if len(text) > githubBodyExcerpt {
		return text[:githubBodyExcerpt] + "..."
	}
	return text
}

// normalizeGitHubLabels trims, de-duplicates (case-insensitively) and sorts the
// label list so the request and the report are deterministic.
func normalizeGitHubLabels(labels []string) []string {
	seen := make(map[string]bool, len(labels))
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		trimmed := strings.TrimSpace(label)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func githubPREditLabelNames(pull githubPREditPull) []string {
	names := make([]string, 0, len(pull.Labels))
	for _, label := range pull.Labels {
		names = append(names, label.Name)
	}
	sort.Strings(names)
	return names
}

func sortedGitHubKeys(patch map[string]interface{}) []string {
	keys := make([]string, 0, len(patch))
	for key := range patch {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// githubTokenFromInit resolves the GitHub token from the trusted init map, then
// the environment. The value is never echoed.
func githubTokenFromInit(init map[string]interface{}) string {
	if token := strings.TrimSpace(githubStringFromInit(init, githubTokenInitKey)); token != "" {
		return token
	}
	for _, name := range githubTokenEnvNames {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token
		}
	}
	return ""
}

// githubStringFromInit reads a string init value, also accepting a numeric one
// (some init payloads carry numbers as float64).
func githubStringFromInit(init map[string]interface{}, key string) string {
	if init == nil {
		return ""
	}
	switch value := init[key].(type) {
	case string:
		return value
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case int:
		return strconv.Itoa(value)
	default:
		return ""
	}
}
