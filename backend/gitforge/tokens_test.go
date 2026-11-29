package gitforge

import "testing"

// TestTokenEnvPicksTheProviderVariable pins the credential routing of ci#1207:
// a git.msgmate.io (Forgejo) target uses the Forgejo variable, everything else
// the GitHub one, and the fallback keeps single-credential installs working.
func TestTokenEnvPicksTheProviderVariable(t *testing.T) {
	forgejoIssue := "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
	githubIssue := "https://github.com/msgmate-io/open-chat-go-ci/issues/1207"

	if got := TokenEnv(forgejoIssue); got != EnvForgejoToken {
		t.Fatalf("TokenEnv(%q) = %q, want %q", forgejoIssue, got, EnvForgejoToken)
	}
	if got := TokenEnv(githubIssue); got != EnvGitHubToken {
		t.Fatalf("TokenEnv(%q) = %q, want %q", githubIssue, got, EnvGitHubToken)
	}
	if got := TokenEnv(""); got != EnvGitHubToken {
		t.Fatalf("TokenEnv(\"\") = %q, want the GitHub default %q", got, EnvGitHubToken)
	}

	t.Setenv(EnvGitHubToken, "")
	t.Setenv(EnvForgejoToken, "")
	if token, env := TokenForURL(forgejoIssue); token != "" || env != EnvForgejoToken {
		t.Fatalf("TokenForURL without credentials = (%q, %q), want (\"\", %q)", token, env, EnvForgejoToken)
	}

	// Only the GitHub credential configured: it is the documented fallback for a
	// Forgejo host too, so an existing installation keeps posting comments.
	t.Setenv(EnvGitHubToken, "test-github-token")
	if token, env := TokenForURL(forgejoIssue); token != "test-github-token" || env != EnvGitHubToken {
		t.Fatalf("TokenForURL fallback = (%q, %q), want the GitHub credential", token, env)
	}

	// The instance-specific credential wins when both are set.
	t.Setenv(EnvForgejoToken, "test-forgejo-token")
	if token, env := TokenForURL(forgejoIssue); token != "test-forgejo-token" || env != EnvForgejoToken {
		t.Fatalf("TokenForURL = (%q, %q), want the Forgejo credential", token, env)
	}
	if token, env := TokenForURL(githubIssue); token != "test-github-token" || env != EnvGitHubToken {
		t.Fatalf("TokenForURL(github) = (%q, %q), want the GitHub credential", token, env)
	}
}

// TestAcceptHeaderPerProvider pins the media type per REST surface.
func TestAcceptHeaderPerProvider(t *testing.T) {
	if got := AcceptHeader("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"); got != AcceptJSON {
		t.Fatalf("Forgejo AcceptHeader = %q, want %q", got, AcceptJSON)
	}
	if got := AcceptHeader("https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207"); got != AcceptGitHubJSON {
		t.Fatalf("GitHub AcceptHeader = %q, want %q", got, AcceptGitHubJSON)
	}
}

// TestHumanURLFoldsTheForgejoAPIPath pins the link rewriting used when a relayed
// trigger/comment carries a Forgejo API URL.
func TestHumanURLFoldsTheForgejoAPIPath(t *testing.T) {
	cases := map[string]string{
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207": "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/42":    "https://git.msgmate.io/msgmate-io/open-chat-go-ci/pulls/42",
		"https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci":             "https://git.msgmate.io/msgmate-io/open-chat-go-ci",
		"https://git.msgmate.io/msgmate-io/open-chat-go-ci":                          "",
		"https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207":        "",
	}
	for in, want := range cases {
		if got := HumanURL(in); got != want {
			t.Fatalf("HumanURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAPIBasePerProvider pins that a Forgejo host gets its /api/v1 base and a
// GitHub host keeps the canonical one.
func TestAPIBasePerProvider(t *testing.T) {
	if got := APIBase(ProviderForgejo, DefaultForgejoHost); got == "" || got[:8] != "https://" {
		t.Fatalf("APIBase(forgejo) = %q, want an https API base", got)
	}
	if got := APIBase(ProviderGitHub, "github.com"); got != "https://api.github.com" {
		t.Fatalf("APIBase(github) = %q, want %q", got, "https://api.github.com")
	}
}
