package githublinks

import "testing"

// ci#1207: the development loop runs against the self-hosted Forgejo at
// git.msgmate.io, so the forge helpers must resolve and normalize its URLs the
// same way they do for github.com - and must keep the GitHub behaviour untouched
// when nothing is configured.
func TestForgeDefaultsToGitHub(t *testing.T) {
	t.Setenv(ForgeAPIBaseEnv, "")
	t.Setenv(ForgeWebBaseEnv, "")
	f := ForgeFromEnv()
	if f.APIBase != "https://api.github.com" || f.WebBase != "https://github.com" {
		t.Fatalf("default forge = %+v, want github", f)
	}
	if got := f.APIURL("repos/o/r/issues/7"); got != "https://api.github.com/repos/o/r/issues/7" {
		t.Fatalf("APIURL = %q", got)
	}
	if got := f.IssueURL("o/r", 7); got != "https://github.com/o/r/issues/7" {
		t.Fatalf("IssueURL = %q", got)
	}
}

func TestForgeFromEnvDerivesTheMissingHalf(t *testing.T) {
	t.Setenv(ForgeAPIBaseEnv, "https://git.msgmate.io/api/v1/")
	t.Setenv(ForgeWebBaseEnv, "")
	f := ForgeFromEnv()
	if f.APIBase != "https://git.msgmate.io/api/v1" || f.WebBase != "https://git.msgmate.io" {
		t.Fatalf("forge = %+v, want the git.msgmate.io forge", f)
	}

	t.Setenv(ForgeAPIBaseEnv, "")
	t.Setenv(ForgeWebBaseEnv, "https://git.msgmate.io")
	f = ForgeFromEnv()
	if f.APIBase != "https://git.msgmate.io/api/v1" || f.WebBase != "https://git.msgmate.io" {
		t.Fatalf("forge = %+v, want the git.msgmate.io forge", f)
	}
}

func TestHumanURLForForgejoAPIPaths(t *testing.T) {
	t.Setenv(ForgeAPIBaseEnv, "https://git.msgmate.io/api/v1")
	t.Setenv(ForgeWebBaseEnv, "")
	cases := map[string]string{
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207": "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42":       "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42",
		"https://git.msgmate.io/msgmate-io/open-chat-go/issues/7":                    "https://git.msgmate.io/msgmate-io/open-chat-go/issues/7",
		"https://api.github.com/repos/o/r/issues/9":                                  "https://github.com/o/r/issues/9",
		"": "",
	}
	for raw, want := range cases {
		if got := HumanURLEnv(raw); got != want {
			t.Errorf("HumanURLEnv(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestRepoFromURL(t *testing.T) {
	t.Setenv(ForgeAPIBaseEnv, "https://git.msgmate.io/api/v1")
	t.Setenv(ForgeWebBaseEnv, "")
	f := ForgeFromEnv()
	cases := map[string]string{
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207": "msgmate-io/open-chat-go-ci",
		"https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42":                    "msgmate-io/open-chat-go",
		"https://github.com/o/r/pull/1":                                              "o/r",
		"https://example.com/o/r":                                                    "",
		"":                                                                           "",
	}
	for raw, want := range cases {
		if got := f.RepoFromURL(raw); got != want {
			t.Errorf("RepoFromURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
