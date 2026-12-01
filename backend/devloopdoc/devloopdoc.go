// Package devloopdoc guards the documentation contract the automatic
// development loop depends on (ci#1207).
//
// The loop is driven entirely by prose: a coding agent reads the playbook, the
// agent instructions and the pull-request template, and the CI merge gate then
// parses the PR body it produced. Two of those contract points are invisible
// when they rot - nothing fails to compile, no test turns red, and the damage
// only shows up as a ticket that never closes or an agent that pushes to the
// wrong forge:
//
//   - the tracker lives on the self-hosted Forgejo at git.msgmate.io, so the
//     docs must name that host instead of implying github.com; and
//   - the merge gate (ci#813) only links a PR when its body carries a
//     standalone line `Closes msgmate-io/open-chat-go-ci#<n>`, anchored at both
//     ends - a bullet, a bold marker or a backtick span makes the PR count as
//     unlinked.
//
// This package checks both markers in the files that carry them so a docs edit
// cannot silently break the loop, and it checks that the deployment files still
// forward the forge-routing environment the loop needs to reach that tracker.
package devloopdoc

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// TrackerHost is the Forgejo instance that hosts the open-chat-go-ci
	// tracker the loop works through.
	TrackerHost = "git.msgmate.io"
	// TrackerRepo is the tracker repository the loop files and closes tickets
	// in.
	TrackerRepo = "msgmate-io/open-chat-go-ci"
	// ClosingKeyword starts the anchored line the ci#813 merge gate parses.
	ClosingKeyword = "Closes"
)

// Marker is one documentation requirement: Needle must appear in every file
// listed in Files.
type Marker struct {
	// Description explains what the marker keeps working, for the failure
	// message.
	Description string
	// Needle is the literal substring the file must contain.
	Needle string
	// Files are workspace-relative paths that must carry Needle.
	Files []string
}

// Markers is the contract the development loop relies on.
func Markers() []Marker {
	return []Marker{
		{
			Description: "the tracker is the Forgejo at " + TrackerHost,
			Needle:      TrackerHost,
			Files:       []string{"DEVELOPMENT.md"},
		},
		{
			Description: "the ci#813 merge gate needs the anchored closing line",
			Needle:      ClosingKeyword + " " + TrackerRepo + "#",
			Files:       []string{"DEVELOPMENT.md", "AGENTS.md"},
		},
		{
			// ci#1207: a turn that ends with a pull request but never writes
			// back leaves the tracker ticket looking untouched, which is
			// indistinguishable from a stalled loop. The documented procedure
			// must keep naming the write-back flag.
			Description: "the turn writes its status back onto the tracker ticket",
			Needle:      "--comment-if-changed",
			Files:       []string{"DEVELOPMENT.md"},
		},
	}
}

// ComposeFiles are the deployment files the loop runs inside. The ci.msgmate.io
// config starts the backend through docker-compose.ci.yaml; the local
// development stack uses docker-compose.yaml.
var ComposeFiles = []string{"docker-compose.ci.yaml", "docker-compose.yaml"}

// DeploymentEnv are the variables that decide which forge the loop talks to.
// A compose file that stops forwarding one of them silently drops the whole
// deployment back onto the public github.com default - the run then reads
// GitHub instead of git.msgmate.io/msgmate-io/open-chat-go-ci, which looks
// like "the agent found no tickets" rather than a wiring bug.
var DeploymentEnv = []string{
	"OPEN_CHAT_GIT_PROVIDER",
	"OPEN_CHAT_GIT_API_BASE",
	"OPEN_CHAT_GIT_WEB_BASE",
	"OPEN_CHAT_GIT_FORGEJO_OWNERS",
	"OPEN_CHAT_GIT_FORGEJO_TOKEN",
}

// MissingDeploymentEnv reports every forge variable that a compose file under
// root fails to pass through to the container. An empty result means the
// deployment wiring matches the forge routing the loop expects.
func MissingDeploymentEnv(root string) []string {
	var misses []string
	for _, rel := range ComposeFiles {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			misses = append(misses, rel+" is unreadable ("+err.Error()+
				"); it must forward "+strings.Join(DeploymentEnv, ", "))
			continue
		}
		text := string(body)
		for _, name := range DeploymentEnv {
			if !strings.Contains(text, name) {
				misses = append(misses, rel+" no longer forwards "+name+
					", so the deployment falls back to the github.com forge")
			}
		}
	}
	return misses
}

