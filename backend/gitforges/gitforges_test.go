package gitforges

import (
	"testing"
)

// envGetterFrom returns a getter backed by a map (the pure resolver seam).
func envGetterFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestResolveDefaultsToPublicGitHub(t *testing.T) {
	forge := ResolveWithEnv(envGetterFrom(nil))
	if forge.Kind != KindGitHub {
		t.Fatalf("Kind = %q, want %q", forge.Kind, KindGitHub)
	}
	if forge.APIBase != GitHubAPIBase || forge.WebBase != GitHubWebBase {
		t.Fatalf("bases = %q/%q, want %q/%q", forge.APIBase, forge.WebBase, GitHubAPIBase, GitHubWebBase)
	}
	if forge.IsSelfHosted() {
		t.Fatalf("public GitHub must not be self-hosted")
	}
	// An empty `auto` marker changes nothing either.
	auto := ResolveWithEnv(envGetterFrom(map[string]string{EnvForge: "auto"}))
	if auto.APIBase != GitHubAPIBase {
		t.Fatalf("auto APIBase = %q, want %q", auto.APIBase, GitHubAPIBase)
	}
}

func TestResolveFromHost(t *testing.T) {
	forge := ResolveWithEnv(envGetterFrom(map[string]string{EnvHost: DefaultHost}))
	if forge.Kind != KindForgejo {
		t.Fatalf("Kind = %q, want %q", forge.Kind, KindForgejo)
	}
	if forge.APIBase != ForgejoAPIBase {
		t.Fatalf("APIBase = %q, want %q", forge.APIBase, ForgejoAPIBase)
	}
	if forge.WebBase != ForgejoWebBase {
		t.Fatalf("WebBase = %q, want %q", forge.WebBase, ForgejoWebBase)
	}
	if !forge.IsSelfHosted() {
		t.Fatalf("git.msgmate.io must be self-hosted")
	}
}

func TestResolveHostShapes(t *testing.T) {
	cases := map[string]string{
		"git.msgmate.io":                  "https://git.msgmate.io",
		"https://git.msgmate.io/":         "https://git.msgmate.io",
		"https://git.msgmate.io/api/v1":   "https://git.msgmate.io",
		"http://forgejo.internal:3000":    "http://forgejo.internal:3000",
		"https://forgejo.internal:3000//": "https://forgejo.internal:3000",
	}
	for raw, wantWeb := range cases {
		forge := ResolveWithEnv(envGetterFrom(map[string]string{EnvHost: raw}))
		if forge.WebBase != wantWeb {
			t.Fatalf("%q: WebBase = %q, want %q", raw, forge.WebBase, wantWeb)
		}
		if forge.APIBase != wantWeb+apiPathSegment {
			t.Fatalf("%q: APIBase = %q, want %q", raw, forge.APIBase, wantWeb+apiPathSegment)
		}
	}
}

func TestResolveAPIBaseOverride(t *testing.T) {
	forge := ResolveWithEnv(envGetterFrom(map[string]string{EnvAPIBase: ForgejoAPIBase}))
	if forge.APIBase != ForgejoAPIBase || forge.WebBase != ForgejoWebBase {
		t.Fatalf("bases = %q/%q, want %q/%q", forge.APIBase, forge.WebBase, ForgejoAPIBase, ForgejoWebBase)
	}
	if !forge.IsSelfHosted() {
		t.Fatalf("an /api/v1 override must be self-hosted")
	}
	// A GitHub API override stays GitHub.
	gh := ResolveWithEnv(envGetterFrom(map[string]string{EnvAPIBase: "https://api.github.com/"}))
	if gh.Kind != KindGitHub || gh.APIBase != GitHubAPIBase {
		t.Fatalf("github override resolved to %+v", gh)
	}
}

func TestResolvePinnedGitHub(t *testing.T) {
	forge := ResolveWithEnv(envGetterFrom(map[string]string{
		EnvForge: "github",
		EnvHost:  DefaultHost,
	}))
	if forge.APIBase != GitHubAPIBase {
		t.Fatalf("APIBase = %q, want %q (an explicit github pin wins)", forge.APIBase, GitHubAPIBase)
	}
	pinned := ResolveWithEnv(envGetterFrom(map[string]string{EnvHost: "github.com"}))
	if pinned.Kind != KindGitHub || pinned.APIBase != GitHubAPIBase {
		t.Fatalf("pinned github.com resolved to %+v", pinned)
	}
}

func TestResolveForcedSelfHostedWithoutHost(t *testing.T) {
	forge := ResolveWithEnv(envGetterFrom(map[string]string{EnvForge: "forgejo"}))
	if forge.APIBase != ForgejoAPIBase {
		t.Fatalf("APIBase = %q, want the deployment forge %q", forge.APIBase, ForgejoAPIBase)
	}
	gitea := ResolveWithEnv(envGetterFrom(map[string]string{
		EnvForge: "gitea",
		EnvHost:  "gitea.example",
	}))
	if gitea.Kind != KindGitea || gitea.APIBase != "https://gitea.example"+apiPathSegment {
		t.Fatalf("gitea resolved to %+v", gitea)
	}
}

