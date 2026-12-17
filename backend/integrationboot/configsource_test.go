package integrationboot

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type testSource struct {
	name    string
	enabled bool
	doc     []byte
	path    string
	prov    string
	err     error
	loaded  *int
}

func (s *testSource) Name() string  { return s.name }
func (s *testSource) Enabled() bool { return s.enabled }
func (s *testSource) Load(_ context.Context) ([]byte, string, string, error) {
	if s.loaded != nil {
		*s.loaded++
	}
	return s.doc, s.path, s.prov, s.err
}

// resetSources clears the registry between tests; the package registry is
// process-global by design.
func resetSources(t *testing.T) {
	t.Helper()
	mu.Lock()
	sources = map[string]ConfigSource{}
	mu.Unlock()
}

func TestRegisterConfigSourceRejectsBadInput(t *testing.T) {
	resetSources(t)
	if err := RegisterConfigSource(nil); err == nil {
		t.Fatal("expected an error for a nil source")
	}
	if err := RegisterConfigSource(&testSource{name: "  "}); err == nil {
		t.Fatal("expected an error for an empty name")
	}
	if err := RegisterConfigSource(&testSource{name: "Git"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Names are case-insensitive identities.
	if err := RegisterConfigSource(&testSource{name: "git"}); err == nil {
		t.Fatal("expected a duplicate-name error")
	}
}

func TestConfigSourcesAreOrderedByName(t *testing.T) {
	resetSources(t)
	for _, name := range []string{"zeta", "alpha", "mid"} {
		if err := RegisterConfigSource(&testSource{name: name}); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	got := []string{}
	for _, source := range ConfigSources() {
		got = append(got, source.Name())
	}
	want := []string{"alpha", "mid", "zeta"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("sources = %v, want %v", got, want)
	}
}

func TestFirstEnabledSourceSkipsDisabledSources(t *testing.T) {
	resetSources(t)
	enabled := &testSource{name: "b-enabled", enabled: true, doc: []byte("x"), path: "/tmp/open-chat.yaml"}
	if err := RegisterConfigSource(&testSource{name: "a-disabled", enabled: false}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterConfigSource(enabled); err != nil {
		t.Fatal(err)
	}
	got := FirstEnabledSource()
	if got == nil || got.Name() != enabled.Name() {
		t.Fatalf("FirstEnabledSource() = %#v, want %q", got, enabled.Name())
	}

	resetSources(t)
	if err := RegisterConfigSource(&testSource{name: "off", enabled: false}); err != nil {
		t.Fatal(err)
	}
	if got := FirstEnabledSource(); got != nil {
		t.Fatalf("FirstEnabledSource() = %#v, want nil", got)
	}
}

func TestLoadIntegrationConfigSourceReportsErrors(t *testing.T) {
	resetSources(t)
	if err := RegisterConfigSource(&testSource{name: "git", enabled: true, err: errors.New("clone failed")}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadIntegrationConfigSource(context.Background()); err == nil {
		t.Fatal("expected the source error to be returned")
	}
}

func TestLoadIntegrationConfigSourceReturnsDisabledAsNoDocument(t *testing.T) {
	resetSources(t)
	if err := RegisterConfigSource(&testSource{name: "git", enabled: false, doc: []byte("ignored")}); err != nil {
		t.Fatal(err)
	}
	doc, path, prov, err := LoadIntegrationConfigSource(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if doc != nil || path != "" || prov != "" {
		t.Fatalf("expected no document, got doc=%q path=%q prov=%q", doc, path, prov)
	}
}

func TestLoadIntegrationConfigSourceReturnsDocumentAndProvenance(t *testing.T) {
	resetSources(t)
	want := &testSource{
		name:    "git",
		enabled: true,
		doc:     []byte("env: {}\n"),
		path:    "/tmp/config-repo/open-chat.yaml",
		prov:    "git https://example/repo@main abc1234",
	}
	loaded := 0
	want.loaded = &loaded
	if err := RegisterConfigSource(want); err != nil {
		t.Fatal(err)
	}
	doc, path, prov, err := LoadIntegrationConfigSource(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(doc) != string(want.doc) || path != want.path || prov != want.prov {
		t.Fatalf("got doc=%q path=%q prov=%q", doc, path, prov)
	}
	if loaded != 1 {
		t.Fatalf("source loaded %d times, want 1", loaded)
	}
}

func TestLoadIntegrationConfigSourceRejectsEmptyDocument(t *testing.T) {
	resetSources(t)
	if err := RegisterConfigSource(&testSource{name: "git", enabled: true, doc: []byte("  \n")}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadIntegrationConfigSource(context.Background()); err == nil {
		t.Fatal("expected an empty document to be an error, not a silently empty config")
	}
}
