// The dev-loop briefing (ci#1207): one canonical block of forge facts that a
// dispatched development agent is given, so every agent run - plan, implement,
// review, consolidate - starts from the same host, tracker and merge-evidence
// rules instead of re-deriving them (or assuming github.com).
//
// The pieces already existed separately: forgetarget.go derives host, tracker
// and CLI from the repository URL, mergesignal.go decides what "green" means,
// development/scripts/forge_loop_doctor.py proves the forge side is reachable
// and development/scripts/forge_pr_create.sh opens the pull request without a
// `tea` binary. This file joins them into the single string a dispatch can
// prepend to an agent's instructions, so the loop cannot be "mostly" wired:
// either the agent got the briefing for the host it actually runs on, or it got
// none at all and fails closed.
//
// Nothing here reads, stores or prints credential material; the briefing names
// environment variables only.
package devloop

import "strings"

// DoctorCommand is the preflight a dispatched agent runs before it trusts the
// forge: it proves the tracker repository and issue API are readable, which is
// what "the automatic development loop works" means (ci#1207).
const DoctorCommand = "python3 development/scripts/forge_loop_doctor.py"

// ReadinessCommand reports whether the coding sandbox itself can do local
// checks, so an agent does not mistake a missing toolchain for a broken change.
const ReadinessCommand = "development/scripts/check_coder_sandbox_readiness.sh"

// AgentBriefing renders the complete dev-loop briefing for a target. An unknown
// host yields "" so a dispatch fails closed instead of inventing a host, a
// tracker or a CLI.
//
// The briefing is deliberately ordered the way an agent works: establish the
// forge, read the ticket there, change code, open the pull request on the same
// host, then read merge evidence on that host only.
func (t ForgeTarget) AgentBriefing() string {
	if !t.known() {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Automatic development loop: forge facts for this run\n")
	b.WriteString(t.PromptNotes())
	b.WriteString("- Preflight before you trust the forge, and stop if it is not green: `" + DoctorCommand + "`\n")
	b.WriteString("- Local sandbox capabilities: `" + ReadinessCommand + "` (a missing `go`/`gofmt` there is a sandbox gap, not a defect in the change)\n")
	b.WriteString("- Branch off the latest `" + IntegrationTrunk + "` and open the pull request against `" + IntegrationTrunk + "`; never push to `" + IntegrationTrunk + "` or `" + ProductionTrunk + "` directly.\n")
	b.WriteString("- The merge state is read on " + t.Host + ": " + t.Signal.Source + ".\n")
	b.WriteString("- " + RollupUnevaluable.Explain() + ".\n")
	return b.String()
}

// BriefingFor resolves the briefing for a repository URL, so a dispatch that
// only knows its checkout can render the right one.
func BriefingFor(repoURL string) string {
	return TargetFor(repoURL).AgentBriefing()
}

// BriefingForRepoSlug resolves the briefing from an `owner/name` slug, a forge
// URL or an issue URL - whatever a dispatch happens to hold. Only the loop's own
// repositories get a briefing: for any other repository the loop has no host,
// trunk or tracker knowledge, and pretending otherwise would send an agent to a
// pull request helper that does not apply to it.
func BriefingForRepoSlug(repo string) string {
	slug := slugOf(repo)
	if !isLoopRepo(slug) {
		return ""
	}
	return DefaultTarget().AgentBriefing()
}

// isLoopRepo reports whether a resolved `owner/name` slug is one of the
// repositories the loop drives (the code repo, its mirrors, the tracker).
func isLoopRepo(slug string) bool {
	if slug == "" {
		return false
	}
	return strings.HasSuffix(slug, "/open-chat-go") ||
		strings.HasSuffix(slug, "/open-chat-go-ci") ||
		slug == DefaultForgeRepo ||
		slug == TrackerRepo
}

// slugOf reduces a repository reference to `owner/name`: a forge URL, an issue
// URL, a bare slug or an empty string all end up here.
func slugOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if rest := pathOf(raw); rest != "" {
		// Strip a trailing entity (`/issues/1207`, `/pulls/9`) so an issue URL
		// resolves to its repository.
		trimmed := trimPath(rest)
		for _, marker := range []string{"/issues/", "/pulls/", "/pull/"} {
			if idx := strings.Index(trimmed, marker); idx > 0 {
				trimmed = trimmed[:idx]
				break
			}
		}
		segments := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(segments) >= 2 {
			return segments[len(segments)-2] + "/" + segments[len(segments)-1]
		}
	}
	return trimPath(strings.Trim(raw, "/"))
}

// DefaultBriefing is the briefing for the loop's own repository (the default
// forge, or whatever FORGE_REPO_URL names).
func DefaultBriefing() string {
	return DefaultTarget().AgentBriefing()
}

// ProductionTrunk is only ever advanced by the automatic promotion PR. The
// integration trunk is named once next to the merge rule that enforces it
// (IntegrationTrunk in forge_state.go) and the briefing reads it from there, so
// the briefing, the pull request helper and the merge verdict cannot drift
// apart.
const ProductionTrunk = "main"
