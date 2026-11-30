package devloop

import (
	"strings"
	"testing"

	"backend/githublinks"
)

// isolateForgeEnv clears every forge variable the preflight reads, so a check
// cannot pass because of a stray value in the test environment. Empty values are
// treated as "not configured" by githublinks, so this is enough.
func isolateForgeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		githublinks.EnvGitProvider,
		githublinks.EnvGitWebBase,
		githublinks.EnvGitAPIBase,
		githublinks.EnvGitHubAPIBase,
		githublinks.EnvGitForgejoOwners,
		githublinks.EnvGitForgejoToken,
		githublinks.EnvGitHubPostToken,
		"FORGEJO_TOKEN",
		"GITEA_TOKEN",
		"GITHUB_TOKEN",
		"GH_TOKEN",
	} {
		t.Setenv(key, "")
	}
}

// ci#1207: the split-forge deployment of this chat - the code lives on
// git.msgmate.io (open-chat/*), the tracker on the same instance under
// msgmate-io/* - must pass every check, otherwise the automatic development loop
// stalls before the pull request exists.
func TestLoopPreflightSplitForgeDeployment(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitForgejoToken, "forgejo-credential-value")

	report := LoopPreflight("open-chat/open-chat-go",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207")

	if defects := report.Defects(); len(defects) > 0 {
		t.Fatalf("expected a clean preflight, got defects: %+v", defects)
	}
	if !report.OK() {
		t.Fatal("report should report OK")
	}
	if report.Provider != githublinks.ProviderForgejo {
		t.Fatalf("provider = %q, want forgejo", report.Provider)
	}
	if report.APIBase != "https://git.msgmate.io/api/v1" {
		t.Fatalf("rest base = %q", report.APIBase)
	}
	if report.AuthScheme != "token" {
		t.Fatalf("authorization scheme = %q, want token", report.AuthScheme)
	}
	if !strings.Contains(report.TrackerLine, "msgmate-io/open-chat-go-ci#1207") {
		t.Fatalf("tracker line = %q", report.TrackerLine)
	}
	if report.CredentialEnvSet != githublinks.EnvGitForgejoToken {
		t.Fatalf("credential variable = %q", report.CredentialEnvSet)
	}
	if !report.ForgePlaybook {
		t.Fatal("a forgejo repository must carry the forge routing block")
	}
}

// The report is an operator document that gets pasted into tickets, so it must
// never carry the credential itself - only the name of the variable.
func TestLoopPreflightNeverRendersCredentialValue(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitForgejoToken, "super-secret-token-value")

	rendered := LoopPreflight("open-chat/open-chat-go",
		"msgmate-io/open-chat-go-ci#1207").Markdown()

	if strings.Contains(rendered, "super-secret-token-value") {
		t.Fatal("the preflight report must never render a credential value")
	}
	if !strings.Contains(rendered, githublinks.EnvGitForgejoToken) {
		t.Fatal("the report should name the credential variable that is set")
	}
}

// A missing credential is the failure that used to be silent: the loop pushed
// the branch and then dropped the comment/PR write-back on a 401.
func TestLoopPreflightMissingCredential(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")

	report := LoopPreflight("open-chat/open-chat-go", "msgmate-io/open-chat-go-ci#1207")

	defects := report.Defects()
	if len(defects) != 1 {
		t.Fatalf("expected exactly one defect, got %+v", defects)
	}
	if defects[0].Name != "credential configured" {
		t.Fatalf("defect = %q, want the credential check", defects[0].Name)
	}
	// The fix has to name the Forgejo variable, not the github.com PAT: sending
	// the GitHub credential to git.msgmate.io is refused there.
	if !strings.Contains(defects[0].Fix, githublinks.EnvGitForgejoToken) {
		t.Fatalf("fix = %q, want it to name %s", defects[0].Fix, githublinks.EnvGitForgejoToken)
	}
	if strings.Contains(defects[0].Fix, githublinks.EnvGitHubPostToken) {
		t.Fatalf("fix = %q, must not suggest the github.com credential", defects[0].Fix)
	}
}

// The failure this check exists for: the deployment routes a repository to the
// self-hosted forge (owner split) but was never told the forge's web base, so the
// REST base silently stays api.github.com and every ticket write-back 404s.
func TestLoopPreflightForgeRoutingWithoutWebBase(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitForgejoToken, "forgejo-credential-value")

	report := LoopPreflight("open-chat/open-chat-go", "msgmate-io/open-chat-go-ci#1207")

	var found bool
	for _, defect := range report.Defects() {
		if defect.Name == "rest base matches forge" {
			found = true
			if !strings.Contains(defect.Fix, githublinks.EnvGitWebBase) {
				t.Fatalf("fix = %q, want it to name %s", defect.Fix, githublinks.EnvGitWebBase)
			}
		}
	}
	if !found {
		t.Fatalf("expected the rest-base check to fail, got %+v", report.Checks)
	}
}

// ... and the inverse, which the owner split already gets right: a github.com
// tracker must not inherit the Forgejo REST base even when one is pinned, because
// OPEN_CHAT_GIT_API_BASE wins globally in the resolver.
func TestLoopPreflightPinnedForgeBasedKeepsGitHubTracker(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitAPIBase, "https://git.msgmate.io/api/v1")
	t.Setenv(githublinks.EnvGitForgejoToken, "forgejo-credential-value")
	t.Setenv(githublinks.EnvGitHubPostToken, "github-credential-value")

	report := LoopPreflight("msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci#1207")

	if report.Provider != githublinks.ProviderGitHub {
		t.Fatalf("provider = %q, want the github.com tracker to route to github", report.Provider)
	}
	if report.APIBase != "https://api.github.com" {
		t.Fatalf("rest base = %q, want api.github.com", report.APIBase)
	}
	if defects := report.Defects(); len(defects) > 0 {
		t.Fatalf("expected a clean preflight for the github.com tracker, got %+v", defects)
	}
}

