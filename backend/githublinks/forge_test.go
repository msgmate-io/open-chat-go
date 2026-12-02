package githublinks

import "testing"

// ci#1207: the automatic development loop reads its tickets from the Forgejo
// tracker at git.msgmate.io, so the forge helpers have to understand that forge -
// web and REST-API shape - and must never fall back to github.com for a ticket
// that lives elsewhere.
func TestParseIssueURLForge(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   IssueRef
		wantOK bool
	}{
		{
			name:   "forgejo web issue",
			in:     "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want:   IssueRef{Forge: ForgeForgejo, Host: ForgejoHost, Slug: CITrackerSlug, Number: 1207, Kind: KindIssue},
			wantOK: true,
		},
		{
			name:   "forgejo web pull with trailing slash and fragment",
			in:     "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/270/#note",
			want:   IssueRef{Forge: ForgeForgejo, Host: ForgejoHost, Slug: "msgmate-io/open-chat-go", Number: 270, Kind: KindPull},
			wantOK: true,
		},
		{
			name:   "forgejo rest issue",
			in:     "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want:   IssueRef{Forge: ForgeForgejo, Host: ForgejoHost, Slug: CITrackerSlug, Number: 1207, Kind: KindIssue},
			wantOK: true,
		},
		{
			name:   "forgejo rest pull with query",
			in:     "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/270?state=open",
			want:   IssueRef{Forge: ForgeForgejo, Host: ForgejoHost, Slug: "msgmate-io/open-chat-go", Number: 270, Kind: KindPull},
			wantOK: true,
		},
		{
			name:   "github web issue still parses",
			in:     "https://github.com/msgmate-io/open-chat-go-ci/issues/813",
			want:   IssueRef{Forge: ForgeGitHub, Host: gitHubWebHost, Slug: CITrackerSlug, Number: 813, Kind: KindIssue},
			wantOK: true,
		},
		{
			name:   "github rest issue still parses",
			in:     "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/927",
			want:   IssueRef{Forge: ForgeGitHub, Host: gitHubAPIHost, Slug: "msgmate-io/open-chat-go", Number: 927, Kind: KindPull},
			wantOK: true,
		},
		{
			name:   "unknown forge is rejected, not downgraded",
			in:     "https://gitlab.example.com/msgmate-io/open-chat-go-ci/issues/5",
			wantOK: false,
		},
		{
			name:   "forge url without a number is rejected",
			in:     "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/",
			wantOK: false,
		},
		{
			name:   "forge url with a non-numeric number is rejected",
			in:     "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/latest",
			wantOK: false,
		},
		{
			name:   "non-issue path is rejected",
			in:     "https://git.msgmate.io/msgmate-io/open-chat-go-ci",
			wantOK: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := ParseIssueURL(testCase.in)
			if ok != testCase.wantOK {
				t.Fatalf("ParseIssueURL(%q) ok = %v, want %v (got %+v)", testCase.in, ok, testCase.wantOK, got)
			}
			if !testCase.wantOK {
				return
			}
			if got != testCase.want {
				t.Fatalf("ParseIssueURL(%q) = %+v, want %+v", testCase.in, got, testCase.want)
			}
		})
	}
}

// TestIssueRefRoundTrip pins the property the loop relies on: rendering a ref and
// parsing it back yields the same forge, slug, number and kind.
func TestIssueRefRoundTrip(t *testing.T) {
	refs := []IssueRef{
		TrackerRef(1207),
		{Forge: ForgeForgejo, Host: ForgejoHost, Slug: "msgmate-io/open-chat-go", Number: 270, Kind: KindPull},
		{Forge: ForgeGitHub, Host: gitHubWebHost, Slug: CITrackerSlug, Number: 813, Kind: KindIssue},
	}
	for _, ref := range refs {
		web := ref.WebURL()
		parsed, ok := ParseIssueURL(web)
		if !ok {
			t.Fatalf("WebURL %q of %+v does not parse back", web, ref)
		}
		if parsed.Forge != ref.Forge || parsed.Slug != ref.Slug || parsed.Number != ref.Number || parsed.Kind != ref.Kind {
			t.Fatalf("web round trip of %+v via %q gave %+v", ref, web, parsed)
		}
		api := ref.APIURL()
		if api == "" {
			t.Fatalf("APIURL of %+v is empty", ref)
		}
		parsedAPI, ok := ParseIssueURL(api)
		if !ok {
			t.Fatalf("APIURL %q of %+v does not parse back", api, ref)
		}
		if parsedAPI.Forge != ref.Forge || parsedAPI.Slug != ref.Slug || parsedAPI.Number != ref.Number || parsedAPI.Kind != ref.Kind {
			t.Fatalf("api round trip of %+v via %q gave %+v", ref, api, parsedAPI)
		}
	}
}

