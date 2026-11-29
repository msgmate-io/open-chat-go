package forgehost

import (
	"reflect"
	"testing"
)

// clearForgeEnv unsets every knob the resolver reads so a test starts from the
// public-GitHub default.
func clearForgeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{APIBaseEnv, WebHostEnv, legacyAPIBaseEnv, "OPEN_CHAT_FORGE_TOKEN", "GITEA_TOKEN", "GITHUB_TOKEN", "GH_TOKEN", "OPEN_CHAT_GITHUB_POST_TOKEN"} {
		t.Setenv(key, "")
	}
}

func TestDefaultResolvesToPublicGitHub(t *testing.T) {
	clearForgeEnv(t)

	if got, want := APIBase(), GitHubAPIBase; got != want {
		t.Fatalf("APIBase() = %q, want %q", got, want)
	}
	if got, want := APIHost(), GitHubAPIHost; got != want {
		t.Fatalf("APIHost() = %q, want %q", got, want)
	}
	if got, want := WebHost(), GitHubHost; got != want {
		t.Fatalf("WebHost() = %q, want %q", got, want)
	}
	if SelfHosted() {
		t.Fatal("SelfHosted() = true for the public GitHub default")
	}
	if hosts := Hosts(); len(hosts) != 0 {
		t.Fatalf("Hosts() = %v, want none for the public GitHub default", hosts)
	}
	if env := CLIHostEnv(); env != nil {
		t.Fatalf("CLIHostEnv() = %v, want nil for the public GitHub default", env)
	}
}

func TestForgejoDeploymentDerivesWebHost(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(APIBaseEnv, "https://git.msgmate.io/api/v1/")

	if got, want := APIBase(), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("APIBase() = %q, want %q (trailing slash trimmed)", got, want)
	}
	if got, want := APIHost(), "git.msgmate.io"; got != want {
		t.Fatalf("APIHost() = %q, want %q", got, want)
	}
	if got, want := WebHost(), "git.msgmate.io"; got != want {
		t.Fatalf("WebHost() = %q, want %q", got, want)
	}
	if !SelfHosted() {
		t.Fatal("SelfHosted() = false for git.msgmate.io")
	}
	if got, want := Hosts(), []string{"git.msgmate.io"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Hosts() = %v, want %v", got, want)
	}
	env := CLIHostEnv()
	if env["GH_HOST"] != "git.msgmate.io" || env["GITEA_HOST"] != "git.msgmate.io" {
		t.Fatalf("CLIHostEnv() = %v, want GH_HOST/GITEA_HOST git.msgmate.io", env)
	}
}

func TestWebHostOverrideAndAPISubdomain(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(APIBaseEnv, "https://api.git.msgmate.io/api/v1")
	if got, want := WebHost(), "git.msgmate.io"; got != want {
		t.Fatalf("WebHost() = %q, want %q (api. label dropped)", got, want)
	}

	t.Setenv(WebHostEnv, "code.msgmate.io")
	if got, want := WebHost(), "code.msgmate.io"; got != want {
		t.Fatalf("WebHost() = %q, want the explicit override %q", got, want)
	}
	if got, want := Hosts(), []string{"api.git.msgmate.io", "code.msgmate.io"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Hosts() = %v, want %v", got, want)
	}
}

func TestLegacyEnvStillHonoured(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(legacyAPIBaseEnv, "http://127.0.0.1:8080")

	if got, want := APIBase(), "http://127.0.0.1:8080"; got != want {
		t.Fatalf("APIBase() = %q, want %q", got, want)
	}
	if got, want := APIHost(), "127.0.0.1"; got != want {
		t.Fatalf("APIHost() = %q, want %q", got, want)
	}
}

func TestAPIBaseEnvWinsOverLegacy(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(legacyAPIBaseEnv, "https://api.github.com")
	t.Setenv(APIBaseEnv, "https://git.msgmate.io/api/v1")

	if got, want := APIBase(), "https://git.msgmate.io/api/v1"; got != want {
		t.Fatalf("APIBase() = %q, want the new env to win over the legacy one (%q)", got, want)
	}
}

func TestAppendHostsKeepsOrderAndDeduplicates(t *testing.T) {
	clearForgeEnv(t)
	t.Setenv(APIBaseEnv, "https://git.msgmate.io/api/v1")

	got := AppendHosts([]string{"github.com", "API.github.com"}, "Git.msgmate.io", "")
	want := []string{"github.com", "API.github.com", "git.msgmate.io"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AppendHosts() = %v, want %v", got, want)
	}
	// The input slice must not be mutated.
	base := []string{"a.example"}
	AppendHosts(base, "b.example")
	if !reflect.DeepEqual(base, []string{"a.example"}) {
		t.Fatalf("AppendHosts mutated its input: %v", base)
	}
}

func TestTokenFromEnvOrder(t *testing.T) {
	clearForgeEnv(t)
	if got := TokenFromEnv(); got != "" {
		t.Fatalf("TokenFromEnv() = %q, want empty", got)
	}
	t.Setenv("GITEA_TOKEN", "forge-token")
	if got, want := TokenFromEnv(), "forge-token"; got != want {
		t.Fatalf("TokenFromEnv() = %q, want %q", got, want)
	}
	t.Setenv("GH_TOKEN", "gh-token")
	if got, want := TokenFromEnv(), "gh-token"; got != want {
		t.Fatalf("TokenFromEnv() = %q, want the earlier env name to win (%q)", got, want)
	}
}
