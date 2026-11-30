package gitforge

import (
	"fmt"
	"os"
	"strings"
)

// Loop preflight (ci#1207).
//
// "Does the automatic development loop work on this host?" is asked every time a
// ticket stalls, and the answer used to require shelling into the pod to check
// four unrelated things: which forge the tracker URL belongs to, whether the
// credential for *that* forge is present, which REST surface the comment/review
// endpoints must use, and whether the sandbox may reach the host at all.
//
// Preflight answers all four in one pure call. It performs no network I/O and
// never reads a token *value*: only the environment variable name is inspected
// and reported, so its result can be logged or posted into a ticket without
// leaking a credential.
//
// It is deliberately advisory: a failing check explains what an operator (or the
// agent itself) has to fix, and LoopReady reports whether the loop can be
// expected to post back to the tracker.

// Check status values.
const (
	CheckOK   = "ok"
	CheckWarn = "warn"
	CheckFail = "fail"
)

// Check is one preflight finding. Detail never contains a secret; for the
// credential checks it names the environment variable that was inspected.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// PreflightInput names the loop's tracker target. Only TrackerURL is required;
// the rest is filled in from the environment when empty.
type PreflightInput struct {
	// TrackerURL is the issue/PR the loop works on, eg
	// https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207.
	TrackerURL string
	// Env resolves environment values; nil means os.Getenv. It exists so the
	// preflight is testable without touching the real environment.
	Env func(string) string
}

// LoopReady reports whether every check passed with CheckOK or CheckWarn.
func LoopReady(checks []Check) bool {
	for _, check := range checks {
		if check.Status == CheckFail {
			return false
		}
	}
	return true
}

// Preflight inspects the loop's forge wiring and returns one finding per aspect.
// It always returns findings (never nil) so a caller can render them as-is.
func Preflight(in PreflightInput) []Check {
	env := in.Env
	if env == nil {
		env = os.Getenv
	}
	checks := make([]Check, 0, 5)

	tracker := strings.TrimSpace(in.TrackerURL)
	ref, ok := Classify(tracker)
	if tracker == "" {
		checks = append(checks, Check{
			Name:   "tracker",
			Status: CheckFail,
			Detail: "no tracker URL: the loop cannot know which issue to continue",
		})
	} else if !ok {
		checks = append(checks, Check{
			Name:   "tracker",
			Status: CheckFail,
			Detail: "tracker URL is not a recognized GitHub/Forgejo issue or pull request URL",
		})
	} else {
		checks = append(checks, Check{
			Name:   "tracker",
			Status: CheckOK,
			Detail: fmt.Sprintf("%s %s %s#%d", ref.Provider, ref.Host, ref.RepoSlug(), ref.Number),
		})
		// The loop must be able to post its report back onto the tracker.
		if endpoint := IssueComments(tracker); endpoint == "" {
			checks = append(checks, Check{
				Name:   "comment-endpoint",
				Status: CheckFail,
				Detail: "no comment endpoint could be derived from the tracker URL",
			})
		} else {
			checks = append(checks, Check{
				Name:   "comment-endpoint",
				Status: CheckOK,
				Detail: endpoint,
			})
		}
	}

	// Credential presence for the forge the tracker lives on. A Forgejo URL
	// inspects OPEN_CHAT_FORGEJO_POST_TOKEN, a GitHub URL
	// OPEN_CHAT_GITHUB_POST_TOKEN; the fallback order is the one TokenForURL
	// applies when it actually posts, so an install that sets only one variable
	// is not reported as broken.
	name := TokenEnv(tracker)
	if strings.TrimSpace(env(name)) != "" {
		checks = append(checks, Check{
			Name:   "credential",
			Status: CheckOK,
			Detail: name + " is set",
		})
	} else if fallback := otherTokenEnv(name); strings.TrimSpace(env(fallback)) != "" {
		checks = append(checks, Check{
			Name:   "credential",
			Status: CheckWarn,
			Detail: name + " is unset; falling back to " + fallback,
		})
	} else {
		checks = append(checks, Check{
			Name:   "credential",
			Status: CheckFail,
			Detail: name + " is unset: the loop can read the ticket but cannot post its report",
		})
	}

	if ref.Host != "" {
		if IsForgejoHost(ref.Host) {
			checks = append(checks, Check{
				Name:   "sandbox-egress",
				Status: CheckOK,
				Detail: ref.Host + ":443 is in the sandbox egress defaults",
			})
		} else {
			checks = append(checks, Check{
				Name:   "sandbox-egress",
				Status: CheckOK,
				Detail: ref.Host + ":443 is the public GitHub endpoint",
			})
		}
	}

	return checks
}

// otherTokenEnv returns the credential variable of the *other* provider.
func otherTokenEnv(name string) string {
	if name == EnvForgejoToken {
		return EnvGitHubToken
	}
	return EnvForgejoToken
}

// Summary renders findings as a one-line-per-check report suitable for a ticket
// comment or a log line.
func Summary(checks []Check) string {
	var builder strings.Builder
	for i, check := range checks {
		if i > 0 {
			builder.WriteString("\n")
		}
		builder.WriteString("- ")
		builder.WriteString(check.Name)
		builder.WriteString(": ")
		builder.WriteString(check.Status)
		builder.WriteString(" (")
		builder.WriteString(check.Detail)
		builder.WriteString(")")
	}
	return builder.String()
}