// A dispatch without a ticket still gets the routing/credential verdict, and the
// ticket half is reported as missing instead of silently passing.
func TestLoopPreflightWithoutTicket(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitHubPostToken, "github-credential-value")

	report := LoopPreflight("msgmate-io/open-chat-go-ci", "")

	if report.Provider != githublinks.ProviderGitHub {
		t.Fatalf("provider = %q, want github by default", report.Provider)
	}
	if report.APIBase != "https://api.github.com" {
		t.Fatalf("rest base = %q", report.APIBase)
	}
	defects := report.Defects()
	if len(defects) != 1 || defects[0].Name != "ticket reference" {
		t.Fatalf("expected only the ticket-reference defect, got %+v", defects)
	}
	if report.ForgePlaybook {
		t.Fatal("a github.com repository must not get the forge routing block")
	}
}

// The compact reference and both URL forms must resolve to the same ticket, or a
// dispatch and the merge gate disagree about which pull request serves it.
func TestLoopPreflightTicketReferenceForms(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitForgejoToken, "forgejo-credential-value")

	forms := []string{
		"msgmate-io/open-chat-go-ci#1207",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
		"https://github.com/msgmate-io/open-chat-go-ci/issues/1207",
	}
	var want string
	for _, form := range forms {
		report := LoopPreflight("open-chat/open-chat-go", form)
		if report.TrackerLine == "" {
			t.Fatalf("form %q produced no tracker line", form)
		}
		if want == "" {
			want = report.TrackerLine
			continue
		}
		if report.TrackerLine != want {
			t.Fatalf("form %q gives %q, want %q", form, report.TrackerLine, want)
		}
	}
}

// Repository references arrive as slugs, clone URLs and REST URLs; all of them
// must resolve to the same routing decision.
func TestNormalizeRepoSlug(t *testing.T) {
	cases := map[string]string{
		"open-chat/open-chat-go":                                     "open-chat/open-chat-go",
		"open-chat/open-chat-go/":                                    "open-chat/open-chat-go",
		"https://git.msgmate.io/open-chat/open-chat-go":              "open-chat/open-chat-go",
		"https://git.msgmate.io/open-chat/open-chat-go.git":          "open-chat/open-chat-go",
		"https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go": "open-chat/open-chat-go",
		"https://github.com/open-chat/open-chat-go/tree/dev/backend": "open-chat/open-chat-go",
		" ": "",
	}
	for input, want := range cases {
		if got := normalizeRepoSlug(input); got != want {
			t.Fatalf("normalizeRepoSlug(%q) = %q, want %q", input, got, want)
		}
	}
}

// A malformed ticket must be reported as such - never resolved to a neighbouring
// ticket number, which would make the loop continue the wrong pull request.
func TestLoopPreflightRejectsMalformedTicket(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitHubPostToken, "github-credential-value")

	for _, ticket := range []string{"1207", "msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci#0", "open-chat#1207"} {
		report := LoopPreflight("msgmate-io/open-chat-go-ci", ticket)
		if report.TrackerLine != "" {
			t.Fatalf("ticket %q must not resolve to a tracker line, got %q", ticket, report.TrackerLine)
		}
		var found bool
		for _, defect := range report.Defects() {
			if defect.Name == "ticket reference" {
				found = true
			}
		}
		if !found {
			t.Fatalf("ticket %q should be reported as an unusable reference", ticket)
		}
	}
}

// ci#1212: the preflight of a split-forge deployment has to report the merge
// signal, so "merge when green" names the host allowed to say green instead of
// reading the mirror's empty rollup.
func TestLoopPreflightReportsMergeSignal(t *testing.T) {
	isolateForgeEnv(t)
	t.Setenv(githublinks.EnvGitProvider, "forgejo")
	t.Setenv(githublinks.EnvGitWebBase, "https://git.msgmate.io")
	t.Setenv(githublinks.EnvGitForgejoToken, "forgejo-credential-value")

	report := LoopPreflight("open-chat/open-chat-go",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1212")

	var found bool
	for _, check := range report.Checks {
		if check.Name != "merge signal" {
			continue
		}
		found = true
		if !check.OK {
			t.Fatalf("merge signal check failed: %+v", check)
		}
		if !strings.Contains(check.Detail, "git.msgmate.io") {
			t.Fatalf("merge signal detail must name the gate host: %q", check.Detail)
		}
	}
	if !found {
		t.Fatal("preflight must carry a merge signal check")
	}
	if report.MergeSignal.Host != "git.msgmate.io" || !report.MergeSignal.Mirror {
		t.Fatalf("merge signal = %+v", report.MergeSignal)
	}
	if !strings.Contains(report.MergeGateNote, "not applicable") {
		t.Fatalf("merge gate note = %q", report.MergeGateNote)
	}

	markdown := report.Markdown()
	if !strings.Contains(markdown, "merge gate") {
		t.Fatalf("markdown report must render the merge gate:\n%s", markdown)
	}
	if strings.Contains(markdown, "forgejo-credential-value") {
		t.Fatalf("markdown report leaked the credential:\n%s", markdown)
	}
}
