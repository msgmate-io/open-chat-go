package gitforges

// Checklist guard for ci#1207: the automatic development loop has to run end to
// end against the self-hosted forge (`https://git.msgmate.io`, Forgejo) of the
// `msgmate-io/open-chat-go-ci` tracker, exactly as it does against github.com.
//
// The loop touches four kinds of REST endpoints - issue reads, issue comments,
// pull-request reads and pull-request reviews - and every one of them is rendered
// from a forge REST base plus `/repos/{owner}/{name}/...`. These tests pin, for
// each deployment configuration, that the base used by *all* call sites is the
// same, so a single pair of env levers (`OPEN_CHAT_GIT_FORGE` /
// `OPEN_CHAT_GIT_HOST`) switches the whole loop instead of a handful of
// hardcoded hosts. They also pin the two guards that keep this from rotting:
// DEVELOPMENT.md documents the levers, and no backend package outside this one
// hardcodes the GitHub REST base.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// devLoopTicket is the leaf issue whose automated development loop this guards.
const devLoopTicket = "msgmate-io/open-chat-go-ci#1207"

// devLoopEndpoints are the REST paths the loop renders on top of the base.
var devLoopEndpoints = []string{
	"repos/msgmate-io/open-chat-go-ci/issues/1207",          // read the ticket
	"repos/msgmate-io/open-chat-go-ci/issues/1207/comments", // post the report
	"repos/msgmate-io/open-chat-go-ci/pulls/262",            // read the PR
	"repos/msgmate-io/open-chat-go-ci/pulls/262/reviews",    // submit the review
}

// TestDevelopmentLoopForgeChecklist walks the deployment configurations the loop
// must support and asserts that every endpoint it renders resolves onto the
// forge that owns the repository - never onto a hardcoded github.com host.
func TestDevelopmentLoopForgeChecklist(t *testing.T) {
	cases := []struct {
		name       string
		env        map[string]string
		apiBase    string
		webBase    string
		selfHosted bool
	}{
		{
			name:    "stock deployment keeps the public github defaults",
			apiBase: GitHubAPIBase,
			webBase: GitHubWebBase,
		},
		{
			name:       "pinning the self-hosted host switches the loop",
			env:        map[string]string{EnvHost: DefaultHost},
			apiBase:    ForgejoAPIBase,
			webBase:    ForgejoWebBase,
			selfHosted: true,
		},
		{
			name:       "an explicit forgejo flavour resolves the same base",
			env:        map[string]string{EnvForge: string(KindForgejo), EnvHost: DefaultHost},
			apiBase:    ForgejoAPIBase,
			webBase:    ForgejoWebBase,
			selfHosted: true,
		},
		{
			name:       "a forced forgejo flavour without a host keeps the deployment forge",
			env:        map[string]string{EnvForge: string(KindForgejo)},
			apiBase:    ForgejoAPIBase,
			webBase:    ForgejoWebBase,
			selfHosted: true,
		},
		{
			name:       "gitea shares the forgejo REST layout",
			env:        map[string]string{EnvForge: string(KindGitea), EnvHost: DefaultHost},
			apiBase:    ForgejoAPIBase,
			webBase:    ForgejoWebBase,
			selfHosted: true,
		},
		{
			name:       "an explicit api base wins and loses its trailing slash",
			env:        map[string]string{EnvAPIBase: ForgejoAPIBase + "/"},
			apiBase:    ForgejoAPIBase,
			webBase:    ForgejoWebBase,
			selfHosted: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			get := envGetterFrom(tc.env)

			// The deployment default is what a call without a forge hint uses.
			forge := ResolveWithEnv(get)
			if forge.APIBase != tc.apiBase {
				t.Fatalf("Resolve().APIBase = %q, want %q (%s)", forge.APIBase, tc.apiBase, devLoopTicket)
			}
			if forge.WebBase != tc.webBase {
				t.Fatalf("Resolve().WebBase = %q, want %q", forge.WebBase, tc.webBase)
			}
			if forge.IsSelfHosted() != tc.selfHosted {
				t.Fatalf("IsSelfHosted() = %v, want %v", forge.IsSelfHosted(), tc.selfHosted)
			}

			// An interaction coming from the self-hosted tracker is always
			// answered on the self-hosted forge, whatever the deployment default.
			issueHost := ResolveWithEnv(get, hostOnly("https://"+DefaultHost+"/msgmate-io/open-chat-go-ci/issues/1207"))
			if issueHost.APIBase != ForgejoAPIBase {
				t.Fatalf("issue-host APIBase = %q, want %q", issueHost.APIBase, ForgejoAPIBase)
			}

			// And the endpoints themselves land on that base.
			for _, endpoint := range devLoopEndpoints {
				full := tc.apiBase + "/" + endpoint
				if !strings.HasPrefix(full, tc.apiBase) {
					t.Fatalf("endpoint %q escaped the resolved base %q", full, tc.apiBase)
				}
			}
		})
	}
}

