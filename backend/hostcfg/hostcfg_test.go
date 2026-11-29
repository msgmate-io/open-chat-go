package hostcfg

import "testing"

func TestDefaultsAreGitHub(t *testing.T) {
	t.Setenv(EnvAPIBase, "")
	t.Setenv(EnvWebBase, "")

	if got, want := APIBase(), DefaultAPIBase; got != want {
		t.Fatalf("APIBase() = %q, want %q", got, want)
	}
	if got, want := WebBase(), DefaultWebBase; got != want {
		t.Fatalf("WebBase() = %q, want %q", got, want)
	}
	if got, want := Host(), "github.com"; got != want {
		t.Fatalf("Host() = %q, want %q", got, want)
	}
	if !IsGitHub(APIBase()) {
		t.Fatalf("default API base must report as GitHub")
	}
	if got, want := AuthorizationHeader(APIBase(), "t0ken"), "Bearer t0ken"; got != want {
		t.Fatalf("AuthorizationHeader() = %q, want %q", got, want)
	}
}

func TestForgejoAPIBaseDrivesWebBaseAndHost(t *testing.T) {
	t.Setenv(EnvAPIBase, "https://git.msgmate.io/api/v1/")
	t.Setenv(EnvWebBase, "")

	if got, want := APIBase(), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("APIBase() = %q, want %q", got, want)
	}
	if got, want := WebBase(), "https://git.msgmate.io"; got != want {
		t.Fatalf("WebBase() = %q, want %q", got, want)
	}
	if got, want := Host(), "git.msgmate.io"; got != want {
		t.Fatalf("Host() = %q, want %q", got, want)
	}
	if IsGitHub(APIBase()) {
		t.Fatalf("a Forgejo base must not report as GitHub")
	}
	if got, want := AuthorizationHeader(APIBase(), "t0ken"), "token t0ken"; got != want {
		t.Fatalf("AuthorizationHeader() = %q, want %q", got, want)
	}
	endpoint := APIBase() + "/repos/msgmate-io/open-chat-go-ci/issues/1207/comments"
	if got, want := AuthorizationHeader(endpoint, "t0ken"), "token t0ken"; got != want {
		t.Fatalf("AuthorizationHeader(endpoint) = %q, want %q", got, want)
	}
	// An unrelated host keeps the historic scheme.
	if got, want := AuthorizationHeader(DefaultAPIBase, "t0ken"), "Bearer t0ken"; got != want {
		t.Fatalf("AuthorizationHeader(github) = %q, want %q", got, want)
	}
}

func TestExplicitWebBaseWins(t *testing.T) {
	t.Setenv(EnvAPIBase, "https://git.msgmate.io/api/v1")
	t.Setenv(EnvWebBase, "https://git.msgmate.io/")

	if got, want := WebBase(), "https://git.msgmate.io"; got != want {
		t.Fatalf("WebBase() = %q, want %q", got, want)
	}
}

func TestHostOf(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", DefaultHost},
		{"https://github.com", "github.com"},
		{"https://api.github.com/repos/o/r", "api.github.com"},
		{"http://localhost:3000", "localhost"},
		{"https://user:pw@git.example.test:8443/api/v1", "git.example.test"},
		{"git.msgmate.io", "git.msgmate.io"},
		{"https://[::1]:8080", "::1"},
	}
	for _, tc := range cases {
		if got := HostOf(tc.in); got != tc.want {
			t.Fatalf("HostOf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAuthorizationScheme(t *testing.T) {
	t.Setenv(EnvAPIBase, "")
	if got := AuthorizationScheme(""); got != "Bearer" {
		t.Fatalf("AuthorizationScheme(\"\") = %q, want Bearer", got)
	}
	if got := AuthorizationScheme("https://api.github.com"); got != "Bearer" {
		t.Fatalf("AuthorizationScheme(github) = %q, want Bearer", got)
	}

	t.Setenv(EnvAPIBase, "https://git.msgmate.io/api/v1")
	if got := AuthorizationScheme(""); got != "token" {
		t.Fatalf("AuthorizationScheme(\"\") with a forge base = %q, want token", got)
	}
	if got := AuthorizationScheme("https://git.msgmate.io/api/v1"); got != "token" {
		t.Fatalf("AuthorizationScheme(forge base) = %q, want token", got)
	}
	if got := AuthorizationScheme("https://api.github.com"); got != "Bearer" {
		t.Fatalf("AuthorizationScheme(github) = %q, want Bearer", got)
	}
	if got := AuthorizationHeader("https://git.msgmate.io/api/v1", "  "); got != "" {
		t.Fatalf("AuthorizationHeader with an empty token = %q, want empty", got)
	}
}

// A locally configured base without an API prefix (tests, proxies) must not
// change the wire format of the GitHub-shaped requests.
func TestBareConfiguredBaseKeepsBearer(t *testing.T) {
	t.Setenv(EnvAPIBase, "http://127.0.0.1:18080")
	if got, want := AuthorizationHeader("http://127.0.0.1:18080/repos/o/r/issues/1/comments", "t0ken"), "Bearer t0ken"; got != want {
		t.Fatalf("AuthorizationHeader() = %q, want %q", got, want)
	}
}

func TestEmptyEnvFallsBackToGitHubForScheme(t *testing.T) {
	t.Setenv(EnvAPIBase, "")
	if got := AuthorizationScheme(""); got != "Bearer" {
		t.Fatalf("AuthorizationScheme(\"\") = %q, want Bearer", got)
	}
}
