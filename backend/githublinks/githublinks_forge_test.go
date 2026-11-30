package githublinks

import "testing"

// The automatic development loop (ci#1207) resolves the forge from the
// deployment environment, so these tests exercise both flavours: GitHub (the
// default) and the Forgejo instance at git.msgmate.io that serves its web UI and
// its REST API from one host under /api/v1.
func TestProviderForgejoFor(t *testing.T) {
	cases := []struct {
		provider string
		want     bool
	}{
		{"", false},
		{"github", false},
		{"GitHub", false},
		{"forgejo", true},
		{"Forgejo", true},
		{" gitea ", true},
		{"unknown", false},
	}
	for _, tc := range cases {
		if got := ProviderForgejoFor(tc.provider); got != tc.want {
			t.Fatalf("ProviderForgejoFor(%q) = %v, want %v", tc.provider, got, tc.want)
		}
	}
}

func TestHumanURLForgejo(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "forgejo issue api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo pull api url becomes web url",
			in:   "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go/pulls/42",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go/pulls/42",
		},
		{
			name: "forgejo web url is left untouched",
			in:   "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
			want: "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
		},
		{
			name: "forgejo non-repo api url is left untouched",
			in:   "https://git.msgmate.io/api/v1/user",
			want: "https://git.msgmate.io/api/v1/user",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HumanURL(tc.in); got != tc.want {
				t.Fatalf("HumanURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAPIBaseFor(t *testing.T) {
	cases := []struct {
		name     string
		webBase  string
		provider string
		want     string
	}{
		{
			name:     "github web base maps to the api host",
			webBase:  "https://github.com",
			provider: ProviderGitHub,
			want:     "https://api.github.com",
		},
		{
			name:     "trailing slash and whitespace are tolerated",
			webBase:  " https://github.com/ ",
			provider: "",
			want:     "https://api.github.com",
		},
		{
			name:     "forgejo web base gains the api prefix",
			webBase:  "https://git.msgmate.io",
			provider: ProviderForgejo,
			want:     "https://git.msgmate.io/api/v1",
		},
		{
			name:     "forgejo api base is idempotent",
			webBase:  "https://git.msgmate.io/api/v1",
			provider: ProviderForgejo,
			want:     "https://git.msgmate.io/api/v1",
		},
		{
			name:     "unknown host is returned unchanged",
			webBase:  "http://127.0.0.1:3000",
			provider: ProviderGitHub,
			want:     "http://127.0.0.1:3000",
		},
		{
			name:     "empty stays empty",
			webBase:  "   ",
			provider: ProviderForgejo,
			want:     "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := APIBaseFor(tc.webBase, tc.provider); got != tc.want {
				t.Fatalf("APIBaseFor(%q, %q) = %q, want %q", tc.webBase, tc.provider, got, tc.want)
			}
		})
	}
}

func TestWebBaseFor(t *testing.T) {
	cases := []struct {
		name    string
		apiBase string
		want    string
	}{
		{"github api host maps to the web host", "https://api.github.com", "https://github.com"},
		{"forgejo api base loses the prefix", "https://git.msgmate.io/api/v1", "https://git.msgmate.io"},
		{"extra trailing slash is tolerated", "https://git.msgmate.io/api/v1/", "https://git.msgmate.io"},
		{"unknown base is returned unchanged", "http://127.0.0.1:3000/api/v4", "http://127.0.0.1:3000/api/v4"},
		{"empty stays empty", "  ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WebBaseFor(tc.apiBase); got != tc.want {
				t.Fatalf("WebBaseFor(%q) = %q, want %q", tc.apiBase, got, tc.want)
			}
		})
	}
}