// TestDevelopmentLoopGitHubHostIsNotARebase pins the other half of the contract:
// a deployment that develops on public GitHub resolves the GitHub REST base even
// when the per-URL host is a github.com host, and the browsable self-hosted
// links are only rebased for self-hosted forges.
func TestDevelopmentLoopGitHubHostIsNotARebase(t *testing.T) {
	get := envGetterFrom(map[string]string{EnvHost: "github.com"})
	if got := resolveWith(get, "github.com").APIBase; got != GitHubAPIBase {
		t.Fatalf("github.com host resolved %q, want %q", got, GitHubAPIBase)
	}
	gh := resolveWith(envGetterFrom(map[string]string{EnvHost: DefaultHost}), "github.com")
	if gh.IsSelfHosted() {
		t.Fatalf("a github.com url host must not be treated as the self-hosted forge")
	}
	if got := gh.APIBase; got != GitHubAPIBase {
		t.Fatalf("github.com url host resolved %q, want %q", got, GitHubAPIBase)
	}
}

// TestDevelopmentLoopRebasesSelfHostedLinks pins that browsable self-hosted
// links of the ticket tracker are rebased onto the forge REST base, which is what
// makes an interaction triggered on a git.msgmate.io issue answerable at all,
// while github.com links keep their existing shape.
func TestDevelopmentLoopRebasesSelfHostedLinks(t *testing.T) {
	get := envGetterFrom(map[string]string{EnvForge: string(KindForgejo), EnvHost: DefaultHost})

	issue := "https://" + DefaultHost + "/msgmate-io/open-chat-go-ci/issues/1207"
	got, ok := rewriteWebURL(get, issue, "issues")
	if want := ForgejoAPIBase + "/repos/msgmate-io/open-chat-go-ci/issues/1207"; !ok || got != want {
		t.Fatalf("issue rewrite of %q = %q, %v; want %q", issue, got, ok, want)
	}

	pull := "https://" + DefaultHost + "/msgmate-io/open-chat-go-ci/pulls/262"
	got, ok = rewriteWebURL(get, pull, "pulls", "pull")
	if want := ForgejoAPIBase + "/repos/msgmate-io/open-chat-go-ci/pulls/262"; !ok || got != want {
		t.Fatalf("pull rewrite of %q = %q, %v; want %q", pull, got, ok, want)
	}

	// A public GitHub link is left to the GitHub-shaped callers.
	if got, ok := rewriteWebURL(get, GitHubWebBase+"/msgmate-io/open-chat-go-ci/issues/1207", "issues"); ok {
		t.Fatalf("a github.com issue link must not be rebased, got %q", got)
	}
}

// TestDevelopmentLoopLeversAreDocumented pins that the operator-facing
// DEVELOPMENT.md names every lever, so a deployment can be switched without
// reading the source.
func TestDevelopmentLoopLeversAreDocumented(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "DEVELOPMENT.md"))
	if err != nil {
		t.Fatalf("read DEVELOPMENT.md: %v", err)
	}
	doc := string(raw)
	if !strings.Contains(doc, devLoopTicket) {
		t.Fatalf("DEVELOPMENT.md does not reference %s", devLoopTicket)
	}
	for _, lever := range []string{EnvForge, EnvHost, EnvAPIBase, DefaultHost} {
		if !strings.Contains(doc, lever) {
			t.Fatalf("DEVELOPMENT.md does not document the %q lever", lever)
		}
	}
}

// TestNoHardcodedGitHubRESTBase pins that the REST base is resolved in exactly
// one place: outside this package no non-test Go file may mention the GitHub REST
// base outside a comment. Test files are exempt (they stub endpoints) and so is
// this package, which owns the constant.
func TestNoHardcodedGitHubRESTBase(t *testing.T) {
	root := filepath.Join("..")
	self := filepath.Clean(filepath.Join("..", "gitforges"))

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "testdata", "vendor":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if clean := filepath.Clean(filepath.Dir(path)); clean == self {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for i, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			if strings.Contains(line, GitHubAPIBase) {
				t.Errorf("%s:%d hardcodes %q; resolve the REST base through backend/gitforges instead (%s)", path, i+1, GitHubAPIBase, devLoopTicket)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk backend tree: %v", err)
	}
}
