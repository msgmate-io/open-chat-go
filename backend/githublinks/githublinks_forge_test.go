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
