package devloop

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"backend/forgehost"
)

// testForgeClient points a client at a local server that speaks the two Forgejo
// endpoints. The forge is resolved by backend/forgehost, so the test only has to
// supply the resolved Forge - it does not re-implement base URL or header rules.
func testForgeClient(t *testing.T, srv *httptest.Server, token string) *ForgeClient {
	t.Helper()
	return &ForgeClient{
		Forge: forgehost.Forge{
			Provider: forgehost.ProviderForgejo,
			APIBase:  srv.URL + "/api/v1/",
			WebBase:  srv.URL,
		},
		Token: token,
		HTTP:  srv.Client(),
	}
}

// ci#1207: the loop has to be able to read the merge state of a PR that lives on
// the forge. This test drives the whole fetch path against a local server that
// speaks the two Forgejo endpoints.
func TestForgeClientFetchesMergeState(t *testing.T) {
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		if r.Header.Get("Authorization") != "token test-token" {
			t.Errorf("Authorization = %q, want the token header", r.Header.Get("Authorization"))
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls/7"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"mergeable":true,"draft":false,"base":{"ref":"dev"},"head":{"sha":"abc123"}}`))
		case strings.HasSuffix(r.URL.Path, "/commits/abc123/statuses"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"status":"success","context":"PR Gate"},
				{"status":"failure","context":"PR Gate"},
				{"status":"success","context":"forge / go"}
			]`))
		default:
			t.Errorf("unexpected forge path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := testForgeClient(t, srv, "test-token")
	state, err := client.FetchForgeMergeState("msgmate-io", "open-chat-go", 7)
	if err != nil {
		t.Fatalf("FetchForgeMergeState: %v", err)
	}
	if !state.Mergeable {
		t.Fatal("a non-draft mergeable PR against dev must be mergeable")
	}
	if len(state.Checks) != 2 || state.Checks["PR Gate"] != "success" || state.Checks["forge / go"] != "success" {
		t.Fatalf("checks = %v, want the newest conclusion per context", state.Checks)
	}
	if len(gotPaths) != 2 {
		t.Fatalf("paths = %v, want exactly the pull and the statuses call", gotPaths)
	}

	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	reading, err := client.FetchForgeReading(sig, "msgmate-io", "open-chat-go", 7)
	if err != nil {
		t.Fatalf("FetchForgeReading: %v", err)
	}
	if reading != RollupGreen {
		t.Fatalf("reading = %q, want %q", reading, RollupGreen)
	}
}

// A forge that answers an error must surface an error and an unevaluable
// reading - never a green light.
func TestForgeClientErrorIsUnevaluable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	client := testForgeClient(t, srv, "test-token")
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	reading, err := client.FetchForgeReading(sig, "msgmate-io", "open-chat-go", 7)
	if err == nil {
		t.Fatal("a forbidden forge answer must be an error")
	}
	if reading != RollupUnevaluable {
		t.Fatalf("reading = %q, want %q", reading, RollupUnevaluable)
	}
	if strings.Contains(err.Error(), "test-token") {
		t.Fatal("the error must never echo the token")
	}
}

// A pull without a head sha cannot be evaluated: the status call would be
// meaningless, so it is an error rather than an empty (green-ish) state.
func TestForgeClientMissingHeadIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"mergeable":true,"draft":false,"base":{"ref":"dev"}}`))
	}))
	defer srv.Close()

	client := testForgeClient(t, srv, "")
	if _, err := client.FetchForgeMergeState("msgmate-io", "open-chat-go", 7); err == nil {
		t.Fatal("a pull without a head sha must be an error")
	}
}

// A payload without `mergeable` (the forge has not computed it yet) is not
// mergeable, so the reading is blocked instead of green.
func TestForgeClientMissingMergeableIsBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/statuses") {
			_, _ = w.Write([]byte(`[{"status":"success","context":"PR Gate"}]`))
			return
		}
		_, _ = w.Write([]byte(`{"draft":false,"base":{"ref":"dev"},"head":{"sha":"abc123"}}`))
	}))
	defer srv.Close()

	client := testForgeClient(t, srv, "")
	state, err := client.FetchForgeMergeState("msgmate-io", "open-chat-go", 7)
	if err != nil {
		t.Fatalf("FetchForgeMergeState: %v", err)
	}
	sig := SignalFor("https://git.msgmate.io/open-chat/open-chat-go.git")
	if got := sig.ReadForgeState(state); got != RollupForgeBlocked {
		t.Fatalf("reading = %q, want %q", got, RollupForgeBlocked)
	}
}

// The client takes its forge and token from the shared resolver: with no
// OPEN_CHAT_GIT_* configuration the loop reads the forge that hosts its own
// repository, and the token comes from forgehost.EnvToken.
func TestForgeClientFromEnv(t *testing.T) {
	for _, key := range []string{forgehost.EnvProvider, forgehost.EnvAPIBase, forgehost.EnvWebBase, forgehost.EnvToken, ForgeTokenEnvAlias} {
		t.Setenv(key, "")
	}
	client := NewForgeClientFromEnv()
	if client.Forge.APIBase != "https://git.msgmate.io/api/v1" {
		t.Fatalf("APIBase = %q, want the forge that hosts %q", client.Forge.APIBase, DefaultForgeRepoURL)
	}
	if !client.Forge.IsForgejo() {
		t.Fatalf("provider = %q, want a Forgejo forge", client.Forge.Provider)
	}
	if client.Token != "" {
		t.Fatal("an unset token must stay empty")
	}

	t.Setenv(forgehost.EnvAPIBase, "https://forge.example/api/v1/")
	t.Setenv(forgehost.EnvWebBase, "https://forge.example")
	t.Setenv(forgehost.EnvToken, "abc")
	client = NewForgeClientFromEnv()
	if client.Forge.APIBase != "https://forge.example/api/v1" {
		t.Fatalf("APIBase = %q, want the configured forge base without a trailing slash", client.Forge.APIBase)
	}
	if client.Token != "abc" {
		t.Fatal("the token from the env must be used")
	}

	// The deployment scripts set the alias; it is read when the shared variable
	// is unset, and the shared variable wins when both are present.
	t.Setenv(forgehost.EnvToken, "")
	t.Setenv(ForgeTokenEnvAlias, "alias-token")
	if got := NewForgeClientFromEnv().Token; got != "alias-token" {
		t.Fatalf("token = %q, want the alias value", got)
	}
	t.Setenv(forgehost.EnvToken, "shared-token")
	if got := NewForgeClientFromEnv().Token; got != "shared-token" {
		t.Fatalf("token = %q, want the shared variable to win", got)
	}
}

// An unresolvable forge is an error, not a guess: the client fails closed rather
// than inventing an API base.
func TestForgeClientRejectsBadCoordinates(t *testing.T) {
	client := &ForgeClient{Forge: forgehost.Forge{Provider: forgehost.ProviderForgejo, APIBase: "http://127.0.0.1:1"}}
	if _, err := client.FetchForgeMergeState("", "open-chat-go", 7); err == nil {
		t.Fatal("a missing owner must be an error")
	}
	if _, err := client.FetchForgeMergeState("msgmate-io", "open-chat-go", 0); err == nil {
		t.Fatal("a non-positive pull number must be an error")
	}
	if _, err := (&ForgeClient{}).FetchForgeMergeState("msgmate-io", "open-chat-go", 7); err == nil {
		t.Fatal("a client without a resolved forge must be an error")
	}
}