// Missing returns one human-readable line per unsatisfied marker, reading the
// files relative to root. A file that cannot be read is reported as a miss
// rather than an error: the guard's job is to say what the docs no longer say.
// An empty result means the documented loop contract is intact.
func Missing(root string) []string {
	var misses []string
	for _, marker := range Markers() {
		for _, rel := range marker.Files {
			body, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				misses = append(misses, rel+" is unreadable ("+err.Error()+"); "+marker.Description)
				continue
			}
			if !strings.Contains(string(body), marker.Needle) {
				misses = append(misses, rel+" no longer states "+marker.Description+
					": expected the literal "+quote(marker.Needle))
			}
		}
	}
	return misses
}

// LoopWorkflow is the workflow that keeps the loop tooling honest on every pull
// request against `dev`.
const LoopWorkflow = ".forgejo/workflows/dev-loop-pr-hygiene.yaml"

// LoopContractJob is the job inside LoopWorkflow that runs the Go half of the
// loop contract (the forge routing, the preflight and the continuity rules).
const LoopContractJob = "loop-contract"

// LoopContractPackages are the Go packages that implement the automatic
// development loop. Each one must stay in the job's `go test` call and in the
// workflow's `paths:` filter: a package dropped from the test call is unchecked,
// and a package dropped from the filter means a change to it no longer even runs
// the job - both leave a broken loop looking green.
var LoopContractPackages = []string{
	"backend/devloop",
	"backend/devloopdoc",
	"backend/ticketcontinuity",
	"backend/githublinks",
	"backend/scripts/devloop_preflight",
}

// LoopContractNeeds are the literal fragments the loop-contract job must carry
// beyond the package list.
//
//   - the targeted test call, so the job cannot degrade into a no-op;
//   - the preflight CLI in `--check` mode, which is the operator entry point for
//     "does this deployment config still serve the tracker?";
//   - the split-forge routing variables the preflight reads, so the check keeps
//     running against a wired forge instead of the github.com default; and
//   - the negative case, because a preflight that only ever passes cannot catch
//     the nameless-404 write-back failure the ticket was about.
var LoopContractNeeds = []string{
	"go test ./devloop/...",
	"scripts/devloop_preflight",
	"--check",
	"OPEN_CHAT_GIT_FORGEJO_OWNERS",
	"if go run ./scripts/devloop_preflight",
}

// MissingLoopWorkflow reports what the PR-hygiene workflow no longer wires for
// the Go half of the loop contract. An empty result means a pull request that
// touches the loop's packages is tested by PR CI instead of only by the heavy
// promotion gate.
func MissingLoopWorkflow(root string) []string {
	body, err := os.ReadFile(filepath.Join(root, LoopWorkflow))
	if err != nil {
		return []string{LoopWorkflow + " is unreadable (" + err.Error() +
			"); nothing runs the loop contract before the promotion gate"}
	}
	text := string(body)
	var misses []string
	if !strings.Contains(text, LoopContractJob) {
		misses = append(misses, LoopWorkflow+" no longer defines the "+LoopContractJob+
			" job, so the Go half of the loop contract is unchecked until the promotion PR")
	}
	for _, pkg := range LoopContractPackages {
		if !strings.Contains(text, pkg) {
			misses = append(misses, LoopWorkflow+" no longer names "+pkg+
				", so the "+LoopContractJob+" job stops covering it")
		}
	}
	for _, needle := range LoopContractNeeds {
		if !strings.Contains(text, needle) {
			misses = append(misses, LoopWorkflow+" no longer runs "+quote(needle)+
				" in the "+LoopContractJob+" job")
		}
	}
	return misses
}

// quote renders a needle for a message without adding escape noise.
func quote(needle string) string {
	return "\"" + needle + "\""
}

// AnchoredClosingLine reports whether body carries the bare closing line for
// issue: the keyword, the tracker repository, `#`, the number, and nothing
// before or after on that line.
//
// This is the strict subset the loop should always write. `PR Test Merge
// Requirement` also tolerates a line wrapped in markdown (a `- ` bullet,
// `**bold**`, a `| table cell |`) or ending in sentence punctuation, but the
// unwrapped form is the only one that stays valid if that relaxation is ever
// tightened again, so agents must not depend on it.
func AnchoredClosingLine(body string, issue string) bool {
	want := ClosingKeyword + " " + TrackerRepo + "#" + issue
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if line == want {
			return true
		}
	}
	return false
}
