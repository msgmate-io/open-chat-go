package gitforges

import "testing"

func TestParseRef(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want Ref
	}{
		{
			name: "github web issue",
			in:   "https://github.com/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ref{Host: "github.com", Kind: KindGitHub, Repo: "msgmate-io/open-chat-go-ci", Number: 1207},
		},
		{
			name: "github api issue",
			in:   "https://api.github.com/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ref{Host: "api.github.com", Kind: KindGitHub, Repo: "msgmate-io/open-chat-go-ci", Number: 1207},
		},
		{
			name: "github web pull",
			in:   "https://github.com/msgmate-io/open-chat-go/pull/1027",
			want: Ref{Host: "github.com", Kind: KindGitHub, Repo: "msgmate-io/open-chat-go", Number: 1027},
		},
		{
			name: "forgejo web issue",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ref{Host: "git.msgmate.io", Kind: KindForgejo, Repo: "msgmate-io/open-chat-go-ci", Number: 1207},
		},
		{
			name: "forgejo api issue",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: Ref{Host: "git.msgmate.io", Kind: KindForgejo, Repo: "msgmate-io/open-chat-go-ci", Number: 1207},
		},
		{
			name: "forgejo api pull",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/12",
			want: Ref{Host: "git.msgmate.io", Kind: KindForgejo, Repo: "msgmate-io/open-chat-go-ci", Number: 12},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := ParseRef(testCase.in)
			if !ok {
				t.Fatalf("ParseRef(%q) failed", testCase.in)
			}
			if got != testCase.want {
				t.Fatalf("ParseRef(%q) = %+v, want %+v", testCase.in, got, testCase.want)
			}
		})
	}
}

func TestParseRefRejects(t *testing.T) {
	for _, in := range []string{
		"",
		"not a url",
		"https://api.github.com/repos/acme/widgets/issues/comments/123",
		"https://api.github.com/repos/acme/widgets",
	} {
		if ref, ok := ParseRef(in); ok {
			t.Fatalf("ParseRef(%q) unexpectedly parsed as %+v", in, ref)
		}
	}
}

func TestEndpoints(t *testing.T) {
	forgejoRef, ok := ParseRef("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207")
	if !ok {
		t.Fatal("forgejo reference did not parse")
	}
	if got, want := CommentsEndpoint(forgejoRef), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"; got != want {
		t.Fatalf("CommentsEndpoint = %q, want %q", got, want)
	}
	if got, want := IssueEndpoint(forgejoRef), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("IssueEndpoint = %q, want %q", got, want)
	}
	if got, want := PullReviewsEndpoint(forgejoRef), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls/1207/reviews"; got != want {
		t.Fatalf("PullReviewsEndpoint = %q, want %q", got, want)
	}

	githubRef, ok := ParseRef("https://github.com/msgmate-io/open-chat-go/issues/7")
	if !ok {
		t.Fatal("github reference did not parse")
	}
	if got, want := CommentsEndpoint(githubRef), "https://api.github.com/repos/msgmate-io/open-chat-go/issues/7/comments"; got != want {
		t.Fatalf("CommentsEndpoint = %q, want %q", got, want)
	}
}

func TestAPIBaseAndAuthScheme(t *testing.T) {
	if got, want := APIBase(KindForgejo, "git.msgmate.io"), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("APIBase = %q, want %q", got, want)
	}
	if got, want := APIBase(KindGitHub, "github.com"), "https://api.github.com"; got != want {
		t.Fatalf("APIBase = %q, want %q", got, want)
	}
	if got, want := NormalizeAPIBase(""), "https://api.github.com"; got != want {
		t.Fatalf("NormalizeAPIBase = %q, want %q", got, want)
	}
	if got, want := AuthScheme("https://git.msgmate.io/api/v1"), "token"; got != want {
		t.Fatalf("AuthScheme(forgejo) = %q, want %q", got, want)
	}
	if got, want := AuthScheme("https://api.github.com"), "Bearer"; got != want {
		t.Fatalf("AuthScheme(github) = %q, want %q", got, want)
	}
	if got, want := AuthorizationHeader("https://git.msgmate.io/api/v1", "abc"), "token abc"; got != want {
		t.Fatalf("AuthorizationHeader = %q, want %q", got, want)
	}
}

func TestForgejoHostsEnv(t *testing.T) {
	t.Setenv(ForgejoHostsEnv, "git.example.test, https://other.test/")
	if !IsForgejoHost("git.example.test") {
		t.Fatal("configured host was not recognized")
	}
	if !IsForgejoHost("other.test") {
		t.Fatal("configured URL host was not recognized")
	}
	if IsForgejoHost("git.msgmate.io") {
		t.Fatal("the default host must not be implied when the env lists others")
	}

	t.Setenv(ForgejoHostsEnv, "")
	if !IsForgejoHost(DefaultForgejoHost) {
		t.Fatal("the default Forgejo host must be recognized")
	}
}

func TestForgejoRepoMapping(t *testing.T) {
	t.Setenv(ForgejoReposEnv, "msgmate-io/open-chat-go-ci, https://git.msgmate.io/msgmate-io/open-chat-go ")
	if !IsForgejoRepo("msgmate-io/open-chat-go-ci") {
		t.Fatal("configured ci repository was not recognized")
	}
	if !IsForgejoRepo("https://git.msgmate.io/msgmate-io/open-chat-go/pull/12") {
		t.Fatal("a repository URL on the forge was not recognized")
	}
	if IsForgejoRepo("msgmate-io/open-chat-go-community") {
		t.Fatal("an unlisted repository must stay on GitHub")
	}

	if got, want := RepoAPIBase("msgmate-io/open-chat-go-ci"), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("RepoAPIBase(ci repo) = %q, want %q", got, want)
	}
	if got, want := RepoAPIBase("msgmate-io/open-chat-go-community"), "https://api.github.com"; got != want {
		t.Fatalf("RepoAPIBase(github repo) = %q, want %q", got, want)
	}

	t.Setenv(ForgejoReposEnv, "")
	if IsForgejoRepo("msgmate-io/open-chat-go-ci") {
		t.Fatal("nothing must be mapped when the env is empty")
	}
}
