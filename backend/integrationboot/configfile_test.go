package integrationboot

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type testFileResolver struct {
	name    string
	enabled bool
	prefix  string
	replace string
	err     error
	calls   *int
}

func (r *testFileResolver) Name() string  { return r.name }
func (r *testFileResolver) Enabled() bool { return r.enabled }
func (r *testFileResolver) ResolveFile(_ context.Context, req ConfigFileRequest) ([]byte, bool, error) {
	if r.calls != nil {
		*r.calls++
	}
	if r.err != nil {
		return nil, true, r.err
	}
	if r.prefix == "" || !strings.HasPrefix(req.Path, r.prefix) {
		return nil, false, nil
	}
	return []byte(r.replace), true, nil
}

func resetFileResolvers(t *testing.T) {
	t.Helper()
	fileResolversMu.Lock()
	fileResolvers = map[string]ConfigFileResolver{}
	fileResolversMu.Unlock()
}

func TestRegisterConfigFileResolverRejectsBadInput(t *testing.T) {
	resetFileResolvers(t)
	if err := RegisterConfigFileResolver(nil); err == nil {
		t.Fatal("expected an error for a nil resolver")
	}
	if err := RegisterConfigFileResolver(&testFileResolver{name: "  "}); err == nil {
		t.Fatal("expected an error for an empty name")
	}
	if err := RegisterConfigFileResolver(&testFileResolver{name: "TVault"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := RegisterConfigFileResolver(&testFileResolver{name: "tvault"}); err == nil {
		t.Fatal("expected a duplicate-name error")
	}
}

func TestConfigFileResolversAreOrderedByName(t *testing.T) {
	resetFileResolvers(t)
	for _, name := range []string{"zeta", "alpha", "mid"} {
		if err := RegisterConfigFileResolver(&testFileResolver{name: name}); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	got := []string{}
	for _, resolver := range ConfigFileResolvers() {
		got = append(got, resolver.Name())
	}
	want := []string{"alpha", "mid", "zeta"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("resolvers = %v, want %v", got, want)
	}
}

func TestConfigFileResolverErrorsPropagate(t *testing.T) {
	resetFileResolvers(t)
	calls := 0
	want := errors.New("bad envelope")
	if err := RegisterConfigFileResolver(&testFileResolver{name: "a", enabled: true, err: want, calls: &calls}); err != nil {
		t.Fatal(err)
	}
	resolver := ConfigFileResolvers()[0]
	if !resolver.Enabled() {
		t.Fatal("expected enabled resolver")
	}
	_, handled, err := resolver.ResolveFile(context.Background(), ConfigFileRequest{Path: "x"})
	if !handled || !errors.Is(err, want) {
		t.Fatalf("expected resolver error, got handled=%v err=%v", handled, err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}