func TestForgeBaseResolution(t *testing.T) {
	t.Run("forgejo web base drives both directions", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		if got := ForgeAPIBase(); got != "https://git.msgmate.io/api/v1" {
			t.Fatalf("ForgeAPIBase() = %q", got)
		}
		if got := ForgeWebBase(); got != "https://git.msgmate.io" {
			t.Fatalf("ForgeWebBase() = %q", got)
		}
	})

	t.Run("explicit api base wins", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		t.Setenv(EnvGitAPIBase, "http://127.0.0.1:3000/api/v1")
		if got := ForgeAPIBase(); got != "http://127.0.0.1:3000/api/v1" {
			t.Fatalf("ForgeAPIBase() = %q", got)
		}
		if got := ForgeWebBase(); got != "https://git.msgmate.io" {
			t.Fatalf("ForgeWebBase() = %q", got)
		}
	})

	t.Run("defaults stay github", func(t *testing.T) {
		if got := ForgeAPIBase(); got != "https://api.github.com" {
			t.Fatalf("ForgeAPIBase() = %q", got)
		}
		if got := ForgeWebBase(); got != "https://github.com" {
			t.Fatalf("ForgeWebBase() = %q", got)
		}
	})
}

// ci#1207: the deployment runs a split forge. Its code lives on the Forgejo
// instance at git.msgmate.io under open-chat/*, while the automatic development
// loop keeps its ticket tracker on github.com (msgmate-io/open-chat-go-ci). A
// single global provider switch cannot serve that, so ownership is resolved per
// repository reference.
func TestSplitForgeOwnerRouting(t *testing.T) {
	t.Run("default split", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		for _, name := range []string{EnvGitAPIBase, EnvGitHubAPIBase} {
			t.Setenv(name, "")
		}
		// Unset/empty so the deployment default applies.
		t.Setenv(EnvGitForgejoOwners, "")
		owners := ForgejoOwners()
		if len(owners) != 2 || owners[0] != "open-chat" || owners[1] != "msgmate-io" {
			t.Fatalf("ForgejoOwners() = %v, want [open-chat msgmate-io]", owners)
		}
		if got := APIBaseForRepo("open-chat/open-chat-go"); got != "https://git.msgmate.io/api/v1" {
			t.Fatalf("APIBaseForRepo(open-chat/open-chat-go) = %q", got)
		}
		// ci#1207: the tracker moved to the same Forgejo instance, so its bare
		// owner reference must route there too - routing it to api.github.com is
		// what made every ticket read/write 404.
		if got := APIBaseForRepo("msgmate-io/open-chat-go-ci"); got != "https://git.msgmate.io/api/v1" {
			t.Fatalf("APIBaseForRepo(msgmate-io/open-chat-go-ci) = %q", got)
		}
		// A full URL is accepted as well, and the owner still decides.
		if got := WebBaseForRepo("https://git.msgmate.io/open-chat/open-chat-go"); got != "https://git.msgmate.io" {
			t.Fatalf("WebBaseForRepo(forgejo url) = %q", got)
		}
		// An owner outside the split is still a github.com repository.
		if got := WebBaseForRepo("someotherorg/other-repo"); got != "https://github.com" {
			t.Fatalf("WebBaseForRepo(github repo) = %q", got)
		}
		if got := ProviderForRepo("open-chat/open-chat-go"); got != ProviderForgejo {
			t.Fatalf("ProviderForRepo(open-chat) = %q", got)
		}
		if got := ProviderForRepo("msgmate-io/open-chat-go-ci"); got != ProviderForgejo {
			t.Fatalf("ProviderForRepo(msgmate-io) = %q", got)
		}
		if got := ProviderForRepo("someotherorg/other-repo"); got != ProviderGitHub {
			t.Fatalf("ProviderForRepo(other owner) = %q", got)
		}
	})

	t.Run("single forge deployment", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		t.Setenv(EnvGitForgejoOwners, "all")
		if owners := ForgejoOwners(); owners != nil {
			t.Fatalf("ForgejoOwners() = %v, want nil", owners)
		}
		if got := APIBaseForRepo("msgmate-io/open-chat-go-ci"); got != "https://git.msgmate.io/api/v1" {
			t.Fatalf("APIBaseForRepo() = %q", got)
		}
	})

	t.Run("explicit owner list", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		t.Setenv(EnvGitForgejoOwners, " open-chat , msgmate-io ")
		for _, repo := range []string{"open-chat/open-chat-go", "msgmate-io/open-chat-go-ci"} {
			if got := APIBaseForRepo(repo); got != "https://git.msgmate.io/api/v1" {
				t.Fatalf("APIBaseForRepo(%q) = %q", repo, got)
			}
		}
		if got := APIBaseForRepo("someone/else"); got != "https://api.github.com" {
			t.Fatalf("APIBaseForRepo(someone/else) = %q", got)
		}
	})

	t.Run("github deployment keeps github for tracked repos", func(t *testing.T) {
		for _, name := range []string{EnvGitProvider, EnvGitWebBase, EnvGitAPIBase, EnvGitForgejoOwners} {
			t.Setenv(name, "")
		}
		t.Setenv(EnvGitHubAPIBase, "https://github.example.test/api/v3")
		if got := APIBaseForRepo("msgmate-io/open-chat-go-ci"); got != "https://github.example.test/api/v3" {
			t.Fatalf("APIBaseForRepo() = %q", got)
		}
		if got := ProviderForRepo("open-chat/open-chat-go"); got != ProviderGitHub {
			t.Fatalf("ProviderForRepo() = %q", got)
		}
	})

	t.Run("forgejo override never leaks to github repos", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		t.Setenv(EnvGitAPIBase, "https://git.msgmate.io/api/v1")
		// An owner outside the split stays a github.com repository even with the
		// Forgejo REST base pinned globally.
		if got := APIBaseForRepo("someotherorg/other-repo"); got != "https://api.github.com" {
			t.Fatalf("APIBaseForRepo() = %q, want api.github.com", got)
		}
	})

	// The tracker moved to the Forgejo instance while keeping the msgmate-io
	// owner, so both a full ticket URL and the bare owner reference have to
	// resolve there (ci#1207).
	t.Run("full forgejo url beats the owner split", func(t *testing.T) {
		t.Setenv(EnvGitProvider, ProviderForgejo)
		t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
		for _, name := range []string{EnvGitAPIBase, EnvGitHubAPIBase, EnvGitForgejoOwners} {
			t.Setenv(name, "")
		}
		tracker := "https://git.msgmate.io/msgmate-io/open-chat-go-ci"
		if got := APIBaseForRepo(tracker); got != "https://git.msgmate.io/api/v1" {
			t.Fatalf("APIBaseForRepo(%q) = %q", tracker, got)
		}
		if got := WebBaseForRepo("https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"); got != "https://git.msgmate.io" {
			t.Fatalf("WebBaseForRepo() = %q", got)
		}
		if got := ProviderForRepo(tracker); got != ProviderForgejo {
			t.Fatalf("ProviderForRepo() = %q", got)
		}
		// The bare owner reference resolves to the same forge as the URL, so a
		// dispatch and its ticket agree on where the tracker lives.
		if got := ProviderForRepo("msgmate-io/open-chat-go-ci"); got != ProviderForgejo {
			t.Fatalf("ProviderForRepo(bare) = %q, want forgejo", got)
		}
		// An explicit github.com URL is never routed to the Forgejo instance.
		if got := ProviderForRepo("https://github.com/msgmate-io/open-chat-go-ci"); got != ProviderGitHub {
			t.Fatalf("ProviderForRepo(github url) = %q", got)
		}
	})
}

func TestProviderForEndpoint(t *testing.T) {
	t.Setenv(EnvGitProvider, ProviderForgejo)
	t.Setenv(EnvGitWebBase, "https://git.msgmate.io")
	cases := []struct {
		endpoint string
		want     string
	}{
		{"https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go", ProviderForgejo},
		{"https://git.msgmate.io/api/v1", ProviderForgejo},
		{"https://api.github.com/repos/msgmate-io/open-chat-go-ci", ProviderGitHub},
		{"", ProviderForgejo},
	}
	for _, tc := range cases {
		if got := ProviderForEndpoint(tc.endpoint); got != tc.want {
			t.Fatalf("ProviderForEndpoint(%q) = %q, want %q", tc.endpoint, got, tc.want)
		}
	}
}