func TestResolveExtraHostWinsOverDeploymentDefault(t *testing.T) {
	// A deployment still defaulting to GitHub must answer an interaction that
	// came from the self-hosted forge on that forge.
	forge := ResolveWithEnv(envGetterFrom(nil), DefaultHost)
	if forge.APIBase != ForgejoAPIBase {
		t.Fatalf("APIBase = %q, want %q", forge.APIBase, ForgejoAPIBase)
	}
	// And an interaction from github.com keeps GitHub even when the deployment
	// is self-hosted.
	gh := ResolveWithEnv(envGetterFrom(map[string]string{EnvHost: DefaultHost}), "github.com")
	if gh.Kind != KindGitHub || gh.APIBase != GitHubAPIBase {
		t.Fatalf("a github.com interaction resolved to %+v", gh)
	}
}

func TestAPIBaseForURLAndRepo(t *testing.T) {
	live := Resolve() // whatever the test environment configures
	get := envGetterFrom(map[string]string{EnvHost: DefaultHost})

	if got := resolveWith(get, hostOnly("https://"+DefaultHost+"/msgmate-io/open-chat-go-ci/issues/1207")).APIBase; got != ForgejoAPIBase {
		t.Fatalf("issue URL resolved to %q, want %q", got, ForgejoAPIBase)
	}
	if got := resolveWith(get, hostOnly("https://github.com/msgmate-io/open-chat-go/pull/1")).APIBase; got != GitHubAPIBase {
		t.Fatalf("github URL resolved to %q, want %q", got, GitHubAPIBase)
	}
	// A repo pinned to the self-hosted host follows the deployment default.
	repoForge := resolveWith(get, hostOnly("https://"+DefaultHost+"/msgmate-io/open-chat-go"))
	if repoForge.APIBase != ForgejoAPIBase || repoForge.WebBase != ForgejoWebBase {
		t.Fatalf("repo forge = %+v", repoForge)
	}
	if !live.IsSelfHosted() && live.APIBase != GitHubAPIBase {
		t.Fatalf("live forge = %+v", live)
	}
}

func TestRewriteWebURLs(t *testing.T) {
	get := envGetterFrom(map[string]string{EnvHost: DefaultHost})
	want := ForgejoAPIBase + "/repos/msgmate-io/open-chat-go-ci/pulls/42"
	got, ok := rewriteWebURL(get, "https://"+DefaultHost+"/msgmate-io/open-chat-go-ci/pulls/42", "pulls", "pull")
	if !ok || got != want {
		t.Fatalf("rewrite = %q/%v, want %q/true", got, ok, want)
	}
	// Gitea/Forgejo expose the singular form as well.
	singular, ok := rewriteWebURL(get, "https://"+DefaultHost+"/msgmate-io/open-chat-go-ci/pull/42", "pulls", "pull")
	if !ok || singular != want {
		t.Fatalf("singular rewrite = %q/%v, want %q/true", singular, ok, want)
	}
	// Issue URLs rebase the same way (the ci.msgmate.io issue tracker).
	issue, ok := rewriteWebURL(get, "https://"+DefaultHost+"/msgmate-io/open-chat-go-ci/issues/1207", "issues")
	if wantIssue := ForgejoAPIBase + "/repos/msgmate-io/open-chat-go-ci/issues/1207"; !ok || issue != wantIssue {
		t.Fatalf("issue rewrite = %q/%v, want %q/true", issue, ok, wantIssue)
	}
	// GitHub URLs are not rewritten.
	if _, ok := rewriteWebURL(get, "https://github.com/msgmate-io/open-chat-go/pulls/1", "pulls", "pull"); ok {
		t.Fatalf("github pull URL must not be rewritten")
	}
	// Malformed / non-issue paths are rejected.
	for _, raw := range []string{"", "   ", "not a url", "https://" + DefaultHost + "/msgmate-io", "https://" + DefaultHost + "/msgmate-io/open-chat-go-ci/wiki/1"} {
		if _, ok := rewriteWebURL(get, raw, "issues"); ok {
			t.Fatalf("%q must not be rewritten", raw)
		}
	}
}

func TestIsSelfHostedURL(t *testing.T) {
	if !IsSelfHostedURL("https://"+DefaultHost+"/msgmate-io/open-chat-go-ci") &&
		!Resolve(DefaultHost).IsSelfHosted() {
		t.Fatalf("the deployment forge must be resolvable as self-hosted")
	}
	if IsSelfHostedURL("") {
		t.Fatalf("an empty URL is not a forge URL")
	}
}
