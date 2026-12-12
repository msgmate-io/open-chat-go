package providerfallback

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// stubRegistry is a ProviderRegistry whose fallback answers are set by the test.
type stubRegistry struct {
	fallback string
	ok       bool
	endpoint string
	err      error
}

func (s stubRegistry) BudgetFallbackBackend(primary string) (string, bool) {
	if !s.ok {
		return "", false
	}
	return s.fallback, true
}

func (s stubRegistry) FallbackEndpoint(primary, fallback, primaryEndpoint string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	if s.endpoint != "" {
		return s.endpoint, nil
	}
	return primaryEndpoint, nil
}

func keyFunc(keys map[string]string) func(string) string {
	return func(backend string) string { return keys[backend] }
}

// TestNoFallbackConfiguredKeepsPrimary pins the default deployment shape: no
// second key registered means the primary keeps serving even when it is marked
// out of budget, so behaviour is never changed silently.
func TestNoFallbackConfiguredKeepsPrimary(t *testing.T) {
	s := NewWithRegistry(stubRegistry{ok: false})
	s.NoteKeyLimit("openrouter")

	got := s.Select("openrouter", "https://openrouter.ai/api/v1", "primary-key", keyFunc(nil))
	if got.Switched {
		t.Fatalf("Switched = true without a configured fallback")
	}
	if got.Backend != "openrouter" || got.Endpoint != "https://openrouter.ai/api/v1" || got.APIKey != "primary-key" {
		t.Fatalf("unexpected selection %+v", got)
	}
	if meta := got.Metadata(); meta["switched"] != false || meta["backend"] != "openrouter" {
		t.Fatalf("metadata = %v", meta)
	}
}

// TestKeyLimitRoutesToFallback is acceptance item 3: after a `key_limit`
// failure, new turns use the secondary provider and the switch is recorded.
func TestKeyLimitRoutesToFallback(t *testing.T) {
	s := NewWithRegistry(stubRegistry{fallback: "openrouter_fallback", ok: true, endpoint: "https://openrouter.ai/api/v1"})
	s.NoteKeyLimit("openrouter")

	got := s.Select("openrouter", "https://openrouter.ai/api/v1", "primary-key",
		keyFunc(map[string]string{"openrouter_fallback": "secondary-key"}))
	if !got.Switched {
		t.Fatal("Switched = false, want true after a key_limit failure")
	}
	if got.Backend != "openrouter_fallback" || got.APIKey != "secondary-key" {
		t.Fatalf("selection = %+v, want the fallback backend and its key", got)
	}
	if got.Reason != "primary_key_limit" {
		t.Fatalf("Reason = %q, want primary_key_limit", got.Reason)
	}
	meta := got.Metadata()
	if meta["switched"] != true || meta["reason"] != "primary_key_limit" || meta["backend"] != "openrouter_fallback" {
		t.Fatalf("metadata = %v", meta)
	}
	if _, ok := meta["since"]; !ok {
		t.Fatalf("metadata must record when the primary was marked out of budget: %v", meta)
	}
}

// TestMetadataNeverContainsKey guards the secret-free contract of the recorded
// switch.
func TestMetadataNeverContainsKey(t *testing.T) {
	s := NewWithRegistry(stubRegistry{fallback: "openrouter_fallback", ok: true})
	s.NoteKeyLimit("openrouter")
	got := s.Select("openrouter", "https://openrouter.ai/api/v1", "primary-secret",
		keyFunc(map[string]string{"openrouter_fallback": "secondary-secret"}))
	for key, value := range got.Metadata() {
		text := strings.ToLower(toString(value))
		if strings.Contains(text, "secret") {
			t.Fatalf("metadata %q leaks key material: %v", key, value)
		}
	}
}

func toString(value interface{}) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// TestPrimaryRecoveryRestoresPrimary pins that new turns return to the primary
// once it is cleared or the cooldown expires.
func TestPrimaryRecoveryRestoresPrimary(t *testing.T) {
	s := NewWithRegistry(stubRegistry{fallback: "openrouter_fallback", ok: true})
	keys := keyFunc(map[string]string{"openrouter_fallback": "secondary-key"})

	s.NoteKeyLimit("openrouter")
	if got := s.Select("openrouter", "e", "p", keys); !got.Switched {
		t.Fatal("expected the fallback while the primary is out of budget")
	}

	s.Clear("openrouter")
	if got := s.Select("openrouter", "e", "p", keys); got.Switched {
		t.Fatalf("Switched = true after Clear, want the primary again: %+v", got)
	}

	now := time.Unix(1700000000, 0)
	s.SetClock(func() time.Time { return now })
	s.NoteKeyLimit("openrouter")
	if !s.BudgetExhausted("openrouter") {
		t.Fatal("BudgetExhausted = false, want true right after a key_limit failure")
	}
	now = now.Add(DefaultCooldown + time.Second)
	if s.BudgetExhausted("openrouter") {
		t.Fatal("BudgetExhausted = true after the cooldown expired")
	}
	if got := s.Select("openrouter", "e", "p", keys); got.Switched {
		t.Fatalf("Switched = true after the cooldown, want the primary: %+v", got)
	}
}

// TestUnusableFallbackKeepsPrimary pins that a configured-but-keyless fallback
// never fails a turn: the primary is kept instead of sending an empty key.
func TestUnusableFallbackKeepsPrimary(t *testing.T) {
	s := NewWithRegistry(stubRegistry{fallback: "openrouter_fallback", ok: true})
	s.NoteKeyLimit("openrouter")

	if got := s.Select("openrouter", "e", "p", keyFunc(map[string]string{})); got.Switched {
		t.Fatalf("Switched = true with an unresolved fallback key: %+v", got)
	}
	if got := s.Select("openrouter", "e", "p", nil); got.Switched {
		t.Fatalf("Switched = true without a key resolver: %+v", got)
	}

	failing := NewWithRegistry(stubRegistry{fallback: "openrouter_fallback", ok: true, err: errors.New("missing host")})
	failing.NoteKeyLimit("openrouter")
	got := failing.Select("openrouter", "e", "p", keyFunc(map[string]string{"openrouter_fallback": "secondary-key"}))
	if got.Switched {
		t.Fatalf("Switched = true although the fallback endpoint failed to resolve: %+v", got)
	}
}

// TestNilSelectorIsInert keeps the zero-value call sites safe.
func TestNilSelectorIsInert(t *testing.T) {
	var s *Selector
	s.NoteKeyLimit("openrouter")
	s.Clear("openrouter")
	if s.BudgetExhausted("openrouter") {
		t.Fatal("nil selector reported an exhausted budget")
	}
	if got := s.Select("openrouter", "e", "p", keyFunc(nil)); got.Switched || got.Backend != "openrouter" {
		t.Fatalf("nil selector selection = %+v", got)
	}
}

// TestProvidersHaveNoChainedFallback pins that a fallback provider is never
// itself fell back from, which would allow routing loops.
func TestProvidersHaveNoChainedFallback(t *testing.T) {
	s := NewWithRegistry(stubRegistry{fallback: "openrouter_fallback_fallback", ok: true})
	s.NoteKeyLimit("openrouter_fallback")
	if got := s.Select("openrouter_fallback", "e", "p", keyFunc(map[string]string{"openrouter_fallback_fallback": "k"})); got.Switched {
		t.Fatalf("a fallback provider must not fall back again: %+v", got)
	}
}
