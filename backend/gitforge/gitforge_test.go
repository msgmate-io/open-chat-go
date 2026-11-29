package gitforge

import "testing"

func TestClassifyForgejoIssue(t *testing.T) {
	ref, ok := Classify("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207")
	if !ok {
		t.Fatal("forgejo issue url must classify")
	}
	if ref.Provider != ProviderForgejo || ref.Host != DefaultForgejoHost {
		t.Fatalf("provider/host = %q/%q", ref.Provider, ref.Host)
	}
	if ref.RepoSlug() != "msgmate-io/open-chat-go-ci" || ref.Kind != KindIssue || ref.Number != 1207 {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	if got, want := IssueComments("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"),
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("IssueComments = %q want %q", got, want)
	}
}

func TestClassifyForgejoPullAndAPIForms(t *testing.T) {
	web := "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42"
	if got, want := PullReviews(web), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42/reviews"; got != want {
		t.Fatalf("PullReviews = %q want %q", got, want)
	}
	api := "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/issues/7"
	ref, ok := Classify(api)
	if !ok || !ref.API || ref.Number != 7 || ref.RepoSlug() != "msgmate-io/open-chat-go" {
		t.Fatalf("api url must classify: %+v ok=%v", ref, ok)
	}
}

func TestClassifyGitHubUnchanged(t *testing.T) {
	if got, want := IssueComments("https://api.github.com/repos/o/r/issues/3"), "https://api.github.com/repos/o/r/issues/3/comments"; got != want {
		t.Fatalf("IssueComments = %q want %q", got, want)
	}
	ref, ok := Classify("https://github.com/o/r/pull/9")
	if !ok || ref.Provider != ProviderGitHub || ref.Kind != KindPull || ref.Number != 9 {
		t.Fatalf("unexpected ref: %+v ok=%v", ref, ok)
	}
	if got, want := PullReviews("https://api.github.com/repos/o/r/pulls/9"), "https://api.github.com/repos/o/r/pulls/9/reviews"; got != want {
		t.Fatalf("PullReviews = %q want %q", got, want)
	}
}

func TestClassifyRejectsUnknownHost(t *testing.T) {
	if _, ok := Classify("https://example.com/o/r/issues/1"); ok {
		t.Fatal("unknown hosts must not classify")
	}
	if _, ok := Classify(""); ok {
		t.Fatal("empty input must not classify")
	}
	if endpoint := IssueComments("https://git.msgmate.io/o/r"); endpoint != "" {
		t.Fatalf("a bare repo url must not yield a comment endpoint: %q", endpoint)
	}
}

func TestForgejoHostsFromEnv(t *testing.T) {
	t.Setenv(EnvForgejoHosts, "https://Git.Example.com:3000/,git.msgmate.io")
	if !IsForgejoHost("git.example.com") {
		t.Fatal("env-configured host must be recognized")
	}
	if got, want := IssueComments("https://git.example.com/o/r/issues/5"), "https://git.example.com/api/v1/repos/o/r/issues/5/comments"; got != want {
		t.Fatalf("IssueComments = %q want %q", got, want)
	}
	hosts := ForgejoHosts()
	if len(hosts) != 2 {
		t.Fatalf("hosts = %v, default must not be duplicated", hosts)
	}
}

func TestIssueCommentsFor(t *testing.T) {
	if got, want := IssueCommentsFor(ProviderForgejo, "", "msgmate-io/open-chat-go-ci", 12),
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/12/comments"; got != want {
		t.Fatalf("IssueCommentsFor = %q want %q", got, want)
	}
	if got, want := IssueCommentsFor("", "", "o/r", 12), "https://api.github.com/repos/o/r/issues/12/comments"; got != want {
		t.Fatalf("default must stay github: %q", got)
	}
	if endpoint := IssueCommentsFor(ProviderForgejo, "", "", 12); endpoint != "" {
		t.Fatalf("missing repo must yield no endpoint: %q", endpoint)
	}
}

func TestIssueTitle(t *testing.T) {
	if got, want := IssueTitle("https://git.msgmate.io/o/r/issues/8"), "https://git.msgmate.io/api/v1/repos/o/r/issues/8"; got != want {
		t.Fatalf("IssueTitle = %q want %q", got, want)
	}
}