func TestIssueRefURLs(t *testing.T) {
	tracker := TrackerRef(1207)
	if got, want := tracker.WebURL(), "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("WebURL = %q, want %q", got, want)
	}
	if got, want := tracker.APIURL(), "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207"; got != want {
		t.Fatalf("APIURL = %q, want %q", got, want)
	}
	if got, want := tracker.Reference(), "msgmate-io/open-chat-go-ci#1207"; got != want {
		t.Fatalf("Reference = %q, want %q", got, want)
	}
	// The merge gate (ci#813) only accepts a standalone, unformatted tracker line.
	if got, want := tracker.TrackerLine(), "Closes msgmate-io/open-chat-go-ci#1207"; got != want {
		t.Fatalf("TrackerLine = %q, want %q", got, want)
	}
	gitHubPull := IssueRef{Forge: ForgeGitHub, Slug: "msgmate-io/open-chat-go", Number: 927, Kind: KindPull}
	if got, want := gitHubPull.WebURL(), "https://github.com/msgmate-io/open-chat-go/pulls/927"; got != want {
		t.Fatalf("github WebURL = %q, want %q", got, want)
	}
	if got, want := gitHubPull.APIURL(), "https://api.github.com/repos/msgmate-io/open-chat-go/pulls/927"; got != want {
		t.Fatalf("github APIURL = %q, want %q", got, want)
	}
	if got := (IssueRef{}).APIURL(); got != "" {
		t.Fatalf("empty ref APIURL = %q, want empty", got)
	}
}

// TestParseIssueRef covers the short references agents and triggers write into
// chat: a bare ticket number is a ticket of the loop's own tracker on the Forgejo
// instance, `gh#` stays on github.com and a qualified ref keeps its host.
func TestParseIssueRef(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		fallback string
		want     IssueRef
		wantOK   bool
	}{
		{
			name:   "bare tracker number resolves to the forgejo tracker",
			in:     "ci#1207",
			want:   TrackerRef(1207),
			wantOK: true,
		},
		{
			name:   "hash-only tracker number resolves to the forgejo tracker",
			in:     "#1207",
			want:   TrackerRef(1207),
			wantOK: true,
		},
		{
			name:   "gh prefix stays on github",
			in:     "gh#813",
			want:   IssueRef{Forge: ForgeGitHub, Host: gitHubWebHost, Slug: CITrackerSlug, Number: 813, Kind: KindIssue},
			wantOK: true,
		},
		{
			name:   "owner/repo ref uses the fallback host",
			in:     "msgmate-io/open-chat-go#270",
			want:   IssueRef{Forge: ForgeForgejo, Host: ForgejoHost, Slug: "msgmate-io/open-chat-go", Number: 270, Kind: KindIssue},
			wantOK: true,
		},
		{
			name:   "qualified ref keeps its own host",
			in:     "github.com/msgmate-io/open-chat-go-ci#813",
			want:   IssueRef{Forge: ForgeGitHub, Host: gitHubWebHost, Slug: CITrackerSlug, Number: 813, Kind: KindIssue},
			wantOK: true,
		},
		{
			name:     "unknown fallback host is rejected",
			in:       "owner/repo#1",
			fallback: "gitlab.example.com",
			wantOK:   false,
		},
		{
			name:   "bare number without a prefix is rejected",
			in:     "1207",
			wantOK: false,
		},
		{
			name:   "empty ref is rejected",
			in:     "   ",
			wantOK: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := ParseIssueRef(testCase.in, testCase.fallback)
			if ok != testCase.wantOK {
				t.Fatalf("ParseIssueRef(%q, %q) ok = %v, want %v (got %+v)", testCase.in, testCase.fallback, ok, testCase.wantOK, got)
			}
			if !testCase.wantOK {
				return
			}
			if got != testCase.want {
				t.Fatalf("ParseIssueRef(%q, %q) = %+v, want %+v", testCase.in, testCase.fallback, got, testCase.want)
			}
		})
	}
}

// TestForgeOfURL recognises the origin remotes a sandbox clones from.
func TestForgeOfURL(t *testing.T) {
	cases := map[string]Forge{
		"https://git.msgmate.io/msgmate-io/open-chat-go.git": ForgeForgejo,
		"git@git.msgmate.io:msgmate-io/open-chat-go.git":     ForgeForgejo,
		"https://github.com/msgmate-io/open-chat-go.git":     ForgeGitHub,
		"git@github.com:msgmate-io/open-chat-go-ci.git":      ForgeGitHub,
		"ssh://git@git.msgmate.io/msgmate-io/open-chat-go":   ForgeForgejo,
		"https://gitlab.example.com/a/b.git":                 ForgeUnknown,
		"":                                                   ForgeUnknown,
	}
	for raw, want := range cases {
		if got := ForgeOfURL(raw); got != want {
			t.Fatalf("ForgeOfURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
