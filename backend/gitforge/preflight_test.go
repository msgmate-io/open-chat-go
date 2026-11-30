package gitforge

import (
	"strings"
	"testing"
)

const ciTrackerURL = "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"

func envFrom(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func checkByName(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, check := range checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("no %q check in %v", name, checks)
	return Check{}
}

func TestPreflightForgejoTrackerIsReady(t *testing.T) {
	checks := Preflight(PreflightInput{
		TrackerURL: ciTrackerURL,
		Env: envFrom(map[string]string{
			EnvForgejoToken: "test-token-value",
		}),
	})

	if !LoopReady(checks) {
		t.Fatalf("loop must be ready with a Forgejo token, got %s", Summary(checks))
	}
	if got := checkByName(t, checks, "tracker"); got.Status != CheckOK {
		t.Fatalf("tracker = %+v", got)
	}
	if got := checkByName(t, checks, "comment-endpoint"); got.Detail !=
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments" {
		t.Fatalf("comment endpoint = %q", got.Detail)
	}
	if got := checkByName(t, checks, "credential"); got.Status != CheckOK {
		t.Fatalf("credential = %+v", got)
	}
}

func TestPreflightNeverIncludesTokenValue(t *testing.T) {
	const secret = "super-secret-forgejo-token"
	checks := Preflight(PreflightInput{
		TrackerURL: ciTrackerURL,
		Env: envFrom(map[string]string{
			EnvForgejoToken: secret,
		}),
	})
	report := Summary(checks)
	if strings.Contains(report, secret) {
		t.Fatalf("preflight report leaked the token value: %s", report)
	}
	for _, check := range checks {
		if strings.Contains(check.Detail, secret) {
			t.Fatalf("check %q leaked the token value", check.Name)
		}
	}
}

func TestPreflightReportsMissingCredential(t *testing.T) {
	checks := Preflight(PreflightInput{
		TrackerURL: ciTrackerURL,
		Env:        envFrom(nil),
	})
	if LoopReady(checks) {
		t.Fatalf("loop must not be ready without any credential: %s", Summary(checks))
	}
	credential := checkByName(t, checks, "credential")
	if credential.Status != CheckFail {
		t.Fatalf("credential = %+v", credential)
	}
	if !strings.Contains(credential.Detail, EnvForgejoToken) {
		t.Fatalf("credential detail should name the variable, got %q", credential.Detail)
	}
}

func TestPreflightAcceptsGitHubFallbackCredential(t *testing.T) {
	checks := Preflight(PreflightInput{
		TrackerURL: ciTrackerURL,
		Env: envFrom(map[string]string{
			EnvGitHubToken: "test-token-value",
		}),
	})
	if !LoopReady(checks) {
		t.Fatalf("loop should tolerate the GitHub fallback credential: %s", Summary(checks))
	}
	if got := checkByName(t, checks, "credential"); got.Status != CheckWarn {
		t.Fatalf("credential = %+v", got)
	}
}

func TestPreflightRejectsEmptyTracker(t *testing.T) {
	checks := Preflight(PreflightInput{Env: envFrom(nil)})
	if LoopReady(checks) {
		t.Fatalf("loop must not be ready without a tracker: %s", Summary(checks))
	}
	if got := checkByName(t, checks, "tracker"); got.Status != CheckFail {
		t.Fatalf("tracker = %+v", got)
	}
}
