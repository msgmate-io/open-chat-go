package gitforge

import (
	"net/http"
	"testing"
)

func TestResolveDefaultsToGitHub(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		baseURL  string
	}{
		{"empty", "", ""},
		{"github", "github", ""},
		{"github uppercase", " GitHub ", ""},
		{"unknown provider falls back", "bitbucket", "https://example.test"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forge := Resolve(tc.provider, tc.baseURL)
			if forge.IsForgejo() {
				t.Fatalf("Resolve(%q) resolved to forgejo", tc.provider)
			}
			if got, want := forge.APIBase(""), "https://api.github.com"; got != want {
				t.Fatalf("APIBase = %q, want %q", got, want)
			}
			if got, want := forge.WebBase(), "https://github.com"; got != want {
				t.Fatalf("WebBase = %q, want %q", got, want)
			}
			if got, want := forge.AuthScheme(), "Bearer"; got != want {
				t.Fatalf("AuthScheme = %q, want %q", got, want)
			}
		})
	}
}

func TestResolveForgejoDefaultsToGitMsgmateIO(t *testing.T) {
	for _, provider := range []string{"forgejo", "Forgejo", "gitea"} {
		forge := Resolve(provider, "")
		if !forge.IsForgejo() {
			t.Fatalf("Resolve(%q) did not resolve to forgejo", provider)
		}
		if got, want := forge.WebBase(), "https://git.msgmate.io"; got != want {
			t.Fatalf("WebBase = %q, want %q", got, want)
		}
		if got, want := forge.APIBase(""), "https://git.msgmate.io/api/v1"; got != want {
			t.Fatalf("APIBase = %q, want %q", got, want)
		}
		if got, want := forge.AuthScheme(), "token"; got != want {
			t.Fatalf("AuthScheme = %q, want %q", got, want)
		}
	}
}

func TestResolveForgejoBaseURLNormalization(t *testing.T) {
	cases := map[string]string{
		"https://git.msgmate.io":           "https://git.msgmate.io",
		"https://git.msgmate.io/":          "https://git.msgmate.io",
		"  https://git.msgmate.io/api/v1 ": "https://git.msgmate.io",
	}
	for input, want := range cases {
		forge := Resolve("forgejo", input)
		if got := forge.WebBase(); got != want {
			t.Fatalf("WebBase(%q) = %q, want %q", input, got, want)
		}
		if got, wantAPI := forge.APIBase(""), want+"/api/v1"; got != wantAPI {
			t.Fatalf("APIBase(%q) = %q, want %q", input, got, wantAPI)
		}
	}
}

func TestAPIBaseOverrideWins(t *testing.T) {
	forge := Resolve("forgejo", "")
	if got, want := forge.APIBase("http://127.0.0.1:8080/api/v1/"), "http://127.0.0.1:8080/api/v1"; got != want {
		t.Fatalf("APIBase override = %q, want %q", got, want)
	}
	github := Resolve("github", "")
	if got, want := github.APIBase("http://127.0.0.1:8080"), "http://127.0.0.1:8080"; got != want {
		t.Fatalf("github APIBase override = %q, want %q", got, want)
	}
}

func TestAuthorizeUsesProviderScheme(t *testing.T) {
	forgejoReq := &http.Request{Header: http.Header{}}
	Resolve("forgejo", "").Authorize(forgejoReq, "  secret-token  ")
	if got, want := forgejoReq.Header.Get("Authorization"), "token secret-token"; got != want {
		t.Fatalf("forgejo Authorization = %q, want %q", got, want)
	}

	githubReq := &http.Request{Header: http.Header{}}
	Resolve("github", "").Authorize(githubReq, "secret-token")
	if got, want := githubReq.Header.Get("Authorization"), "Bearer secret-token"; got != want {
		t.Fatalf("github Authorization = %q, want %q", got, want)
	}

	emptyReq := &http.Request{Header: http.Header{}}
	Resolve("forgejo", "").Authorize(emptyReq, "   ")
	if got := emptyReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("empty token set Authorization = %q, want no header", got)
	}

	// A nil request must not panic (defensive: callers build requests inline).
	Resolve("forgejo", "").Authorize(nil, "secret-token")
}

func TestCurrentReadsEnvironment(t *testing.T) {
	t.Setenv(EnvProvider, "forgejo")
	t.Setenv(EnvBaseURL, "https://git.example.test")
	forge := Current()
	if !forge.IsForgejo() {
		t.Fatal("Current() did not pick up OPEN_CHAT_GIT_PROVIDER")
	}
	if got, want := forge.APIBase(""), "https://git.example.test/api/v1"; got != want {
		t.Fatalf("APIBase = %q, want %q", got, want)
	}

	t.Setenv(EnvProvider, "")
	t.Setenv(EnvBaseURL, "")
	if Current().IsForgejo() {
		t.Fatal("Current() defaulted to forgejo, want github")
	}
}
